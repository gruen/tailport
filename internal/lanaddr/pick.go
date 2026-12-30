// Package lanaddr finds this machine's primary LAN address and the mDNS
// (.local) name it answers to (kata 8tvd). Pure stdlib; the interface list,
// the default-route lookup and the mDNS transport are package-level seams so
// tests never touch the real network.
package lanaddr

import (
	"net"
	"os"
	"strings"
)

// Iface is the slice of net.Interface the picker needs.
type Iface struct {
	Name  string
	Flags net.Flags
	Addrs []net.Addr
}

// interfaces lists this machine's interfaces. A seam for tests.
var interfaces = func() ([]Iface, error) {
	ifs, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	out := make([]Iface, 0, len(ifs))
	for _, i := range ifs {
		addrs, err := i.Addrs()
		if err != nil {
			continue
		}
		out = append(out, Iface{Name: i.Name, Flags: i.Flags, Addrs: addrs})
	}
	return out, nil
}

// defaultRouteIface names the interface owning the IPv4 default route, or ""
// when unknown. A seam for tests.
var defaultRouteIface = defaultRouteIfaceOS

// skippedPrefixes are interface-name prefixes that are never "the LAN":
// tailscale, container and VM bridges or host-only networks (Docker, Podman,
// libvirt, LXC/Incus, Kubernetes CNIs, VirtualBox, VMware, Parallels),
// ZeroTier, and macOS AWDL/low-latency/bridge interfaces.
var skippedPrefixes = []string{
	"tailscale", "utun", "docker", "br-", "veth", "podman", "cni", "virbr",
	"lxcbr", "lxdbr", "incusbr", "flannel", "cali", "kube",
	"vboxnet", "vmnet", "vnic", "zt",
	"bridge", "awdl", "llw",
}

func skipIface(name string) bool {
	n := strings.ToLower(name)
	for _, p := range skippedPrefixes {
		if strings.HasPrefix(n, p) {
			return true
		}
	}
	return false
}

var cgnat = &net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}

type candidate struct {
	iface   string
	ip      net.IP
	private bool
}

// Primary returns this machine's primary LAN IPv4 address as text, or "" when
// there is no candidate. It filters first (up, multicast, not loopback, not
// point-to-point, not a skipped interface, not link-local, not 100.64.0.0/10)
// so a full-tunnel VPN owning the default route can never win, then prefers
// private IPv4, breaking ties with the default-route interface. Cheap: call it
// on every scan so DHCP and Wi-Fi changes show.
func Primary() string {
	ifs, err := interfaces()
	if err != nil {
		return ""
	}
	return pick(ifs, defaultRouteIface())
}

func pick(ifs []Iface, defIface string) string {
	var cands []candidate
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagMulticast == 0 ||
			i.Flags&net.FlagLoopback != 0 || i.Flags&net.FlagPointToPoint != 0 ||
			skipIface(i.Name) {
			continue
		}
		for _, a := range i.Addrs {
			var ip net.IP
			switch v := a.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			ip4 := ip.To4()
			if ip4 == nil || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() || ip4.IsUnspecified() || cgnat.Contains(ip4) {
				continue
			}
			cands = append(cands, candidate{iface: i.Name, ip: ip4, private: ip4.IsPrivate()})
		}
	}
	best := -1
	score := func(c candidate) int {
		s := 0
		if c.private {
			s += 2
		}
		if defIface != "" && c.iface == defIface {
			s++
		}
		return s
	}
	for i, c := range cands {
		if best < 0 || score(c) > score(cands[best]) {
			best = i
		}
	}
	if best < 0 {
		return ""
	}
	return cands[best].ip.String()
}

// shortHostname is the OS hostname up to its first dot.
func shortHostname() string {
	h, _ := os.Hostname()
	h, _, _ = strings.Cut(h, ".")
	return h
}
