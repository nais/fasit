//go:build integration_test

package featureassignment_test

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/nais/fasit/internal/contextloader"
	"github.com/nais/fasit/internal/environment"
	"github.com/nais/fasit/internal/featureassignment"
)

func TestExpireElapsed(t *testing.T) {
	ctx := context.Background()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	container, dsn, err := startPostgresql(ctx, t)
	if err != nil {
		t.Fatalf("start postgres: %v", err)
	}

	setupCtx := func(t *testing.T) (context.Context, *TestMgr) {
		t.Helper()
		mgr := setupTestMgr(ctx, t, container, dsn, logger)
		featureassignment.ChartDownloader = mgr.seeder.ChartDownloader()

		loadContext, err := contextloader.NewLoaderFunc(mgr.db.pool, logger)
		if err != nil {
			t.Fatalf("create loader: %v", err)
		}
		return loadContext(ctx), mgr
	}

	setExpiry := func(t *testing.T, mgr *TestMgr, id uuid.UUID, expiresAt *time.Time) {
		t.Helper()
		if _, err := mgr.db.pool.Exec(ctx, "UPDATE feature_assignments SET expires_at = $1 WHERE id = $2", expiresAt, id); err != nil {
			t.Fatalf("set expires_at: %v", err)
		}
	}

	t.Run("expired assignment is deactivated", func(t *testing.T) {
		ctx, mgr := setupCtx(t)

		id, err := mgr.seeder.CreateAssignment(ctx, "myapp", "1.0.0", environment.Labels{"kind": "tenant", "name": "dev"})
		if err != nil {
			t.Fatalf("create assignment: %v", err)
		}
		past := time.Now().Add(-time.Minute)
		setExpiry(t, mgr, id, &past)

		expired, err := featureassignment.ExpireElapsed(ctx, logger)
		if err != nil {
			t.Fatalf("expire elapsed: %v", err)
		}
		if expired != 1 {
			t.Errorf("expected 1 expired assignment, got %d", expired)
		}

		dep, err := featureassignment.Get(ctx, id)
		if err != nil {
			t.Fatalf("get assignment: %v", err)
		}
		if dep.Active {
			t.Error("expired assignment should be inactive")
		}
	})

	t.Run("future expiry is left alone", func(t *testing.T) {
		ctx, mgr := setupCtx(t)

		id, err := mgr.seeder.CreateAssignment(ctx, "myapp", "1.0.0", environment.Labels{"kind": "tenant", "name": "dev"})
		if err != nil {
			t.Fatalf("create assignment: %v", err)
		}
		future := time.Now().Add(time.Hour)
		setExpiry(t, mgr, id, &future)

		expired, err := featureassignment.ExpireElapsed(ctx, logger)
		if err != nil {
			t.Fatalf("expire elapsed: %v", err)
		}
		if expired != 0 {
			t.Errorf("expected 0 expired assignments, got %d", expired)
		}

		dep, err := featureassignment.Get(ctx, id)
		if err != nil {
			t.Fatalf("get assignment: %v", err)
		}
		if !dep.Active {
			t.Error("assignment with future expiry should still be active")
		}
	})

	t.Run("assignment without expiry is left alone", func(t *testing.T) {
		ctx, mgr := setupCtx(t)

		id, err := mgr.seeder.CreateAssignment(ctx, "myapp", "1.0.0", environment.Labels{"kind": "tenant", "name": "dev"})
		if err != nil {
			t.Fatalf("create assignment: %v", err)
		}
		setExpiry(t, mgr, id, nil)

		expired, err := featureassignment.ExpireElapsed(ctx, logger)
		if err != nil {
			t.Fatalf("expire elapsed: %v", err)
		}
		if expired != 0 {
			t.Errorf("expected 0 expired assignments, got %d", expired)
		}

		dep, err := featureassignment.Get(ctx, id)
		if err != nil {
			t.Fatalf("get assignment: %v", err)
		}
		if !dep.Active {
			t.Error("assignment without expiry should still be active")
		}
	})
}
