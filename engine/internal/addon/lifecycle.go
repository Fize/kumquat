package addon

import (
	"context"
	"errors"
	"fmt"
	"github.com/fize/kumquat/engine/pkg/helm"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	utilerrors "k8s.io/apimachinery/pkg/util/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

var ErrHelmUninstallFailed = errors.New("helm uninstall did not complete")

const OwnershipKey = "addons.kumquat.io/owner-release"

// CleanupHelmRelease uninstalls one owned release and confirms its namespace is absent.
func CleanupHelmRelease(ctx context.Context, config AddonConfig, hc helm.HelmClient, releaseName, namespace string) error {
	reader := config.APIReader
	if reader == nil {
		reader = config.Client
	}
	if reader == nil {
		return fmt.Errorf("%w: namespace reader unavailable for %s", ErrHelmUninstallFailed, namespace)
	}
	ns := &corev1.Namespace{}
	if err := reader.Get(ctx, client.ObjectKey{Name: namespace}, ns); apierrors.IsNotFound(err) {
		return nil
	} else if err != nil {
		return fmt.Errorf("%w: read namespace ownership %s: %w", ErrHelmUninstallFailed, namespace, err)
	}
	if ns.Annotations[OwnershipKey] != releaseName {
		return nil
	}
	var errs []error
	if hc == nil {
		return fmt.Errorf("%w: Helm client unavailable for %s", ErrHelmUninstallFailed, releaseName)
	} else if err := hc.Uninstall(releaseName); err != nil {
		return fmt.Errorf("%w: uninstall %s: %w", ErrHelmUninstallFailed, releaseName, err)
	}
	if config.Client == nil {
		return utilerrors.NewAggregate(append(errs, fmt.Errorf("namespace client unavailable for %s", namespace)))
	}
	uid := ns.UID
	if err := config.Client.Delete(ctx, ns, &client.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid}}); err != nil && !apierrors.IsNotFound(err) {
		errs = append(errs, fmt.Errorf("delete namespace %s: %w", namespace, err))
	}
	if err := reader.Get(ctx, client.ObjectKey{Name: namespace}, &corev1.Namespace{}); err == nil {
		errs = append(errs, fmt.Errorf("namespace cleanup pending: %s still exists", namespace))
	} else if !apierrors.IsNotFound(err) {
		errs = append(errs, fmt.Errorf("observe namespace %s: %w", namespace, err))
	}
	return utilerrors.NewAggregate(errs)
}

// EnsureOwnedNamespace creates a durable owner marker or verifies it before writes.
func EnsureOwnedNamespace(ctx context.Context, config AddonConfig, releaseName, namespace string) error {
	if config.Client == nil {
		return fmt.Errorf("namespace client unavailable for %s", namespace)
	}
	reader := config.APIReader
	if reader == nil {
		reader = config.Client
	}
	ns := &corev1.Namespace{}
	err := reader.Get(ctx, client.ObjectKey{Name: namespace}, ns)
	if apierrors.IsNotFound(err) {
		ns = &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: namespace, Annotations: map[string]string{OwnershipKey: releaseName, "meta.helm.sh/release-name": releaseName, "meta.helm.sh/release-namespace": namespace}, Labels: map[string]string{"app.kubernetes.io/managed-by": "Helm"}}}
		if err := config.Client.Create(ctx, ns); err == nil {
			return nil
		} else if !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("create owned namespace %s: %w", namespace, err)
		}
		ns = &corev1.Namespace{}
		if err := reader.Get(ctx, client.ObjectKey{Name: namespace}, ns); err != nil {
			return fmt.Errorf("read namespace after create race %s: %w", namespace, err)
		}
	} else if err != nil {
		return fmt.Errorf("read namespace ownership %s: %w", namespace, err)
	}
	if ns.Annotations[OwnershipKey] != releaseName {
		return fmt.Errorf("namespace %s is not owned by release %s", namespace, releaseName)
	}
	if ns.Labels["app.kubernetes.io/managed-by"] == "Helm" && ns.Annotations["meta.helm.sh/release-name"] == releaseName && ns.Annotations["meta.helm.sh/release-namespace"] == namespace {
		return nil
	}
	if ns.Labels == nil {
		ns.Labels = map[string]string{}
	}
	ns.Labels["app.kubernetes.io/managed-by"] = "Helm"
	ns.Annotations["meta.helm.sh/release-name"] = releaseName
	ns.Annotations["meta.helm.sh/release-namespace"] = namespace
	return config.Client.Update(ctx, ns)
}
