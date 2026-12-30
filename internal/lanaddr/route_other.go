//go:build !linux

package lanaddr

// defaultRouteIfaceOS is unknown off Linux; the picker falls back to
// interface order for ties.
func defaultRouteIfaceOS() string { return "" }
