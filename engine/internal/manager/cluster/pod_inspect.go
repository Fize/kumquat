package cluster

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// PodLog reads a container log straight from a member cluster through
// Engine's connection to it; logs are never cached.
func (m *ClientManager) PodLog(ctx context.Context, cluster, namespace, pod string, opts *corev1.PodLogOptions) ([]byte, error) {
	c, err := m.GetCluster(ctx, cluster)
	if err != nil {
		return nil, err
	}
	cs, err := kubernetes.NewForConfig(c.GetConfig())
	if err != nil {
		return nil, fmt.Errorf("client for cluster %s: %w", cluster, err)
	}
	return cs.CoreV1().Pods(namespace).GetLogs(pod, opts).DoRaw(ctx)
}

// PodEvents lists the events of a pod straight from a member cluster.
// Events are not cached: there are many and they are read rarely.
func (m *ClientManager) PodEvents(ctx context.Context, cluster, namespace, pod string) ([]corev1.Event, error) {
	c, err := m.GetCluster(ctx, cluster)
	if err != nil {
		return nil, err
	}
	var list corev1.EventList
	if err := c.GetAPIReader().List(ctx, &list, client.InNamespace(namespace),
		client.MatchingFields{"involvedObject.kind": "Pod", "involvedObject.name": pod}); err != nil {
		return nil, err
	}
	return list.Items, nil
}
