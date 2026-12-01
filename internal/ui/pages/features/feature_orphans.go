package features

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/nais/fasit/internal/audit"
	envpkg "github.com/nais/fasit/internal/environment"
	featurepkg "github.com/nais/fasit/internal/feature"
	"github.com/nais/fasit/internal/featureassignment"
	"github.com/nais/fasit/internal/naisdstatus"
	"github.com/nais/fasit/internal/reconciler"
	"github.com/nais/fasit/internal/ui/components"
	"github.com/nais/fasit/internal/ui/view"
	g "maragu.dev/gomponents"
	h "maragu.dev/gomponents/html"
)

type OrphanedRelease struct {
	TenantName      string
	TenantSlug      string
	EnvironmentID   uuid.UUID
	EnvironmentName string
	Version         string
	Status          string
	LastDeployed    time.Time
}

// findOrphanedReleases returns environments where featureName is currently
// reported as installed without any matching active assignment. Fails closed on
// any lookup error so transient failures can never masquerade as "no active
// assignments".
func findOrphanedReleases(ctx context.Context, featureName string) ([]OrphanedRelease, error) {
	releases, err := naisdstatus.ReleaseStatusesForFeature(ctx, featureName)
	if err != nil {
		return nil, fmt.Errorf("list release statuses for %q: %w", featureName, err)
	}
	if len(releases) == 0 {
		return nil, nil
	}

	assignments, err := featureassignment.ListByFeature(ctx, featureName)
	if err != nil {
		return nil, fmt.Errorf("list active assignments for %q: %w", featureName, err)
	}

	tenantEnvs, err := envpkg.ListTenantEnvironments(ctx, false)
	if err != nil {
		return nil, fmt.Errorf("list tenant environments: %w", err)
	}

	envByID := make(map[uuid.UUID]*envpkg.TenantEnvironment, len(tenantEnvs))
	assignedEnvIDs := make(map[uuid.UUID]bool, len(tenantEnvs))
	for _, te := range tenantEnvs {
		envByID[te.ID] = te
		for _, fa := range assignments {
			if targetMatchesLabels(fa.TargetLabels, te.Labels) {
				assignedEnvIDs[te.ID] = true
				break
			}
		}
	}

	var orphans []OrphanedRelease
	for envID, rel := range releases {
		if assignedEnvIDs[envID] {
			continue
		}
		te, ok := envByID[envID]
		if !ok {
			continue
		}
		orphans = append(orphans, OrphanedRelease{
			TenantName:      te.TenantName,
			TenantSlug:      te.TenantName,
			EnvironmentID:   envID,
			EnvironmentName: te.Name,
			Version:         rel.Version,
			Status:          rel.Status,
			LastDeployed:    rel.LastDeployed,
		})
	}

	sort.Slice(orphans, func(i, j int) bool {
		if orphans[i].TenantName == orphans[j].TenantName {
			return orphans[i].EnvironmentName < orphans[j].EnvironmentName
		}
		return orphans[i].TenantName < orphans[j].TenantName
	})
	return orphans, nil
}

func isProtectedRelease(name string) bool {
	return name == "naisd" || name == "fasitd"
}

func orphanBatchFooter(featureName string, orphans []OrphanedRelease) g.Node {
	if len(orphans) == 0 || isProtectedRelease(featureName) {
		return nil
	}

	confirmMsg := fmt.Sprintf(
		"Uninstall %s from all %d orphaned environment%s? This runs helm uninstall in each environment.",
		featureName, len(orphans), pluralSuffix(len(orphans)),
	)
	inputs := make([]g.Node, 0, len(orphans)+1)
	for _, o := range orphans {
		inputs = append(inputs, h.Input(h.Type("hidden"), h.Name("env_id"), h.Value(o.EnvironmentID.String())))
	}
	inputs = append(inputs, h.Button(
		h.Type("submit"),
		h.Class("btn-small"),
		g.Textf("Uninstall all orphaned (%d)", len(orphans)),
	))

	return h.Div(
		h.Class("section-link-row text-right"),
		h.Form(
			h.Method("post"),
			h.Action("/features/"+featureName+"/orphans/uninstall"),
			g.Attr("onsubmit", "return confirm('"+confirmMsg+"')"),
			g.Group(inputs),
		),
	)
}

