package auth

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
)

type stubVerifier struct {
	issuer    string
	principal Principal
	err       error
}

func (s stubVerifier) Issuer() string { return s.issuer }
func (s stubVerifier) Verify(context.Context, string) (Principal, error) {
	return s.principal, s.err
}

func fakeJWT(t *testing.T, claims map[string]any) string {
	t.Helper()
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256"}`))
	body, err := json.Marshal(claims)
	if err != nil {
		t.Fatalf("marshal claims: %v", err)
	}
	payload := base64.RawURLEncoding.EncodeToString(body)
	return hdr + "." + payload + ".sig"
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestNewBearerMiddlewareValidation(t *testing.T) {
	if _, err := NewBearerMiddleware(nil, discardLogger()); err == nil {
		t.Fatal("expected error for empty verifiers")
	}
	if _, err := NewBearerMiddleware([]BearerVerifier{stubVerifier{issuer: ""}}, discardLogger()); err == nil {
		t.Fatal("expected error for empty issuer")
	}
	dup := []BearerVerifier{
		stubVerifier{issuer: "https://auth.example"},
		stubVerifier{issuer: "https://auth.example"},
	}
	if _, err := NewBearerMiddleware(dup, discardLogger()); err == nil {
		t.Fatal("expected error for duplicate issuer")
	}
}

func TestBearerMiddleware(t *testing.T) {
	zitadelIssuer := "https://auth.nais.io"
	tests := []struct {
		name          string
		authHeader    string
		verifiers     []BearerVerifier
		wantStatus    int
		wantWWWAuth   bool
		wantPrincipal Principal
	}{
		{
			name:        "missing header",
			verifiers:   []BearerVerifier{stubVerifier{issuer: zitadelIssuer}},
			wantStatus:  http.StatusUnauthorized,
			wantWWWAuth: true,
		},
		{
			name:        "wrong scheme",
			authHeader:  "Basic abc",
			verifiers:   []BearerVerifier{stubVerifier{issuer: zitadelIssuer}},
			wantStatus:  http.StatusUnauthorized,
			wantWWWAuth: true,
		},
		{
			name:        "malformed jwt",
			authHeader:  "Bearer not-a-jwt",
			verifiers:   []BearerVerifier{stubVerifier{issuer: zitadelIssuer}},
			wantStatus:  http.StatusUnauthorized,
			wantWWWAuth: true,
		},
		{
			name:        "unknown issuer",
			authHeader:  "Bearer " + fakeJWT(t, map[string]any{"iss": "https://evil.example"}),
			verifiers:   []BearerVerifier{stubVerifier{issuer: zitadelIssuer}},
			wantStatus:  http.StatusUnauthorized,
			wantWWWAuth: true,
		},
		{
			name:       "verifier forbidden",
			authHeader: "Bearer " + fakeJWT(t, map[string]any{"iss": zitadelIssuer}),
			verifiers: []BearerVerifier{stubVerifier{
				issuer: zitadelIssuer,
				err:    &tokenAuthError{status: http.StatusForbidden, msg: "forbidden"},
			}},
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "verifier provider unavailable",
			authHeader: "Bearer " + fakeJWT(t, map[string]any{"iss": zitadelIssuer}),
			verifiers: []BearerVerifier{stubVerifier{
				issuer: zitadelIssuer,
				err:    &tokenAuthError{status: http.StatusServiceUnavailable, msg: "authentication provider unavailable"},
			}},
			wantStatus: http.StatusServiceUnavailable,
		},
		{
			name:       "valid token sets principal and email",
			authHeader: "Bearer " + fakeJWT(t, map[string]any{"iss": zitadelIssuer}),
			verifiers: []BearerVerifier{stubVerifier{
				issuer:    zitadelIssuer,
				principal: Principal{Kind: PrincipalZitadel, Actor: "alice@nais.io"},
			}},
			wantStatus:    http.StatusOK,
			wantPrincipal: Principal{Kind: PrincipalZitadel, Actor: "alice@nais.io"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			mw, err := NewBearerMiddleware(tc.verifiers, discardLogger())
			if err != nil {
				t.Fatalf("NewBearerMiddleware: %v", err)
			}

			var gotPrincipal Principal
			var gotEmail string
			handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotPrincipal, _ = GetPrincipal(r.Context())
				gotEmail = GetEmail(r.Context())
				w.WriteHeader(http.StatusOK)
			}))

			req := httptest.NewRequest(http.MethodGet, "/api/v1/environments", nil)
			if tc.authHeader != "" {
				req.Header.Set("Authorization", tc.authHeader)
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body: %s)", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if tc.wantWWWAuth && rec.Header().Get("WWW-Authenticate") != "Bearer" {
				t.Errorf("WWW-Authenticate = %q, want Bearer", rec.Header().Get("WWW-Authenticate"))
			}
			if tc.wantStatus == http.StatusOK {
				if gotPrincipal != tc.wantPrincipal {
					t.Errorf("principal = %+v, want %+v", gotPrincipal, tc.wantPrincipal)
				}
				if gotEmail != tc.wantPrincipal.Actor {
					t.Errorf("email = %q, want %q", gotEmail, tc.wantPrincipal.Actor)
				}
			}
		})
	}
}

