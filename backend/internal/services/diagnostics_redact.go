package services

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"syscall"
	"unicode"

	"capacitarr/internal/db"
)

const (
	publicAddress = "[public address]"
	redactedKey   = "[redacted]"
)

// cgnatRange is used by Tailscale and carrier NAT. It is not publicly routable.
var cgnatRange = netip.MustParsePrefix("100.64.0.0/10")

// localSuffixes are domain endings that cannot be public.
var localSuffixes = []string{
	".local", ".localhost", ".localdomain", ".lan", ".home", ".internal", ".home.arpa",
}

// isLocalHost reports whether a host is certainly not public. When unsure it
// returns false, so that the host is hidden.
func isLocalHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if addr, err := netip.ParseAddr(host); err == nil {
		addr = addr.Unmap()
		return addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() ||
			addr.IsUnspecified() || cgnatRange.Contains(addr)
	}
	if !strings.Contains(host, ".") {
		// Some resolvers read a bare number as an IPv4 address.
		return strings.IndexFunc(host, unicode.IsLetter) >= 0 && !strings.HasPrefix(host, "0x")
	}
	for _, suffix := range localSuffixes {
		if strings.HasSuffix(host, suffix) {
			return true
		}
	}
	return false
}

// reportAddress formats an integration URL for the report. Sign-in details and
// query parameters are always dropped. Public hosts are hidden with their path,
// because hosting providers often put the user name in it.
func reportAddress(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" {
		return "[invalid URL]"
	}
	if isLocalHost(u.Hostname()) {
		return printable((&url.URL{Scheme: u.Scheme, Host: u.Host, Path: u.Path}).String())
	}
	out := u.Scheme + "://" + publicAddress
	if port := u.Port(); port != "" {
		out += ":" + port
	}
	if strings.Trim(u.Path, "/") != "" {
		out += "/..."
	}
	return printable(out)
}

// reportPath formats a folder path. Network share paths (\\host\share) follow
// the same host rule as URLs.
func reportPath(path string) string {
	path = printable(path)
	if !strings.HasPrefix(path, `\\`) && !strings.HasPrefix(path, "//") {
		return path
	}
	host, rest := path[2:], ""
	if i := strings.IndexAny(host, `\/`); i >= 0 {
		host, rest = host[:i], host[i:]
	}
	if host == "" || isLocalHost(host) {
		return path
	}
	return path[:2] + publicAddress + rest
}

var versionPattern = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.+_-]{0,63}$`)

// reportVersion only passes text that looks like a version, because it comes
// from the connected app.
func reportVersion(version string) string {
	if !versionPattern.MatchString(version) {
		return "not recognized"
	}
	return version
}

// printable removes control characters, so that text from an app cannot add
// lines to the report.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return '?'
	}, s)
}

func reportBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	value, exp := float64(n)/unit, 0
	for value >= unit && exp < 5 {
		value /= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", value, "KMGTPE"[exp])
}

var statusPattern = regexp.MustCompile(`unexpected status:? (\d{3})\b`)

// reportError reduces an error to a fixed phrase. The original text is never
// returned, because it can contain addresses.
func reportError(err error) string {
	var (
		dnsErr     *net.DNSError
		netErr     net.Error
		certErr    *tls.CertificateVerificationError
		unknownCA  x509.UnknownAuthorityError
		hostErr    x509.HostnameError
		tlsErr     tls.RecordHeaderError
		syntaxErr  *json.SyntaxError
		jsonTypErr *json.UnmarshalTypeError
	)
	switch {
	case errors.As(err, &dnsErr):
		if dnsErr.IsNotFound {
			return "DNS lookup failed (host name not found)"
		}
		return "DNS lookup failed"
	case errors.As(err, &netErr) && netErr.Timeout():
		return "timed out"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "connection refused"
	case errors.Is(err, syscall.EHOSTUNREACH), errors.Is(err, syscall.ENETUNREACH):
		return "host unreachable"
	case errors.Is(err, syscall.ECONNRESET), errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return "connection closed by the other side"
	case errors.As(err, &certErr), errors.As(err, &unknownCA), errors.As(err, &hostErr):
		return "TLS certificate not trusted"
	case errors.Is(err, http.ErrSchemeMismatch), errors.As(err, &tlsErr):
		return "TLS failed (the app may be using http instead of https)"
	case errors.As(err, &syntaxErr), errors.As(err, &jsonTypErr):
		return "unexpected response format"
	}

	// The integration clients return these as plain text.
	msg := err.Error()
	if m := statusPattern.FindStringSubmatch(msg); m != nil {
		return "HTTP status " + m[1]
	}
	switch {
	case strings.Contains(msg, "unauthorized"), strings.Contains(msg, "auth failed"):
		return "unauthorized (check the API key)"
	case strings.Contains(msg, "got a web page instead of data"):
		return "got a web page instead of data"
	case strings.Contains(msg, "stopped after 10 redirects"):
		return "too many redirects"
	}
	return "other error (see the container logs)"
}

// redactKeys is a last safeguard: no field should contain a key, but an app
// could return one in a path. Very short keys are skipped because they would
// match ordinary words.
func redactKeys(report string, configs []db.IntegrationConfig) string {
	for _, cfg := range configs {
		if len(cfg.APIKey) >= 8 {
			report = strings.ReplaceAll(report, cfg.APIKey, redactedKey)
		}
	}
	return report
}
