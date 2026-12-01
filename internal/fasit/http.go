package fasit

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nais/fasit/internal/api"
	"github.com/nais/fasit/internal/apiv1"
	"github.com/nais/fasit/internal/auth"
	"github.com/nais/fasit/internal/contextloader"
	"github.com/nais/fasit/internal/fasitd"
	"go.opentelemetry.io/otel/metric"
)

func newHTTPServer(ctx context.Context, loadContext contextloader.LoaderFunc, pool *pgxpool.Pool, cfg *Config, meter metric.Meter, log *slog.Logger, fasitdStatus fasitd.StatusSource) (*http.Server, error) {
	router, err := api.SetupRouter(ctx, loadContext, pool, cfg.IAPAudience, cfg.InsecureSkipProxy, meter, log, Version, fasitdStatus)
	if err != nil {
		return nil, fmt.Errorf("setting up router: %w", err)
	}

	return &http.Server{
		Addr:              cfg.HTTPBindAddress,
		Handler:           router,
		ReadHeaderTimeout: 2 * time.Second,
		BaseContext: func(net.Listener) context.Context {
			return ctx
		},
	}, nil
}

func newAPIHTTPServer(ctx context.Context, loadContext contextloader.LoaderFunc, pool *pgxpool.Pool, cfg *Config, log *slog.Logger) (*http.Server, error) {
	zitadelConfigured := 0
	if cfg.ZitadelIssuer != "" {
		zitadelConfigured++
	}
	if cfg.ZitadelProjectID != "" {
		zitadelConfigured++
	}
	if cfg.ZitadelOrgID != "" {
		zitadelConfigured++
	}

	if zitadelConfigured > 0 && zitadelConfigured < 3 {
		return nil, fmt.Errorf("ZITADEL_ISSUER, ZITADEL_PROJECT_ID and ZITADEL_ORG_ID must all be set together")
	}

	var authMW func(http.Handler) http.Handler
	if cfg.InsecureSkipProxy && zitadelConfigured == 0 {
		log.Warn("INSECURE_SKIP_PROXY enabled and Zitadel auth not configured; API v1 using insecure local-dev auth")
		authMW = auth.InsecureAPIAuthMW
	} else {
		var verifiers []auth.BearerVerifier

		ghVerifier, err := auth.NewGitHubOIDCVerifier(ctx, "nais")
		if err != nil {
			return nil, fmt.Errorf("setting up github oidc auth: %w", err)
		}
		verifiers = append(verifiers, ghVerifier)

		if zitadelConfigured == 3 {
			zitadelVerifier, err := auth.NewZitadelVerifier(ctx, auth.ZitadelConfig{
				Issuer:    cfg.ZitadelIssuer,
				ProjectID: cfg.ZitadelProjectID,
				OrgID:     cfg.ZitadelOrgID,
			})
			if err != nil {
				return nil, fmt.Errorf("setting up zitadel auth: %w", err)
			}
			verifiers = append(verifiers, zitadelVerifier)
		} else {
			log.Warn("Zitadel auth not configured; API v1 will reject Zitadel tokens until ZITADEL_ISSUER, ZITADEL_PROJECT_ID and ZITADEL_ORG_ID are set")
		}

		authMW, err = auth.NewBearerMiddleware(verifiers, log)
		if err != nil {
			return nil, fmt.Errorf("setting up api bearer auth: %w", err)
		}
	}

	router := apiv1.NewRouter(ctx, loadContext, pool, authMW, log)

	return &http.Server{
		Addr:              cfg.APIHTTPBindAddress,
		Handler:           router,
		ReadHeaderTimeout: 2 * time.Second,
		BaseContext: func(net.Listener) context.Context {
			return ctx
		},
	}, nil
}
