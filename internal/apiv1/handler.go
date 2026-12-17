package apiv1

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/nais/fasit/internal/apiv1/sqlgen"
	"github.com/nais/fasit/internal/auth"
	"github.com/nais/fasit/internal/database/types"
	"github.com/nais/fasit/internal/environment"
	"github.com/nais/fasit/internal/featureassignment"
	"github.com/nais/fasit/internal/model"
	"github.com/nais/fasit/internal/reconciler"
)

const (
	maxCreateAssignmentBodyBytes = 1 << 20
	createAssignmentTimeout      = 2 * time.Minute
)

type Handler struct {
	querier        sqlgen.Querier
	programContext context.Context
	log            *slog.Logger
}

func NewHandler(programContext context.Context, querier sqlgen.Querier, log *slog.Logger) *Handler {
	return &Handler{
		querier:        querier,
		programContext: programContext,
		log:            log.With("subsystem", "apiv1"),
	}
}

func (h *Handler) ListTenants(w http.ResponseWriter, r *http.Request) {
	rows, err := h.querier.ListTenantsWithEnvironments(r.Context())
	if err != nil {
		h.log.With("err", err).Error("list tenants")
		h.writeError(w, http.StatusInternalServerError, "unable to list tenants")
		return
	}

	tenants := make([]Tenant, 0)
	tenantIndex := make(map[uuid.UUID]int)
	for _, row := range rows {
		env, err := environmentFromRow(sqlgen.ListEnvironmentsRow{
			ID:           row.ID,
			TenantName:   row.TenantName,
			Name:         row.Name,
			Kind:         row.Kind,
			Labels:       row.Labels,
			Reconcile:    row.Reconcile,
			GcpProjectID: row.GcpProjectID,
		})
		if err != nil {
			h.log.With("err", err, "environment_id", row.ID).Error("decode environment")
			h.writeError(w, http.StatusInternalServerError, "unable to decode environment")
			return
		}

		i, ok := tenantIndex[row.TenantID]
		if !ok {
			i = len(tenants)
			tenantIndex[row.TenantID] = i
			tenants = append(tenants, Tenant{
				ID:           row.TenantID,
				Name:         row.TenantName,
				Environments: make([]Environment, 0),
			})
		}
		tenants[i].Environments = append(tenants[i].Environments, env)
	}

	h.writeJSON(w, http.StatusOK, tenants)
}

