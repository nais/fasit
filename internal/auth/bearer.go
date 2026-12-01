package auth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
)

const oidcDiscoveryTimeout = 10 * time.Second

const GitHubOIDCIssuer = "https://token.actions.githubusercontent.com"

const contextPrincipal contextKey = 2

type PrincipalKind string

const (
	PrincipalZitadel  PrincipalKind = "zitadel"
	PrincipalGitHub   PrincipalKind = "github"
	PrincipalLocalDev PrincipalKind = "local-dev"
)

type Principal struct {
	Kind  PrincipalKind
	Actor string
}

type ZitadelConfig struct {
	Issuer    string
	ProjectID string
	OrgID     string
}

type BearerVerifier interface {
	Issuer() string
	Verify(ctx context.Context, rawToken string) (Principal, error)
}

type tokenAuthError struct {
	status int
	msg    string
	err    error
}

func (e *tokenAuthError) Error() string {
	if e.err != nil {
		return e.msg + ": " + e.err.Error()
	}
	return e.msg
}

func (e *tokenAuthError) Unwrap() error {
	return e.err
}

type zitadelClaims struct {
	Email           string `json:"email"`
	ResourceOwnerID string `json:"urn:zitadel:iam:user:resourceowner:id"`
}

type zitadelVerifier struct {
	issuer    string
	projectID string
	orgID     string

	mu       sync.Mutex
	verifier *oidc.IDTokenVerifier
}

func NewZitadelVerifier(cfg ZitadelConfig) (BearerVerifier, error) {
	issuer := strings.TrimRight(cfg.Issuer, "/")
	if issuer == "" || cfg.ProjectID == "" || cfg.OrgID == "" {
		return nil, fmt.Errorf("zitadel issuer, project ID and org ID must all be set")
	}

	return &zitadelVerifier{
		issuer:    issuer,
		projectID: cfg.ProjectID,
		orgID:     cfg.OrgID,
	}, nil
}

func (v *zitadelVerifier) Issuer() string {
	return v.issuer
}

func (v *zitadelVerifier) getVerifier(ctx context.Context) (*oidc.IDTokenVerifier, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.verifier != nil {
		return v.verifier, nil
	}

	discoveryCtx, cancel := context.WithTimeout(ctx, oidcDiscoveryTimeout)
	defer cancel()

	provider, err := oidc.NewProvider(discoveryCtx, v.issuer)
	if err != nil {
		return nil, fmt.Errorf("init zitadel oidc provider: %w", err)
	}
	v.verifier = provider.Verifier(&oidc.Config{
		ClientID: v.projectID,
	})
	return v.verifier, nil
}

func (v *zitadelVerifier) Verify(ctx context.Context, rawToken string) (Principal, error) {
	verifier, err := v.getVerifier(ctx)
	if err != nil {
		return Principal{}, &tokenAuthError{status: http.StatusServiceUnavailable, msg: "authentication provider unavailable", err: err}
	}

	token, err := verifier.Verify(ctx, rawToken)
	if err != nil {
		return Principal{}, &tokenAuthError{status: http.StatusUnauthorized, msg: "invalid token", err: err}
	}

	var claims zitadelClaims
	if err := token.Claims(&claims); err != nil {
		return Principal{}, &tokenAuthError{status: http.StatusUnauthorized, msg: "invalid token claims", err: err}
	}

	if claims.ResourceOwnerID != v.orgID {
		return Principal{}, &tokenAuthError{status: http.StatusForbidden, msg: "forbidden"}
	}

	actor := claims.Email
	if actor == "" {
		if token.Subject == "" {
			return Principal{}, &tokenAuthError{status: http.StatusUnauthorized, msg: "token missing subject"}
		}
		actor = "zitadel:" + token.Subject
	}

	return Principal{Kind: PrincipalZitadel, Actor: actor}, nil
}

type githubOIDCClaims struct {
	Repository string `json:"repository"`
	Owner      string `json:"repository_owner"`
	Actor      string `json:"actor"`
	RunID      string `json:"run_id"`
}

type githubOIDCVerifier struct {
	issuer       string
	allowedOwner string
	audience     string

	mu       sync.Mutex
	verifier *oidc.IDTokenVerifier
}

func NewGitHubOIDCVerifier(allowedOwner, audience string) (BearerVerifier, error) {
	if allowedOwner == "" {
		return nil, fmt.Errorf("github oidc allowed owner must be set")
	}
	if audience == "" {
		return nil, fmt.Errorf("github oidc audience must be set")
	}

	return &githubOIDCVerifier{
		issuer:       GitHubOIDCIssuer,
		allowedOwner: allowedOwner,
		audience:     audience,
	}, nil
}

func (v *githubOIDCVerifier) Issuer() string {
	return v.issuer
}

func (v *githubOIDCVerifier) getVerifier(ctx context.Context) (*oidc.IDTokenVerifier, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.verifier != nil {
		return v.verifier, nil
	}

	discoveryCtx, cancel := context.WithTimeout(ctx, oidcDiscoveryTimeout)
	defer cancel()

	provider, err := oidc.NewProvider(discoveryCtx, v.issuer)
	if err != nil {
		return nil, fmt.Errorf("init github oidc provider: %w", err)
	}
	v.verifier = provider.Verifier(&oidc.Config{
		ClientID: v.audience,
	})
	return v.verifier, nil
}

