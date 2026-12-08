// Package clusterstatus collects the member-cluster status Engine schedules
// on: node counts, allocatable versus requested resources, and the Kubernetes
// version. The agent pushes it for clusters that dial Engine (Edge mode, and
// the Engine host cluster); the manager's HubStatusReporter collects it,
// from per-cluster informer caches, for remote clusters that Engine dials
// (Hub mode). Both publish the same ManagedCluster status fields.
package clusterstatus

import (
	"context"
	"fmt"

	clusterv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Status is one observation of a member cluster.
type Status struct {
	// Resources is nil when the cluster has no nodes.
	Resources []clusterv1alpha1.ResourceSummary
	Nodes     []clusterv1alpha1.NodeSummary
	// KubernetesVersion is empty when it could not be read.
	KubernetesVersion string
}

// Apply copies the observation into a ManagedCluster status.
func (s Status) Apply(status *clusterv1alpha1.ManagedClusterStatus) {
	if s.Resources != nil {
		status.ResourceSummary = s.Resources
	}
	status.NodeSummary = s.Nodes
	if s.KubernetesVersion != "" {
		status.KubernetesVersion = s.KubernetesVersion
	}
}

// Collect lists the cluster's nodes and pods. Pending and running pods count
// as allocated, by their container requests.
func Collect(ctx context.Context, reader client.Reader) (Status, error) {
	nodes := &corev1.NodeList{}
	if err := reader.List(ctx, nodes); err != nil {
		return Status{}, fmt.Errorf("list nodes: %w", err)
	}
	pods := &corev1.PodList{}
	if err := reader.List(ctx, pods); err != nil {
		return Status{}, fmt.Errorf("list pods: %w", err)
	}
	return Status{Resources: resourceSummary(nodes.Items, pods.Items), Nodes: nodeSummary(nodes.Items)}, nil
}

// KubernetesVersion asks the cluster's API server for its version.
func KubernetesVersion(cfg *rest.Config) (string, error) {
	dc, err := discovery.NewDiscoveryClientForConfig(cfg)
	if err != nil {
		return "", err
	}
	info, err := dc.ServerVersion()
	if err != nil {
		return "", err
	}
	return info.GitVersion, nil
}

func addInto(total corev1.ResourceList, add corev1.ResourceList) {
	for name, quantity := range add {
		if existing, ok := total[name]; ok {
			existing.Add(quantity)
			total[name] = existing
		} else {
			total[name] = quantity.DeepCopy()
		}
	}
}

func resourceSummary(nodes []corev1.Node, pods []corev1.Pod) []clusterv1alpha1.ResourceSummary {
	if len(nodes) == 0 {
		return nil
	}
	allocatable, allocated := corev1.ResourceList{}, corev1.ResourceList{}
	for i := range nodes {
		addInto(allocatable, nodes[i].Status.Allocatable)
	}
	for i := range pods {
		if pods[i].Status.Phase != corev1.PodRunning && pods[i].Status.Phase != corev1.PodPending {
			continue
		}
		for _, container := range pods[i].Spec.Containers {
			addInto(allocated, container.Resources.Requests)
		}
	}
	return []clusterv1alpha1.ResourceSummary{{Name: "default", Allocatable: allocatable, Allocated: allocated}}
}

func nodeSummary(nodes []corev1.Node) []clusterv1alpha1.NodeSummary {
	ready := 0
	for i := range nodes {
		for _, cond := range nodes[i].Status.Conditions {
			if cond.Type == corev1.NodeReady && cond.Status == corev1.ConditionTrue {
				ready++
				break
			}
		}
	}
	return []clusterv1alpha1.NodeSummary{{Name: "default", TotalNum: len(nodes), ReadyNum: ready}}
}