func (h *Handler) ListEnvironments(w http.ResponseWriter, r *http.Request) {
	selector, err := parseLabelQuery(r)
	if err != nil {
		h.writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	rows, err := h.querier.ListEnvironments(r.Context())
	if err != nil {
		h.log.With("err", err).Error("list environments")
		h.writeError(w, http.StatusInternalServerError, "unable to list environments")
		return
	}

	envs := make([]Environment, 0, len(rows))
	for _, row := range rows {
		if !labelsContain(row.Labels, selector) {
			continue
		}
		env, err := environmentFromRow(row)
		if err != nil {
			h.log.With("err", err, "environment_id", row.ID).Error("decode environment")
			h.writeError(w, http.StatusInternalServerError, "unable to decode environment")
			return
		}
		envs = append(envs, env)
	}

	h.writeJSON(w, http.StatusOK, envs)
}

func (h *Handler) ListFeatures(w http.ResponseWriter, r *http.Request) {
	rows, err := h.querier.ListFeatures(r.Context())
	if err != nil {
		h.log.With("err", err).Error("list features")
		h.writeError(w, http.StatusInternalServerError, "unable to list features")
		return
	}

	features := make([]Feature, 0, len(rows))
	for _, row := range rows {
		features = append(features, Feature{
			Name:              row.Name,
			LatestVersion:     row.LatestVersion,
			Description:       row.Description,
			Source:            row.Source,
			ActiveAssignments: row.ActiveAssignments,
		})
	}

	h.writeJSON(w, http.StatusOK, features)
}

func (h *Handler) GetFeature(w http.ResponseWriter, r *http.Request) {
	featureName := chi.URLParam(r, "feature")

	row, err := h.querier.GetFeature(r.Context(), featureName)
	if errors.Is(err, pgx.ErrNoRows) {
		h.writeError(w, http.StatusNotFound, "feature not found")
		return
	} else if err != nil {
		h.log.With("err", err, "feature", featureName).Error("get feature")
		h.writeError(w, http.StatusInternalServerError, "unable to get feature")
		return
	}

	h.writeJSON(w, http.StatusOK, Feature{
		Name:              row.Name,
		LatestVersion:     row.LatestVersion,
		Description:       row.Description,
		Source:            row.Source,
		ActiveAssignments: row.ActiveAssignments,
	})
}

func (h *Handler) ListFeatureVersions(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	featureName := chi.URLParam(r, "feature")

	if _, err := h.querier.GetFeature(ctx, featureName); errors.Is(err, pgx.ErrNoRows) {
		h.writeError(w, http.StatusNotFound, "feature not found")
		return
	} else if err != nil {
		h.log.With("err", err, "feature", featureName).Error("get feature")
		h.writeError(w, http.StatusInternalServerError, "unable to get feature")
		return
	}

	versionRows, err := h.querier.ListFeatureVersions(ctx, featureName)
	if err != nil {
		h.log.With("err", err, "feature", featureName).Error("list feature versions")
		h.writeError(w, http.StatusInternalServerError, "unable to list feature versions")
		return
	}

	versions := make([]FeatureVersion, 0, len(versionRows))
	for _, v := range versionRows {
		fv := FeatureVersion{
			Version:     v.Version,
			Chart:       v.Chart,
			Description: v.Description,
			Source:      v.Source,
		}
		if v.LastAssigned.Year() > 1 {
			ts := v.LastAssigned
			fv.LastAssigned = &ts
		}
		versions = append(versions, fv)
	}

	h.writeJSON(w, http.StatusOK, versions)
}

func (h *Handler) ListFeatureAssignments(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	featureName := chi.URLParam(r, "feature")

	if _, err := h.querier.GetFeature(ctx, featureName); errors.Is(err, pgx.ErrNoRows) {
		h.writeError(w, http.StatusNotFound, "feature not found")
		return
	} else if err != nil {
		h.log.With("err", err, "feature", featureName).Error("get feature")
		h.writeError(w, http.StatusInternalServerError, "unable to get feature")
		return
	}

	rows, err := h.querier.ListActiveAssignments(ctx, &featureName)
	if err != nil {
		h.log.With("err", err, "feature", featureName).Error("list feature assignments")
		h.writeError(w, http.StatusInternalServerError, "unable to list feature assignments")
		return
	}

	h.writeJSON(w, http.StatusOK, assignmentsFromRows(rows))
}

func (h *Handler) ListFeatureEnvironments(w http.ResponseWriter, r *http.Request) {
	selector, err := parseLabelQuery(r)
	if err != nil {
		h.writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	ctx := r.Context()
	featureName := chi.URLParam(r, "feature")

	if _, err := h.querier.GetFeature(ctx, featureName); errors.Is(err, pgx.ErrNoRows) {
		h.writeError(w, http.StatusNotFound, "feature not found")
		return
	} else if err != nil {
		h.log.With("err", err, "feature", featureName).Error("get feature")
		h.writeError(w, http.StatusInternalServerError, "unable to get feature")
		return
	}

	assignments, err := h.querier.ListActiveAssignments(ctx, &featureName)
	if err != nil {
		h.log.With("err", err, "feature", featureName).Error("list active assignments")
		h.writeError(w, http.StatusInternalServerError, "unable to list feature assignments")
		return
	}
	if len(assignments) == 0 {
		h.writeJSON(w, http.StatusOK, []FeatureEnvironmentStatus{})
		return
	}

	envRows, err := h.querier.ListEnvironments(ctx)
	if err != nil {
		h.log.With("err", err).Error("list environments")
		h.writeError(w, http.StatusInternalServerError, "unable to list environments")
		return
	}

	type matchedEnv struct {
		env    Environment
		winner sqlgen.ListActiveAssignmentsRow
	}
	var matched []matchedEnv
	winnerIDSet := make(map[uuid.UUID]struct{})

	for _, envRow := range envRows {
		if !labelsContain(envRow.Labels, selector) {
			continue
		}
		winner, ok := winningAssignment(envRow.Labels, assignments)
		if !ok {
			continue
		}
		env, err := environmentFromRow(envRow)
		if err != nil {
			h.log.With("err", err, "environment_id", envRow.ID).Error("decode environment")
			h.writeError(w, http.StatusInternalServerError, "unable to decode environment")
			return
		}
		matched = append(matched, matchedEnv{env: env, winner: winner})
		winnerIDSet[winner.ID] = struct{}{}
	}

	if len(matched) == 0 {
		h.writeJSON(w, http.StatusOK, []FeatureEnvironmentStatus{})
		return
	}

	assignmentIDs := make([]uuid.UUID, 0, len(winnerIDSet))
	for id := range winnerIDSet {
		assignmentIDs = append(assignmentIDs, id)
	}

	deployRows, err := h.querier.ListDeployStatusesForAssignments(ctx, assignmentIDs)
	if err != nil {
		h.log.With("err", err, "feature", featureName).Error("list deploy statuses")
		h.writeError(w, http.StatusInternalServerError, "unable to list rollout statuses")
		return
	}

	decisionRows, err := h.querier.ListDecisionStatusesForAssignments(ctx, assignmentIDs)
	if err != nil {
		h.log.With("err", err, "feature", featureName).Error("list decision statuses")
		h.writeError(w, http.StatusInternalServerError, "unable to list decision statuses")
		return
	}

	type pairKey struct {
		assignmentID uuid.UUID
		envID        uuid.UUID
	}
	deploys := make(map[pairKey]RolloutStatus, len(deployRows))
	for _, d := range deployRows {
		deploys[pairKey{assignmentID: d.FeatureAssignmentID, envID: d.EnvironmentID}] = RolloutStatus{
			Status:    d.Status,
			UpdatedAt: d.Created,
		}
	}
	decisions := make(map[pairKey]DecisionStatus, len(decisionRows))
	for _, d := range decisionRows {
		decisions[pairKey{assignmentID: d.FeatureAssignmentID, envID: d.EnvironmentID}] = DecisionStatus{
			Action:    d.Action,
			Message:   sanitizeDecisionMessage(d.Action, d.Message),
			DecidedAt: d.Created,
		}
	}

	out := make([]FeatureEnvironmentStatus, 0, len(matched))
	for _, m := range matched {
		key := pairKey{assignmentID: m.winner.ID, envID: m.env.ID}
		entry := FeatureEnvironmentStatus{
			Environment:  m.env,
			AssignmentID: m.winner.ID,
			Version:      m.winner.Version,
		}
		if r, ok := deploys[key]; ok {
			entry.Rollout = &r
		}
		if d, ok := decisions[key]; ok {
			entry.Decision = &d
		}
		out = append(out, entry)
	}

	h.writeJSON(w, http.StatusOK, out)
}

func (h *Handler) ListAssignments(w http.ResponseWriter, r *http.Request) {
	var featureFilter *string
	if f := r.URL.Query().Get("feature"); f != "" {
		featureFilter = &f
	}

	rows, err := h.querier.ListActiveAssignments(r.Context(), featureFilter)
	if err != nil {
		h.log.With("err", err).Error("list assignments")
		h.writeError(w, http.StatusInternalServerError, "unable to list assignments")
		return
	}

	h.writeJSON(w, http.StatusOK, assignmentsFromRows(rows))
}

func assignmentsFromRows(rows []sqlgen.ListActiveAssignmentsRow) []Assignment {
	assignments := make([]Assignment, 0, len(rows))
	for _, row := range rows {
		target := map[string]string(row.Target)
		if target == nil {
			target = map[string]string{}
		}
		assignments = append(assignments, Assignment{
			ID:          row.ID,
			Feature:     row.FeatureName,
			Version:     row.Version,
			Target:      target,
			Description: row.Description,
			Created:     row.Created,
			ExpiresAt:   timestamptzPtr(row.ExpiresAt),
		})
	}
	return assignments
}

func (h *Handler) GetAssignment(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	assignmentID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		h.writeError(w, http.StatusBadRequest, "invalid assignment id")
		return
	}

	row, err := h.querier.GetAssignment(ctx, assignmentID)
	if errors.Is(err, pgx.ErrNoRows) {
		h.writeError(w, http.StatusNotFound, "assignment not found")
		return
	} else if err != nil {
		h.log.With("err", err, "assignment_id", assignmentID).Error("get assignment")
		h.writeError(w, http.StatusInternalServerError, "unable to get assignment")
		return
	}

	state := model.FeatureReconcileStatusStateUnknown
	statuses, err := reconciler.ReconcileStatuses(ctx, assignmentID)
	if err != nil {
		// Degrade to UNKNOWN rather than 500: clients are expected to keep polling.
		h.log.With("err", err, "assignment_id", assignmentID).Warn("list reconcile statuses; returning UNKNOWN")
	} else {
		states := make(model.FeatureReconcileStatusStates, len(statuses))
		for i, s := range statuses {
			states[i] = model.FeatureReconcileStatusState(s.State)
		}
		state, _ = states.Aggregate()
	}

	target := map[string]string(row.Target)
	if target == nil {
		target = map[string]string{}
	}

	h.writeJSON(w, http.StatusOK, AssignmentDetail{
		Assignment: Assignment{
			ID:          row.ID,
			Feature:     row.FeatureName,
			Version:     row.Version,
			Target:      target,
			Description: row.Description,
			Created:     row.Created,
			ExpiresAt:   timestamptzPtr(row.ExpiresAt),
		},
		Active: row.Active,
		State:  state,
	})
}

func (h *Handler) CreateAssignment(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxCreateAssignmentBodyBytes)

	var body CreateAssignmentRequest
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		h.log.With("err", err).Warn("decode create assignment request")
		h.writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		h.writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}

	if body.Chart == "" || body.Version == "" {
		h.writeError(w, http.StatusBadRequest, "chart and version are required")
		return
	}
	if ref := body.Ref; ref != nil {
		if ref.Owner == "" || ref.Repo == "" || ref.Ref == "" {
			h.writeError(w, http.StatusBadRequest, "invalid ref: owner, repo and ref are required")
			return
		}
	}

	expiresAt, err := parseTTL(body.TTL)
	if err != nil {
		h.writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	// Use a bounded derivative of programContext rather than r.Context() so
	// chart download and assignment creation are not aborted if the caller disconnects.
	ctx, cancel := context.WithTimeout(h.programContext, createAssignmentTimeout)
	defer cancel()
	ctx = auth.SetEmail(ctx, auth.GetEmail(r.Context()))

	target := body.Target
	if target == nil {
		target = environment.Labels{}
	}

	assignmentID, featureName, err := featureassignment.Create(ctx, featureassignment.CreateFeatureAssignment{
		Chart:       body.Chart,
		Version:     body.Version,
		Description: &body.Description,
		Commit:      body.Ref,
		Target:      target,
		ExpiresAt:   expiresAt,
	})
	if err != nil {
		h.log.With("err", err).Error("create assignment")
		if errors.Is(err, context.DeadlineExceeded) {
			h.writeError(w, http.StatusGatewayTimeout, "assignment creation timed out")
			return
		}
		h.writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	h.writeJSON(w, http.StatusCreated, CreateAssignmentResponse{
		ID:      assignmentID,
		Feature: featureName,
	})

	reconciler.TriggerReconcile()
}

// timestamptzPtr converts a nullable database timestamp to a *time.Time.
func timestamptzPtr(ts pgtype.Timestamptz) *time.Time {
	if !ts.Valid {
		return nil
	}
	return &ts.Time
}

// parseTTL converts an optional Go duration string (e.g. "24h") into an
// absolute expiry time. An empty string means the assignment never expires.
func parseTTL(ttl string) (*time.Time, error) {
	if ttl == "" {
		return nil, nil
	}
	d, err := time.ParseDuration(ttl)
	if err != nil || d <= 0 {
		return nil, fmt.Errorf("invalid ttl %q: must be a positive Go duration (e.g. \"24h\")", ttl)
	}
	t := time.Now().Add(d)
	return &t, nil
}

func (h *Handler) writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		h.log.With("err", err).Error("encode response")
	}
}

