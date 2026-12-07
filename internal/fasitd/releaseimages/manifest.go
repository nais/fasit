// Package releaseimages finds the container images in Helm release manifests.
package releaseimages

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"helm.sh/helm/v3/pkg/release"
	"helm.sh/helm/v3/pkg/releaseutil"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/yaml"
)

type Workload struct {
	Kind       string
	Namespace  string
	Name       string
	Containers []Container
}

type Container struct {
	Name      string
	Init      bool
	Reference string
	Digest    string
}

// Collect fails as a whole on any error, so that a partial inventory is never
// reported as complete.
func Collect(releases []*release.Release) (map[string][]Workload, error) {
	out := make(map[string][]Workload, len(releases))
	for _, r := range releases {
		workloads, err := ParseManifest(r.Manifest, r.Namespace)
		if err != nil {
			return nil, fmt.Errorf("release %s: %w", r.Name, err)
		}
		out[r.Name] = workloads
	}
	return out, nil
}

func ParseManifest(manifest, defaultNamespace string) ([]Workload, error) {
	docs := releaseutil.SplitManifests(manifest)
	keys := make([]string, 0, len(docs))
	for k := range docs {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var workloads []Workload
	for _, k := range keys {
		doc := docs[k]
		if strings.TrimSpace(doc) == "" {
			continue
		}
		w, ok, err := workload([]byte(doc))
		if err != nil {
			return nil, fmt.Errorf("parse manifest document %s: %w", k, err)
		}
		if !ok {
			continue
		}
		if w.Namespace == "" {
			w.Namespace = defaultNamespace
		}
		workloads = append(workloads, w)
	}
	slices.SortFunc(workloads, func(a, b Workload) int {
		return strings.Compare(a.Kind+"/"+a.Namespace+"/"+a.Name, b.Kind+"/"+b.Namespace+"/"+b.Name)
	})
	return workloads, nil
}

// workload decodes a built-in workload by API group and kind. Anything else,
// custom resources reusing a built-in kind name included, is skipped.
func workload(doc []byte) (Workload, bool, error) {
	var typ metav1.TypeMeta
	if err := yaml.Unmarshal(doc, &typ); err != nil {
		return Workload{}, false, err
	}
	gv, err := schema.ParseGroupVersion(typ.APIVersion)
	if err != nil {
		return Workload{}, false, err
	}
	var (
		meta metav1.ObjectMeta
		spec corev1.PodSpec
	)
	switch gv.Group + "/" + typ.Kind {
	case "/Pod":
		var o corev1.Pod
		err = yaml.Unmarshal(doc, &o)
		meta, spec = o.ObjectMeta, o.Spec
	case "/ReplicationController":
		var o corev1.ReplicationController
		err = yaml.Unmarshal(doc, &o)
		meta = o.ObjectMeta
		if o.Spec.Template != nil {
			spec = o.Spec.Template.Spec
		}
	case "apps/ReplicaSet":
		var o appsv1.ReplicaSet
		err = yaml.Unmarshal(doc, &o)
		meta, spec = o.ObjectMeta, o.Spec.Template.Spec
	case "apps/Deployment":
		var o appsv1.Deployment
		err = yaml.Unmarshal(doc, &o)
		meta, spec = o.ObjectMeta, o.Spec.Template.Spec
	case "apps/StatefulSet":
		var o appsv1.StatefulSet
		err = yaml.Unmarshal(doc, &o)
		meta, spec = o.ObjectMeta, o.Spec.Template.Spec
	case "apps/DaemonSet":
		var o appsv1.DaemonSet
		err = yaml.Unmarshal(doc, &o)
		meta, spec = o.ObjectMeta, o.Spec.Template.Spec
	case "batch/Job":
		var o batchv1.Job
		err = yaml.Unmarshal(doc, &o)
		meta, spec = o.ObjectMeta, o.Spec.Template.Spec
	case "batch/CronJob":
		var o batchv1.CronJob
		err = yaml.Unmarshal(doc, &o)
		meta, spec = o.ObjectMeta, o.Spec.JobTemplate.Spec.Template.Spec
	default:
		return Workload{}, false, nil
	}
	if err != nil {
		return Workload{}, false, err
	}
	w := Workload{Kind: typ.Kind, Namespace: meta.Namespace, Name: meta.Name}
	for _, c := range spec.InitContainers {
		w.Containers = append(w.Containers, Container{Name: c.Name, Init: true, Reference: c.Image, Digest: referenceDigest(c.Image)})
	}
	for _, c := range spec.Containers {
		w.Containers = append(w.Containers, Container{Name: c.Name, Reference: c.Image, Digest: referenceDigest(c.Image)})
	}
	return w, len(w.Containers) > 0, nil
}

func referenceDigest(ref string) string {
	i := strings.LastIndex(ref, "@")
	if i < 0 {
		return ""
	}
	d := ref[i+1:]
	if !strings.HasPrefix(d, "sha256:") || len(d) != len("sha256:")+64 {
		return ""
	}
	return d
}
