package rollout

import (
	"context"
	"fmt"

	apps "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// RoutingAuthorizationKey is a resource-scoped opt-in, bound to one Application UID.
const RoutingAuthorizationKey = "rollouts.kumquat.io/authorized-application"

func RoutingAuthorization(app *apps.Application) string {
	return app.Namespace + "/" + app.Name + "@" + string(app.UID)
}
func AuthorizedRouting(obj client.Object, app *apps.Application) bool {
	if app.UID == "" || obj.GetNamespace() != app.Namespace {
		return false
	}
	if obj.GetLabels()[OwnerLabel] != "" || obj.GetAnnotations()[ApplicationAnnotation] != "" {
		return Owns(obj, app)
	}
	if obj.GetAnnotations()[RoutingAuthorizationKey] == RoutingAuthorization(app) {
		return true
	}
	return false
}
func RoutingObject(ctx context.Context, cli client.Client, app *apps.Application, apiVersion, kind, name string) (*unstructured.Unstructured, error) {
	if !RoutingKindAllowed(kind) {
		return nil, fmt.Errorf("unsupported routing GVK %s %s", apiVersion, kind)
	}
	if apiVersion == "" || kind == "" || name == "" {
		return nil, fmt.Errorf("routing reference requires apiVersion, kind, and name")
	}
	u := &unstructured.Unstructured{}
	u.SetAPIVersion(apiVersion)
	u.SetKind(kind)
	if err := cli.Get(ctx, client.ObjectKey{Namespace: app.Namespace, Name: name}, u); err != nil {
		return nil, fmt.Errorf("routing %s/%s: %w", kind, name, err)
	}
	if !AuthorizedRouting(u, app) {
		return nil, fmt.Errorf("routing %s/%s is not authorized for Application %s; add %s=%s", kind, name, app.Name, RoutingAuthorizationKey, RoutingAuthorization(app))
	}
	return u, nil
}
func RoutingKindAllowed(kind string) bool {
	switch kind {
	case "Deployment", "StatefulSet", "DaemonSet", "ReplicaSet", "Pod", "Job", "CronJob", "Application", "Rollout":
		return false
	}
	return kind != ""
}
