package services

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/oauth2"

	"capacitarr/internal/config"
	"capacitarr/internal/events"
)

// OIDCFlowLifetime is how long the user has to finish signing in at the provider.
const OIDCFlowLifetime = 10 * time.Minute

// ErrOIDCUserNotAllowed means that the provider authenticated someone other than
// the configured user.
var ErrOIDCUserNotAllowed = errors.New("this OIDC user is not allowed to sign in")

const (
	oidcHTTPTimeout  = 10 * time.Second
	oidcFlowAudience = "oidc-flow"
)

// OIDCService signs the owner in through an OpenID Connect provider. A sign-in
// ends in the same kind of session as a password login.
type OIDCService struct {
	auth   *AuthService
	cfg    config.OIDCConfig
	secret []byte
	client *http.Client

	mu       sync.Mutex
	provider *oidc.Provider // nil until discovery has succeeded once
}

// NewOIDCService creates an OIDCService. It does not contact the provider, so an
// unreachable provider cannot stop the app from starting.
func NewOIDCService(auth *AuthService, cfg *config.Config) *OIDCService {
	return &OIDCService{
		auth:   auth,
		cfg:    cfg.OIDC,
		secret: []byte(cfg.JWTSecret),
		client: &http.Client{Timeout: oidcHTTPTimeout},
	}
}

// Enabled reports whether OIDC sign-in is configured.
func (s *OIDCService) Enabled() bool { return s.cfg.Enabled() }

// oidcFlow is kept in a signed cookie while the user is at the provider. It ties
// the provider's answer to the browser that asked for it.
type oidcFlow struct {
	jwt.RegisteredClaims
	State    string `json:"state"`
	Nonce    string `json:"nonce"`
	Verifier string `json:"verifier"`
}

// Begin returns the provider URL to send the browser to, and the flow to store
// in a cookie until the provider sends the browser back.
func (s *OIDCService) Begin(ctx context.Context) (authURL, flow string, err error) {
	oauth, _, err := s.discover(ctx)
	if err != nil {
		return "", "", err
	}
	f := oidcFlow{
		RegisteredClaims: jwt.RegisteredClaims{
			Audience:  jwt.ClaimStrings{oidcFlowAudience},
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(OIDCFlowLifetime)),
		},
		State:    rand.Text(),
		Nonce:    rand.Text(),
		Verifier: oauth2.GenerateVerifier(),
	}
	flow, err = jwt.NewWithClaims(jwt.SigningMethodHS256, f).SignedString(s.secret)
	if err != nil {
		return "", "", fmt.Errorf("failed to sign the OIDC flow: %w", err)
	}
	return oauth.AuthCodeURL(f.State, oidc.Nonce(f.Nonce), oauth2.S256ChallengeOption(f.Verifier)), flow, nil
}

// Finish checks the provider's answer and starts a session for the owner.
func (s *OIDCService) Finish(ctx context.Context, flow, state, code string) (string, time.Time, error) {
	fail := func(err error) (string, time.Time, error) { return "", time.Time{}, err }

	var f oidcFlow
	if _, err := jwt.ParseWithClaims(flow, &f, func(*jwt.Token) (any, error) { return s.secret, nil },
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithAudience(oidcFlowAudience), jwt.WithExpirationRequired()); err != nil {
		return fail(fmt.Errorf("the sign-in was not started in this browser or took too long: %w", err))
	}
	if subtle.ConstantTimeCompare([]byte(f.State), []byte(state)) != 1 {
		return fail(errors.New("the OIDC state does not match"))
	}

	oauth, verifier, err := s.discover(ctx)
	if err != nil {
		return fail(err)
	}
	ctx = oidc.ClientContext(ctx, s.client)
	token, err := oauth.Exchange(ctx, code, oauth2.VerifierOption(f.Verifier))
	if err != nil {
		return fail(fmt.Errorf("failed to exchange the OIDC code: %w", err))
	}
	raw, ok := token.Extra("id_token").(string)
	if !ok {
		return fail(errors.New("the OIDC provider returned no ID token"))
	}
	id, err := verifier.Verify(ctx, raw)
	if err != nil {
		return fail(fmt.Errorf("the OIDC ID token is not valid: %w", err))
	}
	if subtle.ConstantTimeCompare([]byte(f.Nonce), []byte(id.Nonce)) != 1 {
		return fail(errors.New("the OIDC nonce does not match"))
	}

	// The subject is the only claim that a provider guarantees to be unique and
	// permanent. Names and email addresses can change hands.
	if s.cfg.AllowedUser == "" || id.Subject != s.cfg.AllowedUser {
		slog.Warn("Rejected an OIDC sign-in. If this was you, set OIDC_ALLOWED_USER to this subject.",
			"component", "auth", "subject", id.Subject)
		return fail(ErrOIDCUserNotAllowed)
	}

	owner, err := s.auth.Owner()
	if err != nil {
		return fail(err)
	}
	session, expires, err := s.auth.createSession(owner)
	if err != nil {
		return fail(err)
	}
	s.auth.bus.Publish(events.LoginEvent{Username: owner.Username})
	return session, expires, nil
}

// discover loads the provider's metadata on first use and keeps it. A failure is
// not kept, so sign-in recovers when the provider does.
func (s *OIDCService) discover(ctx context.Context) (*oauth2.Config, *oidc.IDTokenVerifier, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.provider == nil {
		provider, err := oidc.NewProvider(oidc.ClientContext(ctx, s.client), s.cfg.Issuer)
		if err != nil {
			return nil, nil, fmt.Errorf("failed to reach the OIDC provider: %w", err)
		}
		s.provider = provider
	}
	return &oauth2.Config{
		ClientID:     s.cfg.ClientID,
		ClientSecret: s.cfg.ClientSecret,
		RedirectURL:  s.cfg.RedirectURL,
		Endpoint:     s.provider.Endpoint(),
		Scopes:       []string{oidc.ScopeOpenID},
	}, s.provider.Verifier(&oidc.Config{ClientID: s.cfg.ClientID}), nil
}