func TestRequirePrincipals(t *testing.T) {
	mw := RequirePrincipals(discardLogger(), PrincipalGitHub)
	okHandler := mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	tests := []struct {
		name       string
		principal  *Principal
		wantStatus int
	}{
		{name: "unauthenticated", wantStatus: http.StatusUnauthorized},
		{name: "disallowed principal", principal: &Principal{Kind: PrincipalZitadel, Actor: "a@nais.io"}, wantStatus: http.StatusForbidden},
		{name: "allowed principal", principal: &Principal{Kind: PrincipalGitHub, Actor: "bot@nais/repo/1"}, wantStatus: http.StatusOK},
		{name: "local dev allowed", principal: &Principal{Kind: PrincipalLocalDev, Actor: LocalDevEmail}, wantStatus: http.StatusOK},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/assignments", nil)
			if tc.principal != nil {
				req = req.WithContext(context.WithValue(req.Context(), contextPrincipal, *tc.principal))
			}
			rec := httptest.NewRecorder()
			okHandler.ServeHTTP(rec, req)
			if rec.Code != tc.wantStatus {
				t.Errorf("status = %d, want %d", rec.Code, tc.wantStatus)
			}
		})
	}
}

func TestVerifierConstructorsAndLazyDiscovery(t *testing.T) {
	if _, err := NewZitadelVerifier(ZitadelConfig{Issuer: "https://auth.nais.io"}); err == nil {
		t.Error("expected error for partial zitadel config")
	}
	zv, err := NewZitadelVerifier(ZitadelConfig{
		Issuer:    "https://auth.nais.io/",
		ProjectID: "proj-1",
		OrgID:     "org-1",
	})
	if err != nil {
		t.Fatalf("NewZitadelVerifier: %v", err)
	}
	if zv.Issuer() != "https://auth.nais.io" {
		t.Errorf("issuer = %q, want trailing slash trimmed", zv.Issuer())
	}

	if _, err := NewGitHubOIDCVerifier("nais", ""); err == nil {
		t.Error("expected error for empty github audience")
	}
	if _, err := NewGitHubOIDCVerifier("", "https://fasit-api.nais.io"); err == nil {
		t.Error("expected error for empty github allowed owner")
	}
	if _, err := NewGitHubOIDCVerifier("nais", "https://fasit-api.nais.io"); err != nil {
		t.Fatalf("NewGitHubOIDCVerifier: %v", err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

type oidcTestIssuer struct {
	issuerURL string
	ctx       context.Context
	key       *rsa.PrivateKey
	kid       string
	down      atomic.Bool
}

func newOIDCTestIssuer(t *testing.T) *oidcTestIssuer {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	ti := &oidcTestIssuer{
		issuerURL: "https://issuer.test",
		key:       key,
		kid:       "test-key-1",
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		if ti.down.Load() {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":   ti.issuerURL,
			"jwks_uri": ti.issuerURL + "/jwks",
		})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"keys": []map[string]any{{
				"kty": "RSA",
				"alg": "RS256",
				"use": "sig",
				"kid": ti.kid,
				"n":   base64.RawURLEncoding.EncodeToString(ti.key.N.Bytes()),
				"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(ti.key.E)).Bytes()),
			}},
		})
	})

	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, r)
			return rec.Result(), nil
		}),
	}
	ti.ctx = oidc.ClientContext(context.Background(), client)
	return ti
}