func orphanOverviewRow(featureName string, o OrphanedRelease) g.Node {
	kebabID := "orphan-kebab-" + o.TenantSlug + "-" + o.EnvironmentName
	helmHref := "/tenants/" + o.TenantSlug + "/envs/" + o.EnvironmentName + "?tab=helm"

	menuItems := []g.Node{
		h.A(
			h.Href(helmHref), h.Class("kebab-item"),
			g.Raw(components.IconDocument),
			g.Text("Helm releases"),
		),
	}
	if !isProtectedRelease(featureName) {
		confirmMsg := fmt.Sprintf("Uninstall %s from %s/%s? This runs helm uninstall in the environment.", featureName, o.TenantName, o.EnvironmentName)
		menuItems = append(menuItems, h.Form(
			h.Method("post"),
			h.Action("/features/"+featureName+"/envs/"+o.TenantSlug+"/"+o.EnvironmentName+"/uninstall"),
			g.Attr("onsubmit", "return confirm('"+confirmMsg+"')"),
			h.Button(
				h.Type("submit"),
				h.Class("kebab-item kebab-item-danger"),
				g.Raw(components.IconTrash),
				g.Text("Uninstall"),
			),
		))
	}

	return h.Tr(
		h.Td(h.Span(
			h.Class("tenant-cell"),
			components.TenantAvatar(o.TenantName, components.HasTenantLogo(o.TenantName), "20px"),
			h.Span(g.Text(o.TenantName)),
		)),
		h.Td(h.A(h.Href(helmHref), g.Text(o.EnvironmentName))),
		h.Td(h.Title("Installed without a matching active assignment"), components.Status("ORPHANED")),
		view.TimeCell(o.LastDeployed),
		h.Td(h.Span(h.Class("text-muted"), g.Text(o.Version))),
		h.Td(h.Class("action"), components.KebabWrap(kebabID, menuItems)),
	)
}

func deleteFeatureSection(featureName string) g.Node {
	nodes := []g.Node{
		h.P(h.Class("text-muted"), g.Text("No active assignments and no installed releases.")),
	}
	if !isProtectedRelease(featureName) {
		confirmMsg := fmt.Sprintf(
			"Delete feature %s? This removes the feature, all its global and environment configurations (including secrets), and disabled flags.",
			featureName,
		)
		nodes = append(nodes, h.Div(
			h.Class("section-link-row text-right"),
			h.Form(
				h.Method("post"),
				h.Action("/features/"+featureName+"/delete"),
				g.Attr("onsubmit", "return confirm('"+confirmMsg+"')"),
				h.Button(
					h.Type("submit"),
					h.Class("btn-small"),
					g.Text("Delete feature"),
				),
			),
		))
	}
	return g.Group(nodes)
}

// DeleteFeatureHandler removes a feature once it has no active assignments and
// no installed releases.
func DeleteFeatureHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		featureName := chi.URLParam(r, "feature")

		err := featurepkg.Delete(r.Context(), featureName)
		switch {
		case err == nil, errors.Is(err, featurepkg.ErrFeatureNotFound):
			http.Redirect(w, r, "/features", http.StatusSeeOther)
		case errors.Is(err, featurepkg.ErrFeatureProtected),
			errors.Is(err, featurepkg.ErrFeatureHasActiveAssignments),
			errors.Is(err, featurepkg.ErrFeatureHasInstalledReleases):
			http.Error(w, "Cannot delete feature: "+err.Error(), http.StatusBadRequest)
		default:
			http.Error(w, "Failed to delete feature: "+err.Error(), http.StatusInternalServerError)
		}
	}
}

func pluralSuffix(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// UninstallOrphanHandler asks the environment's agent to uninstall a single
// orphaned release from the feature overview page after verifying on the server
// that the release is currently orphaned in that environment.
func UninstallOrphanHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		featureName := chi.URLParam(r, "feature")
		tenantSlug := chi.URLParam(r, "tenant")
		envName := chi.URLParam(r, "env")

		tenant, err := envpkg.GetTenantByName(r.Context(), tenantSlug)
		if err != nil {
			http.Error(w, "Failed to get environment: "+err.Error(), http.StatusInternalServerError)
			return
		}
		env, err := envpkg.GetByName(r.Context(), tenant.ID, envName)
		if err != nil {
			http.Error(w, "Failed to get environment: "+err.Error(), http.StatusInternalServerError)
			return
		}

		orphans, err := findOrphanedReleases(r.Context(), featureName)
		if err != nil {
			http.Error(w, "Failed to verify orphaned release: "+err.Error(), http.StatusInternalServerError)
			return
		}
		isOrphan := false
		for _, o := range orphans {
			if o.EnvironmentID == env.ID {
				isOrphan = true
				break
			}
		}
		if !isOrphan {
			http.Error(w, "Release is not orphaned in this environment", http.StatusConflict)
			return
		}

		rec := reconciler.FromContext(r.Context())
		if rec == nil {
			http.Error(w, "Reconciler unavailable", http.StatusInternalServerError)
			return
		}

		switch diid, err := rec.Uninstall(r.Context(), tenant.Name, env.Name, featureName); {
		case err == nil:
			if err := audit.Create(r.Context(), audit.CreateParams{
				Action:        audit.ActionUninstall,
				ObjectType:    audit.ObjectTypeFeature,
				ObjectID:      featureName,
				Feature:       featureName,
				EnvironmentID: &env.ID,
				Metadata:      map[string]string{"diid": diid.String()},
			}); err != nil {
				http.Error(w, "Failed to record audit entry: "+err.Error(), http.StatusInternalServerError)
				return
			}
		case errors.Is(err, reconciler.ErrUninstallProtected):
			http.Error(w, "Release cannot be uninstalled: "+err.Error(), http.StatusBadRequest)
			return
		default:
			http.Error(w, "Failed to uninstall: "+err.Error(), http.StatusInternalServerError)
			return
		}

		http.Redirect(w, r, "/features/"+featureName, http.StatusSeeOther) // #nosec G710 -- constant-prefixed relative path from validated route value, not attacker-controlled
	}
}

