package api

import (
	"encoding/json"
	"log/slog"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nais/fasit/internal/api/sqlgen"
)

func NewHttpHandler(pool *pgxpool.Pool, log *slog.Logger) *HttpHandler {
	return &HttpHandler{
		log:     log.With("subsystem", "api-http"),
		querier: sqlgen.New(pool),
	}
}

func (h *HttpHandler) GetTenants(w http.ResponseWriter, req *http.Request) {
	rows, err := h.querier.ListTenantsWithEnvironments(req.Context())
	if err != nil {
		http.Error(w, "unable to list tenants", http.StatusInternalServerError)
		return
	}

	var tenants []Tenant
	tenantIndex := make(map[uuid.UUID]int)
	for _, row := range rows {
		var gcpProjectID *string
		if len(row.GcpProjectID) > 0 {
			var value string
			if err := json.Unmarshal(row.GcpProjectID, &value); err != nil {
				http.Error(w, "unable to decode GCP project ID", http.StatusInternalServerError)
				return
			}
			gcpProjectID = &value
		}

		i, ok := tenantIndex[row.Tenant.ID]
		if !ok {
			i = len(tenants)
			tenantIndex[row.Tenant.ID] = i
			tenants = append(tenants, Tenant{
				ID:   row.Tenant.ID,
				Name: row.Tenant.Name,
			})
		}

		tenants[i].Environments = append(tenants[i].Environments, Environment{
			ID:           row.Environment.ID,
			Name:         row.Environment.Name,
			Kind:         row.Environment.Kind,
			Labels:       row.Environment.Labels,
			GcpProjectID: gcpProjectID,
		})
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(tenants); err != nil {
		h.log.With("err", err).Error("encode GetTenants response")
	}
}
