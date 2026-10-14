package kumquat

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	contract "github.com/fize/kumquat/engine/internal/manager/rollout"
	apps "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	storage "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
	kumlabels "github.com/fize/kumquat/engine/pkg/util/labels"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func nativeFixture(t *testing.T) (*apps.Application, contract.Target, *KumquatAdapter) {
	t.Helper()
	app := rolloutApp()
	ensureTestApplicationIdentity(app)
	app.Spec.RolloutStrategy.Provider = apps.RolloutProviderKumquat
	n := int32(4)
	app.Spec.Replicas = &n
	app.Spec.Selector = &metav1.LabelSelector{MatchLabels: map[string]string{"app": "demo"}}
	raw, e := json.Marshal(corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "demo"}}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "nginx:new"}}}})
	require.NoError(t, e)
	app.Spec.Template = runtime.RawExtension{Raw: raw}
	c := fake.NewClientBuilder().WithScheme(setupTestScheme()).WithStatusSubresource(&appsv1.Deployment{}).Build()
	desired, e := fixtureDeployment(app)
	require.NoError(t, e)
	stable := desired.DeepCopy()
	stable.Spec.Template.Spec.Containers[0].Image = "nginx:old"
	stable.Spec.Template.Labels[nativeRevisionLabel] = revision(stable)
	stable.Status = appsv1.DeploymentStatus{Replicas: n, ReadyReplicas: n, AvailableReplicas: n, UpdatedReplicas: n}
	require.NoError(t, c.Create(context.Background(), stable))
	require.NoError(t, c.Status().Update(context.Background(), stable))
	return app, contract.Target{Client: c, Cluster: "edge", Desired: desired}, &KumquatAdapter{DryRun: func(context.Context, client.Client, *appsv1.Deployment) error { return nil }}
}
func nativeTick(t *testing.T, a *KumquatAdapter, app *apps.Application, target contract.Target) {
	t.Helper()
	require.NoError(t, a.Reconcile(context.Background(), app, target))
}
func nativeGet(t *testing.T, target contract.Target, name string) *appsv1.Deployment {
	t.Helper()
	d := &appsv1.Deployment{}
	require.NoError(t, target.Client.Get(context.Background(), client.ObjectKey{Name: name, Namespace: "default"}, d))
	return d
}
func nativeMarkReady(t *testing.T, target contract.Target, name string) {
	t.Helper()
	d := nativeGet(t, target, name)
	n := *d.Spec.Replicas
	d.Status = appsv1.DeploymentStatus{ObservedGeneration: d.Generation, Replicas: n, UpdatedReplicas: n, ReadyReplicas: n, AvailableReplicas: n}
	require.NoError(t, target.Client.Status().Update(context.Background(), d))
}
func TestNativeCanaryReadinessManualPromotionAndRestart(t *testing.T) {
	app, target, a := nativeFixture(t)
	yes := true
	app.Spec.RolloutStrategy.Canary.Steps[0].Pause = &apps.RolloutPause{Manual: &yes}
	require.NoError(t, a.Preflight(context.Background(), app, target))
	nativeTick(t, a, app, target)
	nativeTick(t, a, app, target)
	stable := nativeGet(t, target, app.Name)
	require.Equal(t, "nginx:old", stable.Spec.Template.Spec.Containers[0].Image)
	require.Equal(t, int32(4), *stable.Spec.Replicas)
	candidateName := nativeName(app, "-candidate")
	require.Equal(t, int32(1), *nativeGet(t, target, candidateName).Spec.Replicas)
	nativeMarkReady(t, target, candidateName)
	nativeTick(t, a, app, target)
	status, e := a.Observe(context.Background(), app, target)
	require.NoError(t, e)
	require.Equal(t, apps.RolloutPhasePaused, status.Phase)
	require.Equal(t, int32(3), *nativeGet(t, target, app.Name).Spec.Replicas)
	// A fresh adapter resumes from persisted progress and remains paused.
	a = &KumquatAdapter{}
	nativeTick(t, a, app, target)
	approved := int32(1)
	app.Spec.RolloutStrategy.Control = &apps.RolloutControl{ApprovedStep: &approved}
	nativeTick(t, a, app, target)
	nativeTick(t, a, app, target)
	require.Equal(t, int32(4), *nativeGet(t, target, candidateName).Spec.Replicas)
	require.Equal(t, "nginx:old", nativeGet(t, target, app.Name).Spec.Template.Spec.Containers[0].Image)
	nativeMarkReady(t, target, candidateName)
	nativeTick(t, a, app, target)
	require.Equal(t, "nginx:new", nativeGet(t, target, app.Name).Spec.Template.Spec.Containers[0].Image)
	// Canonical readiness gates removal of the candidate.
	stable = nativeGet(t, target, app.Name)
	stable.Status.AvailableReplicas = 0
	require.NoError(t, target.Client.Status().Update(context.Background(), stable))
	nativeTick(t, a, app, target)
	require.NotNil(t, nativeGet(t, target, candidateName))
	nativeMarkReady(t, target, app.Name)
	nativeTick(t, a, app, target)
	status, e = a.Observe(context.Background(), app, target)
	require.NoError(t, e)
	require.Equal(t, apps.RolloutPhaseSucceeded, status.Phase)
	require.True(t, apierrors.IsNotFound(target.Client.Get(context.Background(), client.ObjectKey{Name: candidateName, Namespace: "default"}, &appsv1.Deployment{})))
	nativeTick(t, a, app, target)
	require.True(t, apierrors.IsNotFound(target.Client.Get(context.Background(), client.ObjectKey{Name: candidateName, Namespace: "default"}, &appsv1.Deployment{})))
}
func TestNativeTimedPauseAndControlPause(t *testing.T) {
	app, target, a := nativeFixture(t)
	now := time.Date(2026, 10, 13, 1, 0, 0, 0, time.UTC)
	a.Now = func() time.Time { return now }
	duration := int32(60)
	app.Spec.RolloutStrategy.Canary.Steps[0].Pause = &apps.RolloutPause{DurationSeconds: &duration}
	nativeTick(t, a, app, target)
	nativeTick(t, a, app, target)
	nativeMarkReady(t, target, nativeName(app, "-candidate"))
	nativeTick(t, a, app, target)
	now = now.Add(59 * time.Second)
	a = &KumquatAdapter{Now: func() time.Time { return now }}
	nativeTick(t, a, app, target)
	p, e := getProgress(nativeGet(t, target, app.Name))
	require.NoError(t, e)
	require.Equal(t, int32(0), p.Step)
	app.Spec.RolloutStrategy.Control = &apps.RolloutControl{Paused: true}
	now = now.Add(2 * time.Second)
	nativeTick(t, a, app, target)
	p, e = getProgress(nativeGet(t, target, app.Name))
	require.NoError(t, e)
	require.Equal(t, int32(0), p.Step)
	app.Spec.RolloutStrategy.Control.Paused = false
	nativeTick(t, a, app, target)
	p, e = getProgress(nativeGet(t, target, app.Name))
	require.NoError(t, e)
	require.Equal(t, int32(1), p.Step)
}
func TestNativeBlueGreenManualDelayedCleanup(t *testing.T) {
	app, target, a := nativeFixture(t)
	now := time.Date(2026, 10, 13, 1, 0, 0, 0, time.UTC)
	a.Now = func() time.Time { return now }
	delay := int32(30)
	s := app.Spec.RolloutStrategy
	s.Type = apps.RolloutTypeBlueGreen
	s.Canary = nil
	s.BlueGreen = &apps.BlueGreenStrategy{ActiveService: "active", PreviewService: "preview", PromotionPolicy: apps.PromotionManual, ScaleDownDelaySeconds: &delay}
	for _, name := range []string{"active", "preview"} {
		require.NoError(t, target.Client.Create(context.Background(), &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default", Annotations: map[string]string{contract.RoutingAuthorizationKey: contract.RoutingAuthorization(app)}}, Spec: corev1.ServiceSpec{Selector: map[string]string{"app": "demo"}, Ports: []corev1.ServicePort{{Port: 80}}}}))
	}
	require.NoError(t, a.Preflight(context.Background(), app, target))
	nativeTick(t, a, app, target)
	nativeTick(t, a, app, target)
	nativeMarkReady(t, target, nativeName(app, "-candidate"))
	nativeTick(t, a, app, target)
	nativeTick(t, a, app, target)
	status, e := a.Observe(context.Background(), app, target)
	require.NoError(t, e)
	require.Equal(t, apps.RolloutPhasePaused, status.Phase)
	active := &corev1.Service{}
	require.NoError(t, target.Client.Get(context.Background(), client.ObjectKey{Name: "active", Namespace: "default"}, active))
	oldRev := active.Spec.Selector[nativeRevisionLabel]
	require.NotEqual(t, revision(target.Desired), oldRev)
	approved := int32(1)
	s.Control = &apps.RolloutControl{ApprovedStep: &approved}
	nativeTick(t, a, app, target)
	require.NoError(t, target.Client.Get(context.Background(), client.ObjectKey{Name: "active", Namespace: "default"}, active))
	require.Equal(t, revision(target.Desired), active.Spec.Selector[nativeRevisionLabel])
	require.Equal(t, "nginx:old", nativeGet(t, target, app.Name).Spec.Template.Spec.Containers[0].Image)
	now = now.Add(29 * time.Second)
	a = &KumquatAdapter{Now: func() time.Time { return now }}
	nativeTick(t, a, app, target)
	require.Equal(t, "nginx:old", nativeGet(t, target, app.Name).Spec.Template.Spec.Containers[0].Image)
	now = now.Add(2 * time.Second)
	nativeTick(t, a, app, target)
	require.Equal(t, "nginx:new", nativeGet(t, target, app.Name).Spec.Template.Spec.Containers[0].Image)
	nativeMarkReady(t, target, app.Name)
	nativeTick(t, a, app, target)
	status, e = a.Observe(context.Background(), app, target)
	require.NoError(t, e)
	require.Equal(t, apps.RolloutPhaseSucceeded, status.Phase)
	require.NoError(t, a.Delete(context.Background(), app, target))
	require.NoError(t, target.Client.Get(context.Background(), client.ObjectKey{Name: "active", Namespace: "default"}, active))
	require.Equal(t, map[string]string{"app": "demo"}, active.Spec.Selector)
}
func TestNativeInitialAutomaticAndForeignCleanup(t *testing.T) {
	app, target, a := nativeFixture(t)
	require.NoError(t, target.Client.Delete(context.Background(), nativeGet(t, target, app.Name)))
	nativeTick(t, a, app, target)
	nativeMarkReady(t, target, app.Name)
	nativeTick(t, a, app, target)
	s, e := a.Observe(context.Background(), app, target)
	require.NoError(t, e)
	require.Equal(t, apps.RolloutPhaseSucceeded, s.Phase)
	foreign := copyDeployment(app, target.Desired, nativeName(app, "-candidate"), revision(target.Desired), 1)
	foreign.Labels[contract.OwnerLabel] = "other"
	require.NoError(t, target.Client.Create(context.Background(), foreign))
	require.ErrorContains(t, a.Delete(context.Background(), app, target), "foreign")
	require.NotNil(t, nativeGet(t, target, foreign.Name))
}

func TestNativeDeleteRejectsForeignCanonicalProgress(t *testing.T) {
	app, target, a := nativeFixture(t)
	ctx := context.Background()
	foreign := nativeGet(t, target, app.Name)
	if foreign.Labels == nil {
		foreign.Labels = map[string]string{}
	}
	if foreign.Annotations == nil {
		foreign.Annotations = map[string]string{}
	}
	foreign.Labels[contract.OwnerLabel] = "another-application-uid"
	foreign.Annotations[contract.ApplicationAnnotation] = "default/another-application"
	p, err := json.Marshal(nativeProgress{ActiveService: "active", ActiveSelector: map[string]string{"app": "forged"}})
	require.NoError(t, err)
	foreign.Annotations[nativeStateKey] = string(p)
	require.NoError(t, target.Client.Update(ctx, foreign))

	service := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name: "active", Namespace: app.Namespace,
			Labels:      map[string]string{contract.OwnerLabel: string(app.UID)},
			Annotations: map[string]string{contract.ApplicationAnnotation: app.Namespace + "/" + app.Name},
		},
		Spec: corev1.ServiceSpec{Selector: map[string]string{"app": "original"}},
	}
	require.NoError(t, target.Client.Create(ctx, service))

	owned, err := a.OwnedState(ctx, app, target)
	require.NoError(t, err)
	require.False(t, owned, "foreign canonical progress must not count as Application-owned state")
	require.NoError(t, a.Delete(ctx, app, target))

	got := &corev1.Service{}
	require.NoError(t, target.Client.Get(ctx, client.ObjectKeyFromObject(service), got))
	require.Equal(t, service.Spec.Selector, got.Spec.Selector)
	require.Equal(t, service.Labels[contract.OwnerLabel], got.Labels[contract.OwnerLabel])
	require.Equal(t, service.Annotations[contract.ApplicationAnnotation], got.Annotations[contract.ApplicationAnnotation])
}

