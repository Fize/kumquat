package addon

import (
	"context"
	"fmt"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/release"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"testing"
)

type lifecycleHelm struct {
	err         error
	calls       []string
	onUninstall func() error
}

func (h *lifecycleHelm) InstallOrUpgrade(string, string, map[string]interface{}) (*release.Release, error) {
	return nil, fmt.Errorf("unexpected installation")
}
func (h *lifecycleHelm) Uninstall(name string) error {
	h.calls = append(h.calls, name)
	if h.onUninstall != nil {
		return h.onUninstall()
	}
	return h.err
}

func TestCleanupHelmReleaseWaitsForNamespaceAndIsIdempotent(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "owned-addon", Finalizers: []string{"test/hold"}, Annotations: map[string]string{OwnershipKey: "owned-release"}}}
	cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ns).Build()
	hc := &lifecycleHelm{err: fmt.Errorf("uninstall failed")}
	cfg := AddonConfig{Client: cli}
	err := CleanupHelmRelease(ctx, cfg, hc, "owned-release", ns.Name)
	require.ErrorContains(t, err, "uninstall failed")
	live := &corev1.Namespace{}
	require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(ns), live))
	require.True(t, live.DeletionTimestamp.IsZero(), "failed uninstall must preserve namespace and Helm recovery records")
	require.ErrorContains(t, CleanupHelmRelease(ctx, cfg, nil, "owned-release", ns.Name), "Helm client unavailable")
	require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(ns), live))
	require.True(t, live.DeletionTimestamp.IsZero())
	hc.err = nil
	require.ErrorContains(t, CleanupHelmRelease(ctx, cfg, hc, "owned-release", ns.Name), "namespace cleanup pending")
	require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(ns), live))
	require.False(t, live.DeletionTimestamp.IsZero())
	live.Finalizers = nil
	require.NoError(t, cli.Update(ctx, live))
	require.NoError(t, CleanupHelmRelease(ctx, cfg, hc, "owned-release", ns.Name))
	require.NoError(t, CleanupHelmRelease(ctx, cfg, hc, "owned-release", ns.Name))
	require.True(t, apierrors.IsNotFound(cli.Get(ctx, client.ObjectKeyFromObject(ns), &corev1.Namespace{})))
	require.Equal(t, []string{"owned-release", "owned-release"}, hc.calls)
}

func TestCleanupPreservesUnownedAndDifferentlyOwnedNamespaces(t *testing.T) {
	for _, owner := range []string{"", "another-release"} {
		t.Run(owner, func(t *testing.T) {
			ctx := context.Background()
			scheme := runtime.NewScheme()
			require.NoError(t, corev1.AddToScheme(scheme))
			ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "fixed-namespace", Annotations: map[string]string{"addons.kumquat.io/owner-release": owner}, Labels: map[string]string{"app.kubernetes.io/managed-by": "Helm"}}}
			original := ns.DeepCopy()
			cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ns).Build()
			hc := &lifecycleHelm{}
			require.NoError(t, CleanupHelmRelease(ctx, AddonConfig{Client: cli}, hc, "expected-release", ns.Name))
			require.Empty(t, hc.calls)
			require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(ns), ns))
			require.Equal(t, original.Annotations, ns.Annotations)
			require.Equal(t, original.Labels, ns.Labels)
			require.True(t, ns.DeletionTimestamp.IsZero())
		})
	}
}

func TestCleanupNamespaceReplacementRequiresVerifiedUID(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "owned", UID: types.UID("original"), Annotations: map[string]string{OwnershipKey: "release"}}}
	replacing := false
	cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ns).WithInterceptorFuncs(interceptor.Funcs{
		Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
			if !replacing {
				options := &client.DeleteOptions{}
				options.ApplyOptions(opts)
				if options.Preconditions == nil || options.Preconditions.UID == nil {
					return fmt.Errorf("missing UID precondition")
				}
				current := &corev1.Namespace{}
				if err := c.Get(ctx, client.ObjectKeyFromObject(obj), current); err != nil {
					return err
				}
				if *options.Preconditions.UID != current.UID {
					return apierrors.NewConflict(schema.GroupResource{Resource: "namespaces"}, obj.GetName(), fmt.Errorf("UID conflict"))
				}
			}
			return c.Delete(ctx, obj, opts...)
		},
	}).Build()
	hc := &lifecycleHelm{onUninstall: func() error {
		replacing = true
		defer func() { replacing = false }()
		if err := cli.Delete(ctx, ns); err != nil {
			return err
		}
		return cli.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns.Name, UID: types.UID("replacement")}})
	}}
	err := CleanupHelmRelease(ctx, AddonConfig{Client: cli}, hc, "release", ns.Name)
	require.ErrorContains(t, err, "UID")
	replacement := &corev1.Namespace{}
	require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(ns), replacement))
	require.Equal(t, types.UID("replacement"), replacement.UID)
	require.NotContains(t, err.Error(), "missing UID precondition")
}

func TestEnsureNamespaceRequiresExactDurableOwnership(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	for _, owner := range []string{"", "other-release"} {
		ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "existing", Annotations: map[string]string{OwnershipKey: owner}, Labels: map[string]string{"app.kubernetes.io/managed-by": "Helm"}}}
		cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ns).Build()
		require.ErrorContains(t, EnsureOwnedNamespace(ctx, AddonConfig{Client: cli}, "release", ns.Name), "not owned")
		got := &corev1.Namespace{}
		require.NoError(t, cli.Get(ctx, client.ObjectKeyFromObject(ns), got))
		require.Equal(t, ns.Annotations, got.Annotations)
		require.Equal(t, ns.Labels, got.Labels)
	}
	cli := fake.NewClientBuilder().WithScheme(scheme).Build()
	cfg := AddonConfig{Client: cli}
	require.NoError(t, EnsureOwnedNamespace(ctx, cfg, "release", "new"))
	ns := &corev1.Namespace{}
	require.NoError(t, cli.Get(ctx, client.ObjectKey{Name: "new"}, ns))
	require.Equal(t, "release", ns.Annotations[OwnershipKey])
	require.Equal(t, "release", ns.Annotations["meta.helm.sh/release-name"])
	require.Equal(t, "new", ns.Annotations["meta.helm.sh/release-namespace"])
	require.Equal(t, "Helm", ns.Labels["app.kubernetes.io/managed-by"])
	require.NoError(t, EnsureOwnedNamespace(ctx, cfg, "release", "new"))
}

func TestEnsureOwnedNamespaceAuthoritativeCreateRace(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	for _, owner := range []string{"release", "foreign"} {
		t.Run(owner, func(t *testing.T) {
			calls := 0
			reader := fake.NewClientBuilder().WithScheme(scheme).WithInterceptorFuncs(interceptor.Funcs{Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				calls++
				if calls == 1 {
					return apierrors.NewNotFound(schema.GroupResource{Resource: "namespaces"}, key.Name)
				}
				obj.(*corev1.Namespace).ObjectMeta = metav1.ObjectMeta{Name: key.Name, Annotations: map[string]string{OwnershipKey: owner}}
				return nil
			}}).Build()
			cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "race", Annotations: map[string]string{OwnershipKey: owner}}}).Build()
			err := EnsureOwnedNamespace(ctx, AddonConfig{Client: cli, APIReader: reader}, "release", "race")
			if owner == "foreign" {
				require.ErrorContains(t, err, "not owned")
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, 2, calls)
			ns := &corev1.Namespace{}
			require.NoError(t, cli.Get(ctx, client.ObjectKey{Name: "race"}, ns))
			require.Equal(t, owner, ns.Annotations[OwnershipKey])
		})
	}
}
