package clusterpod

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	clusterv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/cluster/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

type fakeInspector struct {
	log     []byte
	events  []corev1.Event
	err     error
	logOpts *corev1.PodLogOptions
	target  string
}

func (f *fakeInspector) PodLog(_ context.Context, cluster, namespace, pod string, opts *corev1.PodLogOptions) ([]byte, error) {
	f.target, f.logOpts = cluster+"/"+namespace+"/"+pod, opts
	return f.log, f.err
}

func (f *fakeInspector) PodEvents(_ context.Context, cluster, namespace, pod string) ([]corev1.Event, error) {
	f.target = cluster + "/" + namespace + "/" + pod
	return f.events, f.err
}

func logRequest(spec clusterv1alpha1.ClusterPodLogSpec) *clusterv1alpha1.ClusterPodLog {
	return &clusterv1alpha1.ClusterPodLog{Spec: spec}
}

func TestPodLogReadsTheTailOfTheMemberLog(t *testing.T) {
	inspect := &fakeInspector{log: []byte("started\npanic: boom\n")}
	r := NewLogREST(newREST(t).hub, inspect)

	out, err := r.Create(context.Background(), logRequest(clusterv1alpha1.ClusterPodLogSpec{Cluster: "a", Namespace: "shop", Pod: "web-1", Container: "app", Previous: true}), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := out.(*clusterv1alpha1.ClusterPodLog)
	if got.Status.Content != "started\npanic: boom\n" || got.Status.Truncated {
		t.Errorf("status = %+v", got.Status)
	}
	o := inspect.logOpts
	if inspect.target != "a/shop/web-1" || o.Container != "app" || !o.Previous || *o.TailLines != defaultTailLines || *o.LimitBytes != maxLogBytes {
		t.Errorf("read %s with %+v", inspect.target, o)
	}

	inspect.log = []byte(strings.Repeat("x", int(maxLogBytes)))
	out, err = r.Create(context.Background(), logRequest(clusterv1alpha1.ClusterPodLogSpec{Cluster: "a", Namespace: "shop", Pod: "web-1"}), nil, nil)
	if err != nil || !out.(*clusterv1alpha1.ClusterPodLog).Status.Truncated {
		t.Errorf("a log at the limit is not marked truncated: %v", err)
	}
}

func TestPodLogRejectsBadRequests(t *testing.T) {
	inspect := &fakeInspector{}
	r := NewLogREST(newREST(t).hub, inspect)
	tooMany, zero := maxTailLines+1, int64(0)
	for name, spec := range map[string]clusterv1alpha1.ClusterPodLogSpec{
		"no cluster":      {Namespace: "shop", Pod: "web-1"},
		"no pod":          {Cluster: "a", Namespace: "shop"},
		"bad namespace":   {Cluster: "a", Namespace: "Shop", Pod: "web-1"},
		"bad container":   {Cluster: "a", Namespace: "shop", Pod: "web-1", Container: "a.b"},
		"too many lines":  {Cluster: "a", Namespace: "shop", Pod: "web-1", TailLines: &tooMany},
		"no lines":        {Cluster: "a", Namespace: "shop", Pod: "web-1", TailLines: &zero},
		"not adopted":     {Cluster: "pending-edge", Namespace: "shop", Pod: "web-1"},
		"unknown cluster": {Cluster: "zz", Namespace: "shop", Pod: "web-1"},
	} {
		if _, err := r.Create(context.Background(), logRequest(spec), nil, nil); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if inspect.target != "" {
		t.Errorf("a rejected request reached the member cluster: %s", inspect.target)
	}
}

func TestPodLogKeepsMemberStatus(t *testing.T) {
	inspect := &fakeInspector{err: apierrors.NewNotFound(schema.GroupResource{Resource: "pods"}, "web-1")}
	r := NewLogREST(newREST(t).hub, inspect)
	spec := clusterv1alpha1.ClusterPodLogSpec{Cluster: "a", Namespace: "shop", Pod: "web-1"}
	if _, err := r.Create(context.Background(), logRequest(spec), nil, nil); !apierrors.IsNotFound(err) {
		t.Errorf("err = %v, want the member's NotFound", err)
	}
	inspect.err = errors.New("dial tcp: i/o timeout")
	if _, err := r.Create(context.Background(), logRequest(spec), nil, nil); !apierrors.IsServiceUnavailable(err) {
		t.Errorf("err = %v, want ServiceUnavailable", err)
	}
}

func TestPodEventsNewestFirstInBothShapes(t *testing.T) {
	at := func(m int) metav1.Time { return metav1.NewTime(time.Date(2026, 1, 1, 0, m, 0, 0, time.UTC)) }
	inspect := &fakeInspector{events: []corev1.Event{
		{Type: "Normal", Reason: "Pulled", Count: 1, FirstTimestamp: at(1), LastTimestamp: at(1), Source: corev1.EventSource{Component: "kubelet"}},
		{Type: "Warning", Reason: "BackOff", Count: 7, FirstTimestamp: at(2), LastTimestamp: at(9), Source: corev1.EventSource{Component: "kubelet"}},
		// events.k8s.io shape: event time and series, no timestamps.
		{Type: "Normal", Reason: "Scheduled", EventTime: metav1.NewMicroTime(at(0).Time), ReportingController: "default-scheduler"},
		{Type: "Warning", Reason: "Unhealthy", EventTime: metav1.NewMicroTime(at(3).Time), Series: &corev1.EventSeries{Count: 4, LastObservedTime: metav1.NewMicroTime(at(5).Time)}},
	}}
	r := NewEventsREST(newREST(t).hub, inspect)
	out, err := r.Create(context.Background(), &clusterv1alpha1.ClusterPodEvents{Spec: clusterv1alpha1.ClusterPodEventsSpec{Cluster: "b", Namespace: "shop", Pod: "web-3"}}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	items := out.(*clusterv1alpha1.ClusterPodEvents).Status.Items
	var reasons []string
	for _, e := range items {
		reasons = append(reasons, e.Reason)
	}
	if strings.Join(reasons, ",") != "BackOff,Unhealthy,Pulled,Scheduled" {
		t.Fatalf("order = %v", reasons)
	}
	if items[0].Count != 7 || items[1].Count != 4 || !items[1].LastTime.Equal(&metav1.Time{Time: at(5).Time}) {
		t.Errorf("counts and times = %+v", items[:2])
	}
	if items[3].Source != "default-scheduler" || items[3].Count != 1 || items[3].FirstTime == nil {
		t.Errorf("scheduled = %+v", items[3])
	}
	if inspect.target != "b/shop/web-3" {
		t.Errorf("read %s", inspect.target)
	}
}
