package main

import (
	"errors"
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// Trusted management networks exempt direct LAN clients from browser login.
// They never exempt machine APIs or the deployment's outer HTTP protection.
type managementNetworkPolicy []netip.Prefix

var managementLocalRanges = [...]netip.Prefix{
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("fc00::/7"),
	netip.MustParsePrefix("::1/128"),
}

func (s *Server) configureManagementNetworks(value string) error {
	var policy managementNetworkPolicy
	if strings.TrimSpace(value) != "" {
		for _, entry := range strings.Split(value, ",") {
			prefix, err := netip.ParsePrefix(strings.TrimSpace(entry))
			if err != nil {
				return errors.New("invalid trusted management network")
			}
			prefix = prefix.Masked()
			local := false
			for _, allowed := range managementLocalRanges {
				if prefix.Bits() >= allowed.Bits() && allowed.Contains(prefix.Addr()) {
					local = true
					break
				}
			}
			if !local {
				return errors.New("trusted management networks must be private or loopback")
			}
			policy = append(policy, prefix)
		}
	}
	s.managementNetworks = policy
	return nil
}

func (policy managementNetworkPolicy) allows(r *http.Request) bool {
	if len(policy) == 0 || !managementLocalHost(r.Host) {
		return false
	}
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	addr := peer.Addr().Unmap()
	for _, prefix := range policy {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

// Literal local addresses prevent a foreign website's DNS rebinding from
// turning browser-originated LAN requests into anonymous management access.
func managementLocalHost(host string) bool {
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	} else if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	return addr.IsPrivate() || addr.IsLoopback()
}
