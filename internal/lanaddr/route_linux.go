//go:build linux

package lanaddr

import (
	"bufio"
	"os"
	"strings"
)

// defaultRouteIfaceOS reads /proc/net/route for the interface with the
// destination-0.0.0.0/mask-0 route (lowest metric wins).
func defaultRouteIfaceOS() string {
	f, err := os.Open("/proc/net/route")
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Scan() // header
	best, bestMetric := "", -1
	for sc.Scan() {
		fs := strings.Fields(sc.Text())
		if len(fs) < 8 || fs[1] != "00000000" || fs[7] != "00000000" {
			continue
		}
		m := 0
		for _, c := range fs[6] {
			if c < '0' || c > '9' {
				m = 0
				break
			}
			m = m*10 + int(c-'0')
		}
		if bestMetric < 0 || m < bestMetric {
			best, bestMetric = fs[0], m
		}
	}
	return best
}
