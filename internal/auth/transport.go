package auth

import (
	"fmt"
	"net"
	"net/url"
	"strings"
)

// SafeForCredentials reports whether a credential (login token, refresh token,
// elevation) may be sent to rawURL: over https, or over plain http only to this
// machine (localhost, a loopback address) for local development.
//
// Credentials are stored per host, not per scheme, so --api-url
// http://studio.taufinity.io maps to the production credentials file; without
// this check the CLI would send production tokens unencrypted.
func SafeForCredentials(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return u.Host != ""
	case "http":
		host := strings.ToLower(u.Hostname())
		if host == "localhost" || strings.HasSuffix(host, ".localhost") {
			return true
		}
		ip := net.ParseIP(host)
		return ip != nil && ip.IsLoopback()
	}
	return false
}

// ErrInsecureTransport is returned for a credentialed request to a plain-http
// host that is not this machine.
func ErrInsecureTransport(rawURL string) error {
	host := rawURL
	if u, err := url.Parse(rawURL); err == nil && u.Host != "" {
		host = u.Scheme + "://" + u.Host
	}
	return fmt.Errorf("refusing to send credentials to %s over plain http: use https (plain http is only allowed for localhost)", host)
}