func (ti *oidcTestIssuer) sign(t *testing.T, key *rsa.PrivateKey, claims map[string]any) string {
	t.Helper()
	hdrJSON, _ := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT", "kid": ti.kid})
	bodyJSON, err := json.Marshal(claims)
	if err != nil {
		t.Fatalf("marshal claims: %v", err)
	}
	signingInput := base64.RawURLEncoding.EncodeToString(hdrJSON) + "." + base64.RawURLEncoding.EncodeToString(bodyJSON)
	sum := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatalf("sign jwt: %v", err)
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func TestZitadelVerifierCryptographicChecks(t *testing.T) {
	issuer := newOIDCTestIssuer(t)
	otherKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate other key: %v", err)
	}

	v, err := NewZitadelVerifier(ZitadelConfig{
		Issuer:    issuer.issuerURL,
		ProjectID: "proj-123",
		OrgID:     "org-456",
	})
	if err != nil {
		t.Fatalf("NewZitadelVerifier: %v", err)
	}

	now := time.Now()
	baseClaims := func() map[string]any {
		return map[string]any{
			"iss":                                   issuer.issuerURL,
			"sub":                                   "user-42",
			"aud":                                   "proj-123",
			"exp":                                   now.Add(time.Hour).Unix(),
			"iat":                                   now.Unix(),
			"email":                                 "alice@nais.io",
			"urn:zitadel:iam:user:resourceowner:id": "org-456",
		}
	}

	// Outage during first verification returns 503 and recovers once issuer is back.
	issuer.down.Store(true)
	_, err = v.Verify(issuer.ctx, issuer.sign(t, issuer.key, baseClaims()))
	var authErr *tokenAuthError
	if !errors.As(err, &authErr) || authErr.status != http.StatusServiceUnavailable {
		t.Fatalf("during outage: err = %v, want 503 tokenAuthError", err)
	}
	issuer.down.Store(false)

	tests := []struct {
		name       string
		signKey    *rsa.PrivateKey
		mutate     func(map[string]any)
		wantStatus int
		wantActor  string
	}{
		{name: "valid with email", signKey: issuer.key, wantActor: "alice@nais.io"},
		{
			name:      "valid without email falls back to subject",
			signKey:   issuer.key,
			mutate:    func(c map[string]any) { delete(c, "email") },
			wantActor: "zitadel:user-42",
		},
		{
			name:       "wrong audience rejected",
			signKey:    issuer.key,
			mutate:     func(c map[string]any) { c["aud"] = "other-project" },
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "wrong org rejected with 403",
			signKey:    issuer.key,
			mutate:     func(c map[string]any) { c["urn:zitadel:iam:user:resourceowner:id"] = "other-org" },
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "expired token rejected",
			signKey:    issuer.key,
			mutate:     func(c map[string]any) { c["exp"] = now.Add(-time.Minute).Unix() },
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "invalid signature rejected",
			signKey:    otherKey,
			wantStatus: http.StatusUnauthorized,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			claims := baseClaims()
			if tc.mutate != nil {
				tc.mutate(claims)
			}
			p, err := v.Verify(issuer.ctx, issuer.sign(t, tc.signKey, claims))
			if tc.wantStatus == 0 {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if p.Kind != PrincipalZitadel || p.Actor != tc.wantActor {
					t.Errorf("principal = %+v, want kind=%s actor=%s", p, PrincipalZitadel, tc.wantActor)
				}
				return
			}
			var ae *tokenAuthError
			if !errors.As(err, &ae) || ae.status != tc.wantStatus {
				t.Errorf("err = %v, want status %d", err, tc.wantStatus)
			}
		})
	}
}

