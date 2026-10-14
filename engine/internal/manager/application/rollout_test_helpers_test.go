package application

import (
	"context"
	"testing"

	"github.com/fize/kumquat/engine/internal/manager/cluster"
	apps "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	clusterv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

type stubRolloutAdapter struct {
	needsDeployment, ownsWorkload bool
	preflight                     func(context.Context, *apps.Application, RolloutTarget) error
	reconcile                     func(context.Context, *apps.Application, RolloutTarget) error
	observe                       func(context.Context, *apps.Application, RolloutTarget) (*apps.RolloutStatus, error)
	delete                        func(context.Context, *apps.Application, RolloutTarget) error
	state                         func(context.Context, *apps.Application, RolloutTarget) (bool, error)
}

func (a *stubRolloutAdapter) RequiresDesiredDeployment() bool { return a.needsDeployment }
func (a *stubRolloutAdapter) OwnsCanonicalWorkload() bool     { return a.ownsWorkload }
func (a *stubRolloutAdapter) Preflight(c context.Context, p *apps.Application, t RolloutTarget) error {
	if a.preflight != nil {
		return a.preflight(c, p, t)
	}
	return nil
}
func (a *stubRolloutAdapter) Reconcile(c context.Context, p *apps.Application, t RolloutTarget) error {
	if a.reconcile != nil {
		return a.reconcile(c, p, t)
	}
	return nil
}
func (a *stubRolloutAdapter) Observe(c context.Context, p *apps.Application, t RolloutTarget) (*apps.RolloutStatus, error) {
	if a.observe != nil {
		return a.observe(c, p, t)
	}
	return &apps.RolloutStatus{Phase: apps.RolloutPhaseInitial}, nil
}
func (a *stubRolloutAdapter) Delete(c context.Context, p *apps.Application, t RolloutTarget) error {
	if a.delete != nil {
		return a.delete(c, p, t)
	}
	return nil
}
func (a *stubRolloutAdapter) OwnedState(c context.Context, p *apps.Application, t RolloutTarget) (bool, error) {
	if a.state != nil {
		return a.state(c, p, t)
	}
	return false, nil
}
func newTestCoordinator(cm clientManager) *RolloutCoordinator {
	return NewRolloutCoordinator(cm, map[apps.RolloutProvider]RolloutAdapter{apps.RolloutProviderKruise: &stubRolloutAdapter{}, apps.RolloutProviderKumquat: &stubRolloutAdapter{needsDeployment: true, ownsWorkload: true}})
}
func newTestStatusAggregator(cm clientManager) *RolloutStatusAggregator {
	c := newTestCoordinator(cm)
	return NewRolloutStatusAggregator(cm, c.Adapters)
}
func rolloutApp() *apps.Application {
	n := int32(4)
	return &apps.Application{ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "default", UID: types.UID("application-uid")}, Spec: apps.ApplicationSpec{Replicas: &n, Workload: apps.WorkloadGVK{APIVersion: "apps/v1", Kind: "Deployment"}, RolloutStrategy: &apps.RolloutStrategy{Provider: apps.RolloutProviderKruise, Type: apps.RolloutTypeCanary, Canary: &apps.CanaryStrategy{Steps: []apps.CanaryStep{{Replicas: intstr.FromString("20%")}, {Replicas: intstr.FromString("100%")}}}}}}
}

func rolloutControllerFixture(t *testing.T, app *apps.Application, targets map[string]client.Client) *ApplicationReconciler {
	t.Helper()
	objs := []client.Object{app, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "creds", Namespace: "kumquat-system"}, Data: map[string][]byte{"token": []byte("token")}}}
	for name := range targets {
		objs = append(objs, &clusterv1alpha1.ManagedCluster{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: clusterv1alpha1.ManagedClusterSpec{ConnectionMode: clusterv1alpha1.ClusterConnectionModeHub, APIServer: "https://" + name, SecretRef: &corev1.LocalObjectReference{Name: "creds"}}})
	}
	hub := fake.NewClientBuilder().WithScheme(setupScheme()).WithObjects(objs...).WithStatusSubresource(&apps.Application{}).Build()
	cm := cluster.NewClientManager(hub, nil, "kumquat-system")
	cm.ClientCreator = func(cfg *rest.Config, _ client.Options) (client.Client, error) {
		return targets[cfg.Host[len("https://"):]], nil
	}
	r := &ApplicationReconciler{Client: hub, Scheme: setupScheme(), ClientManager: cm, RolloutCoordinator: newTestCoordinator(cm), RolloutStatusAggr: newTestStatusAggregator(cm)}
	return r
}
