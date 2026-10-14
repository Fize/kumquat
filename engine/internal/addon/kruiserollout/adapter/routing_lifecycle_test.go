package adapter

import (
	"context"
	"testing"

	contract "github.com/fize/kumquat/engine/internal/manager/rollout"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func TestKruiseInventoriedCustomAPIDisappearanceCleanup(t *testing.T) {
	ctx := context.Background()
	app, c, _, _ := routingCleanupFixture(t)
	app.Spec.RolloutStrategy.ProviderConfig.Kruise.Patches[0].Value.Raw = []byte(`[{"customNetworkRefs":[{"apiVersion":"routing.example.io/v1","kind":"NetworkRoute","name":"custom"}]}]`)
	custom := &unstructured.Unstructured{Object: map[string]interface{}{"apiVersion": "routing.example.io/v1", "kind": "NetworkRoute", "metadata": map[string]interface{}{"name": "custom", "namespace": app.Namespace, "uid": "custom-uid", "annotations": map[string]interface{}{contract.RoutingAuthorizationKey: contract.RoutingAuthorization(app)}}}}
	require.NoError(t, c.Create(ctx, custom))
	a := testKruiseAdapter(t, app)
	require.NoError(t, a.Reconcile(ctx, app, contract.Target{Client: c, Cluster: "a", Replicas: 4}))
	records, err := a.Claims.records(ctx, app, "a")
	require.NoError(t, err)
	require.Len(t, records, 2)
	gone := interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
		if obj.GetObjectKind().GroupVersionKind().Kind == "NetworkRoute" {
			return &meta.NoKindMatchError{GroupKind: schema.GroupKind{Group: "routing.example.io", Kind: "NetworkRoute"}}
		}
		return c.Get(ctx, key, obj, opts...)
	}})
	// Recovery uses the authoritative Hub journal even after the Rollout/API vanish.
	u := NewRolloutBuilder().BuildEmptyRollout(app)
	require.NoError(t, c.Delete(ctx, u))
	fresh := &KruiseAdapter{Claims: a.Claims}
	require.NoError(t, fresh.Delete(ctx, app, contract.Target{Client: gone, Cluster: "a"}))
	has, err := fresh.Claims.Has(ctx, app, "a")
	require.NoError(t, err)
	require.False(t, has)
}
func TestKruiseForgedBusinessLabelsCannotAuthorizeRouting(t *testing.T) {
	app, c, svc, _ := routingCleanupFixture(t)
	delete(svc.Annotations, contract.RoutingAuthorizationKey)
	svc.Labels = map[string]string{"kumquat.io/application-id": app.Labels["kumquat.io/application-id"], "kumquat.io/workspace-id": app.Labels["kumquat.io/workspace-id"], "app.kubernetes.io/managed-by": "kumquat"}
	require.NoError(t, c.Update(context.Background(), svc))
	writes := 0
	guard := interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{Create: func(context.Context, client.WithWatch, client.Object, ...client.CreateOption) error {
		writes++
		return nil
	}, Update: func(context.Context, client.WithWatch, client.Object, ...client.UpdateOption) error {
		writes++
		return nil
	}})
	a := testKruiseAdapter(t, app)
	target := contract.Target{Client: guard, Cluster: "a", Replicas: 4}
	require.ErrorContains(t, a.Preflight(context.Background(), app, target), "not authorized")
	require.ErrorContains(t, a.Reconcile(context.Background(), app, target), "not authorized")
	require.Zero(t, writes)
}
