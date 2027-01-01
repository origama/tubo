package app

import (
	"errors"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// Validate only new CLI input. Existing definitions remain readable. Never
// return URL or address parser errors: they can include the entire target.
// ValidateServiceTarget checks a Service target syntactically (no resolution,
// no dial). Shared by the CLI and the SDK.
func ValidateServiceTarget(target string) error {
	const targetUsage = "invalid_input: use http://host:port, https://host:port, tcp://host:port or unix:///absolute/path"
	u, err := url.Parse(target)
	if err != nil {
		return errors.New(targetUsage)
	}
	if u.User != nil || strings.ContainsAny(target, "?#") {
		return errors.New("invalid_input: byte tunnel targets cannot include credentials, a query or a fragment")
	}
	switch u.Scheme {
	case "unix":
		if !strings.HasPrefix(target, "unix:///") || strings.HasSuffix(u.Path, "/") || strings.ContainsRune(u.Path, 0) {
			return errors.New("invalid_input: use unix:///absolute/path to a socket")
		}
	case "http", "https", "tcp":
		if path := u.EscapedPath(); path != "" && path != "/" {
			return errors.New("invalid_input: a byte tunnel exposes the entire endpoint, not a path; omit the path or use only /")
		}
		// Runtime dials u.Host verbatim, even for HTTP(S).
		if !ValidHostPort(u.Host, false) {
			return errors.New("invalid_input: service target requires host:port with an explicit port (1-65535), including for HTTP(S)")
		}
	default:
		return errors.New(targetUsage)
	}
	return nil
}

var hostLabel = regexp.MustCompile(`^[A-Za-z0-9_](?:[A-Za-z0-9_-]{0,61}[A-Za-z0-9_])?$`)

// Check syntax without resolving a hostname or binding a socket. Port zero
// requests an ephemeral listener; it is not a service destination.
// ValidHostPort checks host:port syntax; allowZero admits port 0 (ephemeral).
func ValidHostPort(address string, allowZero bool) bool {
	host, port, err := net.SplitHostPort(address)
	if err != nil || host == "" {
		return false
	}
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil || (n == 0 && (!allowZero || port != "0")) {
		return false
	}
	if strings.HasPrefix(address, "[") {
		ip, err := netip.ParseAddr(host)
		return err == nil && ip.Is6() && !strings.ContainsAny(ip.Zone(), " \t\r\n/@?#%:")
	}
	if strings.Trim(host, "0123456789.") == "" {
		ip, err := netip.ParseAddr(host)
		return err == nil && ip.Is4()
	}
	host = strings.TrimSuffix(host, ".")
	if len(host) > 253 {
		return false
	}
	for label := range strings.SplitSeq(host, ".") {
		if !hostLabel.MatchString(label) {
			return false
		}
	}
	return true
}
