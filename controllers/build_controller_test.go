package controllers

import (
	"context"
	"strings"
	"testing"

	buildv1 "github.com/openshift/api/build/v1"
	imagev1 "github.com/openshift/api/image/v1"
	"github.com/redhat-cop/operator-utils/pkg/util"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/event"

	quayv1 "github.com/quay/quay-bridge-operator/api/v1"
	"github.com/quay/quay-bridge-operator/pkg/constants"
	"github.com/quay/quay-bridge-operator/pkg/core"
)

const testQuayImage = "quay.example.com/openshift_team-a/app:latest"

// recordingClient records ImageStreamImport creates instead of sending them
// to the fake client: ImageStreamImport is a create-only virtual resource,
// and the fake client rejects the ResourceVersion the reconciler sets on it.
type recordingClient struct {
	client.Client
	imports []*imagev1.ImageStreamImport
}

func (c *recordingClient) Create(ctx context.Context, obj client.Object, opts ...client.CreateOption) error {
	if isi, ok := obj.(*imagev1.ImageStreamImport); ok {
		c.imports = append(c.imports, isi.DeepCopy())
		return nil
	}
	return c.Client.Create(ctx, obj, opts...)
}

func testQuayIntegration() *quayv1.QuayIntegration {
	return &quayv1.QuayIntegration{
		ObjectMeta: metav1.ObjectMeta{Name: "quay"},
		Spec:       quayv1.QuayIntegrationSpec{QuayHostname: "https://quay.example.com", ClusterID: "openshift"},
	}
}

func imageStream(namespace, name string) *imagev1.ImageStream {
	return &imagev1.ImageStream{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}}
}

// managedBuild is a Build as the webhook leaves it, already complete.
func managedBuild(namespace, destination string, to *corev1.ObjectReference) *buildv1.Build {
	b := &buildv1.Build{ObjectMeta: metav1.ObjectMeta{
		Namespace: namespace,
		Name:      "app-1",
		Annotations: map[string]string{
			constants.BuildOperatorManagedAnnotation:        "true",
			constants.BuildDestinationImageStreamAnnotation: destination,
		},
	}}
	b.Spec.Output.To = to
	b.Status.Phase = buildv1.BuildPhaseComplete
	return b
}

func quayOutput(name string) *corev1.ObjectReference {
	return &corev1.ObjectReference{Kind: "DockerImage", Name: name}
}

func newTestReconciler(t *testing.T, objs ...client.Object) (*BuildIntegrationReconciler, *recordingClient, *record.FakeRecorder) {
	t.Helper()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{buildv1.AddToScheme, imagev1.AddToScheme, quayv1.AddToScheme, corev1.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	c := &recordingClient{Client: fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).Build()}
	recorder := record.NewFakeRecorder(10)
	r := &BuildIntegrationReconciler{CoreComponents: core.NewCoreComponents(util.NewReconcilerBase(c, scheme, nil, recorder, c))}
	return r, c, recorder
}

func reconcileBuild(t *testing.T, r *BuildIntegrationReconciler, b *buildv1.Build) ctrl.Result {
	t.Helper()
	result, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Namespace: b.Namespace, Name: b.Name}})
	if err != nil {
		t.Fatalf("Reconcile returned error: %v", err)
	}
	return result
}

func events(recorder *record.FakeRecorder) []string {
	var out []string
	for {
		select {
		case e := <-recorder.Events:
			out = append(out, e)
		default:
			return out
		}
	}
}

func TestReconcileImportsSameNamespaceBuild(t *testing.T) {
	b := managedBuild("team-a", "team-a/app:latest", quayOutput(testQuayImage))
	r, c, _ := newTestReconciler(t, testQuayIntegration(), imageStream("team-a", "app"), b)

	result := reconcileBuild(t, r, b)

	if result.Requeue || result.RequeueAfter != 0 {
		t.Errorf("result = %+v, want no requeue", result)
	}
	if len(c.imports) != 1 {
		t.Fatalf("got %d ImageStreamImports, want 1", len(c.imports))
	}
	isi := c.imports[0]
	if isi.Namespace != "team-a" || isi.Name != "app" {
		t.Errorf("import into %s/%s, want team-a/app", isi.Namespace, isi.Name)
	}
	if from := isi.Spec.Images[0].From.Name; from != testQuayImage {
		t.Errorf("import from %q, want %q", from, testQuayImage)
	}
	if to := isi.Spec.Images[0].To.Name; to != "latest" {
		t.Errorf("import to tag %q, want latest", to)
	}
	got := &buildv1.Build{}
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(b), got); err != nil {
		t.Fatal(err)
	}
	if got.Annotations[constants.BuildDestinationImageStreamTagImportedAnnotation] != "true" {
		t.Error("imported marker not set on the Build")
	}
}

