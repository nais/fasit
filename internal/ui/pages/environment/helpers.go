package environment

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strings"

	"github.com/google/uuid"
	"github.com/nais/fasit/internal/audit"
	"github.com/nais/fasit/internal/auth"
	envpkg "github.com/nais/fasit/internal/environment"
	featurepkg "github.com/nais/fasit/internal/feature"
	"github.com/nais/fasit/internal/feature/featureutil"
	"github.com/nais/fasit/internal/featureassignment"
	"github.com/nais/fasit/internal/naisdstatus"
	"github.com/nais/fasit/internal/reconciler"
	"github.com/nais/fasit/internal/ui/breadcrumb"
	"github.com/nais/fasit/internal/ui/components"
	"github.com/nais/fasit/internal/ui/featureenvs"
	"github.com/nais/fasit/internal/ui/uidata"
	"github.com/nais/fasit/internal/ui/view"
)

type FeatureConfigItem = components.ConfigItem

type FeaturePage struct {
	Breadcrumbs         []breadcrumb.Crumb
	Tenant              *envpkg.Tenant
	TenantSlug          string
	Environment         *Environment
	Feature             *FeatureDetail
	FeatureEnvs         []featureenvs.Environment
	Assignments         []EnvAssignmentItem
	FeatureLog          *FeatureLog
	Status              string
	StatusMessage       string
	ActiveTab           string
	AuditEntries        []*audit.Entry
	WinningAssignment   *featureassignment.FeatureAssignment
	Release             *featurepkg.Release
	RecentDeployHistory []*featurepkg.DeployInstruction
	DeployLogs          map[uuid.UUID][]LogLine
	ExpandedLogID       string
	DecisionHistory     []*reconciler.DecisionLogEntry
}

type FeatureDetail struct {
	*featurepkg.Feature
	Enabled       bool
	DisableReason string
	ConfigItems   []FeatureConfigItem
}

type EnvAssignmentItem struct {
	ID           string
	Version      string
	Status       string
	TargetLabels map[string]string
	Created      string
}

type FeatureLog struct {
	CurrentLog []LogLine
}

type LogLine struct {
	Timestamp string
	Message   string
}

func tenantCrumb(name string, allTenants []view.TenantNav) breadcrumb.Crumb {
	c := breadcrumb.TenantWithSwitcher(name, allTenants)
	c.Icon = components.TenantAvatar(name, components.HasTenantLogo(name), "18px")
	return c
}

func toTenantNavs(tenants []*uidata.Tenant) []view.TenantNav {
	ret := make([]view.TenantNav, 0, len(tenants))
	for _, tenant := range tenants {
		ret = append(ret, view.TenantNav{Name: tenant.Name})
	}
	return ret
}

func toEnvironmentNavs(environments []*envpkg.Environment) []view.EnvironmentNav {
	ret := make([]view.EnvironmentNav, 0, len(environments))
	for _, env := range environments {
		ret = append(ret, view.EnvironmentNav{Name: env.Name})
	}
	return ret
}

// preserveTab keeps the environment switcher on the current tab
func preserveTab(alternatives []breadcrumb.Crumb, tab string) {
	if tab == environmentTabFeatures {
		return
	}

	for i := range alternatives {
		alternatives[i].URL += "?tab=" + tab
	}
}

func getEnvironmentMetadata(env *envpkg.Environment) []MetadataItem {
	metadata := []MetadataItem{}
	addMetadata(&metadata, "ID", env.ID.String())
	addMetadata(&metadata, "Name", env.Name)
	if env.Description != nil {
		addMetadata(&metadata, "Description", *env.Description)
	}
	addMetadata(&metadata, "Kind", env.Kind.String())
	addMetadata(&metadata, "Created", view.FormatTime(env.Created))
	addMetadata(&metadata, "Last Modified", view.FormatTime(env.LastModified))
	addMetadataBool(&metadata, "Reconcile", env.Reconcile)

	return metadata
}

func addMetadata(items *[]MetadataItem, key, value string) {
	if value != "" {
		*items = append(*items, MetadataItem{Key: key, Value: value})
	}
}

func addMetadataBool(items *[]MetadataItem, key string, value bool) {
	*items = append(*items, MetadataItem{Key: key, Value: fmt.Sprintf("%t", value)})
}

