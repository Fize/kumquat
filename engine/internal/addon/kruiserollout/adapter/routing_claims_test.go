package adapter

import (
	"context"
	"fmt"
	"strings"
	"testing"

	contract "github.com/fize/kumquat/engine/internal/manager/rollout"
	apps "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func TestRoutingJournalRejectsUntrustedOrInvalidAuthority(t *testing.T) {
	for _, scenario := range []string{"caller-forged", "missing-token", "wrong-app-uid", "canonical-gvk", "candidate-gvk", "duplicate"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := context.Background()
			app, c, svc, _ := routingCleanupFixture(t)
			adapter := testKruiseAdapter(t, app)
			require.NoError(t, adapter.Reconcile(ctx, app, contract.Target{Client: c, Cluster: "a", Replicas: 4}))
			hub := &apps.Application{}
			require.NoError(t, adapter.Claims.Client.Get(ctx, client.ObjectKeyFromObject(app), hub))
			claim := hub.Status.RoutingClaims[0]
			if scenario == "caller-forged" {
				// Caller-supplied status cannot mint an additional target claim.
				forged := claim
				forged.Name = "forged"
				app.Status.RoutingClaims = append(app.Status.RoutingClaims, forged)
				records, err := adapter.Claims.records(ctx, app, "a")
				require.NoError(t, err)
				require.Len(t, records, 2)
				return
			}
			switch scenario {
			case "missing-token":
				hub.Status.RoutingClaims[0].Token = ""
			case "wrong-app-uid":
				hub.Status.RoutingClaims[0].ApplicationUID = "old-app"
			case "canonical-gvk", "candidate-gvk":
				hub.Status.RoutingClaims[0].APIVersion = "apps/v1"
				hub.Status.RoutingClaims[0].Kind = "Deployment"
				hub.Status.RoutingClaims[0].Name = app.Name
				if scenario == "candidate-gvk" {
					hub.Status.RoutingClaims[0].Name = app.Name + "-candidate"
				}
			case "duplicate":
				hub.Status.RoutingClaims = append(hub.Status.RoutingClaims, claim)
			}
			require.NoError(t, adapter.Claims.Client.Status().Update(ctx, hub))
			writes := 0
			guard := interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
				writes++
				return c.Update(ctx, obj, opts...)
			}})
			require.Error(t, adapter.Delete(ctx, app, contract.Target{Client: guard, Cluster: "a"}))
			require.Zero(t, writes)
			require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(svc), svc))
			require.True(t, contract.Owns(svc, app))
		})
	}
}
func TestRoutingCleanupRequiresTokenAndPreservesReplacement(t *testing.T) {
	for _, scenario := range []string{"missing", "wrong", "replacement"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := context.Background()
			app, c, svc, _ := routingCleanupFixture(t)
			adapter := testKruiseAdapter(t, app)
			require.NoError(t, adapter.Reconcile(ctx, app, contract.Target{Client: c, Cluster: "a", Replicas: 4}))
			require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(svc), svc))
			annotations := svc.Annotations
			if scenario == "replacement" {
				require.NoError(t, c.Delete(ctx, svc))
				svc.ResourceVersion = ""
				svc.UID = "replacement"
				require.NoError(t, c.Create(ctx, svc))
			} else {
				if scenario == "missing" {
					delete(annotations, routingClaimKey)
				} else {
					annotations[routingClaimKey] = strings.Repeat("b", 64)
				}
				require.NoError(t, c.Update(ctx, svc))
			}
			err := adapter.Delete(ctx, app, contract.Target{Client: c, Cluster: "a"})
			if scenario == "replacement" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, "token")
				has, err := adapter.Claims.Has(ctx, app, "a")
				require.NoError(t, err)
				require.True(t, has)
			}
			require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(svc), svc))
			require.True(t, contract.Owns(svc, app))
		})
	}
}
func TestRoutingRetirementRemovalRestartAndConflict(t *testing.T) {
	ctx := context.Background()
	app, c, svc, ingress := routingCleanupFixture(t)
	adapter := testKruiseAdapter(t, app)
	// Canary routing is optional, so the second plan can remove every reference.
	app.Spec.RolloutStrategy.Type = apps.RolloutTypeCanary
	app.Spec.RolloutStrategy.BlueGreen = nil
	app.Spec.RolloutStrategy.Canary = &apps.CanaryStrategy{Steps: []apps.CanaryStep{{Replicas: intstr.FromString("100%")}}}
	app.Spec.RolloutStrategy.ProviderConfig.Kruise.Patches[0].Path = "/spec/strategy/canary/trafficRoutings"
	app.Spec.RolloutStrategy.ProviderConfig.Kruise.Patches[0].Value.Raw = []byte(`[{"service":"active","ingress":{"name":"route"}}]`)
	require.NoError(t, adapter.Reconcile(ctx, app, contract.Target{Client: c, Cluster: "a", Replicas: 4}))
	app.Spec.RolloutStrategy.ProviderConfig = nil
	require.NoError(t, adapter.Reconcile(ctx, app, contract.Target{Client: c, Cluster: "a", Replicas: 4}))
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(svc), svc))
	require.True(t, contract.Owns(svc, app))
	u := NewRolloutBuilder().BuildEmptyRollout(app)
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(u), u))
	u.Object["status"] = map[string]interface{}{"observedGeneration": u.GetGeneration()}
	require.NoError(t, c.Update(ctx, u))
	fail := true
	conflict := true
	broken := interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
		if obj.GetName() == "route" && fail {
			return fmt.Errorf("retirement transport failure")
		}
		if obj.GetName() == "active" && conflict {
			conflict = false
			return apierrors.NewConflict(schema.GroupResource{Resource: "services"}, obj.GetName(), fmt.Errorf("changed"))
		}
		return c.Update(ctx, obj, opts...)
	}})
	require.ErrorContains(t, adapter.Reconcile(ctx, app, contract.Target{Client: broken, Cluster: "a", Replicas: 4}), "retirement transport failure")
	records, err := adapter.Claims.records(ctx, app, "a")
	require.NoError(t, err)
	require.Len(t, records, 1)
	require.Equal(t, "route", records[0].Name)
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(svc), svc))
	require.False(t, contract.Owns(svc, app))
	fail = false
	fresh := &KruiseAdapter{Claims: &RoutingClaimStore{Client: adapter.Claims.Client, Reader: adapter.Claims.Reader}}
	require.NoError(t, fresh.Reconcile(ctx, app, contract.Target{Client: broken, Cluster: "a", Replicas: 4}))
	records, err = fresh.Claims.records(ctx, app, "a")
	require.NoError(t, err)
	require.Empty(t, records)
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(ingress), ingress))
	require.False(t, contract.Owns(ingress, app))
}

