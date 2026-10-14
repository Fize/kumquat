package application

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sort"

	apps "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const lastRolloutProviderKey = "rollouts.kumquat.io/last-provider"

// Persisted provider identity survives strategy removal. Legacy resources are
// also inspected so upgrades and interrupted transitions recover without a marker.
func (r *ApplicationReconciler) reconcileRolloutTransition(ctx context.Context, app *apps.Application) error {
	current := apps.RolloutProvider("")
	if app.Spec.RolloutStrategy != nil {
		if err := app.Spec.RolloutStrategy.Validate(app.Spec.Workload); err != nil {
			return err
		}
		current = app.Spec.RolloutStrategy.Provider
	}
	previous := apps.RolloutProvider(app.Annotations[lastRolloutProviderKey])
	if r.RolloutCoordinator == nil || len(r.RolloutCoordinator.Adapters) == 0 {
		return fmt.Errorf("no rollout adapters registered")
	}
	for _, provider := range []apps.RolloutProvider{previous, current} {
		if provider != "" && r.RolloutCoordinator.Adapters[provider] == nil {
			return fmt.Errorf("missing transition adapter %s", provider)
		}
	}
	providers := registeredRolloutProviders(r.RolloutCoordinator.Adapters)
	if previous == current && previous != "" {
		return nil
	}
	names := map[string]bool{}
	for _, name := range app.Status.AppliedClusters {
		names[name] = true
	}
	for _, t := range app.Status.Placement.Topology {
		names[t.Name] = true
	}
	order := []string{}
	for name := range names {
		order = append(order, name)
	}
	sort.Strings(order)
	var errs []error
	for _, name := range order {
		cli, err := r.ClientManager.GetClient(ctx, name)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		old := map[apps.RolloutProvider]bool{}
		if previous != "" && previous != current {
			old[previous] = true
		}
		for _, provider := range providers {
			if r.RolloutCoordinator == nil || r.RolloutCoordinator.Adapters[provider] == nil {
				errs = append(errs, fmt.Errorf("missing transition adapter %s", provider))
				continue
			}
			present, err := r.RolloutCoordinator.Adapters[provider].OwnedState(ctx, app, RolloutTarget{Client: cli, Cluster: name})
			if err != nil {
				errs = append(errs, err)
				continue
			}
			if present && provider != current {
				old[provider] = true
			}
		}
		for _, provider := range providers {
			if !old[provider] {
				continue
			}
			if r.RolloutCoordinator == nil || r.RolloutCoordinator.Adapters[provider] == nil {
				errs = append(errs, fmt.Errorf("missing transition adapter %s", provider))
				continue
			}
			if err := r.RolloutCoordinator.Adapters[provider].Delete(ctx, app, RolloutTarget{Client: cli, Cluster: name}); err != nil {
				errs = append(errs, fmt.Errorf("transition %s/%s: %w", name, provider, err))
			}
		}
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	if previous == current {
		return nil
	}
	return r.patchApplicationControl(ctx, app, func(fresh *apps.Application) error {
		if fresh.Annotations == nil {
			fresh.Annotations = map[string]string{}
		}
		if current == "" {
			delete(fresh.Annotations, lastRolloutProviderKey)
		} else {
			fresh.Annotations[lastRolloutProviderKey] = string(current)
		}
		return nil
	})
}

// A journal read never grants a stale caller permission to write a fresh version.
func unchangedApplicationPlan(fresh, observed *apps.Application) error {
	if fresh.UID != observed.UID || fresh.Generation != observed.Generation || !reflect.DeepEqual(fresh.Spec, observed.Spec) || !reflect.DeepEqual(fresh.DeletionTimestamp, observed.DeletionTimestamp) || fresh.Annotations[lastRolloutProviderKey] != observed.Annotations[lastRolloutProviderKey] {
		return fmt.Errorf("application plan or lifecycle changed; retry reconciliation")
	}
	return nil
}

// patchApplicationControl changes only controller-owned metadata, preserving
// concurrent spec, annotations and other controllers' finalizers.
func (r *ApplicationReconciler) patchApplicationControl(ctx context.Context, app *apps.Application, mutate func(*apps.Application) error) error {
	observed := app.DeepCopy()
	reader := r.APIReader
	if reader == nil {
		reader = r.Client
	}
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		fresh := &apps.Application{}
		if err := reader.Get(ctx, client.ObjectKeyFromObject(observed), fresh); err != nil {
			return err
		}
		if err := unchangedApplicationPlan(fresh, observed); err != nil {
			return err
		}
		before := fresh.DeepCopy()
		if err := mutate(fresh); err != nil {
			return err
		}
		if err := r.Patch(ctx, fresh, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})); err != nil {
			return err
		}
		*app = *fresh.DeepCopy()
		return nil
	})
}
