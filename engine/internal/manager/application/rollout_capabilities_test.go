package application

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"

	apps "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	storage "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

// Lifecycle mechanics are recorded, while capability decisions come from the
// local double. This also proves coordination does not branch on provider ID.
type capabilityProbe struct {
	RolloutAdapter
	events     *[]string
	wantsState bool
}

func (a *capabilityProbe) Preflight(_ context.Context, _ *apps.Application, target RolloutTarget) error {
	*a.events = append(*a.events, "preflight")
	if a.RequiresDesiredDeployment() && target.Desired == nil {
		panic("provider did not receive desired Deployment")
	}
	if !a.RequiresDesiredDeployment() && target.Desired != nil {
		panic("unrequested Deployment builder ran")
	}
	return nil
}
func (a *capabilityProbe) Reconcile(context.Context, *apps.Application, RolloutTarget) error {
	*a.events = append(*a.events, "rollout")
	return nil
}
func (a *capabilityProbe) Observe(context.Context, *apps.Application, RolloutTarget) (*apps.RolloutStatus, error) {
	*a.events = append(*a.events, "observe")
	return &apps.RolloutStatus{Phase: apps.RolloutPhaseSucceeded}, nil
}
func (a *capabilityProbe) OwnedState(context.Context, *apps.Application, RolloutTarget) (bool, error) {
	*a.events = append(*a.events, "state")
	return a.wantsState, nil
}

func TestCoordinatorUsesInjectedProviderWorkloadCapabilities(t *testing.T) {
	for _, provider := range []apps.RolloutProvider{apps.RolloutProviderKruise, apps.RolloutProviderKumquat} {
		for _, swap := range []bool{false, true} {
			t.Run(string(provider)+map[bool]string{false: "", true: "-swapped"}[swap], func(t *testing.T) {
				app := rolloutApp()
				app.Spec.RolloutStrategy.Provider = provider
				actual := RolloutAdapter(&stubRolloutAdapter{})
				if provider == apps.RolloutProviderKumquat {
					actual = &stubRolloutAdapter{needsDeployment: true, ownsWorkload: true}
				}
				if swap {
					if actual.OwnsCanonicalWorkload() {
						actual = &stubRolloutAdapter{}
					} else {
						actual = &stubRolloutAdapter{needsDeployment: true, ownsWorkload: true}
					}
				}
				events := []string{}
				probe := &capabilityProbe{RolloutAdapter: actual, events: &events}
				cm := &mockClientManager{clients: map[string]client.Client{"a": fake.NewClientBuilder().Build()}}
				c := NewRolloutCoordinator(cm, map[apps.RolloutProvider]RolloutAdapter{provider: probe})
				c.Desired = func(context.Context, *apps.Application, apps.ClusterTopology, client.Client) (*appsv1.Deployment, error) {
					events = append(events, "desired")
					return &appsv1.Deployment{}, nil
				}
				c.ApplyWorkload = func(context.Context, *apps.Application, RolloutTarget) error {
					events = append(events, "canonical")
					return nil
				}
				require.NoError(t, c.ReconcileRollout(context.Background(), app, []apps.ClusterTopology{{Name: "a", Replicas: 4}}))
				if actual.OwnsCanonicalWorkload() {
					require.Equal(t, []string{"desired", "preflight", "rollout", "observe"}, events)
				} else {
					require.Equal(t, []string{"preflight", "rollout", "canonical", "observe"}, events)
				}
			})
		}
	}
}
func TestControllerUsesCanonicalWorkloadOwnershipCapability(t *testing.T) {
	for _, provider := range []apps.RolloutProvider{apps.RolloutProviderKruise, apps.RolloutProviderKumquat} {
		t.Run(string(provider), func(t *testing.T) {
			app := rolloutApp()
			ensureTestApplicationIdentity(app)
			app.Spec.Template = toRaw(&corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "new"}}}})
			target := RolloutTarget{Client: fake.NewClientBuilder().WithScheme(setupScheme()).Build()}
			app.Spec.RolloutStrategy.Provider = provider
			writes := 0
			cli := interceptor.NewClient(target.Client.(client.WithWatch), interceptor.Funcs{Patch: func(context.Context, client.WithWatch, client.Object, client.Patch, ...client.PatchOption) error {
				writes++
				return nil
			}})
			hub := fake.NewClientBuilder().WithScheme(setupScheme()).WithObjects(app.DeepCopy()).WithStatusSubresource(&apps.Application{}).Build()
			r := &ApplicationReconciler{Client: hub, Scheme: setupScheme(), RolloutCoordinator: newTestCoordinator(nil)}
			require.NoError(t, hub.Get(context.Background(), client.ObjectKeyFromObject(app), app))
			require.NoError(t, r.reconcileWorkload(context.Background(), cli, app, &storage.ManagedCluster{}, 0))
			if provider == apps.RolloutProviderKumquat {
				require.Zero(t, writes)
			} else {
				require.Equal(t, 1, writes)
			}
		})
	}
}
func TestNoStrategyQueriesEveryInjectedProviderState(t *testing.T) {
	app := rolloutApp()
	app.Spec.RolloutStrategy = nil
	events := []string{}
	falseState := &capabilityProbe{RolloutAdapter: &stubRolloutAdapter{}, events: &events}
	trueState := &capabilityProbe{RolloutAdapter: &stubRolloutAdapter{needsDeployment: true, ownsWorkload: true}, events: &events, wantsState: true}
	cli := fake.NewClientBuilder().WithScheme(setupScheme()).Build()
	r := &ApplicationReconciler{Client: cli, RolloutCoordinator: NewRolloutCoordinator(nil, map[apps.RolloutProvider]RolloutAdapter{apps.RolloutProviderKumquat: falseState, apps.RolloutProviderKruise: trueState})}
	require.ErrorContains(t, r.reconcileWorkload(context.Background(), cli, app, &storage.ManagedCluster{}, 0), "rollout cleanup required")
	require.Equal(t, []string{"state", "state"}, events)
	// Even a no-longer-selected provider's state blocks an ordinary write.
	require.Empty(t, app.Spec.Template.Raw)
}
