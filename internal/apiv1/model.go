package apiv1

import (
	"time"

	"github.com/google/uuid"
	"github.com/nais/fasit/internal/database/types"
	"github.com/nais/fasit/internal/environment"
	"github.com/nais/fasit/internal/model"
)

type Tenant struct {
	ID           uuid.UUID     `json:"id"`
	Name         string        `json:"name"`
	Environments []Environment `json:"environments"`
}

type Environment struct {
	ID           uuid.UUID             `json:"id"`
	Tenant       string                `json:"tenant"`
	Name         string                `json:"name"`
	Kind         types.EnvironmentKind `json:"kind"`
	Labels       map[string]string     `json:"labels"`
	Reconcile    bool                  `json:"reconcile"`
	GCPProjectID *string               `json:"gcp_project_id"`
}

type Feature struct {
	Name              string  `json:"name"`
	LatestVersion     *string `json:"latest_version"`
	Description       string  `json:"description"`
	Source            string  `json:"source"`
	ActiveAssignments int32   `json:"active_assignments"`
}

type FeatureVersion struct {
	Version      string     `json:"version"`
	Chart        string     `json:"chart"`
	Description  string     `json:"description"`
	Source       string     `json:"source"`
	LastAssigned *time.Time `json:"last_assigned,omitempty"`
}

type FeatureEnvironmentStatus struct {
	Environment  Environment     `json:"environment"`
	AssignmentID uuid.UUID       `json:"assignment_id"`
	Version      string          `json:"version"`
	Rollout      *RolloutStatus  `json:"rollout"`
	Decision     *DecisionStatus `json:"decision"`
}

type RolloutStatus struct {
	Status    string    `json:"status"`
	UpdatedAt time.Time `json:"updated_at"`
}

type DecisionStatus struct {
	Action    string    `json:"action"`
	Message   string    `json:"message"`
	DecidedAt time.Time `json:"decided_at"`
}

type Assignment struct {
	ID          uuid.UUID         `json:"id"`
	Feature     string            `json:"feature"`
	Version     string            `json:"version"`
	Target      map[string]string `json:"target"`
	Description *string           `json:"description,omitempty"`
	Created     time.Time         `json:"created"`
	ExpiresAt   *time.Time        `json:"expires_at,omitempty"`
}

type AssignmentDetail struct {
	Assignment
	Active bool                              `json:"active"`
	State  model.FeatureReconcileStatusState `json:"state"`
}

type CreateAssignmentRequest struct {
	Chart       string              `json:"chart"`
	Version     string              `json:"version"`
	Description string              `json:"description"`
	Ref         *model.GitHubCommit `json:"ref"`
	Target      environment.Labels  `json:"target"`
	TTL         string              `json:"ttl"`
}

type CreateAssignmentResponse struct {
	ID      uuid.UUID `json:"id"`
	Feature string    `json:"feature"`
}
