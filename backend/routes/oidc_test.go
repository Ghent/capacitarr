package routes_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/labstack/echo/v4"

	"capacitarr/internal/config"
	"capacitarr/internal/events"
	"capacitarr/internal/services"
	"capacitarr/internal/testutil"
	"capacitarr/routes"
)

const (
	oidcOwner    = "subject-of-the-owner"
	oidcClientID = "capacitarr"
	oidcSecret   = "test-client-secret" //nolint:gosec // G101: test fixture, not a real credential
	oidcCode     = "single-use-code"
)

// fakeProvider is an OIDC provider that signs real tokens. Tests change its
// fields to make it misbehave.
type fakeProvider struct {
	*httptest.Server
	published *rsa.PrivateKey // the key in its key set
	signing   *rsa.PrivateKey // the key it signs with
	claims    func(jwt.MapClaims)
	method    jwt.SigningMethod
	noIDToken bool

	nonce, challenge string // from the last authorization request
	codeUsed         bool
}

func newFakeProvider(t *testing.T) *fakeProvider {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 3072)
	if err != nil {
		t.Fatalf("key: %v", err)
	}
	p := &fakeProvider{published: key, signing: key, method: jwt.SigningMethodRS256}
	mux := http.NewServeMux()
	reply := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, map[string]any{
			"issuer": p.URL, "authorization_endpoint": p.URL + "/auth", "token_endpoint": p.URL + "/token",
			"jwks_uri": p.URL + "/keys", "id_token_signing_alg_values_supported": []string{"RS256"},
		})
	})
	mux.HandleFunc("/keys", func(w http.ResponseWriter, _ *http.Request) {
		b64 := base64.RawURLEncoding.EncodeToString
		reply(w, map[string]any{"keys": []any{map[string]string{
			"kty": "RSA", "alg": "RS256", "use": "sig", "kid": "k",
			"n": b64(p.published.N.Bytes()), "e": b64(big.NewInt(int64(p.published.E)).Bytes()),
		}}})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
		id, secret, _ := r.BasicAuth()
		sum := sha256.Sum256([]byte(r.FormValue("code_verifier")))
		if id != oidcClientID || secret != oidcSecret || r.FormValue("code") != oidcCode || p.codeUsed ||
			base64.RawURLEncoding.EncodeToString(sum[:]) != p.challenge {
			w.WriteHeader(http.StatusBadRequest)
			reply(w, map[string]string{"error": "invalid_grant"})
			return
		}
		p.codeUsed = true
		out := map[string]any{"access_token": "unused", "token_type": "Bearer"}
		if !p.noIDToken {
			claims := jwt.MapClaims{
				"iss": p.URL, "aud": oidcClientID, "sub": oidcOwner, "nonce": p.nonce,
				"iat": time.Now().Unix(), "exp": time.Now().Add(time.Minute).Unix(),
			}
			if p.claims != nil {
				p.claims(claims)
			}
			token := jwt.NewWithClaims(p.method, claims)
			token.Header["kid"] = "k"
			var key any = p.signing
			switch p.method {
			case jwt.SigningMethodNone: // nosemgrep: go.jwt-go.security.jwt-none-alg.jwt-go-none-algorithm — test-only: the app must reject unsigned tokens
				key = jwt.UnsafeAllowNoneSignatureType // nosemgrep: go.jwt-go.security.jwt-none-alg.jwt-go-none-algorithm — test-only, as above
			case jwt.SigningMethodHS256:
				key = []byte(oidcSecret)
			}
			signed, err := token.SignedString(key) // nosemgrep: go.jwt-go.security.jwt.hardcoded-jwt-key — test-only client secret of the fake provider
			if err != nil {
				t.Errorf("sign: %v", err)
			}
			out["id_token"] = signed
		}
		reply(w, out)
	})
	p.Server = httptest.NewServer(mux)
	t.Cleanup(p.Close)
	return p
}

// oidcApp is Capacitarr with OIDC configured, and a browser's cookies.
type oidcApp struct {
	t       *testing.T
	e       *echo.Echo
	reg     *services.Registry
	cookies map[string]string
}