func (h *Handler) writeError(w http.ResponseWriter, status int, msg string) {
	h.writeJSON(w, status, map[string]string{"error": msg})
}

func environmentFromRow(row sqlgen.ListEnvironmentsRow) (Environment, error) {
	var gcpProjectID *string
	if len(row.GcpProjectID) > 0 {
		if err := json.Unmarshal(row.GcpProjectID, &gcpProjectID); err != nil {
			return Environment{}, err
		}
	}

	labels := map[string]string(row.Labels)
	if labels == nil {
		labels = map[string]string{}
	}

	return Environment{
		ID:           row.ID,
		Tenant:       row.TenantName,
		Name:         row.Name,
		Kind:         row.Kind,
		Labels:       labels,
		Reconcile:    row.Reconcile,
		GCPProjectID: gcpProjectID,
	}, nil
}

// sanitizeDecisionMessage strips raw template render diagnostics that may
// embed secret values from chart config or environment values.
func sanitizeDecisionMessage(action, message string) string {
	if action == string(reconciler.ActionFailRender) {
		return "template render failed"
	}
	return message
}

func winningAssignment(envLabels types.EnvironmentLabels, assignments []sqlgen.ListActiveAssignmentsRow) (sqlgen.ListActiveAssignmentsRow, bool) {
	var winner sqlgen.ListActiveAssignmentsRow
	found := false
	for _, a := range assignments {
		if !labelsContain(envLabels, a.Target) {
			continue
		}
		if !found || featureassignment.IsMoreSpecific(a.Target, winner.Target, a.Created, winner.Created) {
			winner = a
			found = true
		}
	}
	return winner, found
}

func parseLabelQuery(r *http.Request) (map[string]string, error) {
	raw := r.URL.Query()["label"]
	if len(raw) == 0 {
		return nil, nil
	}
	selector := make(map[string]string, len(raw))
	for _, entry := range raw {
		k, v, ok := strings.Cut(entry, "=")
		if !ok || k == "" {
			return nil, fmt.Errorf("invalid label filter %q: expected key=value", entry)
		}
		selector[k] = v
	}
	return selector, nil
}

func labelsContain(envLabels, target map[string]string) bool {
	for k, v := range target {
		val, ok := envLabels[k]
		if !ok || val != v {
			return false
		}
	}
	return true
}
