package fasitd

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/nais/fasit/internal/contextloader"
	envpkg "github.com/nais/fasit/internal/environment"
	"google.golang.org/api/idtoken"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/nais/fasit/internal/fasitd/protogen"
)

// fasitdServiceAccount is the only Kubernetes service account whose token may
// open a fasitd session; other workloads in the cluster can mint tokens for the
// same audience.
const fasitdServiceAccount = "system:serviceaccount:nais-system:fasitd"

// streamIdentity is the environment a stream has proven it belongs to.
// unrestricted marks local development streams with authentication skipped.
// expiresAt is when the token that proved it expires.
type streamIdentity struct {
	tenant       string
	environment  string
	expiresAt    time.Time
	unrestricted bool
}

// sessionGrace is how long a session may outlive the token it authenticated
// with. Agents reconnect with a fresh token well before this; the grace leaves
// room for an in-flight Helm command to finish before the server ends the
// stream.
const sessionGrace = 30 * time.Minute

// sessionDeadline returns when a stream must re-authenticate, or false when it
// never has to (local development).
func sessionDeadline(ctx context.Context) (time.Time, bool) {
	id, ok := identityFrom(ctx)
	if !ok || id.unrestricted || id.expiresAt.IsZero() {
		return time.Time{}, false
	}
	return id.expiresAt.Add(sessionGrace), true
}

type identityKey struct{}

func identityFrom(ctx context.Context) (streamIdentity, bool) {
	id, ok := ctx.Value(identityKey{}).(streamIdentity)
	return id, ok
}

type identifiedStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (s identifiedStream) Context() context.Context { return s.ctx }

func withIdentity(ss grpc.ServerStream, id streamIdentity) grpc.ServerStream {
	return identifiedStream{ServerStream: ss, ctx: context.WithValue(ss.Context(), identityKey{}, id)}
}

// authorizeRegister rejects a Register for any environment other than the one
// the stream authenticated as. Streams without a verified environment (IAP
// assertions) cannot register at all.
func authorizeRegister(ctx context.Context, tenant, environment string) error {
	id, ok := identityFrom(ctx)
	if !ok {
		return status.Error(codes.PermissionDenied, "stream has no verified environment identity")
	}
	if id.unrestricted {
		return nil
	}
	if id.tenant != tenant || id.environment != environment {
		return status.Errorf(codes.PermissionDenied, "authenticated as %s/%s, cannot register as %s/%s", id.tenant, id.environment, tenant, environment)
	}
	return nil
}

// iapAssertionHeader is the gRPC metadata key Google IAP injects the signed JWT
// assertion under. It is a header name, not a secret.
const iapAssertionHeader = "x-goog-iap-jwt-assertion" // #nosec G101

type jwtValidator func(ctx context.Context, idToken, audience string) (*idtoken.Payload, error)

// NewStreamInterceptor authenticates incoming fasitd streams. Agents exposed to
// the internet send a projected KSA token in the Authorization header along
// with x-fasit-tenant / x-fasit-environment, validated against the cluster's
// OIDC issuer. Otherwise it falls back to the Google IAP JWT assertion, which
// carries no environment identity, so such streams cannot register. When
// insecureSkipProxy is set (local development) validation is bypassed.
//
// Rejections return a generic status; the reason is only logged, so callers
// cannot probe which tenants, environments or issuers exist.
func NewStreamInterceptor(loadContext contextloader.LoaderFunc, audience string, insecureSkipProxy bool, log *slog.Logger) grpc.StreamServerInterceptor {
	log = log.With("subsystem", "fasitd-auth")
	return func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		if insecureSkipProxy {
			return handler(srv, withIdentity(ss, streamIdentity{unrestricted: true}))
		}
		if audience == "" {
			return status.Error(codes.Internal, "IAP audience is not configured")
		}

		ctx := ss.Context()
		md, ok := metadata.FromIncomingContext(ctx)
		if !ok {
			return status.Error(codes.Unauthenticated, "unauthenticated")
		}

		authHeaders := md.Get("authorization")
		if len(authHeaders) > 0 && strings.HasPrefix(strings.ToLower(authHeaders[0]), "bearer ") {
			rawToken := authHeaders[0][len("bearer "):]
			id, err := validateKSAToken(ctx, loadContext, md, rawToken, audience, time.Now())
			if err != nil {
				log.With("err", err, "tenant", firstValue(md, "x-fasit-tenant"), "environment", firstValue(md, "x-fasit-environment")).Warn("rejected fasitd stream")
				if errors.Is(err, errAuthUnavailable) {
					return status.Error(codes.Unavailable, "authentication temporarily unavailable")
				}
				return status.Error(codes.Unauthenticated, "unauthenticated")
			}
			return handler(srv, withIdentity(ss, id))
		}

		if err := validateIAP(ctx, audience, idtoken.Validate); err != nil {
			return err
		}
		return handler(srv, ss)
	}
}