func TestNativeDeleteRecoversServicesFromOwnedCanonicalProgress(t *testing.T) {
	app, target, a := nativeFixture(t)
	ctx := context.Background()
	canonical := nativeGet(t, target, app.Name)
	ownedDeployment(app, canonical)
	p, err := json.Marshal(nativeProgress{ActiveService: "active", ActiveSelector: map[string]string{"app": "restored"}})
	require.NoError(t, err)
	if canonical.Annotations == nil {
		canonical.Annotations = map[string]string{}
	}
	canonical.Annotations[nativeStateKey] = string(p)
	require.NoError(t, target.Client.Update(ctx, canonical))

	service := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name: "active", Namespace: app.Namespace,
			Labels:      map[string]string{contract.OwnerLabel: string(app.UID)},
			Annotations: map[string]string{contract.ApplicationAnnotation: app.Namespace + "/" + app.Name},
		},
		Spec: corev1.ServiceSpec{Selector: map[string]string{"app": "currently-routed"}},
	}
	require.NoError(t, target.Client.Create(ctx, service))
	require.NoError(t, a.Delete(ctx, app, target))

	got := &corev1.Service{}
	require.NoError(t, target.Client.Get(ctx, client.ObjectKeyFromObject(service), got))
	require.Equal(t, map[string]string{"app": "restored"}, got.Spec.Selector)
	require.NotContains(t, got.Labels, contract.OwnerLabel)
	require.NotContains(t, got.Annotations, contract.ApplicationAnnotation)
}