func (v *githubOIDCVerifier) Verify(ctx context.Context, rawToken string) (Principal, error) {
	verifier, err := v.getVerifier(ctx)
	if err != nil {
		return Principal{}, &tokenAuthError{status: http.StatusServiceUnavailable, msg: "authentication provider unavailable", err: err}
	}

	token, err := verifier.Verify(ctx, rawToken)
	if err != nil {
		return Principal{}, &tokenAuthError{status: http.StatusUnauthorized, msg: "invalid token", err: err}
	}

	var claims githubOIDCClaims
	if err := token.Claims(&claims); err != nil {
		return Principal{}, &tokenAuthError{status: http.StatusUnauthorized, msg: "invalid token claims", err: err}
	}

	if claims.Owner != v.allowedOwner {
		return Principal{}, &tokenAuthError{status: http.StatusForbidden, msg: "forbidden"}
	}
	if claims.Actor == "" || claims.Repository == "" || claims.RunID == "" {
		return Principal{}, &tokenAuthError{status: http.StatusUnauthorized, msg: "invalid token claims"}
	}

	actor := claims.Actor + "@" + claims.Repository + "/" + claims.RunID
	return Principal{Kind: PrincipalGitHub, Actor: actor}, nil
}

func NewBearerMiddleware(verifiers []BearerVerifier, log *slog.Logger) (func(http.Handler) http.Handler, error) {
	if len(verifiers) == 0 {
		return nil, fmt.Errorf("at least one bearer verifier must be configured")
	}

	byIssuer := make(map[string]BearerVerifier, len(verifiers))
	for _, v := range verifiers {
		if v == nil || v.Issuer() == "" {
			return nil, fmt.Errorf("bearer verifier must have a non-empty issuer")
		}
		if _, exists := byIssuer[v.Issuer()]; exists {
			return nil, fmt.Errorf("duplicate bearer verifier for issuer %q", v.Issuer())
		}
		byIssuer[v.Issuer()] = v
	}

	authLog := log.With("component", "api-auth")

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rawToken, ok := parseBearerToken(r.Header.Get("Authorization"))
			if !ok {
				authLog.With("method", r.Method, "path", r.URL.Path).Warn("missing or invalid authorization header")
				writeAuthError(w, http.StatusUnauthorized, "missing or invalid authorization header", authLog)
				return
			}

			issuer, err := peekJWTIssuer(rawToken)
			if err != nil {
				authLog.With("err", err, "method", r.Method, "path", r.URL.Path).Warn("parse bearer token issuer")
				writeAuthError(w, http.StatusUnauthorized, "invalid token", authLog)
				return
			}

			verifier, ok := byIssuer[issuer]
			if !ok {
				authLog.With("issuer", issuer, "method", r.Method, "path", r.URL.Path).Warn("token issuer not configured")
				writeAuthError(w, http.StatusUnauthorized, "unsupported token issuer", authLog)
				return
			}

			principal, err := verifier.Verify(r.Context(), rawToken)
			if err != nil {
				status := http.StatusUnauthorized
				msg := "invalid token"
				var authErr *tokenAuthError
				if errors.As(err, &authErr) {
					status = authErr.status
					msg = authErr.msg
				}
				authLog.With("err", err, "issuer", issuer, "status", status, "method", r.Method, "path", r.URL.Path).Warn("bearer token verification failed")
				writeAuthError(w, status, msg, authLog)
				return
			}

			ctx := context.WithValue(r.Context(), contextPrincipal, principal)
			ctx = SetEmail(ctx, principal.Actor)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}, nil
}

func InsecureAPIAuthMW(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		email := r.Header.Get("X-Goog-Authenticated-User-Email")
		_, email, _ = strings.Cut(email, ":")
		if email == "" {
			email = LocalDevEmail
		}

		principal := Principal{Kind: PrincipalLocalDev, Actor: email}
		ctx := context.WithValue(r.Context(), contextPrincipal, principal)
		ctx = SetEmail(ctx, email)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func GetPrincipal(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(contextPrincipal).(Principal)
	return p, ok
}

func RequirePrincipals(log *slog.Logger, allowed ...PrincipalKind) func(http.Handler) http.Handler {
	authLog := log.With("component", "api-auth")
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, ok := GetPrincipal(r.Context())
			if !ok {
				writeAuthError(w, http.StatusUnauthorized, "unauthenticated", authLog)
				return
			}
			if p.Kind != PrincipalLocalDev && !slices.Contains(allowed, p.Kind) {
				authLog.With("principal_kind", p.Kind, "actor", p.Actor, "method", r.Method, "path", r.URL.Path).Warn("principal not authorized for route")
				writeAuthError(w, http.StatusForbidden, "forbidden", authLog)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func parseBearerToken(header string) (string, bool) {
	scheme, token, found := strings.Cut(header, " ")
	if !found || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return "", false
	}
	return token, true
}

// peekJWTIssuer extracts the unverified "iss" claim solely to select which
// configured OIDC verifier should cryptographically validate the token.
func peekJWTIssuer(rawToken string) (string, error) {
	parts := strings.Split(rawToken, ".")
	if len(parts) != 3 {
		return "", fmt.Errorf("malformed jwt")
	}

	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", fmt.Errorf("decode jwt payload: %w", err)
	}

	var header struct {
		Issuer string `json:"iss"`
	}
	if err := json.Unmarshal(payload, &header); err != nil {
		return "", fmt.Errorf("unmarshal jwt payload: %w", err)
	}
	if header.Issuer == "" {
		return "", fmt.Errorf("missing iss claim")
	}
	return header.Issuer, nil
}

func writeAuthError(w http.ResponseWriter, status int, msg string, log *slog.Logger) {
	if status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", "Bearer")
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(map[string]string{"error": msg}); err != nil {
		log.With("err", err).Error("encode auth error response")
	}
}
