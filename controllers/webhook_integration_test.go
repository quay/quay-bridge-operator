package controllers

import (
	"encoding/json"
	"testing"

	jsonpatch "github.com/evanphx/json-patch"
	buildv1 "github.com/openshift/api/build/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/quay/quay-bridge-operator/pkg/webhook"
)

// TestWebhookOutputAcceptedByValidateImport runs the real admission webhook on
// a same-namespace Build and feeds its real output to validateImport. Unlike
// TestExpectedQuayImage (which only checks a hand-written string),this would
// fail if the webhook's image format and QuayIntegration.QuayImageForImageStreamTag
// ever drifted apart, since both are exercised for real.
func TestWebhookOutputAcceptedByValidateImport(t *testing.T) {
	qi := testQuayIntegration()
	build := &buildv1.Build{
		// The webhook's patch adds keys under /metadata/annotations, and a
		// JSON "add" at a nested path needs that parent object to already
		// exist in the document (an empty Go map marshals away under
		// omitempty). A real Build at this point already has at least one
		// annotation set by the build controller, e.g. this one.
		ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "app-1", Annotations: map[string]string{"openshift.io/build-config.name": "app"}},
	}
	build.Spec.Strategy.DockerStrategy = &buildv1.DockerBuildStrategy{}
	build.Spec.CommonSpec.Output.To = &corev1.ObjectReference{
		Kind: "ImageStreamTag",
		Name: "app:latest",
	}

	resp := webhook.GetAdmissionResponseForBuild(build, qi)
	if !resp.Allowed {
		t.Fatalf("webhook denied the Build: %+v", resp.Result)
	}
	if len(resp.Patch) == 0 {
		t.Fatal("webhook returned no patch for an eligible Build")
	}

	original, err := json.Marshal(build)
	if err != nil {
		t.Fatal(err)
	}
	patch, err := jsonpatch.DecodePatch(resp.Patch)
	if err != nil {
		t.Fatal(err)
	}
	patched, err := patch.Apply(original)
	if err != nil {
		t.Fatalf("applying the webhook's patch: %v", err)
	}
	mutated := &buildv1.Build{}
	if err := json.Unmarshal(patched, mutated); err != nil {
		t.Fatal(err)
	}
	mutated.Status.Phase = buildv1.BuildPhaseComplete

	target, err := validateImport(mutated, qi)
	if err != nil {
		t.Fatalf("validateImport rejected the webhook's own output: %v", err)
	}
	if target.Namespace != "team-a" || target.Stream != "app" || target.Tag != "latest" {
		t.Errorf("target = %+v, want team-a/app:latest", target)
	}
}
