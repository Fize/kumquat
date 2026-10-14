package adapter

import (
	contract "github.com/fize/kumquat/engine/internal/manager/rollout"

	"context"
	"fmt"

	apps "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func kruiseRoutingResources(ctx context.Context, app *apps.Application, t contract.Target, rollout *unstructured.Unstructured) ([]*unstructured.Unstructured, error) {
	return resolveKruiseRoutingResources(ctx, app, t, rollout, true)
}
func resolveKruiseRoutingResources(ctx context.Context, app *apps.Application, t contract.Target, rollout *unstructured.Unstructured, authorize bool) ([]*unstructured.Unstructured, error) {
	branch := "canary"
	if _, found, _ := unstructured.NestedMap(rollout.Object, "spec", "strategy", "blueGreen"); found {
		branch = "blueGreen"
	}
	routes, _, err := unstructured.NestedSlice(rollout.Object, "spec", "strategy", branch, "trafficRoutings")
	if err != nil {
		return nil, err
	}
	var out []*unstructured.Unstructured
	seen := map[string]bool{}
	add := func(apiVersion, kind, name string) error {
		key := apiVersion + "/" + kind + "/" + name
		if seen[key] {
			return nil
		}
		var u *unstructured.Unstructured
		var err error
		if authorize {
			u, err = contract.RoutingObject(ctx, t.Client, app, apiVersion, kind, name)
		} else {
			u = &unstructured.Unstructured{}
			u.SetAPIVersion(apiVersion)
			u.SetKind(kind)
			err = t.Client.Get(ctx, client.ObjectKey{Namespace: app.Namespace, Name: name}, u)
			if apierrors.IsNotFound(err) || meta.IsNoMatchError(err) {
				return nil
			}
			if err == nil && !contract.Owns(u, app) {
				return nil
			}
		}
		if err != nil {
			return err
		}
		out = append(out, u)
		seen[key] = true
		return nil
	}
	for _, raw := range routes {
		route, ok := raw.(map[string]interface{})
		if !ok {
			return nil, fmt.Errorf("invalid routing entry")
		}
		name, _ := route["service"].(string)
		if err := add("v1", "Service", name); err != nil {
			return nil, err
		}
		if ingress, ok := route["ingress"].(map[string]interface{}); ok {
			name, _ := ingress["name"].(string)
			if err := add("networking.k8s.io/v1", "Ingress", name); err != nil {
				return nil, err
			}
		}
		if gateway, ok := route["gateway"].(map[string]interface{}); ok {
			name, _ := gateway["httpRouteName"].(string)
			if err := add("gateway.networking.k8s.io/v1alpha2", "HTTPRoute", name); err != nil {
				return nil, err
			}
		}
		if refs, ok := route["customNetworkRefs"].([]interface{}); ok {
			for _, raw := range refs {
				ref, ok := raw.(map[string]interface{})
				if !ok {
					return nil, fmt.Errorf("invalid custom routing reference")
				}
				apiVersion, _ := ref["apiVersion"].(string)
				kind, _ := ref["kind"].(string)
				name, _ := ref["name"].(string)
				if err := add(apiVersion, kind, name); err != nil {
					return nil, err
				}
			}
		}
	}
	return out, nil
}
func stampRouting(obj *unstructured.Unstructured, app *apps.Application) {
	labels := obj.GetLabels()
	if labels == nil {
		labels = map[string]string{}
	}
	labels[contract.OwnerLabel] = string(app.UID)
	obj.SetLabels(labels)
	annotations := obj.GetAnnotations()
	if annotations == nil {
		annotations = map[string]string{}
	}
	annotations[contract.ApplicationAnnotation] = app.Namespace + "/" + app.Name
	obj.SetAnnotations(annotations)
}