func isEmptyConfigValue(value string) bool {
	if value == "" {
		return true
	}
	var v any
	if err := json.Unmarshal([]byte(value), &v); err != nil {
		return false
	}
	switch typed := v.(type) {
	case nil:
		return true
	case string:
		return typed == ""
	case []any:
		return len(typed) == 0
	case map[string]any:
		return len(typed) == 0
	default:
		return false
	}
}

func gcpProjectIDFromValues(values []*envpkg.EnvironmentValue) string {
	for _, v := range values {
		if v.Key == "project_id" && !v.Secret {
			return components.RawValueForDisplay(v.Value)
		}
	}
	return ""
}

// gcpProjectHref builds the GCP console link for a project, pinning it to the
// logged-in user via the authuser query param so the link opens in the right
// Google session.
func gcpProjectHref(projectID, userEmail string) string {
	href := "https://console.cloud.google.com/welcome?project=" + projectID
	if userEmail != "" && userEmail != auth.LocalDevEmail && strings.Contains(userEmail, "@") {
		href += "&authuser=" + url.QueryEscape(userEmail)
	}
	return href
}

func featureBreadcrumbs(tenant *envpkg.Tenant, env *envpkg.Environment, featureName string) []breadcrumb.Crumb {
	envCrumb := breadcrumb.FeatureEnvironment(featureName, tenant.Name, env.Name)
	envCrumb.Icon = components.TenantAvatar(tenant.Name, components.HasTenantLogo(tenant.Name), "18px")
	return []breadcrumb.Crumb{
		breadcrumb.Features(),
		breadcrumb.Feature(featureName),
		envCrumb,
	}
}

func loadFeaturePageData(ctx context.Context, tenantSlug, envName, featureName, activeTab string) (*FeaturePage, error) {
	tenant, err := envpkg.GetTenantByName(ctx, tenantSlug)
	if err != nil {
		return nil, err
	}

	env, err := envpkg.GetByName(ctx, tenant.ID, envName)
	if err != nil {
		return nil, err
	}

	feat, err := featureassignment.FeatureForEnvironment(ctx, env.ID, featureName)
	if err != nil {
		return nil, err
	}

	_, disabled, err := featurepkg.GetFeatureDisabledAt(ctx, env.ID, featureName)
	if err != nil {
		return nil, err
	}

	var disableReason string
	if disabled {
		disableReason = audit.LatestDisableReason(ctx, featureName, env.ID)
	}

	breadcrumbs := featureBreadcrumbs(tenant, env, featureName)

	page := &FeaturePage{
		Breadcrumbs: breadcrumbs,
		Tenant:      tenant,
		TenantSlug:  tenantSlug,
		Environment: &Environment{Environment: env, Metadata: getEnvironmentMetadata(env)},
		Feature:     &FeatureDetail{Feature: feat, Enabled: !disabled, DisableReason: disableReason},
		FeatureEnvs: featureenvs.LoadEnvironments(ctx, feat),
		ActiveTab:   activeTab,
	}

	if !env.Reconcile {
		page.Status = "DISABLED"
	} else if disabled {
		page.Status = "DISABLED"
	} else if status, msg, err := reconciler.FeatureStatusForEnvironment(ctx, env.ID, featureName); err == nil && status != "" {
		page.Status = status
		page.StatusMessage = msg
	}

	merged := activeTab != "assignments"

	if merged {
		page.Feature.ConfigItems, err = loadFeatureConfigItems(ctx, feat, env.ID, env.Kind)
		if err != nil {
			return nil, err
		}
	}

	page.FeatureLog = loadFeatureLog(ctx, env.ID, feat)

	if merged {
		if dep, err := featureassignment.WinningAssignment(ctx, env.ID, featureName); err == nil {
			page.WinningAssignment = dep
		}
		page.RecentDeployHistory, _ = featurepkg.ListRecentDeployInstructions(ctx, env.ID, featureName, 50)
		page.DeployLogs = loadDeployLogs(ctx, page.RecentDeployHistory)
		page.Release, _ = naisdstatus.GetReleaseStatus(ctx, env.ID, featureName)
		page.DecisionHistory, _ = reconciler.ListDecisionLog(ctx, env.ID, featureName)
	} else {
		page.Assignments = loadEnvironmentAssignments(ctx, featureName, env.ID)
	}

	entries, err := audit.ListForFeatureInEnvironment(ctx, featureName, env.ID, 3)
	if err != nil {
		return nil, fmt.Errorf("load audit entries: %w", err)
	}
	page.AuditEntries = entries

	return page, nil
}

