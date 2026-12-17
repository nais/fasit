package featureassignment

import (
	"context"
	"fmt"
	"log/slog"
	"time"
)

// RunExpiry deactivates assignments whose TTL has elapsed, then repeats every
// interval until ctx is cancelled. Deactivation goes through Deactivate, the
// same code path as manually removing an assignment. onExpire runs once per
// pass that expired at least one assignment.
func RunExpiry(ctx context.Context, log *slog.Logger, interval time.Duration, onExpire func()) {
	for {
		expired, err := ExpireElapsed(ctx, log)
		if err != nil {
			log.With("err", err).Error("expire assignments")
		} else if expired > 0 && onExpire != nil {
			onExpire()
		}

		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
	}
}

// ExpireElapsed deactivates every assignment whose expires_at is in the past,
// returning the number of assignments expired.
func ExpireElapsed(ctx context.Context, log *slog.Logger) (int, error) {
	ids, err := querier(ctx).ListExpiredFeatureAssignments(ctx)
	if err != nil {
		return 0, fmt.Errorf("list expired assignments: %w", err)
	}

	expired := 0
	for _, id := range ids {
		featureName, err := Deactivate(ctx, id)
		if err != nil {
			log.With("err", err, "assignment_id", id.String()).Error("deactivate expired assignment")
			continue
		}
		log.With("assignment_id", id.String(), "feature", featureName).Info("assignment expired")
		expired++
	}
	return expired, nil
}