func TestNativeFailedReadinessAndInvalidState(t *testing.T) {
	app, target, a := nativeFixture(t)
	stable := nativeGet(t, target, app.Name)
	stable.Status.Conditions = []appsv1.DeploymentCondition{{Type: appsv1.DeploymentProgressing, Status: corev1.ConditionFalse, Reason: "ProgressDeadlineExceeded", Message: "pods failed"}}
	require.NoError(t, target.Client.Status().Update(context.Background(), stable))
	require.ErrorContains(t, a.Reconcile(context.Background(), app, target), "readiness failed")
	s, e := a.Observe(context.Background(), app, target)
	require.Error(t, e)
	require.Equal(t, apps.RolloutPhaseFailed, s.Phase)
}

func TestNativeAcceptsServerDefaultedCandidate(t *testing.T) {
	app, target, a := nativeFixture(t)
	nativeTick(t, a, app, target)
	nativeTick(t, a, app, target)
	candidate := nativeGet(t, target, nativeName(app, "-candidate"))
	candidate.Spec.Template.Spec.RestartPolicy = corev1.RestartPolicyAlways
	candidate.Spec.Template.Spec.DNSPolicy = corev1.DNSClusterFirst
	candidate.Spec.Template.Spec.Containers[0].ImagePullPolicy = corev1.PullIfNotPresent
	require.NoError(t, target.Client.Update(context.Background(), candidate))
	nativeTick(t, a, app, target)
}

