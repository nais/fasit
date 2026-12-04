package api

import (
	"log/slog"

	"github.com/google/uuid"
	"github.com/nais/fasit/internal/api/sqlgen"
	"github.com/nais/fasit/internal/database/types"
)

type HttpHandler struct {
	log     *slog.Logger
	querier sqlgen.Querier
}

type Tenant struct {
	ID           uuid.UUID     `json:"id"`
	Name         string        `json:"name"`
	Environments []Environment `json:"environments"`
}

type Environment struct {
	ID           uuid.UUID               `json:"id"`
	Name         string                  `json:"name"`
	Kind         types.EnvironmentKind   `json:"kind"`
	Labels       types.EnvironmentLabels `json:"labels"`
	GcpProjectID *string                 `json:"gcp_project_id"`
}
