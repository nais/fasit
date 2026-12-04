package apiv1

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nais/fasit/internal/apiv1/sqlgen"
	"github.com/nais/fasit/internal/auth"
	"github.com/nais/fasit/internal/contextloader"
)

func NewRouter(programContext context.Context, loadContext contextloader.LoaderFunc, pool *pgxpool.Pool, authMW func(http.Handler) http.Handler, log *slog.Logger) http.Handler {
	h := NewHandler(programContext, sqlgen.New(pool), log)
	return newRouter(h, loadContext, authMW, log)
}

func newRouter(h *Handler, loadContext contextloader.LoaderFunc, authMW func(http.Handler) http.Handler, log *slog.Logger) http.Handler {
	r := chi.NewMux()
	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		h.writeError(w, http.StatusNotFound, "not found")
	})
	r.MethodNotAllowed(func(w http.ResponseWriter, r *http.Request) {
		h.writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	})

	r.Route("/api/v1", func(r chi.Router) {
		r.Use(contextMiddleware(loadContext))
		r.Use(authMW)
		r.Use(requestLogger(log))

		r.Group(func(r chi.Router) {
			r.Use(auth.RequirePrincipals(log, auth.PrincipalZitadel, auth.PrincipalWorkload))
			r.Get("/tenants", h.ListTenants)
		})

		r.Group(func(r chi.Router) {
			r.Use(auth.RequirePrincipals(log, auth.PrincipalZitadel))
			r.Get("/environments", h.ListEnvironments)
			r.Get("/features", h.ListFeatures)
			r.Get("/features/{feature}", h.GetFeature)
			r.Get("/features/{feature}/versions", h.ListFeatureVersions)
			r.Get("/features/{feature}/assignments", h.ListFeatureAssignments)
			r.Get("/features/{feature}/environments", h.ListFeatureEnvironments)
			r.Get("/assignments", h.ListAssignments)
		})

		r.Group(func(r chi.Router) {
			r.Use(auth.RequirePrincipals(log, auth.PrincipalZitadel, auth.PrincipalGitHub))
			r.Get("/assignments/{id}", h.GetAssignment)
		})

		r.Group(func(r chi.Router) {
			r.Use(auth.RequirePrincipals(log, auth.PrincipalGitHub))
			r.Post("/assignments", h.CreateAssignment)
		})
	})

	return r
}

func contextMiddleware(fn contextloader.LoaderFunc) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r = r.WithContext(fn(r.Context()))
			next.ServeHTTP(w, r)
		})
	}
}

func requestLogger(log *slog.Logger) func(http.Handler) http.Handler {
	reqLog := log.With("subsystem", "apiv1")
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
			next.ServeHTTP(ww, r)
			reqLog.With(
				"method", r.Method,
				"path", r.URL.Path,
				"status", ww.Status(),
				"duration_ms", time.Since(start).Milliseconds(),
				"actor", auth.GetEmail(r.Context()),
			).Info("api request")
		})
	}
}
