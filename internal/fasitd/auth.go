package fasitd

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/nais/fasit/internal/contextloader"
	envpkg "github.com/nais/fasit/internal/environment"
	"golang.org/x/sync/singleflight"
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
type streamIdentity struct {
	tenant       string
	environment  string
	unrestricted bool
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

// errAuthUnavailable marks failures to reach an environment's OIDC issuer, as
// opposed to a token being rejected.
var errAuthUnavailable = errors.New("oidc discovery unavailable")

const (
	oidcFetchTimeout    = 10 * time.Second
	discoveryFailureTTL = 30 * time.Second
)

var oidcHTTPClient = &http.Client{Timeout: oidcFetchTimeout}

// TODO: replace these naive maps with a cache that handles refresh and
// eviction; verifiers are created once per issuer here and never invalidated.
// Signing-key rotation is still picked up, since remote key sets refetch on an
// unknown key ID.
var (
	providerCache sync.Map
	keySetCache   sync.Map
	// discoveryFailures remembers failed discoveries briefly so repeated
	// requests for an unreachable issuer do not each trigger a fetch.
	discoveryFailures sync.Map
	discoveryGroup    singleflight.Group
)

type discoveryFailure struct {
	err   error
	until time.Time
}

func getOIDCVerifier(issuer, discoveryURL, audience string, now time.Time) (*oidc.IDTokenVerifier, error) {
	if v, ok := cachedVerifier(issuer, discoveryURL, audience); ok {
		return v, nil
	}

	cacheKey := issuer + "\x00" + discoveryURL
	if f, ok := discoveryFailures.Load(cacheKey); ok && now.Before(f.(discoveryFailure).until) {
		return nil, f.(discoveryFailure).err
	}

	// One fetch per issuer at a time, detached from any single caller so a
	// disconnecting client does not cancel it for the others.
	_, err, _ := discoveryGroup.Do(cacheKey, func() (any, error) {
		return nil, discover(issuer, discoveryURL)
	})
	if err != nil {
		discoveryFailures.Store(cacheKey, discoveryFailure{err: err, until: now.Add(discoveryFailureTTL)})
		return nil, err
	}
	discoveryFailures.Delete(cacheKey)

	v, ok := cachedVerifier(issuer, discoveryURL, audience)
	if !ok {
		return nil, fmt.Errorf("%w: discovery for %s left no cached verifier", errAuthUnavailable, issuer)
	}
	return v, nil
}

func cachedVerifier(issuer, discoveryURL, audience string) (*oidc.IDTokenVerifier, bool) {
	cfg := &oidc.Config{ClientID: audience}
	if discoveryURL == "" {
		p, ok := providerCache.Load(issuer)
		if !ok {
			return nil, false
		}
		return p.(*oidc.Provider).Verifier(cfg), true
	}
	ks, ok := keySetCache.Load(discoveryURL)
	if !ok {
		return nil, false
	}
	return oidc.NewVerifier(issuer, ks.(oidc.KeySet), cfg), true
}

// discover fetches the issuer's discovery document and signing keys into the
// caches. Without an explicit discovery URL go-oidc appends
// /.well-known/openid-configuration to the issuer; with one, that document is
// fetched verbatim and the token's iss is still validated against the issuer.
func discover(issuer, discoveryURL string) error {
	ctx := oidc.ClientContext(context.Background(), oidcHTTPClient)
	if discoveryURL == "" {
		provider, err := oidc.NewProvider(ctx, issuer)
		if err != nil {
			return fmt.Errorf("%w: discover from issuer: %w", errAuthUnavailable, err)
		}
		providerCache.Store(issuer, provider)
		return nil
	}
	keySet, err := remoteKeySetFromDiscovery(ctx, discoveryURL)
	if err != nil {
		return fmt.Errorf("%w: %w", errAuthUnavailable, err)
	}
	keySetCache.Store(discoveryURL, keySet)
	return nil
}

func remoteKeySetFromDiscovery(ctx context.Context, discoveryURL string) (oidc.KeySet, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, discoveryURL, nil)
	if err != nil {
		return nil, fmt.Errorf("build discovery request: %w", err)
	}
	resp, err := oidcHTTPClient.Do(req) // #nosec G704 -- discoveryURL is the environment's admin-configured oidc_discovery_url, not request-derived
	if err != nil {
		return nil, fmt.Errorf("fetch discovery document: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("discovery document %s: status %d: %s", discoveryURL, resp.StatusCode, body)
	}

	var doc struct {
		JWKSURI string `json:"jwks_uri"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&doc); err != nil {
		return nil, fmt.Errorf("decode discovery document: %w", err)
	}
	if doc.JWKSURI == "" {
		return nil, fmt.Errorf("discovery document %s has no jwks_uri", discoveryURL)
	}

	// ctx carries only the HTTP client, not a request's cancellation: the
	// cached key set lives for the process lifetime.
	return oidc.NewRemoteKeySet(ctx, doc.JWKSURI), nil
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
	return streamIdentity{tenant: tenant.Name, environment: env.Name}, nil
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
