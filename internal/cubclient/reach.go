package cubclient

import (
	"net"
	"net/url"
	"strings"
)

// OnThisMachine says whether a hub's address is a loopback one: a hub that
// listens on its own machine only, which nothing elsewhere can reach.
func OnThisMachine(server string) bool {
	u, err := url.Parse(server)
	if err != nil {
		return false
	}
	h := u.Hostname()
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}
