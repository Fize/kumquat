// Package clusterpod serves the read-only pod queries of the aggregated API
// from Engine's member-cluster caches.
package clusterpod

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"time"

	clusterv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/cluster/v1alpha1"
	storagev1alpha1 "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/internalversion"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/selection"
	"k8s.io/apimachinery/pkg/util/duration"
	"k8s.io/apiserver/pkg/registry/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// PodSource hands out the pod cache of a member cluster and whether its
// initial load finished.
type PodSource interface {
	Pods(ctx context.Context, cluster string) (client.Reader, bool, error)
}

// REST lists pods across member clusters.
type REST struct {
	hub  client.Client
	pods PodSource
}

var (
	_ rest.Scoper               = &REST{}
	_ rest.Lister               = &REST{}
	_ rest.Storage              = &REST{}
	_ rest.SingularNameProvider = &REST{}
)

func NewREST(hub client.Client, pods PodSource) *REST { return &REST{hub: hub, pods: pods} }

func (r *REST) New() runtime.Object     { return &clusterv1alpha1.ClusterPod{} }
func (r *REST) NewList() runtime.Object { return &clusterv1alpha1.ClusterPodList{} }
func (r *REST) Destroy()                {}
func (r *REST) NamespaceScoped() bool   { return false }
func (r *REST) GetSingularName() string { return "clusterpod" }

// query is a parsed list request.
type query struct {
	cluster, namespace, name, node, phase string
	labels                                labels.Selector
	offset                                int
	limit                                 int
}

func parseQuery(options *internalversion.ListOptions) (query, error) {
	q := query{labels: labels.Everything()}
	if options == nil {
		return q, nil
	}
	if options.LabelSelector != nil {
		q.labels = options.LabelSelector
	}
	if options.FieldSelector != nil {
		for _, req := range options.FieldSelector.Requirements() {
			if req.Operator != selection.Equals && req.Operator != selection.DoubleEquals {
				return q, apierrors.NewBadRequest(fmt.Sprintf("field selector %s: only = is supported", req.Field))
			}
			switch req.Field {
			case clusterv1alpha1.ClusterPodFieldCluster:
				q.cluster = req.Value
			case clusterv1alpha1.ClusterPodFieldNamespace:
				q.namespace = req.Value
			case clusterv1alpha1.ClusterPodFieldName:
				q.name = req.Value
			case clusterv1alpha1.ClusterPodFieldNode:
				q.node = req.Value
			case clusterv1alpha1.ClusterPodFieldPhase:
				q.phase = req.Value
			default:
				return q, apierrors.NewBadRequest(fmt.Sprintf("field selector %s is not supported; use cluster, metadata.namespace, metadata.name, spec.nodeName or status.phase", req.Field))
			}
		}
	}
	if options.Continue != "" {
		n, err := strconv.Atoi(options.Continue)
		if err != nil || n < 0 {
			return q, apierrors.NewBadRequest("invalid continue token")
		}
		q.offset = n
	}
	if options.Limit < 0 {
		return q, apierrors.NewBadRequest("limit must not be negative")
	}
	q.limit = int(options.Limit)
	return q, nil
}

func (q query) matches(pod *corev1.Pod) bool {
	return (q.name == "" || pod.Name == q.name) &&
		(q.node == "" || pod.Spec.NodeName == q.node) &&
		(q.phase == "" || string(pod.Status.Phase) == q.phase)
}

type match struct {
	cluster string
	pod     *corev1.Pod
}

func (r *REST) List(ctx context.Context, options *internalversion.ListOptions) (runtime.Object, error) {
	q, err := parseQuery(options)
	if err != nil {
		return nil, err
	}
	var clusters storagev1alpha1.ManagedClusterList
	if err := r.hub.List(ctx, &clusters); err != nil {
		return nil, err
	}
	sort.Slice(clusters.Items, func(i, j int) bool { return clusters.Items[i].Name < clusters.Items[j].Name })

	out := &clusterv1alpha1.ClusterPodList{Sources: []clusterv1alpha1.ClusterPodSource{}, Items: []clusterv1alpha1.ClusterPod{}}
	var matches []match
	for i := range clusters.Items {
		mc := &clusters.Items[i]
		if !mc.IsAdopted() || (q.cluster != "" && mc.Name != q.cluster) {
			continue
		}
		src := clusterv1alpha1.ClusterPodSource{
			Cluster:           mc.Name,
			Stale:             mc.Status.State != storagev1alpha1.ClusterReady,
			LastKeepAliveTime: mc.Status.LastKeepAliveTime,
		}
		reader, synced, err := r.pods.Pods(ctx, mc.Name)
		switch {
		case err != nil:
			src.Message = err.Error()
		case !synced:
			src.Message = "pods are still loading"
		default:
			src.Synced = true
			found, err := listCluster(ctx, reader, q)
			if err != nil {
				src.Synced = false
				src.Message = err.Error()
			}
			for _, pod := range found {
				matches = append(matches, match{cluster: mc.Name, pod: pod})
			}
		}
		out.Sources = append(out.Sources, src)
	}

	sort.Slice(matches, func(i, j int) bool {
		a, b := matches[i], matches[j]
		if a.cluster != b.cluster {
			return a.cluster < b.cluster
		}
		if a.pod.Namespace != b.pod.Namespace {
			return a.pod.Namespace < b.pod.Namespace
		}
		return a.pod.Name < b.pod.Name
	})
	start := min(q.offset, len(matches))
	end := len(matches)
	if q.limit > 0 && start+q.limit < end {
		end = start + q.limit
	}
	for _, m := range matches[start:end] {
		out.Items = append(out.Items, summarize(m.cluster, m.pod))
	}
	if end < len(matches) {
		remaining := int64(len(matches) - end)
		out.Continue = strconv.Itoa(end)
		out.RemainingItemCount = &remaining
	}
	return out, nil
}

