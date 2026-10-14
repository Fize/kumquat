package application

import (
	"context"
	"testing"

	apps "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

type registryProbe struct {
	recordingAdapter
	name    string
	present bool
}

func (a *registryProbe) OwnedState(context.Context, *apps.Application, RolloutTarget) (bool, error) {
	*a.events = append(*a.events, "state:"+a.name)
	return a.present, nil
}
func (a *registryProbe) Delete(context.Context, *apps.Application, RolloutTarget) error {
	*a.events = append(*a.events, "delete:"+a.name)
	return nil
}

func TestCustomRegisteredProvidersParticipateInCleanupAndTransition(t *testing.T) {
	for _, operation := range []string{"delete", "transition"} {
		t.Run(operation, func(t *testing.T) {
			ctx := context.Background()
			app := rolloutApp()
			app.Spec.RolloutStrategy = nil
			app.Status.AppliedClusters = []string{"a"}
			app.Annotations = map[string]string{lastRolloutProviderKey: "zeta"}
			target := fake.NewClientBuilder().WithScheme(setupScheme()).Build()
			r := rolloutControllerFixture(t, app, map[string]client.Client{"a": target})
			hub := r.Client
			cm := r.ClientManager
			events := []string{}
			alpha := &registryProbe{recordingAdapter: recordingAdapter{events: &events}, name: "alpha"}
			zeta := &registryProbe{recordingAdapter: recordingAdapter{events: &events}, name: "zeta", present: true}
			adapters := map[apps.RolloutProvider]RolloutAdapter{"zeta": zeta, "alpha": alpha}
			require.Equal(t, []apps.RolloutProvider{"alpha", "zeta"}, registeredRolloutProviders(adapters))
			c := NewRolloutCoordinator(cm, adapters)
			if operation == "delete" {
				require.NoError(t, c.DeleteRollout(ctx, app, []string{"a"}))
				require.Equal(t, []string{"delete:alpha", "delete:zeta"}, events)
			} else {
				r.RolloutCoordinator = c
				r.APIReader = hub
				require.NoError(t, r.reconcileRolloutTransition(ctx, app))
				require.Equal(t, []string{"state:alpha", "state:zeta", "delete:zeta"}, events)
				got := &apps.Application{}
				require.NoError(t, hub.Get(ctx, client.ObjectKeyFromObject(app), got))
				require.Empty(t, got.Annotations[lastRolloutProviderKey])
			}
		})
	}
}
func TestIncompleteRegistryCannotFinishTransitionOrDeletion(t *testing.T) {
	for _, scenario := range []string{"empty", "missing-previous", "nil-previous", "missing-current"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := context.Background()
			app := rolloutApp()
			app.Spec.RolloutStrategy = nil
			app.Finalizers = []string{ApplicationFinalizer}
			app.Status.AppliedClusters = []string{"a"}
			app.Annotations = map[string]string{lastRolloutProviderKey: "zeta"}
			target := fake.NewClientBuilder().WithScheme(setupScheme()).Build()
			r := rolloutControllerFixture(t, app, map[string]client.Client{"a": target})
			hub := r.Client
			cm := r.ClientManager
			require.NoError(t, hub.Get(ctx, client.ObjectKeyFromObject(app), app))
			events := []string{}
			alpha := &registryProbe{recordingAdapter: recordingAdapter{events: &events}, name: "alpha"}
			adapters := map[apps.RolloutProvider]RolloutAdapter{"alpha": alpha}
			if scenario == "empty" {
				adapters = nil
			}
			if scenario == "nil-previous" {
				adapters["zeta"] = nil
			}
			if scenario == "missing-current" {
				app.Spec.RolloutStrategy = rolloutApp().Spec.RolloutStrategy
				delete(app.Annotations, lastRolloutProviderKey)
				require.NoError(t, hub.Update(ctx, app))
			}
			c := NewRolloutCoordinator(cm, adapters)
			r.RolloutCoordinator = c
			r.APIReader = hub
			require.Error(t, r.reconcileRolloutTransition(ctx, app))
			require.Empty(t, events)
			got := &apps.Application{}
			require.NoError(t, hub.Get(ctx, client.ObjectKeyFromObject(app), got))
			require.Equal(t, app.Annotations[lastRolloutProviderKey], got.Annotations[lastRolloutProviderKey])
			require.Contains(t, got.Finalizers, ApplicationFinalizer)
			require.Error(t, c.DeleteRollout(ctx, app, []string{"a"}))
			if scenario != "empty" {
				require.Equal(t, []string{"delete:alpha"}, events, "other registered cleanup still runs")
			}
		})
	}
}
