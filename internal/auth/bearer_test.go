package auth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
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
