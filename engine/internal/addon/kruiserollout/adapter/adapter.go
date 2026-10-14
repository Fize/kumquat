package adapter

import (
	contract "github.com/fize/kumquat/engine/internal/manager/rollout"

	"context"
	"errors"
	"fmt"
	"reflect"
	"strconv"

	apps "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type KruiseAdapter struct {
	Builder *RolloutBuilder
	Claims  *RoutingClaimStore
	// DryRun is injectable only for tests, since fake clients cannot emulate discovery/admission.
	DryRun func(context.Context, client.Client, *unstructured.Unstructured) error
}

const workloadGenerationAnnotation = "rollouts.kumquat.io/workload-generation"

func (a *KruiseAdapter) builder() *RolloutBuilder {
	if a.Builder == nil {
		return NewRolloutBuilder()
	}
	return a.Builder
}
func (a *KruiseAdapter) Preflight(ctx context.Context, app *apps.Application, t contract.Target) error {
	desired, e := a.builder().BuildRollout(app, t.Cluster)
	if e != nil {
		return e
	}
	if _, err := kruiseRoutingResources(ctx, app, t, desired); err != nil {
		return err
	}
	workload := &unstructured.Unstructured{}
	workload.SetAPIVersion(app.Spec.Workload.APIVersion)
	workload.SetKind(app.Spec.Workload.Kind)
	if err := t.Client.Get(ctx, client.ObjectKey{Name: app.Name, Namespace: app.Namespace}, workload); err == nil {
		if workload.GetAnnotations()["rollouts.kumquat.io/progress"] != "" {
			return fmt.Errorf("remove native rollout tracking before changing provider to Kruise")
		}
	} else if meta.IsNoMatchError(err) {
		return fmt.Errorf("unsupported target workload API %s %s: %w", app.Spec.Workload.APIVersion, app.Spec.Workload.Kind, err)
	} else if !apierrors.IsNotFound(err) {
		return err
	}
	count := t.Replicas
	if count == 0 && app.Spec.Replicas != nil {
		count = *app.Spec.Replicas
	}
	if count == 0 {
		value, _, _ := unstructured.NestedInt64(workload.Object, "spec", "replicas")
		count = int32(value)
	}
	if err := contract.ValidateTargetCanary(app.Spec.RolloutStrategy, count); err != nil {
		return err
	}
	if a.DryRun != nil {
		return a.DryRun(ctx, t.Client, desired)
	}
	live := a.builder().BuildEmptyRollout(app)
	e = t.Client.Get(ctx, client.ObjectKeyFromObject(live), live)
	if meta.IsNoMatchError(e) {
		return fmt.Errorf("unsupported provider Kruise: v1beta1 API unavailable: %w", e)
	}
	if apierrors.IsNotFound(e) {
		e = t.Client.Create(ctx, desired, client.DryRunAll, &client.CreateOptions{Raw: &metav1.CreateOptions{FieldValidation: "Strict"}})
	} else if e == nil {
		if !live.GetDeletionTimestamp().IsZero() {
			return fmt.Errorf("rollout deletion is pending")
		}
		if !contract.Owns(live, app) {
			return fmt.Errorf("existing Rollout is not owned by this Application")
		}
		live.Object["spec"] = desired.Object["spec"]
		e = t.Client.Update(ctx, live, client.DryRunAll, &client.UpdateOptions{Raw: &metav1.UpdateOptions{FieldValidation: "Strict"}})
	}
	if meta.IsNoMatchError(e) {
		return fmt.Errorf("unsupported provider Kruise: v1beta1 API unavailable: %w", e)
	}
	return e
}
func (a *KruiseAdapter) Reconcile(ctx context.Context, app *apps.Application, t contract.Target) error {
	desired, e := a.builder().BuildRollout(app, t.Cluster)
	if e != nil {
		return e
	}
	workload := &unstructured.Unstructured{}
	workload.SetAPIVersion(app.Spec.Workload.APIVersion)
	workload.SetKind(app.Spec.Workload.Kind)
	if e = t.Client.Get(ctx, client.ObjectKey{Name: app.Name, Namespace: app.Namespace}, workload); e == nil {
		annotations := desired.GetAnnotations()
		annotations[workloadGenerationAnnotation] = strconv.FormatInt(workload.GetGeneration(), 10)
		desired.SetAnnotations(annotations)
	} else if !apierrors.IsNotFound(e) {
		return e
	}
	return retry.OnError(retry.DefaultRetry, func(err error) bool { return apierrors.IsConflict(err) || apierrors.IsAlreadyExists(err) }, func() error {
		live := a.builder().BuildEmptyRollout(app)
		getErr := t.Client.Get(ctx, client.ObjectKeyFromObject(live), live)
		if getErr != nil && !apierrors.IsNotFound(getErr) {
			return getErr
		}
		if getErr == nil {
			if !live.GetDeletionTimestamp().IsZero() {
				return fmt.Errorf("rollout deletion is pending")
			}
			if !contract.Owns(live, app) {
				return fmt.Errorf("existing Rollout is not owned by this Application")
			}
		}
		routes, err := kruiseRoutingResources(ctx, app, t, desired)
		if err != nil {
			return err
		}
		stamped, err := a.Claims.stamp(ctx, app, t, routes, planHash(desired))
		if err != nil {
			return err
		}
		if apierrors.IsNotFound(getErr) {
			err = t.Client.Create(ctx, desired.DeepCopy(), &client.CreateOptions{Raw: &metav1.CreateOptions{FieldValidation: "Strict"}})
		} else if !reflect.DeepEqual(live.Object["spec"], desired.Object["spec"]) || live.GetAnnotations()[workloadGenerationAnnotation] != desired.GetAnnotations()[workloadGenerationAnnotation] {
			live.Object["spec"] = desired.Object["spec"]
			annotations := live.GetAnnotations()
			if annotations == nil {
				annotations = map[string]string{}
			}
			if generation := desired.GetAnnotations()[workloadGenerationAnnotation]; generation != "" {
				annotations[workloadGenerationAnnotation] = generation
			} else {
				delete(annotations, workloadGenerationAnnotation)
			}
			live.SetAnnotations(annotations)
			err = t.Client.Update(ctx, live, &client.UpdateOptions{Raw: &metav1.UpdateOptions{FieldValidation: "Strict"}})
		}
		if err != nil {
			return errors.Join(err, rollbackRoutingClaims(ctx, t, app, stamped))
		}
		current := a.builder().BuildEmptyRollout(app)
		if err := t.Client.Get(ctx, client.ObjectKeyFromObject(current), current); err != nil {
			return err
		}
		return a.Claims.converge(ctx, app, t, current, routes)
	})
}

