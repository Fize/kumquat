package application

import (
	"context"
	"errors"
	"fmt"
	"testing"

	apps "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	storage "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

type mockClientManager struct {
	clients map[string]client.Client
	err     error
}

func (m *mockClientManager) GetClient(ctx context.Context, name string) (client.Client, error) {
	if m.err != nil {
		return nil, m.err
	}
	if c := m.clients[name]; c != nil {
		return c, nil
	}
	return nil, fmt.Errorf("missing %s", name)
}
func setupTestScheme() *runtime.Scheme {
	s := runtime.NewScheme()
	_ = apps.AddToScheme(s)
	_ = storage.AddToScheme(s)
	_ = corev1.AddToScheme(s)
	_ = appsv1.AddToScheme(s)
	return s
}

type recordingAdapter struct {
	events        *[]string
	failPreflight string
	failReconcile bool
	phase         apps.RolloutStatusPhase
}

type gatedRecordingAdapter struct {
	*recordingAdapter
	ready map[string]bool
}

func (a *gatedRecordingAdapter) WorkloadReady(_ context.Context, _ *apps.Application, target RolloutTarget) (bool, error) {
	*a.events = append(*a.events, "ready:"+target.Cluster)
	return a.ready[target.Cluster], nil
}

func (a *recordingAdapter) Preflight(ctx context.Context, app *apps.Application, t RolloutTarget) error {
	*a.events = append(*a.events, "preflight:"+t.Cluster)
	if t.Cluster == a.failPreflight {
		return errors.New("unsupported provider")
	}
	return nil
}
func (a *recordingAdapter) Reconcile(ctx context.Context, app *apps.Application, t RolloutTarget) error {
	*a.events = append(*a.events, "write:"+t.Cluster)
	if a.failReconcile {
		return errors.New("write failed")
	}
	return nil
}
func (a *recordingAdapter) Observe(ctx context.Context, app *apps.Application, t RolloutTarget) (*apps.RolloutStatus, error) {
	return &apps.RolloutStatus{Phase: a.phase}, nil
}
func (a *recordingAdapter) Delete(ctx context.Context, app *apps.Application, t RolloutTarget) error {
	*a.events = append(*a.events, "delete:"+t.Cluster)
	if a.failReconcile {
		return errors.New("delete failed")
	}
	return nil
}
func TestCoordinatorPreflightsAllBeforeWrites(t *testing.T) {
	ctx := context.Background()
	app := rolloutApp()
	topo := []apps.ClusterTopology{{Name: "a", Replicas: 4}, {Name: "b", Replicas: 4}}
	cm := &mockClientManager{clients: map[string]client.Client{"a": fake.NewClientBuilder().Build(), "b": fake.NewClientBuilder().Build()}}
	c := newTestCoordinator(cm)
	events := []string{}
	a := &recordingAdapter{events: &events, failPreflight: "b", phase: apps.RolloutPhaseSucceeded}
	c.Adapters[apps.RolloutProviderKruise] = a
	require.Error(t, c.ReconcileRollout(ctx, app, topo))
	require.Equal(t, []string{"preflight:a", "preflight:b"}, events)
	events = nil
	a.failPreflight = ""
	app.Spec.RolloutStrategy.ClusterOrder = &apps.ClusterOrder{Mode: apps.ClusterOrderSequential, Clusters: []string{"b", "a"}}
	require.NoError(t, c.ReconcileRollout(ctx, app, topo))
	require.Equal(t, []string{"preflight:a", "preflight:b", "write:b", "write:a"}, events)
	events = nil
	a.phase = apps.RolloutPhaseProgressing
	require.NoError(t, c.ReconcileRollout(ctx, app, topo))
	require.Equal(t, []string{"preflight:a", "preflight:b", "write:b"}, events)
	events = nil
	app.Spec.RolloutStrategy.ClusterOrder = &apps.ClusterOrder{Mode: apps.ClusterOrderParallel}
	a.failReconcile = true
	err := c.ReconcileRollout(ctx, app, topo)
	require.Error(t, err)
	require.Contains(t, err.Error(), "a")
	require.Contains(t, err.Error(), "b")
	require.Contains(t, events, "write:a")
	require.Contains(t, events, "write:b")
	events = nil
	c.Adapters[apps.RolloutProviderKumquat] = a
	err = c.DeleteRollout(ctx, app, []string{"a", "b"})
	require.Error(t, err)
	require.Len(t, events, 4)
}
func TestCoordinatorRejectsResolvedCanaryDecreaseForEveryProvider(t *testing.T) {
	for _, provider := range []apps.RolloutProvider{apps.RolloutProviderKumquat, apps.RolloutProviderKruise} {
		t.Run(string(provider), func(t *testing.T) {
			app := rolloutApp()
			app.Spec.RolloutStrategy.Provider = provider
			app.Spec.RolloutStrategy.Canary.Steps = []apps.CanaryStep{{Replicas: intstr.FromString("100%")}, {Replicas: intstr.FromInt(2)}}
			c := newTestCoordinator(&mockClientManager{clients: map[string]client.Client{"a": fake.NewClientBuilder().Build(), "b": fake.NewClientBuilder().Build()}})
			events := []string{}
			c.Adapters[provider] = &recordingAdapter{events: &events}
			c.Desired = func(context.Context, *apps.Application, apps.ClusterTopology, client.Client) (*appsv1.Deployment, error) {
				return &appsv1.Deployment{}, nil
			}
			require.ErrorContains(t, c.ReconcileRollout(context.Background(), app, []apps.ClusterTopology{{Name: "a", Replicas: 2}, {Name: "b", Replicas: 4}}), "decrease")
			require.NotContains(t, events, "write:a")
			app.Spec.RolloutStrategy.Canary.Steps = []apps.CanaryStep{{Replicas: intstr.FromInt(5)}}
			require.ErrorContains(t, c.ReconcileRollout(context.Background(), app, []apps.ClusterTopology{{Name: "a", Replicas: 4}}), "exceed")
		})
	}
}
func (a *recordingAdapter) OwnedState(context.Context, *apps.Application, RolloutTarget) (bool, error) {
	return false, nil
}

func (a *recordingAdapter) RequiresDesiredDeployment() bool { return false }
func (a *recordingAdapter) OwnsCanonicalWorkload() bool     { return false }

func TestCoordinatorSequentialWaitsForObservedSuccess(t *testing.T) {
	ctx := context.Background()
	app := rolloutApp()
	app.Spec.RolloutStrategy.ClusterOrder = &apps.ClusterOrder{Mode: apps.ClusterOrderSequential, Clusters: []string{"a", "b"}}
	cm := &mockClientManager{clients: map[string]client.Client{"a": fake.NewClientBuilder().Build(), "b": fake.NewClientBuilder().Build()}}
	c := newTestCoordinator(cm)
	observed := map[string]bool{"b": true}
	writes := []string{}
	applied := map[string]bool{}
	c.Adapters[apps.RolloutProviderKruise] = &stubRolloutAdapter{observe: func(_ context.Context, _ *apps.Application, target RolloutTarget) (*apps.RolloutStatus, error) {
		phase := apps.RolloutPhaseProgressing
		if observed[target.Cluster] {
			phase = apps.RolloutPhaseSucceeded
		}
		return &apps.RolloutStatus{Phase: phase}, nil
	}}
	c.ApplyWorkload = func(_ context.Context, _ *apps.Application, target RolloutTarget) error {
		if !applied[target.Cluster] {
			writes = append(writes, target.Cluster)
			applied[target.Cluster] = true
		}
		return nil
	}
	topology := []apps.ClusterTopology{{Name: "b", Replicas: 4}, {Name: "a", Replicas: 4}}
	require.NoError(t, c.ReconcileRollout(ctx, app, topology))
	require.Equal(t, []string{"a"}, writes)
	observed["a"] = true
	require.NoError(t, c.ReconcileRollout(ctx, app, topology))
	require.Equal(t, []string{"a", "b"}, writes)
}

func TestCoordinatorSequentialStopsAfterReconcileFailure(t *testing.T) {
	ctx := context.Background()
	app := rolloutApp()
	app.Spec.RolloutStrategy.ClusterOrder = &apps.ClusterOrder{Mode: apps.ClusterOrderSequential, Clusters: []string{"a", "b"}}
	c := newTestCoordinator(&mockClientManager{clients: map[string]client.Client{"a": fake.NewClientBuilder().Build(), "b": fake.NewClientBuilder().Build()}})
	events := []string{}
	c.Adapters[apps.RolloutProviderKruise] = &recordingAdapter{events: &events, failReconcile: true, phase: apps.RolloutPhaseSucceeded}

	err := c.ReconcileRollout(ctx, app, []apps.ClusterTopology{{Name: "a", Replicas: 4}, {Name: "b", Replicas: 4}})
	require.ErrorContains(t, err, "reconcile a")
	require.Equal(t, []string{"preflight:a", "preflight:b", "write:a"}, events)
	phases := map[string]apps.RolloutStatusPhase{}
	for _, status := range app.Status.ClustersStatus {
		if status.Rollout != nil {
			phases[status.ClusterName] = status.Rollout.Phase
		}
	}
	require.Equal(t, apps.RolloutPhaseFailed, phases["a"])
	require.Equal(t, apps.RolloutPhasePending, phases["b"])
}

func TestCoordinatorWaitsForProviderBeforeApplyingWorkload(t *testing.T) {
	ctx := context.Background()
	app := rolloutApp()
	topology := []apps.ClusterTopology{{Name: "a", Replicas: 4}, {Name: "b", Replicas: 4}}
	cm := &mockClientManager{clients: map[string]client.Client{"a": fake.NewClientBuilder().Build(), "b": fake.NewClientBuilder().Build()}}
	c := newTestCoordinator(cm)
	events := []string{}
	adapter := &gatedRecordingAdapter{
		recordingAdapter: &recordingAdapter{events: &events, phase: apps.RolloutPhaseSucceeded},
		ready:            map[string]bool{},
	}
	c.Adapters[apps.RolloutProviderKruise] = adapter
	c.ApplyWorkload = func(_ context.Context, _ *apps.Application, target RolloutTarget) error {
		events = append(events, "apply:"+target.Cluster)
		return nil
	}

	require.NoError(t, c.ReconcileRollout(ctx, app, topology))
	require.Equal(t, []string{"preflight:a", "preflight:b", "write:a", "ready:a", "write:b", "ready:b"}, events)
	for _, status := range app.Status.ClustersStatus {
		require.Equal(t, apps.RolloutPhasePending, status.Rollout.Phase)
		require.Contains(t, status.Rollout.Message, "provider")
	}

	events = nil
	adapter.ready["a"] = true
	adapter.ready["b"] = true
	require.NoError(t, c.ReconcileRollout(ctx, app, topology))
	require.Equal(t, []string{"preflight:a", "preflight:b", "write:a", "ready:a", "apply:a", "write:b", "ready:b", "apply:b"}, events)
}

func TestCoordinatorSequentialStopsAtProviderActivationGate(t *testing.T) {
	ctx := context.Background()
	app := rolloutApp()
	app.Spec.RolloutStrategy.ClusterOrder = &apps.ClusterOrder{Mode: apps.ClusterOrderSequential, Clusters: []string{"a", "b"}}
	topology := []apps.ClusterTopology{{Name: "a", Replicas: 4}, {Name: "b", Replicas: 4}}
	cm := &mockClientManager{clients: map[string]client.Client{"a": fake.NewClientBuilder().Build(), "b": fake.NewClientBuilder().Build()}}
	c := newTestCoordinator(cm)
	events := []string{}
	adapter := &gatedRecordingAdapter{
		recordingAdapter: &recordingAdapter{events: &events, phase: apps.RolloutPhaseSucceeded},
		ready:            map[string]bool{"b": true},
	}
	c.Adapters[apps.RolloutProviderKruise] = adapter
	c.ApplyWorkload = func(_ context.Context, _ *apps.Application, target RolloutTarget) error {
		events = append(events, "apply:"+target.Cluster)
		return nil
	}

	require.NoError(t, c.ReconcileRollout(ctx, app, topology))
	require.Equal(t, []string{"preflight:a", "preflight:b", "write:a", "ready:a"}, events)

	events = nil
	adapter.ready["a"] = true
	require.NoError(t, c.ReconcileRollout(ctx, app, topology))
	require.Equal(t, []string{"preflight:a", "preflight:b", "write:a", "ready:a", "apply:a", "write:b", "ready:b", "apply:b"}, events)
}
func TestProviderStateBlocksOrdinaryWorkloadWrites(t *testing.T) {
	for _, typ := range []apps.RolloutType{apps.RolloutTypeCanary, apps.RolloutTypeBlueGreen} {
		t.Run(string(typ), func(t *testing.T) {
			app := rolloutApp()
			app.Spec.RolloutStrategy = nil
			d := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: app.Name, Namespace: app.Namespace}, Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "stable"}}}}}}
			writes := 0
			target := fake.NewClientBuilder().WithScheme(setupTestScheme()).WithObjects(d).WithInterceptorFuncs(interceptor.Funcs{Patch: func(context.Context, client.WithWatch, client.Object, client.Patch, ...client.PatchOption) error {
				writes++
				return nil
			}}).Build()
			r := &ApplicationReconciler{Client: fake.NewClientBuilder().WithScheme(setupScheme()).Build(), RolloutCoordinator: newTestCoordinator(nil)}
			r.RolloutCoordinator.Adapters[apps.RolloutProviderKumquat] = &stubRolloutAdapter{state: func(context.Context, *apps.Application, RolloutTarget) (bool, error) { return true, nil }}
			require.ErrorContains(t, r.reconcileWorkload(context.Background(), target, app, &storage.ManagedCluster{}, 0), "rollout cleanup required")
			require.Zero(t, writes)
			got := &appsv1.Deployment{}
			require.NoError(t, target.Get(context.Background(), client.ObjectKeyFromObject(d), got))
			require.Equal(t, d.Spec, got.Spec)
		})
	}
}
