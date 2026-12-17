package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/nais/fasit/internal/auth"
	"github.com/nais/fasit/internal/contextloader"
	"github.com/nais/fasit/internal/database"
	"github.com/nais/fasit/internal/environment"
	"github.com/nais/fasit/internal/feature"
	"github.com/nais/fasit/internal/featureassignment"
	"github.com/nais/fasit/internal/featureassignment/featureassignmenttest"
	"github.com/nais/fasit/internal/ioconvenience"
)

type (
	tenant          = string
	environmentName = string
	envSpec         struct {
		kind   environment.EnvironmentKind
		labels environment.Labels
	}
)

var envs = map[tenant]map[environmentName]envSpec{
	"acme": {
		"management": {
			kind: environment.EnvironmentKindManagement,
			labels: environment.Labels{
				"tier": "core",
			},
		},
		"dev": {
			kind: environment.EnvironmentKindTenant,
			labels: environment.Labels{
				"tier":   "dev",
				"region": "eu",
			},
		},
		"prod": {
			kind: environment.EnvironmentKindTenant,
			labels: environment.Labels{
				"tier":   "prod",
				"region": "eu",
			},
		},
	},
	"globex": {
		"management": {
			kind: environment.EnvironmentKindManagement,
			labels: environment.Labels{
				"tier": "core",
			},
		},
		"dev": {
			kind: environment.EnvironmentKindTenant,
			labels: environment.Labels{
				"tier":   "dev",
				"region": "eu",
			},
		},
		"prod": {
			kind: environment.EnvironmentKindTenant,
			labels: environment.Labels{
				"tier":   "prod",
				"region": "eu",
			},
		},
	},
}

