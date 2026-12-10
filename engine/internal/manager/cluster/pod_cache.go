package cluster

import (
	"context"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const lastAppliedAnnotation = "kubectl.kubernetes.io/last-applied-configuration"

// slimCached is the transform of every member-cluster cache. It drops
// managedFields, the largest part of most objects, which Engine never reads.
//
// Member-cluster caches also hold every pod of every cluster, for status and
// for the pod queries of the aggregated API, so pods keep only what those read:
// metadata (without managedFields and the last-applied annotation), node,
// container names, images, resource requests and ConfigMap references,
// volumes, and the status without the per-container detail Engine does not
// show. Engine never writes pods, so nothing is lost on the server.
//
// Code that reads another pod field from a member-cluster client must keep
// it here, or it reads the zero value.
func slimCached(obj interface{}) (interface{}, error) {
	pod, ok := obj.(*corev1.Pod)
	if !ok {
		return cache.TransformStripManagedFields()(obj)
	}
	pod.ManagedFields = nil
	if _, ok := pod.Annotations[lastAppliedAnnotation]; ok {
		delete(pod.Annotations, lastAppliedAnnotation)
	}
	pod.Spec = corev1.PodSpec{
		NodeName:       pod.Spec.NodeName,
		Volumes:        pod.Spec.Volumes,
		InitContainers: slimContainers(pod.Spec.InitContainers),
		Containers:     slimContainers(pod.Spec.Containers),
	}
	for i := range pod.Status.ContainerStatuses {
		s := &pod.Status.ContainerStatuses[i]
		s.LastTerminationState = corev1.ContainerState{}
		s.ImageID, s.ContainerID = "", ""
		s.AllocatedResources, s.Resources, s.VolumeMounts = nil, nil, nil
	}
	pod.Status.InitContainerStatuses = nil
	pod.Status.EphemeralContainerStatuses = nil
	return pod, nil
}

func slimContainers(in []corev1.Container) []corev1.Container {
	if in == nil {
		return nil
	}
	out := make([]corev1.Container, len(in))
	for i, c := range in {
		var env []corev1.EnvVar
		for _, e := range c.Env {
			if e.ValueFrom != nil && e.ValueFrom.ConfigMapKeyRef != nil {
				env = append(env, corev1.EnvVar{Name: e.Name, ValueFrom: &corev1.EnvVarSource{ConfigMapKeyRef: e.ValueFrom.ConfigMapKeyRef}})
			}
		}
		out[i] = corev1.Container{
			Name:      c.Name,
			Image:     c.Image,
			Resources: corev1.ResourceRequirements{Requests: c.Resources.Requests},
			EnvFrom:   c.EnvFrom,
			Env:       env,
		}
	}
	return out
}

// Pods returns the pod cache of a member cluster and whether it finished its
// initial load. It connects to the cluster if Engine has not yet, without
// waiting for the load.
func (m *ClientManager) Pods(ctx context.Context, clusterName string) (client.Reader, bool, error) {
	c, err := m.GetCluster(ctx, clusterName)
	if err != nil {
		return nil, false, err
	}
	informer, err := c.GetCache().GetInformer(ctx, &corev1.Pod{}, cache.BlockUntilSynced(false))
	if err != nil {
		return nil, false, err
	}
	return c.GetCache(), informer.HasSynced(), nil
}

// Warm connects to a member cluster and starts loading its pods, so the
// first query finds them cached.
func (m *ClientManager) Warm(ctx context.Context, clusterName string) error {
	_, _, err := m.Pods(ctx, clusterName)
	return err
}
