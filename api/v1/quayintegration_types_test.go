package v1

import "testing"

// TestQuayImageForImageStreamTag pins the image reference format shared by
// the admission webhook (which writes it as a Build's output) and the Build
// reconciler (which recomputes it to verify a completed Build's provenance).
// Both call this one method, so they cannot drift apart silently.
func TestQuayImageForImageStreamTag(t *testing.T) {
	qi := &QuayIntegration{Spec: QuayIntegrationSpec{QuayHostname: "https://quay.example.com:8443", ClusterID: "OpenShift"}}
	got, err := qi.QuayImageForImageStreamTag("team-a", "app", "latest")
	if err != nil {
		t.Fatal(err)
	}
	if want := "quay.example.com:8443/openshift_team-a/app:latest"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}

	qi.Spec.QuayHostname = "quay.example.com"
	if _, err := qi.QuayImageForImageStreamTag("team-a", "app", "latest"); err == nil {
		t.Fatal("expected an error for a quayHostname without a scheme")
	}

	qi.Spec.QuayHostname = ""
	if _, err := qi.QuayImageForImageStreamTag("team-a", "app", "latest"); err == nil {
		t.Fatal("expected an error for an empty quayHostname")
	}
}