func TestReconcileRefusesForgedBuilds(t *testing.T) {
	tests := map[string]*buildv1.Build{
		"destination in another namespace":    managedBuild("team-a", "prod/payments-api:latest", quayOutput("evil.example.com/x/y:latest")),
		"another namespace with its Quay ref": managedBuild("team-a", "prod/payments-api:latest", quayOutput("quay.example.com/openshift_prod/payments-api:latest")),
		"external output in own namespace":    managedBuild("team-a", "team-a/app:latest", quayOutput("evil.example.com/x/y:latest")),
		"output kind is not DockerImage":      managedBuild("team-a", "team-a/app:latest", &corev1.ObjectReference{Kind: "ImageStreamTag", Name: "app:latest"}),
		"no output":                           managedBuild("team-a", "team-a/app:latest", nil),
		"malformed destination":               managedBuild("team-a", "team-a/app", quayOutput(testQuayImage)),
		"missing destination": func() *buildv1.Build {
			b := managedBuild("team-a", "", quayOutput(testQuayImage))
			delete(b.Annotations, constants.BuildDestinationImageStreamAnnotation)
			return b
		}(),
		"namespace excluded by QuayIntegration": managedBuild("kube-system", "kube-system/app:latest", quayOutput("quay.example.com/openshift_kube-system/app:latest")),
	}
	for name, b := range tests {
		t.Run(name, func(t *testing.T) {
			r, c, recorder := newTestReconciler(t, testQuayIntegration(),
				imageStream("team-a", "app"), imageStream("prod", "payments-api"), imageStream("kube-system", "app"), b)

			result := reconcileBuild(t, r, b)

			if len(c.imports) != 0 {
				t.Fatalf("created %d ImageStreamImports, want 0: %+v", len(c.imports), c.imports[0].ObjectMeta)
			}
			if result.Requeue || result.RequeueAfter != 0 {
				t.Errorf("result = %+v, want no requeue", result)
			}
			evs := events(recorder)
			if len(evs) != 1 || !strings.Contains(evs[0], reasonInvalidImportProvenance) {
				t.Errorf("events = %q, want one %s event", evs, reasonInvalidImportProvenance)
			}
		})
	}
}

// TestReconcileRefusesNamespaceOutsideExplicitAllowlist covers the other
// branch of IsAllowedNamespace: an AllowlistNamespaces QuayIntegration treats
// any namespace not on the list as excluded, independent of the kube-/openshift-
// prefix rule exercised above.
func TestReconcileRefusesNamespaceOutsideExplicitAllowlist(t *testing.T) {
	qi := testQuayIntegration()
	qi.Spec.AllowlistNamespaces = []string{"team-b"}
	b := managedBuild("team-a", "team-a/app:latest", quayOutput(testQuayImage))
	r, c, recorder := newTestReconciler(t, qi, imageStream("team-a", "app"), b)

	result := reconcileBuild(t, r, b)

	if len(c.imports) != 0 {
		t.Fatalf("created %d ImageStreamImports, want 0", len(c.imports))
	}
	if result.Requeue || result.RequeueAfter != 0 {
		t.Errorf("result = %+v, want no requeue", result)
	}
	evs := events(recorder)
	if len(evs) != 1 || !strings.Contains(evs[0], reasonInvalidImportProvenance) {
		t.Errorf("events = %q, want one %s event", evs, reasonInvalidImportProvenance)
	}
}