func newOIDCApp(t *testing.T, issuer string, change func(*config.OIDCConfig)) *oidcApp {
	t.Helper()
	cfg := testutil.TestConfig()
	cfg.BaseURL = "/capacitarr/"
	cfg.OIDC = config.OIDCConfig{
		Issuer: issuer, ClientID: oidcClientID, ClientSecret: oidcSecret, AllowedUser: oidcOwner,
		RedirectURL: "http://app.test/capacitarr/" + config.OIDCCallbackPath,
	}
	if change != nil {
		change(&cfg.OIDC)
	}
	bus := events.NewEventBus()
	t.Cleanup(bus.Close)
	a := &oidcApp{t: t, e: echo.New(), reg: services.NewRegistry(testutil.SetupTestDB(t), bus, cfg), cookies: map[string]string{}}
	api := a.e.Group("/capacitarr/api/v1")
	protected := api.Group("", routes.RequireAuth(a.reg))
	routes.RegisterAuthRoutes(api, protected, a.reg)
	if _, err := a.reg.Auth.Bootstrap("admin", "password123"); err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	return a
}

func (a *oidcApp) get(path string) *httptest.ResponseRecorder {
	a.t.Helper()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/capacitarr/api/v1"+path, nil)
	for name, value := range a.cookies {
		req.AddCookie(&http.Cookie{Name: name, Value: value}) // nosemgrep — test request: HttpOnly/Secure are set by the server when issuing cookies, not when sending them in test requests
	}
	rec := httptest.NewRecorder()
	a.e.ServeHTTP(rec, req)
	for _, c := range (&http.Response{Header: rec.Header()}).Cookies() {
		if c.MaxAge < 0 {
			delete(a.cookies, c.Name)
		} else {
			a.cookies[c.Name] = c.Value
		}
	}
	return rec
}

// begin starts a sign-in and returns the callback path the provider would use.
func (a *oidcApp) begin(p *fakeProvider) string {
	a.t.Helper()
	to, err := url.Parse(a.get("/auth/oidc/login").Header().Get("Location"))
	if err != nil {
		a.t.Fatalf("Location: %v", err)
	}
	q := to.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("state") == "" || q.Get("nonce") == "" {
		a.t.Fatalf("authorization request lacks PKCE, state, or nonce: %s", to)
	}
	p.nonce, p.challenge, p.codeUsed = q.Get("nonce"), q.Get("code_challenge"), false
	return "/auth/oidc/callback?code=" + oidcCode + "&state=" + url.QueryEscape(q.Get("state"))
}

func (a *oidcApp) signedIn() bool { return a.get("/auth/apikey").Code == http.StatusOK }

func (a *oidcApp) wantRefused(res *httptest.ResponseRecorder, reason string) {
	a.t.Helper()
	if got, want := res.Header().Get("Location"), "/capacitarr/login?oidc="+reason; got != want {
		a.t.Errorf("Location = %q, want %q", got, want)
	}
	if a.cookies["jwt"] != "" || a.cookies["authenticated"] != "" || a.signedIn() {
		a.t.Error("a refused sign-in must not start a session")
	}
}

func TestOIDC_SignInAndLogout(t *testing.T) {
	p := newFakeProvider(t)
	a := newOIDCApp(t, p.URL, nil)

	callback := a.begin(p)
	res := a.get(callback)
	if got := res.Header().Get("Location"); res.Code != http.StatusFound || got != "/capacitarr/" {
		t.Fatalf("callback = %d to %q, want 302 to the app", res.Code, got)
	}
	if !a.signedIn() {
		t.Fatal("not signed in after the callback")
	}

	session := a.cookies["jwt"]
	if err := a.reg.Auth.EndSession(session); err != nil {
		t.Fatalf("EndSession: %v", err)
	}
	if a.signedIn() {
		t.Error("an OIDC session must end like any other")
	}

	// The same answer from the provider must not work twice.
	delete(a.cookies, "jwt")
	delete(a.cookies, "authenticated")
	a.wantRefused(a.get(callback), "failed")
}

