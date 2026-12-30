package lanaddr

import (
	"encoding/binary"
	"errors"
	"net"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Name is this machine's mDNS identity for its LAN address.
type Name struct {
	// Host is the <name>.local to show. When Answered is false it is only a
	// guess (the OS hostname + ".local"), good enough to show with a hint.
	Host string
	// Answered says a responder actually vouched for Host (macOS: scutil's
	// LocalHostName; Linux: a PTR reply from one of our own addresses).
	Answered bool
}

// Seams, replaced by tests.
var (
	goos = runtime.GOOS
	// scutilName runs `scutil --get LocalHostName` (macOS).
	scutilName = func() (string, error) {
		out, err := exec.Command("scutil", "--get", "LocalHostName").Output()
		return strings.TrimSpace(string(out)), err
	}
	// mdnsTarget is where the PTR query goes (the mDNS multicast group).
	mdnsTarget = &net.UDPAddr{IP: net.IPv4(224, 0, 0, 251), Port: 5353}
	// ownIPs lists this machine's own addresses; a reply is trusted only when
	// its source is one of them.
	ownIPs = func() []net.IP {
		addrs, _ := net.InterfaceAddrs()
		var out []net.IP
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok {
				out = append(out, n.IP)
			}
		}
		return out
	}
	// bindIP is the local address the query is sent from (nil = any).
	bindIP = func(ip net.IP) net.IP { return ip }
	// queryTimeout bounds the Linux lookup.
	queryTimeout = time.Second
)

// Lookup resolves the mDNS name for lanIP. It never blocks longer than about
// queryTimeout and never returns an empty Host unless the OS hostname is
// unknown too.
func Lookup(lanIP string) Name {
	fallback := ""
	if h := shortHostname(); h != "" {
		fallback = strings.ToLower(h) + ".local"
	}
	if goos == "darwin" {
		if n, err := scutilName(); err == nil && n != "" {
			return Name{Host: n + ".local", Answered: true}
		}
		return Name{Host: fallback}
	}
	if goos == "linux" {
		if n, ok := queryPTR(net.ParseIP(lanIP)); ok {
			return Name{Host: n, Answered: true}
		}
	}
	return Name{Host: fallback}
}

// encodeQuery builds a legacy-unicast PTR query (RFC 6762 6.7): non-5353 source
// port, QU bit clear, nonzero ID.
func encodeQuery(id uint16, ip net.IP) []byte {
	ip4 := ip.To4()
	b := make([]byte, 12, 64)
	binary.BigEndian.PutUint16(b[0:], id)
	binary.BigEndian.PutUint16(b[4:], 1) // QDCOUNT
	for i := 3; i >= 0; i-- {
		l := strconv.Itoa(int(ip4[i]))
		b = append(b, byte(len(l)))
		b = append(b, l...)
	}
	for _, l := range []string{"in-addr", "arpa"} {
		b = append(b, byte(len(l)))
		b = append(b, l...)
	}
	b = append(b, 0)
	b = binary.BigEndian.AppendUint16(b, 12) // PTR
	b = binary.BigEndian.AppendUint16(b, 1)  // IN
	return b
}

var errMalformed = errors.New("malformed dns message")

// readName decodes a possibly compressed name at off, returning it and the
// offset just past its in-place encoding.
func readName(msg []byte, off int) (string, int, error) {
	var parts []string
	end, jumped := 0, false
	for hops := 0; hops < 32; hops++ {
		if off >= len(msg) {
			return "", 0, errMalformed
		}
		c := int(msg[off])
		switch {
		case c == 0:
			if !jumped {
				end = off + 1
			}
			return strings.Join(parts, "."), end, nil
		case c&0xC0 == 0xC0:
			if off+1 >= len(msg) {
				return "", 0, errMalformed
			}
			if !jumped {
				end = off + 2
			}
			jumped = true
			off = (c&0x3F)<<8 | int(msg[off+1])
		case c&0xC0 != 0:
			return "", 0, errMalformed
		default:
			if off+1+c > len(msg) {
				return "", 0, errMalformed
			}
			parts = append(parts, string(msg[off+1:off+1+c]))
			off += 1 + c
		}
	}
	return "", 0, errMalformed
}

// parseReply extracts the PTR target from a response with the given ID.
func parseReply(msg []byte, id uint16) (string, bool) {
	if len(msg) < 12 || binary.BigEndian.Uint16(msg) != id || msg[2]&0x80 == 0 {
		return "", false
	}
	qd := int(binary.BigEndian.Uint16(msg[4:]))
	an := int(binary.BigEndian.Uint16(msg[6:]))
	off := 12
	for i := 0; i < qd; i++ {
		_, n, err := readName(msg, off)
		if err != nil || n+4 > len(msg) {
			return "", false
		}
		off = n + 4
	}
	for i := 0; i < an; i++ {
		_, n, err := readName(msg, off)
		if err != nil || n+10 > len(msg) {
			return "", false
		}
		typ := binary.BigEndian.Uint16(msg[n:])
		rdlen := int(binary.BigEndian.Uint16(msg[n+8:]))
		rd := n + 10
		if rd+rdlen > len(msg) {
			return "", false
		}
		if typ == 12 {
			name, _, err := readName(msg, rd)
			name = strings.TrimSuffix(name, ".")
			if err == nil && strings.HasSuffix(strings.ToLower(name), ".local") && !strings.ContainsAny(name, " /") {
				return name, true
			}
		}
		off = rd + rdlen
	}
	return "", false
}

// queryPTR sends one reverse query for ip and returns the .local name a
// responder on this machine answers with.
func queryPTR(ip net.IP) (string, bool) {
	if ip.To4() == nil {
		return "", false
	}
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: bindIP(ip)})
	if err != nil {
		return "", false
	}
	defer conn.Close()
	id := uint16(time.Now().UnixNano()%65534) + 1
	if _, err := conn.WriteToUDP(encodeQuery(id, ip), mdnsTarget); err != nil {
		return "", false
	}
	_ = conn.SetReadDeadline(time.Now().Add(queryTimeout))
	own := ownIPs()
	buf := make([]byte, 1500)
	for {
		n, src, err := conn.ReadFromUDP(buf)
		if err != nil {
			return "", false
		}
		if !isOwn(own, src.IP) {
			continue // another device's answer: never trust it for our name
		}
		if name, ok := parseReply(buf[:n], id); ok {
			return name, true
		}
	}
}

func isOwn(own []net.IP, ip net.IP) bool {
	for _, o := range own {
		if o.Equal(ip) {
			return true
		}
	}
	return false
}