// TestReconcileMarksRefusedBuildAndStopsRetrying covers the predicate/needsImport
// side of the refusal-spam finding: once a Build is refused, it is marked the
// same way a successful import is marked, so neither a later reconcile nor
// the predicate admits it again.
func TestReconcileMarksRefusedBuildAndStopsRetrying(t *testing.T) {
	b := managedBuild("team-a", "prod/payments-api:latest", quayOutput("evil.example.com/x/y:latest"))
	r, c, recorder := newTestReconciler(t, testQuayIntegration(), imageStream("team-a", "app"), imageStream("prod", "payments-api"), b)

	reconcileBuild(t, r, b)

	got := &buildv1.Build{}
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(b), got); err != nil {
		t.Fatal(err)
	}
	if got.Annotations[constants.BuildDestinationImageStreamTagRefusedAnnotation] != "true" {
		t.Fatal("refused marker not set on the Build")
	}
	if needsImport(got) {
		t.Error("a refused Build must not need import again")
	}

	// A second reconcile (e.g. the periodic resync) must not re-check or re-log.
	reconcileBuild(t, r, got)
	if len(c.imports) != 0 {
		t.Fatalf("created %d ImageStreamImports, want 0", len(c.imports))
	}
	if evs := events(recorder); len(evs) != 1 {
		t.Errorf("events after two reconciles = %q, want exactly the one from the first", evs)
	}
}

func TestReconcileSkipsBuildsThatDoNotNeedImport(t *testing.T) {
	running := managedBuild("team-a", "prod/payments-api:latest", quayOutput("evil.example.com/x/y:latest"))
	running.Status.Phase = buildv1.BuildPhaseRunning
	imported := managedBuild("team-a", "team-a/app:latest", quayOutput(testQuayImage))
	imported.Annotations[constants.BuildDestinationImageStreamTagImportedAnnotation] = "true"
	unmanaged := managedBuild("team-a", "team-a/app:latest", quayOutput(testQuayImage))
	delete(unmanaged.Annotations, constants.BuildOperatorManagedAnnotation)
	refused := managedBuild("team-a", "team-a/app:latest", quayOutput(testQuayImage))
	refused.Annotations[constants.BuildDestinationImageStreamTagRefusedAnnotation] = "true"

	for name, b := range map[string]*buildv1.Build{"not complete": running, "already imported": imported, "not managed": unmanaged, "already refused": refused} {
		t.Run(name, func(t *testing.T) {
			r, c, recorder := newTestReconciler(t, testQuayIntegration(), imageStream("team-a", "app"), imageStream("prod", "payments-api"), b)

			reconcileBuild(t, r, b)

			if len(c.imports) != 0 {
				t.Fatalf("created %d ImageStreamImports, want 0", len(c.imports))
			}
			if evs := events(recorder); len(evs) != 0 {
				t.Errorf("events = %q, want none", evs)
			}
		})
	}
}

func TestReconcileRetriesMissingImageStream(t *testing.T) {
	b := managedBuild("team-a", "team-a/app:latest", quayOutput(testQuayImage))
	r, c, _ := newTestReconciler(t, testQuayIntegration(), b)

	result := reconcileBuild(t, r, b)

	if len(c.imports) != 0 {
		t.Fatalf("created %d ImageStreamImports, want 0", len(c.imports))
	}
	if result.RequeueAfter != constants.RequeuePeriod {
		t.Errorf("RequeueAfter = %v, want %v", result.RequeueAfter, constants.RequeuePeriod)
	}
}

func TestBuildPredicate(t *testing.T) {
	ready := managedBuild("team-a", "team-a/app:latest", quayOutput(testQuayImage))
	running := ready.DeepCopy()
	running.Status.Phase = buildv1.BuildPhaseRunning
	imported := ready.DeepCopy()
	imported.Annotations[constants.BuildDestinationImageStreamTagImportedAnnotation] = "true"

	p := buildPredicate()

	unmanaged := ready.DeepCopy()
	delete(unmanaged.Annotations, constants.BuildOperatorManagedAnnotation)

	if !p.Create(event.CreateEvent{Object: ready}) {
		t.Error("Create of a completed managed Build must be admitted (completed while the controller was not running)")
	}
	if p.Create(event.CreateEvent{Object: running}) {
		t.Error("Create of a running Build must be filtered")
	}
	if p.Create(event.CreateEvent{Object: unmanaged}) {
		t.Error("Create of an unmanaged completed Build must be filtered")
	}
	if !p.Update(event.UpdateEvent{ObjectOld: running, ObjectNew: ready}) {
		t.Error("Update to Complete must be admitted")
	}
	if p.Update(event.UpdateEvent{ObjectOld: ready, ObjectNew: imported}) {
		t.Error("Update that sets the imported marker must be filtered")
	}
	if p.Delete(event.DeleteEvent{Object: ready}) || p.Generic(event.GenericEvent{Object: ready}) {
		t.Error("Delete and Generic events must be filtered")
	}
}