func loadFeatureConfigItems(ctx context.Context, feat *featurepkg.Feature, envID uuid.UUID, envKind envpkg.EnvironmentKind) ([]FeatureConfigItem, error) {
	configs, err := featurepkg.GetEnvConfig(ctx, feat, envID)
	if err != nil {
		return nil, err
	}

	for key, val := range feat.Values {
		if val.Config == nil && val.Computed == nil {
			continue
		}
		ignored := featurepkg.ContainsKind(val.IgnoreKind, envKind)
		found := false
		// Stored rows for ignored keys are matched even for computed-only values,
		// so they surface as inert instead of masquerading as orphaned.
		if val.Config != nil || ignored {
			for _, cfg := range configs {
				if cfg.Key == key {
					cfg.Value = &val
					if ignored {
						cfg.NotApplicable = string(envKind)
					}
					found = true
					break
				}
			}
		}
		if !found && !ignored {
			value := val
			configs = append(configs, &featurepkg.Configuration{
				ID:      uuid.NewSHA1(uuid.Nil, []byte(feat.Name+"|"+key)),
				Key:     key,
				Value:   &value,
				Content: feat.ValuesYAML[key],
				Source:  featurepkg.ConfigSourceHelm,
			})
		}
	}

	sort.Slice(configs, func(i, j int) bool {
		return configs[i].Key < configs[j].Key
	})

	hasComputed := false
	for _, cfg := range configs {
		if cfg.Value != nil && cfg.Value.Computed != nil {
			hasComputed = true
			break
		}
	}

	var rendered map[string]any
	if hasComputed {
		var rerr error
		rendered, rerr = featurepkg.HelmValues(ctx, feat, envID)
		if rerr != nil {
			rendered = nil
		}
	}

	globalConfigs, err := featurepkg.GetGlobalConfig(ctx, feat.Name)
	if err != nil {
		return nil, err
	}
	globalByKey := make(map[string][]byte, len(globalConfigs))
	for _, gc := range globalConfigs {
		globalByKey[gc.Key] = gc.Content
	}

	items := make([]FeatureConfigItem, 0, len(configs))
	for _, cfg := range configs {
		item := FeatureConfigItem{
			ID:            cfg.ID.String(),
			Key:           cfg.Key,
			Source:        string(cfg.Source),
			Value:         components.RawValueForDisplay(cfg.Content),
			HasValue:      rawHasValue(cfg.Content),
			IsOrphaned:    cfg.Value == nil,
			NotApplicable: cfg.NotApplicable,
			MappedCount:   countTemplateRefs(feat.Values, cfg.Key),
		}
		if cfg.Value != nil {
			item.DisplayName = cfg.Value.DisplayName
			item.Description = cfg.Value.Description
			item.Required = cfg.Value.Required
			if cfg.Value.Config != nil {
				item.Type = strings.ToUpper(cfg.Value.Config.Type.String())
				item.IsSecret = cfg.Value.Config.Secret
				item.IsConfigurable = true
			}
			if cfg.Value.Computed != nil {
				item.IsComputed = true
				item.Template = cfg.Value.Computed.Template
			}
		}
		if cfg.Source == featurepkg.ConfigSourceEnv {
			if gv, ok := globalByKey[cfg.Key]; ok {
				item.FallbackValue = components.RawValueForDisplay(gv)
			} else if raw, ok := feat.ValuesYAML[cfg.Key]; ok {
				item.FallbackValue = components.RawValueForDisplay(raw)
			}
		}
		items = append(items, item)
	}

	if rendered != nil {
		for i, item := range items {
			if !item.IsComputed || items[i].IsSecret {
				continue
			}
			if item.IsConfigurable && item.Source == string(featurepkg.ConfigSourceEnv) {
				continue
			}
			if v, found, hasVal := lookupHelmValue(rendered, item.Key); found {
				items[i].Value = v
				items[i].HasValue = hasVal
			}
		}
	}

	return items, nil
}

func countTemplateRefs(values featurepkg.Values, key string) int {
	needle := ".Configs." + key
	count := 0
	for k, v := range values {
		if k == key || v.Computed == nil || v.Computed.Template == "" {
			continue
		}
		if strings.Contains(v.Computed.Template, needle) {
			count++
		}
	}
	return count
}

