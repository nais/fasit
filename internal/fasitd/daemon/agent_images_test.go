package daemon

import (
	"context"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/nais/fasit/internal/fasitd/protogen"
	"google.golang.org/protobuf/testing/protocmp"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/release"
)

type staticLister struct{ releases []*release.Release }

func (l staticLister) List() ([]*release.Release, error) { return l.releases, nil }

func helmRelease(name, manifest string) *release.Release {
	return &release.Release{
		Name:      name,
		Namespace: "nais-system",
		Version:   3,
		Manifest:  manifest,
		Chart:     &chart.Chart{Metadata: &chart.Metadata{Version: "1.0.0"}},
		Info:      &release.Info{Status: release.StatusDeployed},
	}
}

const webManifest = `apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
spec:
  template:
    spec:
      containers:
        - name: web
          image: registry.example/web:1.2.3
`

// firstInventory runs the agent until its first release report and returns it.
func firstInventory(t *testing.T, opts AgentOptions) *protogen.ReleaseInventory {
	t.Helper()
	opts.ReleaseInterval = time.Hour
	opts.DryRun = true
	stream := newFakeStream(0)
	agent := newTestAgent(stream, opts)
	go func() {
		time.Sleep(20 * time.Millisecond)
		close(stream.recvCh)
	}()
	_ = agent.Run(context.Background())

	stream.mu.Lock()
	defer stream.mu.Unlock()
	for _, m := range stream.sent {
		if inv := m.GetReleases(); inv != nil {
			return inv
		}
	}
	t.Fatal("no release inventory sent")
	return nil
}

func TestAgentReportsReleaseImages(t *testing.T) {
	inv := firstInventory(t, AgentOptions{
		ReleaseLister: staticLister{[]*release.Release{helmRelease("web", webManifest)}},
	})
	if !inv.GetImagesReported() {
		t.Fatal("images_reported = false, want true")
	}
	want := []*protogen.ReleaseWorkload{{
		Kind: "Deployment", Namespace: "nais-system", Name: "web",
		Containers: []*protogen.ContainerImage{{Container: "web", Reference: "registry.example/web:1.2.3"}},
	}}
	if diff := cmp.Diff(want, inv.GetReleases()[0].GetWorkloads(), protocmp.Transform()); diff != "" {
		t.Errorf("workloads mismatch (-want +got):\n%s", diff)
	}
}

func TestAgentKeepsReportingReleasesWhenImagesFail(t *testing.T) {
	inv := firstInventory(t, AgentOptions{
		ReleaseLister: staticLister{[]*release.Release{
			helmRelease("web", webManifest),
			helmRelease("broken", "kind: Deployment\nspec: ["),
		}},
	})
	if inv.GetImagesReported() {
		t.Error("images_reported = true, want false after a failed collection")
	}
	if got := len(inv.GetReleases()); got != 2 {
		t.Fatalf("releases = %d, want 2", got)
	}
	for _, r := range inv.GetReleases() {
		if len(r.GetWorkloads()) != 0 {
			t.Errorf("release %s has workloads after a failed collection", r.GetName())
		}
	}
}
