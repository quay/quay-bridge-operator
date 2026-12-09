/*
Copyright 2021.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package controllers

import (
	"context"

	"github.com/go-logr/logr"
	buildv1 "github.com/openshift/api/build/v1"

	imagev1 "github.com/openshift/api/image/v1"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/quay/quay-bridge-operator/pkg/constants"
	"github.com/quay/quay-bridge-operator/pkg/core"
	"github.com/quay/quay-bridge-operator/pkg/logging"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"

	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

// BuildIntegrationReconciler reconciles a QuayIntegration object
type BuildIntegrationReconciler struct {
	CoreComponents core.CoreComponents
	Log            logr.Logger
}

//+kubebuilder:rbac:groups=build.openshift.io,resources=builds,verbs=get;list;watch;create;update;patch

func (r *BuildIntegrationReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {

	logging.Log.Info("Reconciling Build", "Request.Namespace", req.Namespace, "Request.Name", req.Name)

	instance := &buildv1.Build{}
	err := r.CoreComponents.ReconcilerBase.GetClient().Get(ctx, req.NamespacedName, instance)

	if err != nil {
		if apierrors.IsNotFound(err) {
			return reconcile.Result{}, nil
		}

		// Error reading the object - requeue the request.
		return reconcile.Result{}, err
	}

	if !needsImport(instance) {
		return reconcile.Result{}, nil
	}

	quayIntegration, result, err := r.CoreComponents.GetQuayIntegration(instance)

	if err != nil {
		return result, err
	}

	target, err := validateImport(instance, &quayIntegration)
	if err != nil {
		// A refusal is final. Do not use ManageError here: it always sets
		// RequeueAfter, which would retry the refused Build forever.
		logging.Log.Info("Refusing ImageStream import for Build", "Namespace", instance.Namespace, "Build", instance.Name, "Reason", err.Error())
		r.CoreComponents.ReconcilerBase.GetRecorder().Event(instance, corev1.EventTypeWarning, reasonInvalidImportProvenance, err.Error())
		// Mark the refusal the same way a successful import is marked, so a
		// later Update or the periodic resync does not re-check and re-log
		// it. If the marker can't be written, the refusal still stands; it
		// is just logged and re-emitted again later.
		instance.GetAnnotations()[constants.BuildDestinationImageStreamTagRefusedAnnotation] = "true"
		if updateErr := r.CoreComponents.ReconcilerBase.GetClient().Update(ctx, instance); updateErr != nil {
			logging.Log.Info("Unable to mark Build as refused", "Namespace", instance.Namespace, "Build", instance.Name, "Error", updateErr.Error())
		}
		return reconcile.Result{}, nil
	}

	logging.Log.Info("Importing ImageStream after Build", "ImageStream Namespace", target.Namespace, "ImageStream Name", target.Stream, "ImageStream Tag", target.Tag)

	// First, Get the ImageStream
	existingImageStream := &imagev1.ImageStream{}
	err = r.CoreComponents.ReconcilerBase.GetClient().Get(ctx, types.NamespacedName{Namespace: target.Namespace, Name: target.Stream}, existingImageStream)
	if err != nil {
		return r.CoreComponents.ManageError(&core.QuayIntegrationCoreError{
			Object:       instance,
			Message:      "Unable to locate ImageStream",
			KeyAndValues: []interface{}{"Namespace", target.Namespace, "ImageStream", target.Stream},
			Reason:       "ProcessingError",
		})

	}

	isi := &imagev1.ImageStreamImport{
		ObjectMeta: metav1.ObjectMeta{
			Name:            target.Stream,
			Namespace:       target.Namespace,
			ResourceVersion: existingImageStream.GetResourceVersion(),
		},
		Spec: imagev1.ImageStreamImportSpec{
			Import: true,
			Images: []imagev1.ImageImportSpec{
				{
					From: corev1.ObjectReference{
						Kind: "DockerImage",
						Name: target.Image,
					},
					To: &corev1.LocalObjectReference{Name: target.Tag},
					ImportPolicy: imagev1.TagImportPolicy{
						Insecure:  quayIntegration.Spec.InsecureRegistry,
						Scheduled: quayIntegration.Spec.ScheduledImageStreamImport,
					},
					ReferencePolicy: imagev1.TagReferencePolicy{
						Type: imagev1.SourceTagReferencePolicy,
					},
				},
			},
		},
	}

	err = r.CoreComponents.ReconcilerBase.GetClient().Create(ctx, isi)

	if err != nil {
		return r.CoreComponents.ManageError(&core.QuayIntegrationCoreError{
			Object:       instance,
			Message:      "Error occurred creating ImageStreamImport",
			KeyAndValues: []interface{}{"Namespace", target.Namespace, "ImageStream", target.Stream},
			Reason:       "ProcessingError",
			Error:        err,
		})
	}

	// Update the Build
	instance.GetAnnotations()[constants.BuildDestinationImageStreamTagImportedAnnotation] = "true"

	err = r.CoreComponents.ReconcilerBase.GetClient().Update(ctx, instance)
	if err != nil {
		return r.CoreComponents.ManageError(&core.QuayIntegrationCoreError{
			Object:       instance,
			Message:      "Error occurred updating Build",
			KeyAndValues: []interface{}{"Namespace", instance.Namespace, "Build", instance.Name},
			Reason:       "ProcessingError",
			Error:        err,
		})
	}

	return reconcile.Result{}, nil

}

// SetupWithManager sets up the controller with the Manager.
func (r *BuildIntegrationReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&buildv1.Build{}, builder.WithPredicates(buildPredicate())).
		Complete(r)
}
