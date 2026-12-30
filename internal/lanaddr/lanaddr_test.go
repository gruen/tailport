package lanaddr

import (
	"net"
	"testing"
	"time"
)

func ipn(cidr string) net.Addr {
	ip, n, _ := net.ParseCIDR(cidr)
	n.IP = ip
	return n
}

const up = net.FlagUp | net.FlagMulticast | net.FlagBroadcast

func TestPick(t *testing.T) {
	tests := []struct {
		name string
		ifs  []Iface
		def  string
		want string
	}{
		{"single NIC", []Iface{{"eno2", up, []net.Addr{ipn("192.168.1.224/24")}}}, "eno2", "192.168.1.224"},
		{"tailscale ignored", []Iface{
			{"tailscale0", up | net.FlagPointToPoint, []net.Addr{ipn("100.81.94.92/32")}},
			{"eno2", up, []net.Addr{ipn("192.168.1.224/24")}}}, "eno2", "192.168.1.224"},
		{"tailscale-named but not p2p still ignored", []Iface{
			{"tailscale0", up, []net.Addr{ipn("100.81.94.92/32")}}}, "", ""},
		{"cgnat on odd iface ignored", []Iface{{"eth9", up, []net.Addr{ipn("100.70.1.1/24")}}}, "", ""},
		{"docker bridge ignored", []Iface{
			{"docker0", up, []net.Addr{ipn("172.17.0.1/16")}},
			{"br-abc", up, []net.Addr{ipn("172.18.0.1/16")}},
			{"veth1", up, []net.Addr{ipn("172.19.0.1/16")}},
			{"virbr0", up, []net.Addr{ipn("192.168.122.1/24")}},
			{"eno2", up, []net.Addr{ipn("10.0.0.5/24")}}}, "eno2", "10.0.0.5"},
		{"full-tunnel VPN owning default route loses", []Iface{
			{"tun0", up | net.FlagPointToPoint, []net.Addr{ipn("10.8.0.2/24")}},
			{"wlan0", up, []net.Addr{ipn("192.168.0.20/24")}}}, "tun0", "192.168.0.20"},
		{"non-p2p VPN iface owning default still beaten by private+default? tie goes to default", []Iface{
			{"wlan0", up, []net.Addr{ipn("192.168.0.20/24")}},
			{"eno2", up, []net.Addr{ipn("192.168.1.224/24")}}}, "eno2", "192.168.1.224"},
		{"multiple NICs no default: first wins", []Iface{
			{"wlan0", up, []net.Addr{ipn("192.168.0.20/24")}},
			{"eno2", up, []net.Addr{ipn("192.168.1.224/24")}}}, "", "192.168.0.20"},
		{"private beats public", []Iface{
			{"eth1", up, []net.Addr{ipn("203.0.113.9/24")}},
			{"eth0", up, []net.Addr{ipn("10.1.1.1/24")}}}, "eth1", "10.1.1.1"},
		{"down ignored", []Iface{{"eno2", net.FlagMulticast, []net.Addr{ipn("192.168.1.2/24")}}}, "", ""},
		{"no multicast ignored", []Iface{{"eno2", net.FlagUp, []net.Addr{ipn("192.168.1.2/24")}}}, "", ""},
		{"loopback ignored", []Iface{{"lo", up | net.FlagLoopback, []net.Addr{ipn("127.0.0.1/8")}}}, "", ""},
		{"link-local and ipv6 ignored", []Iface{{"eno2", up, []net.Addr{ipn("169.254.3.4/16"), ipn("fe80::1/64"), ipn("2001:db8::1/64")}}}, "", ""},
		{"mac bridge/awdl ignored", []Iface{
			{"bridge100", up, []net.Addr{ipn("192.168.64.1/24")}},
			{"awdl0", up, []net.Addr{ipn("10.9.9.9/24")}},
			{"llw0", up, []net.Addr{ipn("10.9.9.8/24")}},
			{"en0", up, []net.Addr{ipn("192.168.1.9/24")}}}, "", "192.168.1.9"},
		{"no candidates", nil, "", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := pick(tc.ifs, tc.def); got != tc.want {
				t.Fatalf("pick = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestPrimaryUsesSeams(t *testing.T) {
	oi, od := interfaces, defaultRouteIface
	defer func() { interfaces, defaultRouteIface = oi, od }()
	interfaces = func() ([]Iface, error) {
		return []Iface{{"eno2", up, []net.Addr{ipn("192.168.1.224/24")}}}, nil
	}
	defaultRouteIface = func() string { return "eno2" }
	if got := Primary(); got != "192.168.1.224" {
		t.Fatal(got)
	}
}

// fakeResponder listens on loopback, records the query and answers with reply
// (built from the query) when reply != nil.
func fakeResponder(t *testing.T, reply func(q []byte) []byte) (*net.UDPAddr, chan []byte) {
	t.Helper()
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	got := make(chan []byte, 1)
	go func() {
		buf := make([]byte, 1500)
		n, src, err := c.ReadFromUDP(buf)
		if err != nil {
			return
		}
		q := append([]byte(nil), buf[:n]...)
		got <- q
		if reply != nil {
			if r := reply(q); r != nil {
				c.WriteToUDP(r, src)
			}
		}
	}()
	return c.LocalAddr().(*net.UDPAddr), got
}

func buildReply(q []byte, target string) []byte {
	r := append([]byte(nil), q...)
	r[2], r[3] = 0x84, 0 // response, authoritative
	r[6], r[7] = 0, 1    // ANCOUNT
	// answer: pointer to question name, PTR IN, ttl 120
	r = append(r, 0xC0, 12, 0, 12, 0, 1, 0, 0, 0, 120)
	var rd []byte
	for _, l := range splitDots(target) {
		rd = append(rd, byte(len(l)))
		rd = append(rd, l...)
	}
	rd = append(rd, 0)
	r = append(r, byte(len(rd)>>8), byte(len(rd)))
	return append(r, rd...)
}

func splitDots(s string) []string {
	var out []string
	cur := ""
	for _, c := range s {
		if c == '.' {
			out = append(out, cur)
			cur = ""
		} else {
			cur += string(c)
		}
	}
	return append(out, cur)
}

func withSeams(t *testing.T, target *net.UDPAddr, own []net.IP) {
	ot, oo, ob, oq, og := mdnsTarget, ownIPs, bindIP, queryTimeout, goos
	t.Cleanup(func() { mdnsTarget, ownIPs, bindIP, queryTimeout, goos = ot, oo, ob, oq, og })
	mdnsTarget = target
	ownIPs = func() []net.IP { return own }
	bindIP = func(net.IP) net.IP { return net.IPv4(127, 0, 0, 1) }
	queryTimeout = 300 * time.Millisecond
	goos = "linux"
}

func TestLookupLinuxAnswered(t *testing.T) {
	addr, got := fakeResponder(t, func(q []byte) []byte { return buildReply(q, "lysander.local") })
	withSeams(t, addr, []net.IP{net.IPv4(127, 0, 0, 1)})
	n := Lookup("192.168.1.224")
	if !n.Answered || n.Host != "lysander.local" {
		t.Fatalf("got %+v", n)
	}
	q := <-got
	want := encodeQuery(uint16(q[0])<<8|uint16(q[1]), net.ParseIP("192.168.1.224"))
	if string(q) != string(want) {
		t.Fatalf("query = %x, want %x", q, want)
	}
	// 224.1.168.192.in-addr.arpa, PTR, IN, QU clear, 1 question.
	if q[5] != 1 || q[2]&0x80 != 0 || (q[0] == 0 && q[1] == 0) {
		t.Fatalf("bad header % x", q[:12])
	}
	name, _, err := readName(q, 12)
	if err != nil || name != "224.1.168.192.in-addr.arpa" {
		t.Fatalf("qname %q %v", name, err)
	}
	if q[len(q)-4] != 0 || q[len(q)-3] != 12 || q[len(q)-2] != 0 || q[len(q)-1] != 1 {
		t.Fatalf("qtype/class % x", q[len(q)-4:])
	}
}

func TestLookupLinuxForeignSourceRejected(t *testing.T) {
	addr, _ := fakeResponder(t, func(q []byte) []byte { return buildReply(q, "evil.local") })
	withSeams(t, addr, []net.IP{net.IPv4(10, 9, 9, 9)}) // loopback is NOT ours
	n := Lookup("192.168.1.224")
	if n.Answered || n.Host == "evil.local" {
		t.Fatalf("foreign reply accepted: %+v", n)
	}
}

func TestLookupLinuxTimeout(t *testing.T) {
	addr, _ := fakeResponder(t, nil)
	withSeams(t, addr, []net.IP{net.IPv4(127, 0, 0, 1)})
	start := time.Now()
	n := Lookup("192.168.1.224")
	if n.Answered || time.Since(start) > 2*time.Second {
		t.Fatalf("got %+v after %v", n, time.Since(start))
	}
}

func TestLookupRejectsBadReplies(t *testing.T) {
	for name, mut := range map[string]func([]byte) []byte{
		"wrong id":       func(r []byte) []byte { r[0] ^= 0xff; return r },
		"not a .local":   func(r []byte) []byte { return nil },
		"query not resp": func(r []byte) []byte { r[2] = 0; return r },
		"truncated":      func(r []byte) []byte { return r[:20] },
	} {
		t.Run(name, func(t *testing.T) {
			addr, _ := fakeResponder(t, func(q []byte) []byte {
				target := "x.local"
				if name == "not a .local" {
					target = "x.example.com"
				}
				return mut(buildReply(q, target))
			})
			withSeams(t, addr, []net.IP{net.IPv4(127, 0, 0, 1)})
			if n := Lookup("192.168.1.224"); n.Answered {
				t.Fatalf("accepted: %+v", n)
			}
		})
	}
}

func TestLookupDarwinScutil(t *testing.T) {
	og, os := goos, scutilName
	defer func() { goos, scutilName = og, os }()
	goos = "darwin"
	scutilName = func() (string, error) { return "Mikes-MacBook-2", nil }
	if n := Lookup("192.168.1.9"); !n.Answered || n.Host != "Mikes-MacBook-2.local" {
		t.Fatalf("%+v", n)
	}
	scutilName = func() (string, error) { return "", net.ErrClosed }
	if n := Lookup("192.168.1.9"); n.Answered {
		t.Fatalf("%+v", n)
	}
}
