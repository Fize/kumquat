package adapter

import (
	"context"
	"reflect"
	"testing"

	contract "github.com/fize/kumquat/engine/internal/manager/rollout"
	apps "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func TestKruiseObservationRequiresCurrentPlanAndWorkload(t *testing.T) {
	ctx := context.Background()
	app := rolloutApp()
	u, err := NewRolloutBuilder().BuildRollout(app, "a")
	require.NoError(t, err)
	u.SetGeneration(1)
	u.Object["status"] = map[string]interface{}{"phase": "Healthy", "observedGeneration": int64(1), "canaryStatus": map[string]interface{}{"observedWorkloadGeneration": int64(1)}}
	n := int32(4)
	d := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: app.Name, Namespace: app.Namespace, Generation: 1}, Spec: appsv1.DeploymentSpec{Replicas: &n}, Status: appsv1.DeploymentStatus{ObservedGeneration: 1}}
	c := fake.NewClientBuilder().WithScheme(setupTestScheme()).WithObjects(u, d).WithStatusSubresource(&appsv1.Deployment{}).WithInterceptorFuncs(interceptor.Funcs{Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
		if desired, ok := obj.(*unstructured.Unstructured); ok && desired.GetKind() == "Rollout" {
			live := NewRolloutBuilder().BuildEmptyRollout(app)
			if err := c.Get(ctx, client.ObjectKeyFromObject(live), live); err != nil {
				return err
			}
			if !reflect.DeepEqual(live.Object["spec"], desired.Object["spec"]) {
				desired.SetGeneration(live.GetGeneration() + 1)
			}
		}
		return c.Update(ctx, obj, opts...)
	}}).Build()
	a := testKruiseAdapter(t, app)
	require.False(t, a.RequiresDesiredDeployment())
	require.False(t, a.OwnsCanonicalWorkload())
	target := contract.Target{Client: c, Cluster: "a", Replicas: 4}
	app.Spec.RolloutStrategy.Canary.Steps[0].Replicas = intstr.FromString("30%")
	require.NoError(t, a.Reconcile(ctx, app, target))
	s, err := a.Observe(ctx, app, target)
	require.NoError(t, err)
	require.Equal(t, apps.RolloutPhaseProgressing, s.Phase)
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(u), u))
	require.Equal(t, int64(2), u.GetGeneration())
	u.Object["status"].(map[string]interface{})["observedGeneration"] = int64(2)
	require.NoError(t, c.Update(ctx, u))
	s, err = a.Observe(ctx, app, target)
	require.NoError(t, err)
	require.Equal(t, apps.RolloutPhaseSucceeded, s.Phase)
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(d), d))
	d.Generation = 2
	require.NoError(t, c.Update(ctx, d))
	s, err = a.Observe(ctx, app, target)
	require.NoError(t, err)
	require.Equal(t, apps.RolloutPhaseProgressing, s.Phase)
	d.Status.ObservedGeneration = 2
	require.NoError(t, c.Status().Update(ctx, d))
	s, err = a.Observe(ctx, app, target)
	require.NoError(t, err)
	require.Equal(t, apps.RolloutPhaseProgressing, s.Phase, "provider has not observed the workload")
	require.NoError(t, unstructured.SetNestedField(u.Object, int64(2), "status", "canaryStatus", "observedWorkloadGeneration"))
	require.NoError(t, c.Update(ctx, u))
	s, err = a.Observe(ctx, app, target)
	require.NoError(t, err)
	require.Equal(t, apps.RolloutPhaseSucceeded, s.Phase)
}
