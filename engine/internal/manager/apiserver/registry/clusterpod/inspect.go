package clusterpod

import (
	"context"
	"fmt"
	"sort"

	clusterv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/cluster/v1alpha1"
	storagev1alpha1 "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/apiserver/pkg/registry/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// PodInspector reads what the cache does not hold, straight from a member
// cluster.
type PodInspector interface {
	PodLog(ctx context.Context, cluster, namespace, pod string, opts *corev1.PodLogOptions) ([]byte, error)
	PodEvents(ctx context.Context, cluster, namespace, pod string) ([]corev1.Event, error)
}

const (
	defaultTailLines int64 = 500
	maxTailLines     int64 = 5000
	// maxLogBytes caps one answer; a few thousand lines of ordinary logs fit.
	maxLogBytes int64 = 2 << 20
)

// target checks the pod a request names and that its cluster is adopted.
func target(ctx context.Context, hub client.Client, cluster, namespace, pod string) error {
	for field, value := range map[string]string{"cluster": cluster, "namespace": namespace, "pod": pod} {
		if value == "" {
			return apierrors.NewBadRequest(fmt.Sprintf("spec.%s is required", field))
		}
		if len(validation.IsDNS1123Subdomain(value)) > 0 {
			return apierrors.NewBadRequest(fmt.Sprintf("spec.%s %q is not a valid name", field, value))
		}
	}
	var mc storagev1alpha1.ManagedCluster
	if err := hub.Get(ctx, client.ObjectKey{Name: cluster}, &mc); err != nil {
		return err
	}
	if !mc.IsAdopted() {
		return apierrors.NewBadRequest(fmt.Sprintf("cluster %s is not adopted", cluster))
	}
	return nil
}

// memberError keeps the member cluster's own status (NotFound, BadRequest
// for a container that has not started, ...) and reports the rest as the
// member cluster being unavailable.
func memberError(err error, cluster string) error {
	if _, ok := err.(apierrors.APIStatus); ok {
		return err
	}
	return apierrors.NewServiceUnavailable(fmt.Sprintf("cluster %s: %v", cluster, err))
}

// LogREST answers ClusterPodLog requests.
type LogREST struct {
	hub     client.Client
	inspect PodInspector
}

var (
	_ rest.Creater              = &LogREST{}
	_ rest.Scoper               = &LogREST{}
	_ rest.SingularNameProvider = &LogREST{}
)

func NewLogREST(hub client.Client, inspect PodInspector) *LogREST {
	return &LogREST{hub: hub, inspect: inspect}
}

func (r *LogREST) New() runtime.Object     { return &clusterv1alpha1.ClusterPodLog{} }
func (r *LogREST) Destroy()                {}
func (r *LogREST) NamespaceScoped() bool   { return false }
func (r *LogREST) GetSingularName() string { return "clusterpodlog" }

func (r *LogREST) Create(ctx context.Context, obj runtime.Object, _ rest.ValidateObjectFunc, _ *metav1.CreateOptions) (runtime.Object, error) {
	req, ok := obj.(*clusterv1alpha1.ClusterPodLog)
	if !ok {
		return nil, apierrors.NewBadRequest(fmt.Sprintf("not a ClusterPodLog: %T", obj))
	}
	s := req.Spec
	if err := target(ctx, r.hub, s.Cluster, s.Namespace, s.Pod); err != nil {
		return nil, err
	}
	if s.Container != "" && len(validation.IsDNS1123Label(s.Container)) > 0 {
		return nil, apierrors.NewBadRequest(fmt.Sprintf("spec.container %q is not a valid name", s.Container))
	}
	tail := defaultTailLines
	if s.TailLines != nil {
		if *s.TailLines < 1 || *s.TailLines > maxTailLines {
			return nil, apierrors.NewBadRequest(fmt.Sprintf("spec.tailLines must be between 1 and %d", maxTailLines))
		}
		tail = *s.TailLines
	}
	limit := maxLogBytes
	content, err := r.inspect.PodLog(ctx, s.Cluster, s.Namespace, s.Pod, &corev1.PodLogOptions{
		Container: s.Container, Previous: s.Previous, TailLines: &tail, LimitBytes: &limit,
	})
	if err != nil {
		return nil, memberError(err, s.Cluster)
	}
	out := req.DeepCopy()
	out.Status = clusterv1alpha1.ClusterPodLogStatus{Content: string(content), Truncated: int64(len(content)) >= limit}
	return out, nil
}

// EventsREST answers ClusterPodEvents requests.
type EventsREST struct {
	hub     client.Client
	inspect PodInspector
}

var (
	_ rest.Creater              = &EventsREST{}
	_ rest.Scoper               = &EventsREST{}
	_ rest.SingularNameProvider = &EventsREST{}
)

func NewEventsREST(hub client.Client, inspect PodInspector) *EventsREST {
	return &EventsREST{hub: hub, inspect: inspect}
}

func (r *EventsREST) New() runtime.Object     { return &clusterv1alpha1.ClusterPodEvents{} }
func (r *EventsREST) Destroy()                {}
func (r *EventsREST) NamespaceScoped() bool   { return false }
func (r *EventsREST) GetSingularName() string { return "clusterpodevents" }

func (r *EventsREST) Create(ctx context.Context, obj runtime.Object, _ rest.ValidateObjectFunc, _ *metav1.CreateOptions) (runtime.Object, error) {
	req, ok := obj.(*clusterv1alpha1.ClusterPodEvents)
	if !ok {
		return nil, apierrors.NewBadRequest(fmt.Sprintf("not a ClusterPodEvents: %T", obj))
	}
	s := req.Spec
	if err := target(ctx, r.hub, s.Cluster, s.Namespace, s.Pod); err != nil {
		return nil, err
	}
	events, err := r.inspect.PodEvents(ctx, s.Cluster, s.Namespace, s.Pod)
	if err != nil {
		return nil, memberError(err, s.Cluster)
	}
	out := req.DeepCopy()
	out.Status.Items = make([]clusterv1alpha1.ClusterPodEvent, 0, len(events))
	for i := range events {
		out.Status.Items = append(out.Status.Items, podEvent(&events[i]))
	}
	sort.SliceStable(out.Status.Items, func(i, j int) bool {
		return lastTime(out.Status.Items[i]).After(lastTime(out.Status.Items[j]).Time)
	})
	return out, nil
}

// podEvent flattens both event shapes: core events fill the timestamps and
// count, events.k8s.io ones the event time and series.
func podEvent(e *corev1.Event) clusterv1alpha1.ClusterPodEvent {
	out := clusterv1alpha1.ClusterPodEvent{Type: e.Type, Reason: e.Reason, Message: e.Message, Count: e.Count, Source: e.Source.Component}
	if out.Source == "" {
		out.Source = e.ReportingController
	}
	first, last := e.FirstTimestamp, e.LastTimestamp
	if first.IsZero() && !e.EventTime.IsZero() {
		first = metav1.NewTime(e.EventTime.Time)
	}
	if e.Series != nil {
		out.Count = e.Series.Count
		if !e.Series.LastObservedTime.IsZero() {
			last = metav1.NewTime(e.Series.LastObservedTime.Time)
		}
	}
	if last.IsZero() {
		last = first
	}
	if out.Count == 0 {
		out.Count = 1
	}
	if !first.IsZero() {
		out.FirstTime = first.DeepCopy()
	}
	if !last.IsZero() {
		out.LastTime = last.DeepCopy()
	}
	return out
}

func lastTime(e clusterv1alpha1.ClusterPodEvent) metav1.Time {
	if e.LastTime == nil {
		return metav1.Time{}
	}
	return *e.LastTime
}
