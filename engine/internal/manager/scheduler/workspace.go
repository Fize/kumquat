package scheduler

import (
	"context"

	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacev1alpha1 "github.com/fize/kumquat/engine/pkg/apis/workspace/v1alpha1"
)

// workspaceNamespace is the namespace a workspace provisions on its clusters.
func workspaceNamespace(ws *workspacev1alpha1.Workspace) string {
	if ws.Spec.Name != "" {
		return ws.Spec.Name
	}
	return ws.Name
}

// workspaceOf returns the workspace that provisions namespace, or nil when
// no workspace does. Applications outside any workspace are placed as
// before, on any cluster.
func workspaceOf(ctx context.Context, c client.Reader, namespace string) (*workspacev1alpha1.Workspace, error) {
	var list workspacev1alpha1.WorkspaceList
	if err := c.List(ctx, &list); err != nil {
		return nil, err
	}
	for i := range list.Items {
		ws := &list.Items[i]
		if ws.DeletionTimestamp.IsZero() && workspaceNamespace(ws) == namespace {
			return ws, nil
		}
	}
	return nil, nil
}

// provisioned reports the clusters the workspace's namespace is ready on:
// applied and not failing. A cluster the workspace no longer selects stays
// applied, with a failure, until its applications move, so it takes no new
// ones.
func provisioned(ws *workspacev1alpha1.Workspace) map[string]bool {
	failed := make(map[string]bool, len(ws.Status.FailedClusters))
	for _, f := range ws.Status.FailedClusters {
		failed[f.Name] = true
	}
	ready := make(map[string]bool, len(ws.Status.AppliedClusters))
	for _, name := range ws.Status.AppliedClusters {
		if !failed[name] {
			ready[name] = true
		}
	}
	return ready
}

// uncovered reports whether applications of the workspace must leave a
// cluster: the workspace never reached it, or no longer selects it. A cluster
// the workspace targets but failed to update keeps its applications, as the
// namespace is usually still there.
func uncovered(ws *workspacev1alpha1.Workspace, cluster string) bool {
	applied := false
	for _, name := range ws.Status.AppliedClusters {
		if name == cluster {
			applied = true
			break
		}
	}
	failed := false
	for _, f := range ws.Status.FailedClusters {
		if f.Name == cluster {
			failed = true
			break
		}
	}
	return applied == failed
}
