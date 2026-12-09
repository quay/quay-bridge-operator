package webhook

import (
	"encoding/json"
	"strings"
	"testing"

	buildv1 "github.com/openshift/api/build/v1"
	quayv1 "github.com/quay/quay-bridge-operator/api/v1"
	jsonpatch "gomodules.xyz/jsonpatch/v2"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// TestGetAdmissionResponseForBuildDeniesEmptyHostname covers the case the
// code used to silently write a malformed image for: a QuayIntegration whose
// quayHostname has no host. The request must be denied, not mutated.
func TestGetAdmissionResponseForBuildDeniesEmptyHostname(t *testing.T) {
	qi := &quayv1.QuayIntegration{Spec: quayv1.QuayIntegrationSpec{QuayHostname: "not-a-url", ClusterID: "openshift"}}
	build := &buildv1.Build{ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "app-1"}}
	build.Spec.Strategy.DockerStrategy = &buildv1.DockerBuildStrategy{}
	build.Spec.CommonSpec.Output.To = &corev1.ObjectReference{Kind: "ImageStreamTag", Name: "app:latest"}

	resp := GetAdmissionResponseForBuild(build, qi)

	if resp.Allowed {
		t.Fatal("expected the request to be denied for a quayHostname with no host")
	}
	if resp.Result == nil || resp.Result.Message == "" {
		t.Error("expected a Result message explaining the denial")
	}
}

// TestGetAdmissionResponseForBuildDeniesCrossNamespaceOutput covers the UX
// fix for a Build whose output names an ImageStreamTag in another namespace:
// the webhook used to rewrite it to push into that other namespace's Quay
// org, and the Build reconciler then always refused the resulting import
// with no explanation at admission time. It must now be denied immediately,
// with a message naming both namespaces.
func TestGetAdmissionResponseForBuildDeniesCrossNamespaceOutput(t *testing.T) {
	qi := &quayv1.QuayIntegration{Spec: quayv1.QuayIntegrationSpec{QuayHostname: "https://quay.example.com", ClusterID: "openshift"}}
	build := &buildv1.Build{ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "app-1"}}
	build.Spec.Strategy.DockerStrategy = &buildv1.DockerBuildStrategy{}
	build.Spec.CommonSpec.Output.To = &corev1.ObjectReference{Kind: "ImageStreamTag", Namespace: "team-b", Name: "app:latest"}

	resp := GetAdmissionResponseForBuild(build, qi)

	if resp.Allowed {
		t.Fatal("expected a cross-namespace output Build to be denied")
	}
	if resp.Result == nil {
		t.Fatal("expected a Result message explaining the denial")
	}
	for _, want := range []string{"team-a", "team-b"} {
		if !strings.Contains(resp.Result.Message, want) {
			t.Errorf("denial message %q does not name namespace %q", resp.Result.Message, want)
		}
	}
}

// TestGetAdmissionResponseForBuildAllowsExplicitSameNamespaceOutput is a
// regression guard: a Build that names its own namespace explicitly in
// output.to (rather than leaving it empty) must still be rewritten and
// allowed, exactly as an empty-namespace output is.
func TestGetAdmissionResponseForBuildAllowsExplicitSameNamespaceOutput(t *testing.T) {
	qi := &quayv1.QuayIntegration{Spec: quayv1.QuayIntegrationSpec{QuayHostname: "https://quay.example.com", ClusterID: "openshift"}}
	build := &buildv1.Build{ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "app-1"}}
	build.Spec.Strategy.DockerStrategy = &buildv1.DockerBuildStrategy{}
	build.Spec.CommonSpec.Output.To = &corev1.ObjectReference{Kind: "ImageStreamTag", Namespace: "team-a", Name: "app:latest"}

	resp := GetAdmissionResponseForBuild(build, qi)

	if !resp.Allowed {
		t.Fatalf("expected an explicit same-namespace output to be allowed, got denial: %+v", resp.Result)
	}
	var patch []jsonpatch.JsonPatchOperation
	if err := json.Unmarshal(resp.Patch, &patch); err != nil {
		t.Fatal(err)
	}
	for _, op := range patch {
		if op.Path == "/spec/output/to/name" {
			if want := "quay.example.com/openshift_team-a/app:latest"; op.Value != want {
				t.Errorf("output name = %v, want %q", op.Value, want)
			}
		}
	}
}
