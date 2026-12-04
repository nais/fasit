package feature

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/nais/fasit/internal/feature/featuresql"
)

func TestSecretConfigUpsertUsesPersistedValue(t *testing.T) {
	for _, scope := range []string{"global", "environment"} {
		for _, tc := range []struct {
			name      string
			input     json.RawMessage
			persisted []byte
			changed   string
		}{
			{name: "description only with compact array", input: json.RawMessage(`["a","b"]`), persisted: []byte(`["a", "b"]`), changed: "false"},
			{name: "changed array", input: json.RawMessage(`["a","c"]`), persisted: []byte(`["a", "c"]`), changed: "true"},
		} {
			t.Run(scope+"/"+tc.name, func(t *testing.T) {
				ctx, q, audits := newTestCtx(t)
				envID := uuid.New()
				description := "new description"
				input := NewConfiguration{
					Feature: "app", Key: "items", Value: tc.input, Secret: true, Description: &description,
				}
				existingValue := []byte(`["a", "b"]`)
				if scope == "global" {
					q.configGlobalGetByKeyFunc = func(context.Context, featuresql.GetGlobalConfigByKeyParams) (featuresql.ConfigurationsGlobal, error) {
						return featuresql.ConfigurationsGlobal{Feature: "app", Key: "items", Value: existingValue, Secret: true}, nil
					}
					q.configGlobalUpsertFunc = func(_ context.Context, arg featuresql.UpsertGlobalConfigParams) (featuresql.ConfigurationsGlobal, error) {
						return featuresql.ConfigurationsGlobal{Feature: arg.Feature, Key: arg.Key, Value: tc.persisted, Secret: true}, nil
					}
					if _, err := CreateGlobalConfig(ctx, input); err != nil {
						t.Fatal(err)
					}
				} else {
					input.EnvironmentID = &envID
					q.configEnvGetByKeyFunc = func(context.Context, featuresql.GetEnvConfigByKeyParams) (featuresql.ConfigurationsEnvironment, error) {
						return featuresql.ConfigurationsEnvironment{EnvironmentID: envID, Feature: "app", Key: "items", Value: existingValue, Secret: true}, nil
					}
					q.configEnvUpsertFunc = func(_ context.Context, arg featuresql.UpsertEnvConfigParams) (featuresql.ConfigurationsEnvironment, error) {
						return featuresql.ConfigurationsEnvironment{EnvironmentID: arg.EnvironmentID, Feature: arg.Feature, Key: arg.Key, Value: tc.persisted, Secret: true}, nil
					}
					if _, err := CreateEnvConfig(ctx, input); err != nil {
						t.Fatal(err)
					}
				}
				if len(audits.Creates) != 1 {
					t.Fatalf("got %d audit entries, want 1", len(audits.Creates))
				}
				var metadata map[string]string
				if err := json.Unmarshal(audits.Creates[0].Metadata, &metadata); err != nil {
					t.Fatal(err)
				}
				if metadata["valueChanged"] != tc.changed {
					t.Errorf("valueChanged = %q, want %q", metadata["valueChanged"], tc.changed)
				}
				if metadata["secret"] != "true" || len(metadata) != 2 {
					t.Errorf("unexpected secret audit metadata: %v", metadata)
				}
			})
		}
	}
}