func firstValue(md metadata.MD, key string) string {
	if v := md.Get(key); len(v) > 0 {
		return v[0]
	}
	return ""
}

// CheckListenerSecurity refuses to serve unauthenticated fasitd streams on
// anything but a loopback address: with insecureSkipProxy any caller could
// register as any environment and receive its commands.
func CheckListenerSecurity(bindAddress string, insecureSkipProxy bool) error {
	if !insecureSkipProxy {
		return nil
	}
	host, _, err := net.SplitHostPort(bindAddress)
	if err != nil {
		return fmt.Errorf("parse fasitd bind address %q: %w", bindAddress, err)
	}
	if host == "localhost" {
		return nil
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return nil
	}
	return fmt.Errorf("INSECURE_SKIP_PROXY disables fasitd authentication; FASITD_GRPC_BIND_ADDRESS must be a loopback address (e.g. 127.0.0.1:4445), got %q", bindAddress)
}

// maxTokenSize bounds the bearer token accepted before any parsing.
const maxTokenSize = 16 << 10

// precheckKSAToken rejects tokens that cannot belong to fasitd before any
// database lookup or OIDC discovery, so unauthenticated callers cannot make
// Fasit do work on their behalf. The claims are not trusted here; the
// signature is verified afterwards against the environment's issuer.
func precheckKSAToken(rawToken, audience string, now time.Time) error {
	if len(rawToken) > maxTokenSize {
		return errors.New("token too large")
	}
	parts := strings.Split(rawToken, ".")
	if len(parts) != 3 {
		return errors.New("malformed token")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return fmt.Errorf("decode token payload: %w", err)
	}
	var claims struct {
		Subject  string        `json:"sub"`
		Audience audienceClaim `json:"aud"`
		Expiry   int64         `json:"exp"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return fmt.Errorf("decode token claims: %w", err)
	}
	if claims.Subject != fasitdServiceAccount {
		return fmt.Errorf("token subject %q is not the fasitd service account", claims.Subject)
	}
	if !slices.Contains(claims.Audience, audience) {
		return errors.New("token audience does not match")
	}
	if !time.Unix(claims.Expiry, 0).After(now) {
		return errors.New("token is expired")
	}
	return nil
}

// audienceClaim accepts the JWT aud claim as either a string or an array.
type audienceClaim []string

func (a *audienceClaim) UnmarshalJSON(b []byte) error {
	var single string
	if err := json.Unmarshal(b, &single); err == nil {
		*a = audienceClaim{single}
		return nil
	}
	var many []string
	if err := json.Unmarshal(b, &many); err != nil {
		return err
	}
	*a = many
	return nil
}

func validateKSAToken(ctx context.Context, loadContext contextloader.LoaderFunc, md metadata.MD, rawToken, audience string, now time.Time) (streamIdentity, error) {
	if err := precheckKSAToken(rawToken, audience, now); err != nil {
		return streamIdentity{}, err
	}

	tenantHeaders := md.Get("x-fasit-tenant")
	envHeaders := md.Get("x-fasit-environment")
	if len(tenantHeaders) == 0 || len(envHeaders) == 0 {
		return streamIdentity{}, errors.New("missing tenant/environment headers")
	}

	reqCtx := loadContext(ctx)
	tenant, err := envpkg.GetTenantByName(reqCtx, tenantHeaders[0])
	if err != nil {
		return streamIdentity{}, fmt.Errorf("unknown tenant: %w", err)
	}
	env, err := envpkg.GetByName(reqCtx, tenant.ID, envHeaders[0])
	if err != nil {
		return streamIdentity{}, fmt.Errorf("unknown environment: %w", err)
	}

	if env.OIDCIssuer == nil || *env.OIDCIssuer == "" {
		return streamIdentity{}, errors.New("environment has no OIDC issuer configured")
	}
	discoveryURL := ""
	if env.OIDCDiscoveryURL != nil {
		discoveryURL = *env.OIDCDiscoveryURL
	}

	verifier, err := getOIDCVerifier(*env.OIDCIssuer, discoveryURL, audience, now)
	if err != nil {
		return streamIdentity{}, err
	}
	token, err := verifier.Verify(reqCtx, rawToken)
	if err != nil {
		return streamIdentity{}, fmt.Errorf("invalid KSA token: %w", err)
	}
	if token.Subject != fasitdServiceAccount {
		return streamIdentity{}, fmt.Errorf("token subject %q is not the fasitd service account", token.Subject)
	}
	return streamIdentity{tenant: tenant.Name, environment: env.Name, expiresAt: token.Expiry}, nil
}

// iapStreamInterceptor validates only the Google IAP JWT assertion. It is the
// pre-KSA behaviour, retained for the dedicated interceptor unit tests.
func iapStreamInterceptor(audience string, insecureSkipProxy bool, validate jwtValidator) grpc.StreamServerInterceptor {
	return func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		if insecureSkipProxy {
			return handler(srv, ss)
		}
		if audience == "" {
			return status.Error(codes.Internal, "IAP audience is not configured")
		}
		if err := validateIAP(ss.Context(), audience, validate); err != nil {
			return err
		}
		return handler(srv, ss)
	}
}

func validateIAP(ctx context.Context, audience string, validate jwtValidator) error {
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return status.Error(codes.Unauthenticated, "missing metadata")
	}
	vals := md.Get(iapAssertionHeader)
	if len(vals) == 0 || vals[0] == "" {
		return status.Error(codes.Unauthenticated, "missing IAP assertion")
	}

	payload, err := validate(ctx, vals[0], audience)
	if err != nil {
		return status.Error(codes.Unauthenticated, "invalid IAP assertion")
	}
	if payload.Issuer != "https://cloud.google.com/iap" {
		return status.Error(codes.Unauthenticated, "invalid IAP assertion issuer")
	}
	if time.Unix(payload.IssuedAt, 0).After(time.Now().Add(30 * time.Second)) {
		return status.Error(codes.Unauthenticated, "IAP assertion issued in the future")
	}
	return nil
}

// NewGrpcServer builds the dedicated, authenticated gRPC server that serves the
// fasitd session protocol on its own listener.
func NewGrpcServer(srv *Server, loadContext contextloader.LoaderFunc, audience string, insecureSkipProxy bool) (*grpc.Server, error) {
	if !insecureSkipProxy && audience == "" {
		return nil, fmt.Errorf("INSECURE_SKIP_PROXY must be true when IAP audience is empty")
	}
	s := grpc.NewServer(
		grpc.ChainStreamInterceptor(NewStreamInterceptor(loadContext, audience, insecureSkipProxy, srv.log)),
		grpc.KeepaliveParams(keepalive.ServerParameters{
			Time:    30 * time.Second,
			Timeout: 10 * time.Second,
		}),
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{
			MinTime:             10 * time.Second,
			PermitWithoutStream: true,
		}),
	)
	protogen.RegisterFasitdServer(s, srv)
	return s, nil
}