func main() {
	log := slog.Default()
	now := time.Now().UTC().Format("2006-01-02-150405")
	seq := 0
	newVersion := func() string {
		seq++
		b := make([]byte, 3)
		_, _ = rand.Read(b)
		return fmt.Sprintf("%s-%x%d", now, b, seq)
	}

	ctx := context.Background()
	dbConn, cancel, err := database.NewConnPool(ctx, "postgres://postgres:postgres@localhost:5432/fasit?sslmode=disable", log)
	if err != nil {
		panic(err)
	}
	defer ioconvenience.CloseWithLog(cancel, log)

	loadContext, err := contextloader.NewLoaderFunc(dbConn, slog.Default())
	if err != nil {
		panic(err)
	}
	ctx = loadContext(ctx)
	ctx = auth.SetEmail(ctx, "setup_local_env")

	for tenantName, environments := range envs {
		_, err := environment.CreateTenant(ctx, &environment.TenantCreate{Name: tenantName})
		if err != nil && !strings.Contains(err.Error(), "duplicate key value violates unique constraint") {
			log.With("err", err).Error("fatal")
			os.Exit(1)
		}

		t, err := environment.GetTenantByName(ctx, tenantName)
		if err != nil {
			log.With("err", err).Error("fatal")
			os.Exit(1)
		}

		for env, spec := range environments {
			lbls := environment.Labels{}
			for k, v := range spec.labels {
				lbls[k] = v
			}
			lbls["kind"] = strings.ToLower(spec.kind.String())

			e, err := environment.Create(ctx, &environment.EnvironmentCreate{
				Name:     env,
				TenantID: t.ID,
				Kind:     spec.kind,
				Labels:   lbls,
			})
			if err != nil {
				if strings.Contains(err.Error(), "duplicate key value violates unique constraint") {
					continue
				}
				log.With("err", err).Error("fatal")
				os.Exit(1)
			}

			envValues := map[string]string{
				"project_id": fmt.Sprintf("%s-%s", tenantName, env),
				"region":     "eu-north-1",
			}
			for k, v := range envValues {
				if err := environment.SetEnvironmentValue(ctx, e.ID, k, json.RawMessage(fmt.Sprintf("%q", v)), false); err != nil {
					log.With("err", err).Error("fatal")
					os.Exit(1)
				}
			}

			// Secret env values consumed by computed templates below so the
			// env-config view exercises secret-taint masking.
			secretEnvValues := map[string]string{
				"db_password": "s3cr3t-" + tenantName + "-" + env,
				"alert_token": "tok-" + tenantName + "-" + env,
			}
			for k, v := range secretEnvValues {
				if err := environment.SetEnvironmentValue(ctx, e.ID, k, json.RawMessage(fmt.Sprintf("%q", v)), true); err != nil {
					log.With("err", err).Error("fatal")
					os.Exit(1)
				}
			}
		}
	}

	envID := func(tenantName, envName string) uuid.UUID {
		t, err := environment.GetTenantByName(ctx, tenantName)
		if err != nil {
			log.With("err", err).Error("fatal")
			os.Exit(1)
		}
		env, err := environment.GetByName(ctx, t.ID, envName)
		if err != nil {
			log.With("err", err, "tenant", tenantName, "env", envName).Error("fatal")
			os.Exit(1)
		}
		return env.ID
	}

	seeder := featureassignmenttest.NewSeeder()
	featureassignment.ChartDownloader = seeder.ChartDownloader()

	tenantOnly := []environment.EnvironmentKind{"tenant"}
	allKinds := []environment.EnvironmentKind{"tenant", "management", "onprem"}

	str := &feature.Config{Type: feature.ConfigTypeString}
	intCfg := &feature.Config{Type: feature.ConfigTypeInt}
	boolCfg := &feature.Config{Type: feature.ConfigTypeBool}
	secret := &feature.Config{Type: feature.ConfigTypeString, Secret: true}
	strArr := &feature.Config{Type: feature.ConfigTypeStringArray}

	// Small, generic catalog where every active feature has valid dependencies
	// and complete required config so local reconciliation succeeds out of the box.
	featureValues := map[string]feature.Values{
		"ingress-controller": {
			"replicas":      {DisplayName: "Replicas", Description: "Number of controller replicas", Required: true, Config: intCfg},
			"logLevel":      {DisplayName: "Log Level", Config: str},
			"tlsKey":        {DisplayName: "TLS Key", Description: "Default TLS signing key", Required: true, Config: secret},
			"extraHeaders":  {DisplayName: "Extra Headers", Description: "Additional response headers", Config: strArr},
			"clusterDomain": {DisplayName: "Cluster Domain", Description: "Derived from tenant and environment", Computed: &feature.Computed{Template: `"{{ .Env.name }}.{{ .Tenant.Name }}.example.com"`}},
			"adminDsn":      {DisplayName: "Admin DSN", Description: "Derived from secret env db_password", Computed: &feature.Computed{Template: `"postgres://ingress:{{ .Env.db_password }}@db.{{ .Env.name }}.local/ingress"`}},
		},
		"policy-engine": {
			"replicaCount":     {DisplayName: "Replica Count", Required: true, Config: intCfg},
			"webhookTimeout":   {DisplayName: "Webhook Timeout", Description: "Timeout in seconds", Config: intCfg},
			"signingKey":       {DisplayName: "Webhook Signing Key", Required: true, Config: secret},
			"webhookUrl":       {DisplayName: "Webhook URL", Computed: &feature.Computed{Template: `"https://policy.{{ .Env.name }}.{{ .Tenant.Name }}.example.com/hook"`}},
			"signedWebhookUrl": {DisplayName: "Signed Webhook URL", Description: "Derived from secret config signingKey", Computed: &feature.Computed{Template: `"https://policy.{{ .Env.name }}.{{ .Tenant.Name }}.example.com/hook?sig={{ .Configs.signingKey }}"`}},
		},
		"app-gateway": {
			"port":          {DisplayName: "Port", Required: true, Config: intCfg},
			"debugMode":     {DisplayName: "Debug Mode", Config: boolCfg},
			"sessionSecret": {DisplayName: "Session Secret", Required: true, Config: secret},
			"baseUrl":       {DisplayName: "Base URL", Computed: &feature.Computed{Template: `"https://gw.{{ .Env.name }}.{{ .Tenant.Name }}.example.com"`}},
			"alertWebhook":  {DisplayName: "Alert Webhook", Description: "Derived from secret env alert_token", Computed: &feature.Computed{Template: `"https://alerts.example.com/hooks/{{ .Env.alert_token }}"`}},
		},
		"metrics-collector": {
			"scrapeInterval": {DisplayName: "Scrape Interval", Description: "Seconds between scrapes", Required: true, Config: intCfg},
			"retentionDays":  {DisplayName: "Retention Days", Config: intCfg},
			"writeToken":     {DisplayName: "Write Token", Required: true, Config: secret},
			"remoteWriteUrl": {DisplayName: "Remote Write URL", Computed: &feature.Computed{Template: `"https://metrics.example.com/api/v1/push/{{ .Env.project_id }}"`}},
		},
		"legacy-notifier": {
			"webhookUrl": {DisplayName: "Webhook URL", Required: true, Config: str},
			"apiToken":   {DisplayName: "API Token", Config: secret},
		},
	}

	featureDefaults := map[string]map[string]any{
		"ingress-controller": {
			"replicas":     2,
			"logLevel":     "info",
			"extraHeaders": []string{"X-Frame-Options=DENY", "X-Content-Type-Options=nosniff"},
		},
		"policy-engine": {
			"replicaCount":   2,
			"webhookTimeout": 10,
		},
		"app-gateway": {
			"port":      8080,
			"debugMode": false,
		},
		"metrics-collector": {
			"scrapeInterval": 30,
			"retentionDays":  14,
		},
		"legacy-notifier": {
			"webhookUrl": "https://notify.example.com/legacy",
		},
	}

	// Required secret configs seeded globally so every active feature passes
	// config validation during reconciliation.
	seedGlobalKeys := map[string]string{
		"ingress-controller": "tlsKey",
		"policy-engine":      "signingKey",
		"app-gateway":        "sessionSecret",
		"metrics-collector":  "writeToken",
		"legacy-notifier":    "apiToken",
	}

	featureDescriptions := map[string]string{
		"ingress-controller": "Cluster ingress routing and TLS termination",
		"policy-engine":      "Admission policy validation for workloads",
		"app-gateway":        "Application API gateway and session proxy",
		"metrics-collector":  "Prometheus metrics scraping and remote write",
		"legacy-notifier":    "Deprecated notification relay (decommissioned)",
	}

	featureDependencies := map[string][]string{
		"app-gateway": {"ingress-controller"},
	}

	addAssignment := func(name, version string, target environment.Labels, kinds []environment.EnvironmentKind) *featureassignmenttest.Seeder {
		return seeder.AddAssignmentWithValues(name, version, target, kinds, featureValues[name], featureDefaults[name], featureDescriptions[name], featureDependencies[name]...)
	}

	// Seed older versions first so version history and superseding are visible.
	addAssignment("ingress-controller", newVersion(), environment.Labels{"kind": "tenant"}, tenantOnly)
	addAssignment("policy-engine", newVersion(), environment.Labels{}, allKinds)

	// Current active assignments.
	addAssignment("ingress-controller", newVersion(), environment.Labels{"kind": "tenant"}, tenantOnly)
	addAssignment("ingress-controller", newVersion(), environment.Labels{"kind": "tenant", "tenant": "acme", "name": "dev"}, tenantOnly)
	addAssignment("policy-engine", newVersion(), environment.Labels{}, allKinds)
	addAssignment("app-gateway", newVersion(), environment.Labels{"kind": "tenant"}, tenantOnly)
	metricsVersion := newVersion()
	addAssignment("metrics-collector", metricsVersion, environment.Labels{"kind": "tenant", "tier": "prod"}, tenantOnly)

	// Temporary assignment on the same version: demonstrates TTL expiry without
	// introducing a newer chart version.
	addAssignment("metrics-collector", metricsVersion, environment.Labels{"kind": "tenant", "tier": "dev"}, tenantOnly).
		WithTTL(24 * time.Hour)

	// Decommissioned feature: seeded then deactivated below so it remains in
	// the features table with 0 active assignments and orphaned releases.
	addAssignment("legacy-notifier", newVersion(), environment.Labels{"kind": "tenant"}, tenantOnly)

	ctx = auth.SetEmail(ctx, "ci-bot@acme/platform/123456789")
	if _, err := seeder.Seed(ctx); err != nil {
		log.With("err", err).Error("fatal")
		os.Exit(1)
	}

	ctx = auth.SetEmail(ctx, "setup_local_env")

	// Deactivate legacy-notifier assignments so it shows up as unassigned with
	// orphaned releases (seeded via FASIT_FAKE_NAISD_ORPHAN_RELEASES).
	if legacyAssignments, err := featureassignment.ListByFeature(ctx, "legacy-notifier"); err == nil {
		for _, fa := range legacyAssignments {
			if _, err := featureassignment.Deactivate(ctx, fa.ID); err != nil {
				log.With("err", err, "id", fa.ID).Error("deactivate legacy-notifier assignment")
			}
		}
	}

	for featureName, defaults := range featureDefaults {
		for key, val := range defaults {
			b, err := json.Marshal(val)
			if err != nil {
				log.With("err", err, "feature", featureName, "key", key).Error("marshal default")
				continue
			}
			if _, err := feature.CreateGlobalConfig(ctx, feature.NewConfiguration{
				Feature: featureName,
				Key:     key,
				Value:   json.RawMessage(b),
			}); err != nil && !strings.Contains(err.Error(), "duplicate key value violates unique constraint") {
				log.With("err", err, "feature", featureName, "key", key).Error("seed global default")
			}
		}
	}

	for featureName, key := range seedGlobalKeys {
		b, err := json.Marshal("local-dev-" + featureName)
		if err != nil {
			log.With("err", err, "feature", featureName, "key", key).Error("marshal global value")
			continue
		}
		if _, err := feature.CreateGlobalConfig(ctx, feature.NewConfiguration{
			Feature: featureName,
			Key:     key,
			Value:   json.RawMessage(b),
		}); err != nil && !strings.Contains(err.Error(), "duplicate key value violates unique constraint") {
			log.With("err", err, "feature", featureName, "key", key).Error("seed global value")
		}
	}

	// Disable one feature in one environment so DISABLED status is represented.
	if err := feature.DisableFeature(ctx, envID("globex", "dev"), "app-gateway", "disabled during local gateway testing"); err != nil {
		log.With("err", err).Error("disable app-gateway in globex/dev")
	}

	// Environment-level config overrides + one stale key for the Config UI.
	overrides := []struct {
		tenant, env, feature, key string
		value                     string
	}{
		{"acme", "dev", "ingress-controller", "replicas", `4`},
		{"acme", "dev", "ingress-controller", "logLevel", `"debug"`},
		{"acme", "dev", "ingress-controller", "legacyProxyTimeout", `"30s"`},
		{"globex", "prod", "app-gateway", "port", `9090`},
	}
	for _, o := range overrides {
		id := envID(o.tenant, o.env)
		if _, err := feature.CreateEnvConfig(ctx, feature.NewConfiguration{
			EnvironmentID: &id,
			Feature:       o.feature,
			Key:           o.key,
			Value:         json.RawMessage(o.value),
		}); err != nil && !strings.Contains(err.Error(), "duplicate key value violates unique constraint") {
			log.With("err", err, "feature", o.feature, "key", o.key, "tenant", o.tenant, "env", o.env).Error("seed override")
		}
	}

	// Seed a couple of representative audit entries from fictional operators.
	ctx = auth.SetEmail(ctx, "alice@example.com")
	if confs, err := feature.GetGlobalConfig(ctx, "ingress-controller"); err == nil {
		for _, c := range confs {
			if c.Key == "logLevel" {
				_, _ = feature.UpdateConfig(ctx, c.ID, feature.UpdateConfiguration{
					Value: json.RawMessage(`"warn"`),
				})
				break
			}
		}
	}

	ctx = auth.SetEmail(ctx, "bob@example.com")
	_ = environment.SetLabels(ctx, envID("acme", "dev"), environment.Labels{
		"kind":   "tenant",
		"tier":   "dev",
		"region": "eu",
	})
	_ = environment.DeleteEnvironmentValue(ctx, envID("acme", "prod"), "region")
}
