package feature

import "testing"

func TestSecretConfigAuditValueChange(t *testing.T) {
	for _, tc := range []struct {
		name    string
		old     []byte
		new     []byte
		changed string
	}{
		{name: "new value", new: []byte(`"example"`), changed: "true"},
		{name: "changed value", old: []byte(`"before"`), new: []byte(`"after"`), changed: "true"},
		{name: "description only", old: []byte(`"same"`), new: []byte(`"same"`), changed: "false"},
		{name: "deleted value", old: []byte(`"example"`), changed: "true"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			metadata := configChangeMetadata(configAuditInfo{secret: true, oldVal: tc.old, newVal: tc.new})
			if metadata["valueChanged"] != tc.changed {
				t.Errorf("valueChanged = %q, want %q", metadata["valueChanged"], tc.changed)
			}
			if metadata["secret"] != "true" || len(metadata) != 2 {
				t.Errorf("secret audit should contain only secret and valueChanged flags, got %v", metadata)
			}
		})
	}
}