// Use the existing API's IntOrString constructor without accepting weight semantics.

func TestRoutingJournalConflictAndPreparedRestart(t *testing.T) {
	ctx := context.Background()
	app, c, svc, _ := routingCleanupFixture(t)
	store := testRoutingStore(t, app)
	obj := &unstructured.Unstructured{}
	obj.SetAPIVersion("v1")
	obj.SetKind("Service")
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(svc), obj))
	first := true
	source := interceptor.NewClient(store.Client.(client.WithWatch), interceptor.Funcs{SubResourceUpdate: func(ctx context.Context, cli client.Client, sub string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
		if first {
			first = false
			hub := &apps.Application{}
			require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(app), hub))
			hub.Status.AppliedClusters = []string{"fresh-status"}
			require.NoError(t, cli.Status().Update(ctx, hub))
			return apierrors.NewConflict(schema.GroupResource{Group: "apps.kumquat.io", Resource: "applications"}, app.Name, fmt.Errorf("concurrent status update"))
		}
		return cli.SubResource(sub).Update(ctx, obj, opts...)
	}})
	store.Client = source
	store.Reader = source
	desired, err := NewRolloutBuilder().BuildRollout(app, "a")
	require.NoError(t, err)
	records, err := store.prepare(ctx, app, contract.Target{Client: c, Cluster: "a"}, []*unstructured.Unstructured{obj}, planHash(desired))
	require.NoError(t, err)
	require.Len(t, records, 1)
	require.True(t, validDigest(records[0].Token))
	require.Equal(t, "Prepared", records[0].State)
	// Process restarts between durable prepare and the target write.
	fresh := &KruiseAdapter{Claims: &RoutingClaimStore{Client: source, Reader: source}}
	require.NoError(t, fresh.Reconcile(ctx, app, contract.Target{Client: c, Cluster: "a", Replicas: 4}))
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(svc), svc))
	require.Equal(t, records[0].Token, svc.Annotations[routingClaimKey])
	hub := &apps.Application{}
	require.NoError(t, source.Get(ctx, client.ObjectKeyFromObject(app), hub))
	require.Equal(t, []string{"fresh-status"}, hub.Status.AppliedClusters)
	require.NoError(t, fresh.Delete(ctx, app, contract.Target{Client: c, Cluster: "a"}))
	require.NoError(t, source.Get(ctx, client.ObjectKeyFromObject(app), hub))
	require.Empty(t, hub.Status.RoutingClaims)
	require.Equal(t, []string{"fresh-status"}, hub.Status.AppliedClusters)
}
