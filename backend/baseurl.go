package main

import (
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"regexp"
	"strings"
)

// htmlTemplates holds pre-processed HTML entry points. The templates contain
// CSP nonce placeholders (__CSP_NONCE__) that are replaced with a fresh
// cryptographic nonce on every request. When BASE_URL is not "/", asset paths
// and Nuxt runtime config are also rewritten for subdirectory deployment.
type htmlTemplates struct {
	index []byte // template for index.html
	spa   []byte // template for 200.html (SPA fallback), may be nil
}

// apiBaseURLPattern matches the Nuxt runtime config apiBaseUrl value.
// Nuxt minifies config keys without quotes, so we match both quoted and
// unquoted key forms: apiBaseUrl:"..." or "apiBaseUrl":"..."
var apiBaseURLPattern = regexp.MustCompile(`"?apiBaseUrl"?:"[^"]*"`)

// buildHTMLTemplates reads the HTML entry points from the embedded FS,
// optionally rewrites them for subdirectory deployment, and injects CSP
// nonce placeholders. The returned templates are used on every request to
// inject a per-request nonce before serving.
func buildHTMLTemplates(fsys fs.FS, baseURL string) *htmlTemplates {
	tmpl := &htmlTemplates{}

	// Read index.html
	indexData, err := readFSFile(fsys, "index.html")
	if err != nil {
		slog.Error("Failed to read index.html for template processing",
			"component", "baseurl", "error", err)
		return nil
	}

	// Apply base URL rewriting if serving from a subdirectory
	if baseURL != "/" {
		indexData = rewriteHTML(indexData, baseURL)
	}

	// Inject CSP nonce placeholders into inline scripts
	var nonceCount int
	tmpl.index, nonceCount = injectNoncePlaceholders(indexData)
	totalNonces := nonceCount
	if nonceCount == 0 {
		slog.Warn("CSP nonce injection found zero scripts in index.html — inline scripts will be blocked by CSP",
			"component", "baseurl", "file", "index.html")
	}

	// Read and process 200.html (SPA fallback) if it exists
	spaData, err := readFSFile(fsys, "200.html")
	if err == nil {
		if baseURL != "/" {
			spaData = rewriteHTML(spaData, baseURL)
		}
		tmpl.spa, nonceCount = injectNoncePlaceholders(spaData)
		totalNonces += nonceCount
		if nonceCount == 0 {
			slog.Warn("CSP nonce injection found zero scripts in 200.html — inline scripts will be blocked by CSP",
				"component", "baseurl", "file", "200.html")
		}
	}

	logMsg := "HTML templates prepared with CSP nonce placeholders"
	if baseURL != "/" {
		logMsg = "HTML templates rewritten for subdirectory deployment with CSP nonce placeholders"
	}
	slog.Info(logMsg,
		"component", "baseurl",
		"baseURL", baseURL,
		"nonceInjections", totalNonces,
		"indexSize", len(tmpl.index),
		"spaSize", len(tmpl.spa),
	)

	return tmpl
}

// readFSFile reads a file from an fs.FS and returns its contents.
func readFSFile(fsys fs.FS, name string) ([]byte, error) {
	f, err := fsys.Open(name)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", name, err)
	}
	defer func() { _ = f.Close() }()

	data, err := io.ReadAll(f)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", name, err)
	}
	return data, nil
}

// rewriteHTML rewrites a Nuxt-generated HTML file for subdirectory deployment.
// It performs the following replacements:
//
//  1. Asset paths: "/_assets/" → "{baseURL}_assets/" in href and src attributes
//  2. Nuxt app.baseURL: "baseURL":"/" → "baseURL":"{baseURL}"
//  3. Nuxt buildAssetsDir: "buildAssetsDir":"/_assets/" → "buildAssetsDir":"{baseURL}_assets/"
//  4. Nuxt apiBaseUrl: "apiBaseUrl":"..." → "apiBaseUrl":"{baseURL without trailing slash}"
//  5. Favicon href: "/favicon.svg" or "favicon.svg" → "{baseURL}favicon.svg"
//
// The baseURL parameter must start and end with "/" (e.g. "/capacitarr/").
func rewriteHTML(html []byte, baseURL string) []byte {
	// Defensive: ensure baseURL has correct format
	if !strings.HasPrefix(baseURL, "/") {
		baseURL = "/" + baseURL
	}
	if !strings.HasSuffix(baseURL, "/") {
		baseURL += "/"
	}

	// apiBaseUrl should not have a trailing slash (it's a URL prefix for fetch)
	apiBase := strings.TrimRight(baseURL, "/")

	result := html

	// 1. Rewrite asset paths in HTML attributes
	//    href="/_assets/..." → href="{baseURL}_assets/..."
	//    src="/_assets/..."  → src="{baseURL}_assets/..."
	result = bytes.ReplaceAll(result,
		[]byte(`"/_assets/`),
		[]byte(fmt.Sprintf(`"%s_assets/`, baseURL)))

	// 2. Rewrite Nuxt app.baseURL in the __NUXT__ config script
	//    Nuxt minifies config keys without quotes in production builds, so we
	//    must handle both forms: baseURL:"/" and "baseURL":"/"
	result = bytes.ReplaceAll(result,
		[]byte(`baseURL:"/"`),
		[]byte(fmt.Sprintf(`baseURL:"%s"`, baseURL)))

	// 3. Restore buildAssetsDir to its original value. Step 1's blanket replacement
	//    also caught buildAssetsDir:"/_assets/" inside the __NUXT__ config. Nuxt
	//    treats buildAssetsDir as relative to baseURL and will prepend the new
	//    baseURL automatically. If we left it rewritten, we'd get a double prefix
	//    (e.g. /capacitarr/capacitarr/_assets/ for dynamic asset loads).
	result = bytes.ReplaceAll(result,
		[]byte(fmt.Sprintf(`buildAssetsDir:"%s_assets/"`, baseURL)),
		[]byte(`buildAssetsDir:"/_assets/"`))

	// 4. Rewrite Nuxt apiBaseUrl in the __NUXT__ config script
	//    apiBaseUrl:"<anything>" → apiBaseUrl:"{apiBase}"
	//    This ensures useApi() and useEventStream() construct correct API paths.
	result = apiBaseURLPattern.ReplaceAll(result,
		[]byte(fmt.Sprintf(`apiBaseUrl:"%s"`, apiBase)))

	// 5. Point the icon at the subdirectory. A relative href such as
	//    "favicon.svg" resolves against the current path, so /capacitarr/login/
	//    would request /capacitarr/login/favicon.svg.
	iconHref := []byte(fmt.Sprintf(`href="%sfavicon.svg"`, baseURL))
	result = bytes.ReplaceAll(result, []byte(`href="/favicon.svg"`), iconHref)
	result = bytes.ReplaceAll(result, []byte(`href="favicon.svg"`), iconHref)

	return result
}