// UninstallAllOrphansHandler sends an uninstall instruction to every
// environment currently running featureName without a matching active
// assignment, rejecting the request if the computed orphan set differs from the
// expected env_id list submitted by the form.
func UninstallAllOrphansHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		featureName := chi.URLParam(r, "feature")

		if err := r.ParseForm(); err != nil {
			http.Error(w, "Failed to parse form", http.StatusBadRequest)
			return
		}
		expectedEnvIDs, err := parseExpectedEnvIDs(r.Form["env_id"])
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		feature, err := featurepkg.FeatureByName(r.Context(), featureName)
		if err != nil {
			handleFeatureLoadError(w, r, err)
			return
		}
		verifiedName := feature.Name

		rec := reconciler.FromContext(r.Context())
		if rec == nil {
			http.Error(w, "Reconciler unavailable", http.StatusInternalServerError)
			return
		}

		orphans, err := findOrphanedReleases(r.Context(), verifiedName)
		if err != nil {
			http.Error(w, "Failed to verify orphaned releases: "+err.Error(), http.StatusInternalServerError)
			return
		}
		if !orphanSetMatches(orphans, expectedEnvIDs) {
			http.Error(w, "Orphaned release list has changed; reload the page and try again", http.StatusConflict)
			return
		}

		var succeeded, failed int
		for _, o := range orphans {
			diid, err := rec.Uninstall(r.Context(), o.TenantName, o.EnvironmentName, verifiedName)
			if errors.Is(err, reconciler.ErrUninstallProtected) {
				http.Error(w, "Release cannot be uninstalled: "+err.Error(), http.StatusBadRequest)
				return
			}
			if err != nil {
				slog.With("feature", verifiedName, "tenant", o.TenantName, "env", o.EnvironmentName, "err", err).Error("failed to send uninstall for orphaned release")
				failed++
				continue
			}
			envID := o.EnvironmentID
			if err := audit.Create(r.Context(), audit.CreateParams{
				Action:        audit.ActionUninstall,
				ObjectType:    audit.ObjectTypeFeature,
				ObjectID:      verifiedName,
				Feature:       verifiedName,
				EnvironmentID: &envID,
				Metadata:      map[string]string{"diid": diid.String()},
			}); err != nil {
				slog.With("feature", verifiedName, "tenant", o.TenantName, "env", o.EnvironmentName, "err", err).Error("failed to record uninstall audit entry")
			}
			succeeded++
		}

		if failed > 0 && succeeded == 0 {
			http.Error(w, "Failed to uninstall orphaned releases", http.StatusInternalServerError)
			return
		}

		http.Redirect(w, r, "/features/"+verifiedName, http.StatusSeeOther) // #nosec G710 -- constant-prefixed relative path from DB-verified feature name
	}
}

func parseExpectedEnvIDs(raw []string) (map[uuid.UUID]bool, error) {
	if len(raw) == 0 {
		return nil, errors.New("expected at least one env_id")
	}
	ids := make(map[uuid.UUID]bool, len(raw))
	for _, s := range raw {
		id, err := uuid.Parse(s)
		if err != nil {
			return nil, fmt.Errorf("invalid env_id %q", s)
		}
		ids[id] = true
	}
	return ids, nil
}

func orphanSetMatches(orphans []OrphanedRelease, expected map[uuid.UUID]bool) bool {
	if len(orphans) != len(expected) {
		return false
	}
	for _, o := range orphans {
		if !expected[o.EnvironmentID] {
			return false
		}
	}
	return true
}
