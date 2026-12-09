package controllers

import (
	"fmt"
	"strings"

	buildv1 "github.com/openshift/api/build/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	quayv1 "github.com/quay/quay-bridge-operator/api/v1"
	"github.com/quay/quay-bridge-operator/pkg/constants"
)

// reasonInvalidImportProvenance is the Event reason for a refused import.
const reasonInvalidImportProvenance = "InvalidImageStreamImportProvenance"

// destination is the ImageStream tag named by a Build's destination
// annotation, <namespace>/<stream>:<tag>.
type destination struct {
	Namespace string
	Stream    string
	Tag       string
}

// parseDestination parses a destination annotation value strictly.
func parseDestination(value string) (destination, error) {
	parts := strings.Split(value, "/")
	if len(parts) != 2 || parts[0] == "" {
		return destination{}, fmt.Errorf("destination %q must be <namespace>/<stream>:<tag>", value)
	}
	nameTag := strings.Split(parts[1], ":")
	if len(nameTag) != 2 || nameTag[0] == "" || nameTag[1] == "" {
		return destination{}, fmt.Errorf("destination %q must be <namespace>/<stream>:<tag>", value)
	}
	return destination{Namespace: parts[0], Stream: nameTag[0], Tag: nameTag[1]}, nil
}

// importTarget is what a Build is allowed to import: its Quay image, into an
// ImageStream tag in the Build's own namespace.
type importTarget struct {
	destination
	Image string
}

// needsImport reports whether a Build is ready for import: complete, marked
// as managed by the webhook, and neither imported nor already refused. A
// tenant can write every one of these fields, so this only decides when work
// happens. It is not a security check; validateImport is. A refused Build is
// not retried: the refusal is marked the same way a successful import is, so
// a later Update or the periodic resync does not re-check and re-log it.
func needsImport(build *buildv1.Build) bool {
	annotations := build.GetAnnotations()
	_, managed := annotations[constants.BuildOperatorManagedAnnotation]
	_, imported := annotations[constants.BuildDestinationImageStreamTagImportedAnnotation]
	_, refused := annotations[constants.BuildDestinationImageStreamTagRefusedAnnotation]
	return managed && !imported && !refused && build.Status.Phase == buildv1.BuildPhaseComplete
}

// validateImport decides whether a Build may cause an ImageStreamImport. A
// Build in namespace N may only import into namespace N, and only the Quay
// image the webhook redirected its output to. Annotations are untrusted: they
// may name the stream and tag, never the namespace. Any error is a refusal.
func validateImport(build *buildv1.Build, qi *quayv1.QuayIntegration) (importTarget, error) {
	if !qi.IsAllowedNamespace(build.Namespace) {
		return importTarget{}, fmt.Errorf("namespace %q is not managed by the QuayIntegration", build.Namespace)
	}

	dest, err := parseDestination(build.GetAnnotations()[constants.BuildDestinationImageStreamAnnotation])
	if err != nil {
		return importTarget{}, err
	}
	if dest.Namespace != build.Namespace {
		return importTarget{}, fmt.Errorf("destination namespace %q is not the Build namespace %q", dest.Namespace, build.Namespace)
	}

	expected, err := qi.QuayImageForImageStreamTag(build.Namespace, dest.Stream, dest.Tag)
	if err != nil {
		return importTarget{}, err
	}
	to := build.Spec.Output.To
	if to == nil || to.Kind != "DockerImage" || to.Name != expected {
		return importTarget{}, fmt.Errorf("Build output is not the managed Quay image %q", expected)
	}

	return importTarget{destination: dest, Image: expected}, nil
}

// buildPredicate admits Create and Update events for Builds that need an
// import. Create matters: a Build that completed while the controller was not
// running (rollout, leader handoff) only shows up as a Create event when the
// new leader starts.
func buildPredicate() predicate.Predicate {
	return predicate.Funcs{
		CreateFunc:  func(e event.CreateEvent) bool { return isImportCandidate(e.Object) },
		UpdateFunc:  func(e event.UpdateEvent) bool { return isImportCandidate(e.ObjectNew) },
		DeleteFunc:  func(event.DeleteEvent) bool { return false },
		GenericFunc: func(event.GenericEvent) bool { return false },
	}
}

func isImportCandidate(obj client.Object) bool {
	build, ok := obj.(*buildv1.Build)
	return ok && needsImport(build)
}
