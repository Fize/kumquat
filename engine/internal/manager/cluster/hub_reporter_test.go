package cluster

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fize/kumquat/engine/internal/clusterstatus"
	clusterv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
	"github.com/stretchr/testify/assert"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func observedStatus() clusterstatus.Status {
	return clusterstatus.Status{
		Resources:         []clusterv1alpha1.ResourceSummary{{Name: "default", Allocatable: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("4")}}},
		Nodes:             []clusterv1alpha1.NodeSummary{{Name: "default", TotalNum: 1, ReadyNum: 1}},
		KubernetesVersion: "v1.29.2",
	}
}

func reporterClient(t *testing.T, objs ...client.Object) client.Client {
	t.Helper()
	return fake.NewClientBuilder().WithScheme(newClusterScheme(t)).WithObjects(objs...).WithStatusSubresource(objs...).Build()
}

func TestHubStatusReporterEnsureBeforeStart(t *testing.T) {
	h := &HubStatusReporter{}
	assert.False(t, h.Ensure("remote"))
	assert.False(t, h.Running("remote"))
}

// A heartbeat publishes the agent's status fields and leaves the state to
// the reconciler.
func TestHubStatusReporterBeatPublishesStatus(t *testing.T) {
	cl := reporterClient(t, remoteHubCluster(clusterv1alpha1.ClusterPending, nil))
	h := &HubStatusReporter{Client: cl, Observe: func(context.Context, string) (clusterstatus.Status, error) { return observedStatus(), nil }}
	assert.False(t, h.beat(context.Background(), "remote"))

	var got clusterv1alpha1.ManagedCluster
	assert.NoError(t, cl.Get(context.Background(), types.NamespacedName{Name: "remote"}, &got))
	assert.NotNil(t, got.Status.LastKeepAliveTime)
	assert.Equal(t, "v1.29.2", got.Status.KubernetesVersion)
	assert.Len(t, got.Status.ResourceSummary, 1)
	assert.Equal(t, 1, got.Status.NodeSummary[0].ReadyNum)
	assert.Equal(t, clusterv1alpha1.ClusterPending, got.Status.State)
}

func TestHubStatusReporterFailedBeatPublishesNothing(t *testing.T) {
	cl := reporterClient(t, remoteHubCluster(clusterv1alpha1.ClusterReady, nil))
	h := &HubStatusReporter{Client: cl, Observe: func(context.Context, string) (clusterstatus.Status, error) {
		return clusterstatus.Status{}, errors.New("unreachable")
	}}
	assert.False(t, h.beat(context.Background(), "remote"))

	var got clusterv1alpha1.ManagedCluster
	assert.NoError(t, cl.Get(context.Background(), types.NamespacedName{Name: "remote"}, &got))
	assert.Nil(t, got.Status.LastKeepAliveTime)
	assert.Empty(t, got.Status.ResourceSummary)
}

func TestHubStatusReporterBeatsEveryIntervalUntilStopped(t *testing.T) {
	var beats atomic.Int32
	h := &HubStatusReporter{
		Client:   reporterClient(t, remoteHubCluster(clusterv1alpha1.ClusterReady, nil)),
		Interval: 10 * time.Millisecond,
		Observe: func(context.Context, string) (clusterstatus.Status, error) {
			beats.Add(1)
			return observedStatus(), nil
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = h.Start(ctx) }()
	assert.Eventually(t, func() bool { return h.Ensure("remote") }, time.Second, time.Millisecond)
	assert.Eventually(t, func() bool { return beats.Load() >= 3 }, time.Second, time.Millisecond)

	h.Stop("remote")
	assert.False(t, h.Running("remote"))
	time.Sleep(30 * time.Millisecond)
	stopped := beats.Load()
	time.Sleep(50 * time.Millisecond)
	assert.Equal(t, stopped, beats.Load(), "no heartbeat after Stop")
}

func TestHubStatusReporterGoroutineExitsWhenClusterDeleted(t *testing.T) {
	h := &HubStatusReporter{
		Client:   reporterClient(t),
		Interval: 10 * time.Millisecond,
		Observe:  func(context.Context, string) (clusterstatus.Status, error) { return observedStatus(), nil },
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = h.Start(ctx) }()
	assert.Eventually(t, func() bool { return h.Ensure("gone") }, time.Second, time.Millisecond)
	assert.Eventually(t, func() bool { return !h.Running("gone") }, time.Second, time.Millisecond)
}

func TestHubStatusReporterStopsAllWithManager(t *testing.T) {
	h := &HubStatusReporter{Observe: func(ctx context.Context, _ string) (clusterstatus.Status, error) {
		<-ctx.Done()
		return clusterstatus.Status{}, ctx.Err()
	}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = h.Start(ctx); close(done) }()
	assert.Eventually(t, func() bool { return h.Ensure("a") && h.Ensure("b") }, time.Second, time.Millisecond)
	cancel()
	<-done
	assert.False(t, h.Running("a"))
	assert.False(t, h.Running("b"))
	assert.False(t, h.Ensure("c"))
}
