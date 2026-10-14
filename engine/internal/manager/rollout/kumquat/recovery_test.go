package kumquat

import (
	"context"
	"errors"
	"fmt"
	"testing"

	contract "github.com/fize/kumquat/engine/internal/manager/rollout"
	apps "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func TestNativeBlueGreenDeleteRetainsRecoveryAcrossRestart(t *testing.T) {
	for _, operation := range []string{"Get", "Update"} {
		t.Run(operation, func(t *testing.T) {
			ctx := context.Background()
			app, target, a := nativeFixture(t)
			app.Spec.RolloutStrategy.Type = apps.RolloutTypeBlueGreen
			app.Spec.RolloutStrategy.Canary = nil
			app.Spec.RolloutStrategy.BlueGreen = &apps.BlueGreenStrategy{ActiveService: "active", PreviewService: "preview", PromotionPolicy: apps.PromotionManual}
			for _, name := range []string{"active", "preview"} {
				require.NoError(t, target.Client.Create(ctx, &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: app.Namespace, Annotations: map[string]string{contract.RoutingAuthorizationKey: contract.RoutingAuthorization(app)}}, Spec: corev1.ServiceSpec{Selector: map[string]string{"app": "demo"}}}))
			}
			nativeTick(t, a, app, target)
			nativeTick(t, a, app, target)
			nativeMarkReady(t, target, nativeName(app, "-candidate"))
			nativeTick(t, a, app, target)
			nativeTick(t, a, app, target)
			canonical := nativeGet(t, target, app.Name)
			recovery := canonical.Annotations[nativeStateKey]
			require.NotEmpty(t, recovery)
			fault := true
			intercepted := interceptor.NewClient(target.Client.(client.WithWatch), interceptor.Funcs{
				Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
					if _, ok := obj.(*corev1.Service); ok && key.Name == "active" && operation == "Get" && fault {
						fault = false
						return fmt.Errorf("transient Service Get")
					}
					return c.Get(ctx, key, obj, opts...)
				},
				Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
					if _, ok := obj.(*corev1.Service); ok && obj.GetName() == "active" && operation == "Update" && fault {
						fault = false
						return fmt.Errorf("transient Service Update")
					}
					return c.Update(ctx, obj, opts...)
				},
			})
			err := a.Delete(ctx, app, contract.Target{Client: intercepted})
			require.ErrorContains(t, err, "transient Service "+operation)
			require.True(t, errors.Is(err, contract.ErrRecoveryRequired))
			require.Equal(t, recovery, nativeGet(t, target, app.Name).Annotations[nativeStateKey])
			require.NoError(t, target.Client.Get(ctx, client.ObjectKey{Name: nativeName(app, "-candidate"), Namespace: app.Namespace}, &appsv1.Deployment{}))
			fresh := &KumquatAdapter{}
			require.NoError(t, fresh.Delete(ctx, app, target))
			for _, name := range []string{"active", "preview"} {
				svc := &corev1.Service{}
				require.NoError(t, target.Client.Get(ctx, client.ObjectKey{Name: name, Namespace: app.Namespace}, svc))
				require.Equal(t, map[string]string{"app": "demo"}, svc.Spec.Selector)
				require.False(t, contract.Owns(svc, app))
			}
			require.Empty(t, nativeGet(t, target, app.Name).Annotations[nativeStateKey])
			require.True(t, apierrors.IsNotFound(target.Client.Get(ctx, client.ObjectKey{Name: nativeName(app, "-candidate"), Namespace: app.Namespace}, &appsv1.Deployment{})))
		})
	}
}
func TestNativeOwnedStateAfterStrategyRemoval(t *testing.T) {
	for _, typ := range []apps.RolloutType{apps.RolloutTypeCanary, apps.RolloutTypeBlueGreen} {
		t.Run(string(typ), func(t *testing.T) {
			app, target, a := nativeFixture(t)
			require.True(t, a.RequiresDesiredDeployment())
			require.True(t, a.OwnsCanonicalWorkload())
			if typ == apps.RolloutTypeBlueGreen {
				app.Spec.RolloutStrategy.Type = typ
				app.Spec.RolloutStrategy.Canary = nil
				app.Spec.RolloutStrategy.BlueGreen = &apps.BlueGreenStrategy{ActiveService: "active", PromotionPolicy: apps.PromotionManual}
				require.NoError(t, target.Client.Create(context.Background(), &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "active", Namespace: app.Namespace, Annotations: map[string]string{contract.RoutingAuthorizationKey: contract.RoutingAuthorization(app)}}, Spec: corev1.ServiceSpec{Selector: map[string]string{"app": "demo"}}}))
			}
			nativeTick(t, a, app, target)
			nativeTick(t, a, app, target)
			app.Spec.RolloutStrategy = nil
			exists, err := (&KumquatAdapter{}).OwnedState(context.Background(), app, target)
			require.NoError(t, err)
			require.True(t, exists)
		})
	}
}
func TestNativeForgedBusinessLabelsCannotAuthorizeRouting(t *testing.T) {
	app, target, a := nativeFixture(t)
	app.Spec.RolloutStrategy.Type = apps.RolloutTypeBlueGreen
	app.Spec.RolloutStrategy.Canary = nil
	app.Spec.RolloutStrategy.BlueGreen = &apps.BlueGreenStrategy{ActiveService: "active", PromotionPolicy: apps.PromotionAutomatic}
	svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "active", Namespace: app.Namespace, Labels: map[string]string{"kumquat.io/application-id": app.Labels["kumquat.io/application-id"], "kumquat.io/workspace-id": app.Labels["kumquat.io/workspace-id"], "app.kubernetes.io/managed-by": "kumquat"}}, Spec: corev1.ServiceSpec{Selector: map[string]string{"app": "demo"}}}
	require.NoError(t, target.Client.Create(context.Background(), svc))
	writes := 0
	target.Client = interceptor.NewClient(target.Client.(client.WithWatch), interceptor.Funcs{Create: func(context.Context, client.WithWatch, client.Object, ...client.CreateOption) error {
		writes++
		return nil
	}, Update: func(context.Context, client.WithWatch, client.Object, ...client.UpdateOption) error {
		writes++
		return nil
	}})
	require.ErrorContains(t, a.Preflight(context.Background(), app, target), "not authorized")
	require.ErrorContains(t, a.Reconcile(context.Background(), app, target), "not authorized")
	require.Zero(t, writes)
}