// rawHasValue reports whether raw represents an explicitly set value. An absent
// value (empty raw) or a JSON null is not set; a JSON empty string "" is.
func rawHasValue(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return true
	}
	return v != nil
}

func lookupHelmValue(m map[string]any, key string) (string, bool, bool) {
	keys, err := featureutil.SmartDotSplit(key)
	if err != nil || len(keys) == 0 {
		return "", false, false
	}
	var cur any = m
	for _, k := range keys {
		mm, ok := cur.(map[string]any)
		if !ok {
			return "", false, false
		}
		cur, ok = mm[k]
		if !ok {
			return "", false, false
		}
	}
	switch v := cur.(type) {
	case string:
		return v, true, true
	case nil:
		return "", true, false
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return "", false, false
		}
		return string(b), true, true
	}
}

func loadEnvironmentAssignments(ctx context.Context, featureName string, envID uuid.UUID) []EnvAssignmentItem {
	envLabels, err := envpkg.GetLabels(ctx, envID)
	if err != nil {
		return nil
	}

	assignments, err := featureassignment.ListByFeature(ctx, featureName)
	if err != nil {
		return nil
	}

	statusesByFA, err := reconciler.AllReconcileStatuses(ctx)
	if err != nil {
		return nil
	}

	type candidate struct {
		id      string
		version string
		target  map[string]string
		created string
		status  string
	}

	var candidates []candidate
	maxLabels := 0

	for _, dep := range assignments {
		target := dep.TargetLabels
		if !labelsMatch(envLabels, target) {
			continue
		}

		fallbackState := "UNKNOWN"
		for _, s := range statusesByFA[dep.ID] {
			if s.EnvironmentID == envID {
				fallbackState = reconciler.NormalizeStatus(string(s.State))
				break
			}
		}
		status := fallbackState

		candidates = append(candidates, candidate{
			id:      dep.ID.String(),
			version: dep.Feature.Version,
			target:  target,
			created: view.FormatTime(dep.Created),
			status:  status,
		})
		if len(target) > maxLabels {
			maxLabels = len(target)
		}
	}

	items := make([]EnvAssignmentItem, 0, len(candidates))
	for _, c := range candidates {
		if len(c.target) == maxLabels {
			items = append(items, EnvAssignmentItem{
				ID:           c.id,
				Version:      c.version,
				Status:       c.status,
				TargetLabels: c.target,
				Created:      c.created,
			})
		}
	}

	sort.Slice(items, func(i, j int) bool {
		return items[i].Created > items[j].Created
	})
	return items
}

func labelsMatch(envLabels, target map[string]string) bool {
	for k, v := range target {
		if envLabels[k] != v {
			return false
		}
	}
	return true
}

func loadFeatureLog(ctx context.Context, envID uuid.UUID, feat *featurepkg.Feature) *FeatureLog {
	di, err := featurepkg.GetLatestDeployInstruction(ctx, envID, feat.Name)
	if err != nil {
		return nil
	}
	lines, err := uidata.GetLogLines(ctx, di.ID)
	if err != nil {
		return nil
	}
	ret := &FeatureLog{}
	for _, line := range lines {
		ret.CurrentLog = append(ret.CurrentLog, LogLine{Timestamp: view.FormatTime(line.Timestamp), Message: line.Message})
	}
	return ret
}

// loadDeployLogs fetches the Helm log lines for each deploy instruction so the
// deploy-history popover can expand them per entry. Deploys without logs are
// omitted from the map.
func loadDeployLogs(ctx context.Context, history []*featurepkg.DeployInstruction) map[uuid.UUID][]LogLine {
	if len(history) == 0 {
		return map[uuid.UUID][]LogLine{}
	}
	ids := make([]uuid.UUID, len(history))
	for i, di := range history {
		ids[i] = di.ID
	}
	byID, err := uidata.GetLogLinesForDeployInstructions(ctx, ids)
	if err != nil {
		return map[uuid.UUID][]LogLine{}
	}
	logs := make(map[uuid.UUID][]LogLine, len(byID))
	for id, lines := range byID {
		converted := make([]LogLine, len(lines))
		for i, line := range lines {
			converted[i] = LogLine{Timestamp: view.FormatTime(line.Timestamp), Message: line.Message}
		}
		logs[id] = converted
	}
	return logs
}
