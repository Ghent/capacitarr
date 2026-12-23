package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/labstack/echo/v4"
)

func subdirectoryTestFS() fstest.MapFS {
	return fstest.MapFS{
		"index.html":     &fstest.MapFile{Data: []byte(sampleHTML)},
		"favicon.svg":    &fstest.MapFile{Data: []byte("<svg></svg>")},
		"favicon.ico":    &fstest.MapFile{Data: []byte("ico")},
		"_assets/app.js": &fstest.MapFile{Data: []byte("console.log('ok')")},
	}
}

func setupSubdirectoryServer(t *testing.T) *echo.Echo {
	t.Helper()
	e := echo.New()
	e.HideBanner = true
	e.HidePort = true

	fsys := subdirectoryTestFS()
	tmpl := buildHTMLTemplates(fsys, "/capacitarr/")
	if tmpl == nil {
		t.Fatal("expected HTML templates")
	}

	e.GET("/capacitarr/api/v1/health", func(c echo.Context) error {
		return c.JSON(http.StatusOK, map[string]string{"status": "ok"})
	})

	baseURL := "/capacitarr"
	uiGroup := e.Group(baseURL)
	uiGroup.GET("/*", spaHandler(fsys, baseURL, tmpl))
	e.GET(baseURL, func(c echo.Context) error {
		return c.Redirect(http.StatusMovedPermanently, "/capacitarr/")
	})
	e.GET("/", func(c echo.Context) error {
		return c.Redirect(http.StatusMovedPermanently, "/capacitarr/")
	})
	return e
}

func TestSPAHandler_SubdirectoryServesRewrittenIndex(t *testing.T) {
	e := setupSubdirectoryServer(t)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/capacitarr/", nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /capacitarr/ status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	assertContains(t, body, `baseURL:"/capacitarr/"`)
	assertContains(t, body, `apiBaseUrl:"/capacitarr"`)
	assertContains(t, body, `href="/capacitarr/_assets/entry.DeJAGcQG.css"`)
	assertContains(t, body, `href="/capacitarr/favicon.svg"`)
	assertContains(t, body, `buildAssetsDir:"/_assets/"`)
}

func TestSPAHandler_SubdirectorySPAFallback(t *testing.T) {
	e := setupSubdirectoryServer(t)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/capacitarr/login", nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /capacitarr/login status = %d, want 200", rec.Code)
	}
	assertContains(t, rec.Body.String(), `href="/capacitarr/favicon.svg"`)
}

func TestSPAHandler_SubdirectoryStaticFiles(t *testing.T) {
	e := setupSubdirectoryServer(t)

	tests := []struct {
		path       string
		wantStatus int
		wantBody   string
	}{
		{"/capacitarr/favicon.svg", http.StatusOK, "<svg></svg>"},
		{"/capacitarr/favicon.ico", http.StatusOK, "ico"},
		{"/capacitarr/_assets/app.js", http.StatusOK, "console.log('ok')"},
		{"/favicon.svg", http.StatusNotFound, ""},
		{"/favicon.ico", http.StatusNotFound, ""},
	}

	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, tt.path, nil)
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, req)
			if rec.Code != tt.wantStatus {
				t.Fatalf("GET %s status = %d, want %d", tt.path, rec.Code, tt.wantStatus)
			}
			if tt.wantBody != "" && rec.Body.String() != tt.wantBody {
				t.Errorf("GET %s body = %q, want %q", tt.path, rec.Body.String(), tt.wantBody)
			}
		})
	}
}

func TestSPAHandler_SubdirectoryRedirects(t *testing.T) {
	e := setupSubdirectoryServer(t)

	for _, path := range []string{"/", "/capacitarr"} {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusMovedPermanently {
			t.Errorf("GET %s status = %d, want 301", path, rec.Code)
		}
		if loc := rec.Header().Get("Location"); loc != "/capacitarr/" {
			t.Errorf("GET %s Location = %q, want /capacitarr/", path, loc)
		}
	}
}

func TestSPAHandler_SubdirectoryHealthIsPrefixed(t *testing.T) {
	e := setupSubdirectoryServer(t)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/capacitarr/api/v1/health", nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("prefixed health status = %d, want 200", rec.Code)
	}

	req = httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/health", nil)
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unprefixed health status = %d, want 404", rec.Code)
	}
}

func TestRewriteHTML_DoesNotDoublePrefixAssets(t *testing.T) {
	result := string(rewriteHTML([]byte(sampleHTML), "/capacitarr/"))
	if strings.Contains(result, "/capacitarr/capacitarr/") {
		t.Fatal("rewriteHTML double-prefixed a subdirectory path")
	}
}