// listCluster returns the matching pods of one cluster. The pods are the
// cache's own objects, not copies: they are only read, to build summaries of
// one page, so a query over every pod does not copy every pod.
func listCluster(ctx context.Context, reader client.Reader, q query) ([]*corev1.Pod, error) {
	opts := []client.ListOption{client.UnsafeDisableDeepCopy, client.MatchingLabelsSelector{Selector: q.labels}}
	if q.namespace != "" {
		opts = append(opts, client.InNamespace(q.namespace))
	}
	var list corev1.PodList
	if err := reader.List(ctx, &list, opts...); err != nil {
		return nil, err
	}
	var out []*corev1.Pod
	for i := range list.Items {
		if q.matches(&list.Items[i]) {
			out = append(out, &list.Items[i])
		}
	}
	return out, nil
}

func summarize(cluster string, pod *corev1.Pod) clusterv1alpha1.ClusterPod {
	out := clusterv1alpha1.ClusterPod{
		TypeMeta: metav1.TypeMeta{APIVersion: clusterv1alpha1.GroupVersion.String(), Kind: "ClusterPod"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              pod.Name,
			Namespace:         pod.Namespace,
			UID:               pod.UID,
			Labels:            copyMap(pod.Labels),
			OwnerReferences:   append([]metav1.OwnerReference(nil), pod.OwnerReferences...),
			CreationTimestamp: pod.CreationTimestamp,
			DeletionTimestamp: pod.DeletionTimestamp.DeepCopy(),
		},
		Cluster: cluster,
		Spec:    clusterv1alpha1.ClusterPodSpec{NodeName: pod.Spec.NodeName},
		Status: clusterv1alpha1.ClusterPodStatus{
			Phase:   string(pod.Status.Phase),
			Reason:  pod.Status.Reason,
			Message: pod.Status.Message,
			PodIP:   pod.Status.PodIP,
			HostIP:  pod.Status.HostIP,
			StartAt: pod.Status.StartTime.DeepCopy(),
		},
	}
	for _, c := range pod.Spec.Containers {
		out.Spec.Containers = append(out.Spec.Containers, clusterv1alpha1.ClusterPodContainer{Name: c.Name, Image: c.Image})
	}
	for _, cond := range pod.Status.Conditions {
		if cond.Type == corev1.PodReady {
			out.Status.Ready = cond.Status == corev1.ConditionTrue
		}
	}
	for _, cs := range pod.Status.ContainerStatuses {
		s := clusterv1alpha1.ClusterPodContainerStatus{Name: cs.Name, Ready: cs.Ready, RestartCount: cs.RestartCount}
		switch {
		case cs.State.Waiting != nil:
			s.State, s.Reason = "Waiting", cs.State.Waiting.Reason
		case cs.State.Running != nil:
			s.State = "Running"
		case cs.State.Terminated != nil:
			s.State, s.Reason = "Terminated", cs.State.Terminated.Reason
		}
		out.Status.ContainerStatuses = append(out.Status.ContainerStatuses, s)
	}
	return out
}

func age(t metav1.Time) string {
	if t.IsZero() {
		return "<unknown>"
	}
	return duration.HumanDuration(time.Since(t.Time))
}

func copyMap(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func (r *REST) ConvertToTable(_ context.Context, object runtime.Object, _ runtime.Object) (*metav1.Table, error) {
	table := &metav1.Table{ColumnDefinitions: []metav1.TableColumnDefinition{
		{Name: "Cluster", Type: "string"},
		{Name: "Namespace", Type: "string"},
		{Name: "Name", Type: "string", Format: "name"},
		{Name: "Ready", Type: "string"},
		{Name: "Status", Type: "string"},
		{Name: "Restarts", Type: "integer"},
		{Name: "Node", Type: "string"},
		{Name: "Age", Type: "string"},
	}}
	var pods []clusterv1alpha1.ClusterPod
	switch o := object.(type) {
	case *clusterv1alpha1.ClusterPodList:
		pods = o.Items
		table.Continue = o.Continue
		table.RemainingItemCount = o.RemainingItemCount
	case *clusterv1alpha1.ClusterPod:
		pods = []clusterv1alpha1.ClusterPod{*o}
	default:
		return nil, fmt.Errorf("unsupported type for table conversion: %T", object)
	}
	for i := range pods {
		p := &pods[i]
		ready, restarts := 0, int32(0)
		status := p.Status.Phase
		for _, cs := range p.Status.ContainerStatuses {
			if cs.Ready {
				ready++
			}
			restarts += cs.RestartCount
			if cs.Reason != "" && cs.State != "Running" {
				status = cs.Reason
			}
		}
		if p.Status.Reason != "" {
			status = p.Status.Reason
		}
		table.Rows = append(table.Rows, metav1.TableRow{
			Object: runtime.RawExtension{Object: p},
			Cells: []interface{}{p.Cluster, p.Namespace, p.Name, fmt.Sprintf("%d/%d", ready, len(p.Spec.Containers)),
				status, restarts, p.Spec.NodeName, age(p.CreationTimestamp)},
		})
	}
	return table, nil
}