// WorkloadReady prevents the workload update from racing ahead of the Kruise
// controller's observation of the Rollout plan for this target cluster.
func (a *KruiseAdapter) WorkloadReady(ctx context.Context, app *apps.Application, t contract.Target) (bool, error) {
	u := a.builder().BuildEmptyRollout(app)
	if err := t.Client.Get(ctx, client.ObjectKeyFromObject(u), u); err != nil {
		if apierrors.IsNotFound(err) {
			return false, nil
		}
		return false, err
	}
	if !contract.Owns(u, app) {
		return false, fmt.Errorf("foreign Rollout")
	}
	if u.GetAnnotations()["rollouts.kumquat.io/cluster"] != t.Cluster {
		return false, fmt.Errorf("rollout belongs to another target cluster")
	}
	observed, found, err := unstructured.NestedInt64(u.Object, "status", "observedGeneration")
	if err != nil {
		return false, err
	}
	return found && observed >= u.GetGeneration(), nil
}

func (a *KruiseAdapter) Observe(ctx context.Context, app *apps.Application, t contract.Target) (*apps.RolloutStatus, error) {
	u := a.builder().BuildEmptyRollout(app)
	if e := t.Client.Get(ctx, client.ObjectKeyFromObject(u), u); e != nil {
		return nil, e
	}
	if !contract.Owns(u, app) {
		return nil, fmt.Errorf("foreign Rollout")
	}
	status := normalizeKruiseStatus(u)
	// v1beta1 status.observedGeneration identifies the Rollout plan observed by Kruise.
	planObserved, planFound, _ := unstructured.NestedInt64(u.Object, "status", "observedGeneration")
	if status.Phase == apps.RolloutPhaseSucceeded && (!planFound || planObserved < u.GetGeneration()) {
		status.Phase = apps.RolloutPhaseProgressing
		status.Message = "Waiting for Kruise to observe the current Rollout generation"
	}
	workload := &unstructured.Unstructured{}
	workload.SetAPIVersion(app.Spec.Workload.APIVersion)
	workload.SetKind(app.Spec.Workload.Kind)
	err := t.Client.Get(ctx, client.ObjectKey{Name: app.Name, Namespace: app.Namespace}, workload)
	if apierrors.IsNotFound(err) {
		status.Phase = apps.RolloutPhaseInitial
		return status, nil
	}
	if err != nil {
		return status, err
	}
	total, _, _ := unstructured.NestedInt64(workload.Object, "status", "replicas")
	ready, _, _ := unstructured.NestedInt64(workload.Object, "status", "readyReplicas")
	status.StableReplicas = int32(total) - status.CandidateReplicas
	if status.StableReplicas < 0 {
		status.StableReplicas = 0
	}
	status.ReadyReplicas = int32(ready)
	observed, _, _ := unstructured.NestedInt64(workload.Object, "status", "observedGeneration")
	branch := "canaryStatus"
	if app.Spec.RolloutStrategy != nil && app.Spec.RolloutStrategy.Type == apps.RolloutTypeBlueGreen {
		branch = "blueGreenStatus"
	}
	providerObserved, found, _ := unstructured.NestedInt64(u.Object, "status", branch, "observedWorkloadGeneration")
	if status.Phase == apps.RolloutPhaseSucceeded && (observed < workload.GetGeneration() || (found && providerObserved < workload.GetGeneration())) {
		status.Phase = apps.RolloutPhaseProgressing
		status.Message = "Waiting for provider to observe the current workload generation"
	}
	if status.Phase == apps.RolloutPhaseSucceeded {
		status.StableReplicas = int32(total)
		status.CandidateReplicas = 0
		updated, _, _ := unstructured.NestedInt64(workload.Object, "status", "updatedReplicas")
		status.UpdatedReplicas = int32(updated)
	}
	return status, nil
}
func (a *KruiseAdapter) Delete(ctx context.Context, app *apps.Application, t contract.Target) error {
	u := a.builder().BuildEmptyRollout(app)
	e := t.Client.Get(ctx, client.ObjectKeyFromObject(u), u)
	if apierrors.IsNotFound(e) || meta.IsNoMatchError(e) {
		return a.Claims.cleanup(ctx, app, t)
	}
	if e != nil {
		return e
	}
	if !contract.Owns(u, app) {
		return fmt.Errorf("refusing to delete foreign Rollout")
	}
	uid := u.GetUID()
	rv := u.GetResourceVersion()
	if e = t.Client.Delete(ctx, u, &client.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid, ResourceVersion: &rv}}); e != nil && !apierrors.IsNotFound(e) {
		return e
	}
	e = t.Client.Get(ctx, client.ObjectKeyFromObject(u), u)
	if apierrors.IsNotFound(e) || meta.IsNoMatchError(e) {
		return a.Claims.cleanup(ctx, app, t)
	}
	if e != nil {
		return e
	}
	return fmt.Errorf("rollout deletion pending")
}

func (a *KruiseAdapter) OwnedState(ctx context.Context, app *apps.Application, t contract.Target) (bool, error) {
	u := a.builder().BuildEmptyRollout(app)
	err := t.Client.Get(ctx, client.ObjectKeyFromObject(u), u)
	if err != nil && !apierrors.IsNotFound(err) && !meta.IsNoMatchError(err) {
		return false, err
	}
	present := err == nil && contract.Owns(u, app)
	claimed, err := a.Claims.Has(ctx, app, t.Cluster)
	return present || claimed, err
}

func (a *KruiseAdapter) RequiresDesiredDeployment() bool { return false }
func (a *KruiseAdapter) OwnsCanonicalWorkload() bool     { return false }