func TestNativeBlueGreenAutomaticAndFinalizerCleanup(t *testing.T) {
	app, target, a := nativeFixture(t)
	s := app.Spec.RolloutStrategy
	s.Type = apps.RolloutTypeBlueGreen
	s.Canary = nil
	s.BlueGreen = &apps.BlueGreenStrategy{ActiveService: "active", PromotionPolicy: apps.PromotionAutomatic}
	require.NoError(t, target.Client.Create(context.Background(), &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "active", Namespace: "default", Annotations: map[string]string{contract.RoutingAuthorizationKey: contract.RoutingAuthorization(app)}}, Spec: corev1.ServiceSpec{Selector: map[string]string{"app": "demo"}, Ports: []corev1.ServicePort{{Port: 80}}}}))
	require.NoError(t, a.Preflight(context.Background(), app, target))
	nativeTick(t, a, app, target)
	nativeTick(t, a, app, target)
	nativeMarkReady(t, target, nativeName(app, "-candidate"))
	nativeTick(t, a, app, target)
	nativeTick(t, a, app, target)
	require.Equal(t, "nginx:new", nativeGet(t, target, app.Name).Spec.Template.Spec.Containers[0].Image)
	candidate := nativeGet(t, target, nativeName(app, "-candidate"))
	candidate.Finalizers = []string{"test/hold"}
	require.NoError(t, target.Client.Update(context.Background(), candidate))
	nativeMarkReady(t, target, app.Name)
	require.ErrorContains(t, a.Reconcile(context.Background(), app, target), "cleanup pending")
	p, err := getProgress(nativeGet(t, target, app.Name))
	require.NoError(t, err)
	require.NotEqual(t, apps.RolloutPhaseSucceeded, p.Phase)
	candidate = nativeGet(t, target, candidate.Name)
	candidate.Finalizers = nil
	require.NoError(t, target.Client.Update(context.Background(), candidate))
	a = &KumquatAdapter{}
	nativeTick(t, a, app, target)
	status, err := a.Observe(context.Background(), app, target)
	require.NoError(t, err)
	require.Equal(t, apps.RolloutPhaseSucceeded, status.Phase)
}
func TestNativeRejectsUnsupportedInputsBeforeWrites(t *testing.T) {
	app, target, a := nativeFixture(t)
	app.Spec.Workload.Kind = "StatefulSet"
	require.Error(t, a.Preflight(context.Background(), app, target))
	app.Spec.Workload.Kind = "Deployment"
	app.Spec.RolloutStrategy.ProviderConfig = &apps.RolloutProviderConfig{}
	require.Error(t, a.Preflight(context.Background(), app, target))
	app.Spec.RolloutStrategy.ProviderConfig = nil
	app.Spec.RolloutStrategy.Canary.Steps[0].Replicas = intstr.FromInt(5)
	require.ErrorContains(t, a.Preflight(context.Background(), app, target), "exceed")
	require.True(t, apierrors.IsNotFound(target.Client.Get(context.Background(), client.ObjectKey{Name: nativeName(app, "-candidate"), Namespace: "default"}, &appsv1.Deployment{})))
}

