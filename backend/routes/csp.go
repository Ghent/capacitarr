package routes

// OpenerPolicy is the Cross-Origin-Opener-Policy header value. "Sign in with Plex" opens
// a window of plex.tv and waits until it is closed. With "same-origin", the browser cuts
// the connection to that window, which then looks closed right away.
const OpenerPolicy = "same-origin-allow-popups"

// BuildCSP returns the full Content-Security-Policy header value for the
// given nonce. This is the single source of truth for CSP policy — used by
// both the production middleware (main.go) and the test middleware (testutil).
//
// Policy directives:
//   - script-src: nonce-based — allows the server's own inline scripts
//     (theme/splash loader, Nuxt runtime config) while blocking injected scripts.
//   - style-src: 'unsafe-inline' is required by Vue/Nuxt runtime styles.
//   - img-src: data: URIs (inline SVGs, base64 favicons), https: (poster images
//     from TMDB/TVDB CDNs), http: (poster images proxied through local *arr integrations).
//   - connect-src: 'self' covers API calls and SSE. "Sign in with Plex" gets its token
//     from plex.tv in the browser.
func BuildCSP(nonce string) string {
	return "default-src 'self'; " +
		"script-src 'self' 'nonce-" + nonce + "'; " +
		"style-src 'self' 'unsafe-inline'; " +
		"img-src 'self' data: https: http:; " +
		"font-src 'self'; " +
		"connect-src 'self' https://plex.tv; " +
		"frame-ancestors 'none'; " +
		"base-uri 'self'; " +
		"form-action 'self'"
}