func TestOIDC_RejectsBadTokens(t *testing.T) {
	other, err := rsa.GenerateKey(rand.Reader, 3072)
	if err != nil {
		t.Fatalf("key: %v", err)
	}
	set := func(claim string, value any) func(*fakeProvider) {
		return func(p *fakeProvider) { p.claims = func(c jwt.MapClaims) { c[claim] = value } }
	}
	tests := []struct {
		name     string
		sabotage func(*fakeProvider)
		reason   string
	}{
		{"another user", set("sub", "someone-else"), "denied"},
		{"subject in another case", set("sub", "SUBJECT-OF-THE-OWNER"), "denied"},
		{"expired", set("exp", time.Now().Add(-time.Hour).Unix()), "failed"},
		{"for another app", set("aud", "another-app"), "failed"},
		{"from another issuer", set("iss", "https://issuer.example"), "failed"},
		{"from another sign-in", set("nonce", "another-nonce"), "failed"},
		{"signed by another key", func(p *fakeProvider) { p.signing = other }, "failed"},
		{"unsigned", func(p *fakeProvider) { p.method = jwt.SigningMethodNone }, "failed"}, // nosemgrep: go.jwt-go.security.jwt-none-alg.jwt-go-none-algorithm — test-only: the app must reject unsigned tokens
		{"signed with the client secret", func(p *fakeProvider) { p.method = jwt.SigningMethodHS256 }, "failed"},
		{"missing", func(p *fakeProvider) { p.noIDToken = true }, "failed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := newFakeProvider(t)
			tt.sabotage(p)
			a := newOIDCApp(t, p.URL, nil)
			a.wantRefused(a.get(a.begin(p)), tt.reason)
		})
	}
}

func TestOIDC_RejectsForgedCallbacks(t *testing.T) {
	p := newFakeProvider(t)
	tests := []struct {
		name  string
		forge func(a *oidcApp, callback string) string
	}{
		{"another state", func(_ *oidcApp, _ string) string { return "/auth/oidc/callback?state=forged&code=" + oidcCode }},
		{"no state", func(_ *oidcApp, _ string) string { return "/auth/oidc/callback?code=" + oidcCode }},
		{"another code", func(_ *oidcApp, cb string) string { return strings.Replace(cb, oidcCode, "stolen", 1) }},
		{"started in another browser", func(a *oidcApp, cb string) string { delete(a.cookies, "oidc_flow"); return cb }},
		{"session token as flow", func(a *oidcApp, cb string) string {
			token, _, err := a.reg.Auth.Login("admin", "password123")
			if err != nil {
				t.Fatalf("Login: %v", err)
			}
			a.cookies["oidc_flow"] = token
			return cb
		}},
		{"provider reports an error", func(_ *oidcApp, _ string) string { return "/auth/oidc/callback?error=access_denied" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := newOIDCApp(t, p.URL, nil)
			a.wantRefused(a.get(tt.forge(a, a.begin(p))), "failed")
		})
	}
}

// The flow cookie is signed with the session key, but must never be a session.
func TestOIDC_FlowCookieIsNotASession(t *testing.T) {
	p := newFakeProvider(t)
	a := newOIDCApp(t, p.URL, nil)
	a.begin(p)
	a.cookies["jwt"] = a.cookies["oidc_flow"]
	if a.signedIn() {
		t.Error("the flow cookie was accepted as a session")
	}
}

func TestOIDC_NoAllowedUserRejectsEveryone(t *testing.T) {
	p := newFakeProvider(t)
	for _, subject := range []string{oidcOwner, ""} {
		p.claims = func(c jwt.MapClaims) { c["sub"] = subject }
		a := newOIDCApp(t, p.URL, func(c *config.OIDCConfig) { c.AllowedUser = "" })
		a.wantRefused(a.get(a.begin(p)), "denied")
	}
}

func TestOIDC_ProviderDown(t *testing.T) {
	p := newFakeProvider(t)
	issuer := p.URL
	p.Close()
	a := newOIDCApp(t, issuer, nil)
	a.wantRefused(a.get("/auth/oidc/login"), "failed")
	if _, _, err := a.reg.Auth.Login("admin", "password123"); err != nil {
		t.Errorf("password login must keep working: %v", err)
	}
}

func TestOIDC_Disabled(t *testing.T) {
	a := newOIDCApp(t, "", nil)
	for _, path := range []string{"/auth/oidc/login", "/auth/oidc/callback"} {
		if got := a.get(path).Code; got != http.StatusNotFound {
			t.Errorf("%s = %d, want 404", path, got)
		}
	}
	for issuer, want := range map[string]bool{"": false, "https://issuer.example": true} {
		var status map[string]bool
		if err := json.NewDecoder(newOIDCApp(t, issuer, nil).get("/auth/status").Body).Decode(&status); err != nil {
			t.Fatalf("status: %v", err)
		}
		if status["oidc"] != want {
			t.Errorf("issuer %q: status oidc = %v, want %v", issuer, status["oidc"], want)
		}
	}
}
