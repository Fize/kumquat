package application

import (
	"context"
	"errors"
	"fmt"
	"sort"

	rollout "github.com/fize/kumquat/engine/internal/manager/rollout"
	apps "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	"github.com/fize/kumquat/engine/pkg/util/labels"
	appsv1 "k8s.io/api/apps/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"

	"sigs.k8s.io/controller-runtime/pkg/client"
)

type clientManager interface {
	GetClient(context.Context, string) (client.Client, error)
}
type RolloutCoordinator struct {
	ApplyWorkload func(context.Context, *apps.Application, RolloutTarget) error
	ClientManager clientManager
	Adapters      map[apps.RolloutProvider]RolloutAdapter
	Desired       func(context.Context, *apps.Application, apps.ClusterTopology, client.Client) (*appsv1.Deployment, error)
}

type RolloutTarget = rollout.Target
type RolloutAdapter = rollout.Adapter

// workloadActivationGate is an optional provider capability. Providers that
// need to observe their rollout plan before the canonical workload changes can
// delay that workload write without expanding the contract for every adapter.
type workloadActivationGate interface {
	WorkloadReady(context.Context, *apps.Application, RolloutTarget) (bool, error)
}

func NewRolloutCoordinator(cm clientManager, adapters map[apps.RolloutProvider]rollout.Adapter) *RolloutCoordinator {
	return &RolloutCoordinator{ClientManager: cm, Adapters: adapters}
}
func buildDesiredDeployment(ctx context.Context, app *apps.Application, t apps.ClusterTopology, cli client.Client) (*appsv1.Deployment, error) {
	copy := app.DeepCopy()
	copy.Spec.Replicas = &t.Replicas
	u := &unstructured.Unstructured{}
	u.SetAPIVersion("apps/v1")
	u.SetKind("Deployment")
	u.SetName(app.Name)
	u.SetNamespace(app.Namespace)
	labels.CopyBusinessIdentity(u, app)
	r := &ApplicationReconciler{}
	if e := r.configureWorkload(u, copy.Spec, 0); e != nil {
		return nil, e
	}
	if e := preserveLiveWorkloadSelector(ctx, cli, u, app.Spec.Selector != nil); e != nil {
		return nil, e
	}
	if e := configureImmutablePodIdentity(u, labels.ImmutablePodIdentity(app)); e != nil {
		return nil, e
	}
	d := &appsv1.Deployment{}
	if e := runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, d); e != nil {
		return nil, e
	}
	return d, nil
}
func (c *RolloutCoordinator) ReconcileRollout(ctx context.Context, app *apps.Application, topology []apps.ClusterTopology) error {
	s := app.Spec.RolloutStrategy
	if s == nil {
		return nil
	}
	if e := s.Validate(app.Spec.Workload); e != nil {
		return e
	}
	if e := s.ValidateTargets(topology); e != nil {
		return e
	}
	a := c.Adapters[s.Provider]
	if a == nil {
		return fmt.Errorf("unsupported provider %s", s.Provider)
	}
	targets := map[string]RolloutTarget{}
	var errs []error
	// Acquire and preflight EVERY target before the first real write.
	for _, t := range topology {
		if _, exists := targets[t.Name]; exists {
			errs = append(errs, fmt.Errorf("duplicate Placement target %s", t.Name))
			continue
		}
		if err := rollout.ValidateTargetCanary(s, t.Replicas); err != nil {
			errs = append(errs, fmt.Errorf("preflight %s: %w", t.Name, err))
			continue
		}
		cli, e := c.ClientManager.GetClient(ctx, t.Name)
		if e != nil {
			errs = append(errs, fmt.Errorf("%s: %w", t.Name, e))
			continue
		}
		target := RolloutTarget{Client: cli, Cluster: t.Name, Replicas: t.Replicas}
		if a.RequiresDesiredDeployment() {
			build := c.Desired
			if build == nil {
				build = buildDesiredDeployment
			}
			target.Desired, e = build(ctx, app, t, cli)
			if e != nil {
				errs = append(errs, e)
				continue
			}
		}
		targets[t.Name] = target
		if e = a.Preflight(ctx, app, target); e != nil {
			errs = append(errs, fmt.Errorf("preflight %s: %w", t.Name, e))
		}
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	order := make([]string, 0, len(topology))
	for _, t := range topology {
		order = append(order, t.Name)
	}
	sequential := s.ClusterOrder != nil && s.ClusterOrder.Mode == apps.ClusterOrderSequential
	if sequential {
		order = s.ClusterOrder.Clusters
	}
	for _, name := range order {
		(&RolloutStatusAggregator{}).updateClusterRolloutStatus(app, name, &apps.RolloutStatus{Phase: apps.RolloutPhasePending, Message: "Waiting for rollout execution"})
	}
	for _, name := range order {
		target := targets[name]
		if e := a.Reconcile(ctx, app, target); e != nil {
			errs = append(errs, fmt.Errorf("reconcile %s: %w", name, e))
			(&RolloutStatusAggregator{}).updateClusterRolloutStatus(app, name, &apps.RolloutStatus{Phase: apps.RolloutPhaseFailed, Message: e.Error()})
			if sequential {
				break
			}
			continue
		}
		if !a.OwnsCanonicalWorkload() {
			if gate, ok := a.(workloadActivationGate); ok {
				ready, err := gate.WorkloadReady(ctx, app, target)
				if err != nil {
					errs = append(errs, fmt.Errorf("workload readiness %s: %w", name, err))
					(&RolloutStatusAggregator{}).updateClusterRolloutStatus(app, name, &apps.RolloutStatus{Phase: apps.RolloutPhaseFailed, Message: err.Error()})
					if sequential {
						break
					}
					continue
				}
				if !ready {
					(&RolloutStatusAggregator{}).updateClusterRolloutStatus(app, name, &apps.RolloutStatus{Phase: apps.RolloutPhasePending, Message: "Waiting for rollout provider to observe the current plan"})
					if sequential {
						break
					}
					continue
				}
			}
			if c.ApplyWorkload != nil {
				if err := c.ApplyWorkload(ctx, app, target); err != nil {
					errs = append(errs, fmt.Errorf("workload %s: %w", name, err))
					(&RolloutStatusAggregator{}).updateClusterRolloutStatus(app, name, &apps.RolloutStatus{Phase: apps.RolloutPhaseFailed, Message: err.Error()})
					if sequential {
						break
					}
					continue
				}
			}
		}
		status, e := a.Observe(ctx, app, target)
		if e != nil && !apierrors.IsNotFound(e) {
			errs = append(errs, fmt.Errorf("observe %s: %w", name, e))
			status = &apps.RolloutStatus{Phase: apps.RolloutPhaseFailed, Message: e.Error()}
		}
		if status != nil {
			(&RolloutStatusAggregator{}).updateClusterRolloutStatus(app, name, status)
		}
		if sequential && (e != nil || status == nil || status.Phase != apps.RolloutPhaseSucceeded) {
			break
		}
	}
	return errors.Join(errs...)
}
func (c *RolloutCoordinator) DeleteRollout(ctx context.Context, app *apps.Application, clusters []string) error {
	var errs []error
	if len(c.Adapters) == 0 {
		errs = append(errs, fmt.Errorf("no rollout adapters registered"))
	}
	previous := apps.RolloutProvider(app.Annotations[lastRolloutProviderKey])
	if previous != "" && c.Adapters[previous] == nil {
		errs = append(errs, fmt.Errorf("missing cleanup adapter %s", previous))
	}
	if app.Spec.RolloutStrategy != nil && c.Adapters[app.Spec.RolloutStrategy.Provider] == nil {
		errs = append(errs, fmt.Errorf("missing cleanup adapter %s", app.Spec.RolloutStrategy.Provider))
	}
	for _, name := range clusters {
		cli, e := c.ClientManager.GetClient(ctx, name)
		if e != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, e))
			continue
		}
		t := RolloutTarget{Client: cli, Cluster: name}
		// All injected providers are inspected to preserve cleanup coverage.
		for _, provider := range registeredRolloutProviders(c.Adapters) {
			a := c.Adapters[provider]
			if a == nil {
				errs = append(errs, fmt.Errorf("missing cleanup adapter %s", provider))
				continue
			}
			if e = a.Delete(ctx, app, t); e != nil {
				errs = append(errs, fmt.Errorf("%s/%s: %w", name, provider, e))
			}
		}
	}
	return errors.Join(errs...)
}

func registeredRolloutProviders(adapters map[apps.RolloutProvider]RolloutAdapter) []apps.RolloutProvider {
	providers := make([]apps.RolloutProvider, 0, len(adapters))
	for provider := range adapters {
		providers = append(providers, provider)
	}
	sort.Slice(providers, func(i, j int) bool { return string(providers[i]) < string(providers[j]) })
	return providers
}