func TestGitHubOIDCVerifierCryptographicChecks(t *testing.T) {
	issuer := newOIDCTestIssuer(t)
	v := &githubOIDCVerifier{
		oidc:         lazyOIDCVerifier{issuer: issuer.issuerURL, clientID: "https://fasit-api.nais.io"},
		allowedOwner: "nais",
	}

	now := time.Now()
	baseClaims := func() map[string]any {
		return map[string]any{
			"iss":              issuer.issuerURL,
			"sub":              "repo:nais/fasit:ref:refs/heads/main",
			"aud":              "https://fasit-api.nais.io",
			"exp":              now.Add(time.Hour).Unix(),
			"iat":              now.Unix(),
			"repository_owner": "nais",
			"repository":       "nais/fasit",
			"actor":            "octocat",
			"run_id":           "12345",
		}
	}

	tests := []struct {
		name       string
		mutate     func(map[string]any)
		wantStatus int
		wantActor  string
	}{
		{name: "valid token", wantActor: "octocat@nais/fasit/12345"},
		{
			name:       "wrong audience rejected",
			mutate:     func(c map[string]any) { c["aud"] = "https://other-service.example" },
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "wrong repository owner rejected with 403",
			mutate:     func(c map[string]any) { c["repository_owner"] = "evil-org" },
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "missing run_id rejected",
			mutate:     func(c map[string]any) { delete(c, "run_id") },
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "expired token rejected",
			mutate:     func(c map[string]any) { c["exp"] = now.Add(-time.Minute).Unix() },
			wantStatus: http.StatusUnauthorized,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			claims := baseClaims()
			if tc.mutate != nil {
				tc.mutate(claims)
			}
			p, err := v.Verify(issuer.ctx, issuer.sign(t, issuer.key, claims))
			if tc.wantStatus == 0 {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if p.Kind != PrincipalGitHub || p.Actor != tc.wantActor {
					t.Errorf("principal = %+v, want kind=%s actor=%s", p, PrincipalGitHub, tc.wantActor)
				}
				return
			}
			var ae *tokenAuthError
			if !errors.As(err, &ae) || ae.status != tc.wantStatus {
				t.Errorf("err = %v, want status %d", err, tc.wantStatus)
			}
		})
	}
}

func TestWorkloadOIDCVerifierCryptographicChecks(t *testing.T) {
	issuer := newOIDCTestIssuer(t)
	v, err := NewWorkloadOIDCVerifier(WorkloadConfig{
		Issuer:          issuer.issuerURL,
		Audience:        "https://fasit-api.nais.io",
		AllowedSubjects: []string{"system:serviceaccount:nais-system:m8e"},
	})
	if err != nil {
		t.Fatalf("NewWorkloadOIDCVerifier: %v", err)
	}

	now := time.Now()
	baseClaims := func() map[string]any {
		return map[string]any{
			"iss": issuer.issuerURL,
			"sub": "system:serviceaccount:nais-system:m8e",
			"aud": []string{"https://fasit-api.nais.io"},
			"exp": now.Add(time.Hour).Unix(),
			"iat": now.Unix(),
		}
	}

	tests := []struct {
		name       string
		mutate     func(map[string]any)
		wantStatus int
		wantActor  string
	}{
		{name: "valid PSAT", wantActor: "system:serviceaccount:nais-system:m8e"},
		{
			name:       "wrong audience rejected",
			mutate:     func(c map[string]any) { c["aud"] = []string{"nais"} },
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "unlisted subject rejected with 403",
			mutate:     func(c map[string]any) { c["sub"] = "system:serviceaccount:default:other" },
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "expired token rejected",
			mutate:     func(c map[string]any) { c["exp"] = now.Add(-time.Minute).Unix() },
			wantStatus: http.StatusUnauthorized,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			claims := baseClaims()
			if tc.mutate != nil {
				tc.mutate(claims)
			}
			p, err := v.Verify(issuer.ctx, issuer.sign(t, issuer.key, claims))
			if tc.wantStatus == 0 {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if p.Kind != PrincipalWorkload || p.Actor != tc.wantActor {
					t.Errorf("principal = %+v, want kind=%s actor=%s", p, PrincipalWorkload, tc.wantActor)
				}
				return
			}
			var ae *tokenAuthError
			if !errors.As(err, &ae) || ae.status != tc.wantStatus {
				t.Errorf("err = %v, want status %d", err, tc.wantStatus)
			}
		})
	}
}
