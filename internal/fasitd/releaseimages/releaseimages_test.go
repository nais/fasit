package releaseimages

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"helm.sh/helm/v3/pkg/release"
)

var digestC = "sha256:" + strings.Repeat("c", 64)

const manifest = `---
# Source: feature/templates/service.yaml
apiVersion: v1
kind: Service
metadata:
  name: web
spec:
  selector:
    app: web
---
# Source: feature/templates/deployment.yaml
apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
spec:
  selector:
    matchLabels:
      app: web
  template:
    metadata:
      labels:
        app: web
    spec:
      initContainers:
        - name: migrate
          image: registry.example/migrate@sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc
      containers:
        - name: web
          image: registry.example/web:1.2.3
---
# Source: feature/templates/cronjob.yaml
apiVersion: batch/v1
kind: CronJob
metadata:
  name: cleanup
  namespace: jobs
spec:
  schedule: "0 * * * *"
  jobTemplate:
    spec:
      template:
        spec:
          containers:
            - name: cleanup
              image: registry.example/cleanup:2
`

var wantWorkloads = []Workload{
	{
		Kind: "CronJob", Namespace: "jobs", Name: "cleanup",
		Containers: []Container{{Name: "cleanup", Reference: "registry.example/cleanup:2"}},
	},
	{
		Kind: "Deployment", Namespace: "nais-system", Name: "web",
		Containers: []Container{
			{Name: "migrate", Init: true, Reference: "registry.example/migrate@" + digestC, Digest: digestC},
			{Name: "web", Reference: "registry.example/web:1.2.3"},
		},
	},
}

func TestParseManifest(t *testing.T) {
	got, err := ParseManifest(manifest, "nais-system")
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(wantWorkloads, got); diff != "" {
		t.Errorf("ParseManifest() mismatch (-want +got):\n%s", diff)
	}
}

func TestParseManifestSkipsOtherKindsWithWorkloadLikeFields(t *testing.T) {
	const crd = `apiVersion: example.com/v1
kind: Pipeline
metadata:
  name: build
spec:
  template: "not a pod template"
  containers: 3
`
	got, err := ParseManifest(crd+"---\n"+manifest, "nais-system")
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(wantWorkloads, got); diff != "" {
		t.Errorf("ParseManifest() mismatch (-want +got):\n%s", diff)
	}
}

func TestParseManifestSkipsCustomResourcesWithBuiltInKindNames(t *testing.T) {
	const crd = `apiVersion: example.com/v1
kind: Job
metadata:
  name: build
spec:
  template: "not a pod template"
`
	got, err := ParseManifest(crd+"---\n"+manifest, "nais-system")
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(wantWorkloads, got); diff != "" {
		t.Errorf("ParseManifest() mismatch (-want +got):\n%s", diff)
	}
}

func TestParseManifestPodsAndReplicaControllers(t *testing.T) {
	const docs = `apiVersion: v1
kind: Pod
metadata:
  name: once
spec:
  containers:
    - name: once
      image: registry.example/once:1
---
apiVersion: apps/v1
kind: ReplicaSet
metadata:
  name: rs
spec:
  selector:
    matchLabels:
      app: rs
  template:
    spec:
      containers:
        - name: rs
          image: registry.example/rs:1
---
apiVersion: v1
kind: ReplicationController
metadata:
  name: rc
spec:
  template:
    spec:
      containers:
        - name: rc
          image: registry.example/rc:1
---
apiVersion: v1
kind: ReplicationController
metadata:
  name: no-template
`
	got, err := ParseManifest(docs, "ns")
	if err != nil {
		t.Fatal(err)
	}
	want := []Workload{
		{Kind: "Pod", Namespace: "ns", Name: "once", Containers: []Container{{Name: "once", Reference: "registry.example/once:1"}}},
		{Kind: "ReplicaSet", Namespace: "ns", Name: "rs", Containers: []Container{{Name: "rs", Reference: "registry.example/rs:1"}}},
		{Kind: "ReplicationController", Namespace: "ns", Name: "rc", Containers: []Container{{Name: "rc", Reference: "registry.example/rc:1"}}},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("ParseManifest() mismatch (-want +got):\n%s", diff)
	}
}

func TestParseManifestRejectsInvalidYAML(t *testing.T) {
	if _, err := ParseManifest("kind: Deployment\nspec: [", "ns"); err == nil {
		t.Fatal("expected error")
	}
}

func TestCollect(t *testing.T) {
	got, err := Collect([]*release.Release{
		{Name: "feature", Namespace: "nais-system", Manifest: manifest},
		{Name: "empty", Namespace: "nais-system"},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]Workload{"feature": wantWorkloads, "empty": nil}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("Collect() mismatch (-want +got):\n%s", diff)
	}
}

func TestCollectFailsOnAnyBadRelease(t *testing.T) {
	_, err := Collect([]*release.Release{
		{Name: "feature", Namespace: "nais-system", Manifest: manifest},
		{Name: "broken", Namespace: "nais-system", Manifest: "kind: Deployment\nspec: ["},
	})
	if err == nil || !strings.Contains(err.Error(), "broken") {
		t.Fatalf("err = %v, want error naming the broken release", err)
	}
}

func TestReferenceDigest(t *testing.T) {
	digestA := "sha256:" + strings.Repeat("a", 64)
	tests := map[string]string{
		"registry.example/web@" + digestA:   digestA,
		"registry.example/web:1@" + digestA: digestA,
		"registry.example/web:1":            "",
		digestA:                             "",
		"registry.example/web@sha256:short": "",
	}
	for in, want := range tests {
		if got := referenceDigest(in); got != want {
			t.Errorf("referenceDigest(%q) = %q, want %q", in, got, want)
		}
	}
}