func TestNativeZeroDurationPauseAdvancesImmediately(t *testing.T) {
	app, target, a := nativeFixture(t)
	zero := int32(0)
	app.Spec.RolloutStrategy.Canary.Steps[0].Pause = &apps.RolloutPause{DurationSeconds: &zero}
	nativeTick(t, a, app, target)
	nativeTick(t, a, app, target)
	nativeMarkReady(t, target, nativeName(app, "-candidate"))
	nativeTick(t, a, app, target)
	p, err := getProgress(nativeGet(t, target, app.Name))
	require.NoError(t, err)
	require.Equal(t, int32(1), p.Step)
	require.Equal(t, apps.RolloutPhaseProgressing, p.Phase)
}

func TestNativeCleanupDoesNotRecreateCandidateAfterRestart(t *testing.T) {
	app, target, a := nativeFixture(t)
	nativeTick(t, a, app, target)
	nativeTick(t, a, app, target)
	name := nativeName(app, "-candidate")
	nativeMarkReady(t, target, name)
	nativeTick(t, a, app, target)
	nativeTick(t, a, app, target)
	nativeMarkReady(t, target, name)
	nativeTick(t, a, app, target)
	nativeMarkReady(t, target, app.Name)
	require.NoError(t, target.Client.Delete(context.Background(), nativeGet(t, target, name)))
	creates := 0
	target.Client = interceptor.NewClient(target.Client.(client.WithWatch), interceptor.Funcs{Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
		creates++
		return c.Create(ctx, obj, opts...)
	}})
	a = &KumquatAdapter{}
	nativeTick(t, a, app, target)
	require.Zero(t, creates, "recovery after deletion must not recreate a candidate")
	s, err := a.Observe(context.Background(), app, target)
	require.NoError(t, err)
	require.Equal(t, apps.RolloutPhaseSucceeded, s.Phase)
}

func TestNativeBlueGreenIsolatesActiveBeforeCandidateWarmupAndRestart(t *testing.T) {
	app, target, a := nativeFixture(t)
	ctx := context.Background()
	s := app.Spec.RolloutStrategy
	s.Type = apps.RolloutTypeBlueGreen
	s.Canary = nil
	s.BlueGreen = &apps.BlueGreenStrategy{ActiveService: "active", PromotionPolicy: apps.PromotionManual}
	service := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "active", Namespace: app.Namespace, Annotations: map[string]string{contract.RoutingAuthorizationKey: contract.RoutingAuthorization(app)}}, Spec: corev1.ServiceSpec{Selector: map[string]string{"app": "demo"}}}
	require.NoError(t, target.Client.Create(ctx, service))
	stable := nativeGet(t, target, app.Name)
	delete(stable.Spec.Template.Labels, nativeRevisionLabel)
	stable.Generation = 2
	stable.Status.ObservedGeneration = 1
	require.NoError(t, target.Client.Update(ctx, stable))
	require.NoError(t, target.Client.Status().Update(ctx, stable))
	nativeTick(t, a, app, target)
	nativeTick(t, a, app, target)
	candidate := &appsv1.Deployment{}
	require.True(t, apierrors.IsNotFound(target.Client.Get(ctx, client.ObjectKey{Name: nativeName(app, "-candidate"), Namespace: app.Namespace}, candidate)))
	nativeTick(t, &KumquatAdapter{}, app, target)
	require.True(t, apierrors.IsNotFound(target.Client.Get(ctx, client.ObjectKey{Name: nativeName(app, "-candidate"), Namespace: app.Namespace}, candidate)))
	nativeMarkReady(t, target, app.Name)
	nativeTick(t, &KumquatAdapter{}, app, target)
	candidate = nativeGet(t, target, nativeName(app, "-candidate"))
	require.Positive(t, *candidate.Spec.Replicas)
	require.NoError(t, target.Client.Get(ctx, client.ObjectKeyFromObject(service), service))
	require.Equal(t, nativeGet(t, target, app.Name).Spec.Template.Labels[nativeRevisionLabel], service.Spec.Selector[nativeRevisionLabel])
	require.NotEqual(t, candidate.Spec.Template.Labels[nativeRevisionLabel], service.Spec.Selector[nativeRevisionLabel])
	nativeTick(t, &KumquatAdapter{}, app, target)
	require.NoError(t, target.Client.Get(ctx, client.ObjectKeyFromObject(service), service))
	require.NotEqual(t, candidate.Spec.Template.Labels[nativeRevisionLabel], service.Spec.Selector[nativeRevisionLabel])
}

func TestNativeRejectsUnauthorizedRoutingWithoutWrites(t *testing.T) {
	for _, crossApplication := range []bool{false, true} {
		t.Run(fmt.Sprint(crossApplication), func(t *testing.T) {
			app, target, a := nativeFixture(t)
			s := app.Spec.RolloutStrategy
			s.Type = apps.RolloutTypeBlueGreen
			s.Canary = nil
			s.BlueGreen = &apps.BlueGreenStrategy{ActiveService: "active", PromotionPolicy: apps.PromotionAutomatic}
			svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "active", Namespace: app.Namespace}, Spec: corev1.ServiceSpec{Selector: map[string]string{"app": "demo"}}}
			if crossApplication {
				svc.Labels = map[string]string{contract.OwnerLabel: "another-uid"}
				svc.Annotations = map[string]string{contract.ApplicationAnnotation: "default/another"}
			}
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
		})
	}
}
func setupTestScheme() *runtime.Scheme {
	s := runtime.NewScheme()
	_ = apps.AddToScheme(s)
	_ = storage.AddToScheme(s)
	_ = corev1.AddToScheme(s)
	_ = appsv1.AddToScheme(s)
	return s
}

func rolloutApp() *apps.Application {
	n := int32(4)
	return &apps.Application{ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "default", UID: types.UID("application-uid")}, Spec: apps.ApplicationSpec{Replicas: &n, Workload: apps.WorkloadGVK{APIVersion: "apps/v1", Kind: "Deployment"}, RolloutStrategy: &apps.RolloutStrategy{Provider: apps.RolloutProviderKruise, Type: apps.RolloutTypeCanary, Canary: &apps.CanaryStrategy{Steps: []apps.CanaryStep{{Replicas: intstr.FromString("20%")}, {Replicas: intstr.FromString("100%")}}}}}}
}
func ensureTestApplicationIdentity(app *apps.Application) {
	if app.UID == "" {
		app.UID = types.UID("test-" + app.Name)
	}
	if app.Labels == nil {
		app.Labels = map[string]string{}
	}
	app.Labels[kumlabels.ApplicationIDKey] = "application_test"
	app.Labels[kumlabels.WorkspaceIDKey] = "workspace_test"
}

func fixtureDeployment(app *apps.Application) (*appsv1.Deployment, error) {
	template := corev1.PodTemplateSpec{}
	if err := json.Unmarshal(app.Spec.Template.Raw, &template); err != nil {
		return nil, err
	}
	for key, value := range kumlabels.ImmutablePodIdentity(app) {
		template.Labels[key] = value
	}
	d := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: app.Name, Namespace: app.Namespace}, Spec: appsv1.DeploymentSpec{Replicas: app.Spec.Replicas, Selector: app.Spec.Selector.DeepCopy(), Template: template}}
	kumlabels.CopyBusinessIdentity(d, app)
	return d, nil
}
