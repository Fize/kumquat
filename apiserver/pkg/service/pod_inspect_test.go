package service

import (
	"errors"
	"testing"
	"time"

	"github.com/fize/kumquat/apiserver/pkg/model"
	clusterv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/cluster/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

func TestPodLogReadsAPodOfTheApplication(t *testing.T) {
	engine := &fakeEngine{items: []clusterv1alpha1.ClusterPod{clusterPod("east", "web-1")}, log: clusterv1alpha1.ClusterPodLogStatus{Content: "panic: boom\n"}}
	f := newActionFixture(t, engine.funcs())

	out, err := f.gateway.PodLog(f.ctx, model.ResourceApplication, f.app, PodRef{Cluster: "east", Name: "web-1"}, PodLogQuery{Previous: true, TailLines: 100})
	requireNoError(t, err)
	if out.Content != "panic: boom\n" || out.Container != "app" || !out.Previous {
		t.Errorf("log = %+v; the first container is the default", out)
	}
	// The pod is looked up among the application's pods first.
	if got := sortedFields(engine.last); got != "cluster=east,metadata.name=web-1,metadata.namespace=tenant" {
		t.Errorf("lookup = %q", got)
	}
	req := engine.created.(*clusterv1alpha1.ClusterPodLog).Spec
	if req.Cluster != "east" || req.Namespace != "tenant" || req.Pod != "web-1" || req.Container != "app" || !req.Previous || *req.TailLines != 100 {
		t.Errorf("request = %+v", req)
	}
}

func TestPodLogRefusesPodsOutsideTheResource(t *testing.T) {
	engine := &fakeEngine{}
	f := newActionFixture(t, engine.funcs())
	_, err := f.gateway.PodLog(f.ctx, model.ResourceApplication, f.app, PodRef{Cluster: "east", Name: "other-app-1"}, PodLogQuery{})
	if !errors.Is(err, ErrPodNotFound) {
		t.Errorf("err = %v, want ErrPodNotFound", err)
	}
	if engine.created != nil {
		t.Error("a pod outside the application reached Engine")
	}
	for _, c := range []struct {
		ref PodRef
		q   PodLogQuery
	}{
		{PodRef{Name: "web-1"}, PodLogQuery{}},
		{PodRef{Cluster: "east", Name: "web-1"}, PodLogQuery{Container: "Bad_Name"}},
		{PodRef{Cluster: "east", Name: "web-1"}, PodLogQuery{TailLines: 9000}},
	} {
		if _, err := f.gateway.PodLog(f.ctx, model.ResourceApplication, f.app, c.ref, c.q); err == nil || errors.Is(err, ErrPodNotFound) {
			t.Errorf("%+v %+v: err = %v, want a validation error", c.ref, c.q, err)
		}
	}
	requireNoError(t, f.db.Create(&model.ResourceRecord{ID: "cluster_east", Kind: model.ResourceCluster, Name: "east", EngineName: "east", SyncState: "synced"}).Error)
	if _, err := f.gateway.PodLog(f.ctx, model.ResourceCluster, "cluster_east", PodRef{Cluster: "east", Name: "web-1"}, PodLogQuery{}); err == nil {
		t.Error("a cluster pod without a namespace accepted")
	}
}

func TestPodLogMapsEngineErrors(t *testing.T) {
	engine := &fakeEngine{items: []clusterv1alpha1.ClusterPod{clusterPod("east", "web-1")}}
	f := newActionFixture(t, engine.funcs())
	ref := PodRef{Cluster: "east", Name: "web-1"}

	engine.createErr = apierrors.NewBadRequest(`previous terminated container "app" in pod "web-1" not found`)
	if _, err := f.gateway.PodLog(f.ctx, model.ResourceApplication, f.app, ref, PodLogQuery{Previous: true}); err == nil || errors.Is(err, ErrPodsUnavailable) {
		t.Errorf("err = %v, want a request error", err)
	}
	engine.createErr = apierrors.NewNotFound(schema.GroupResource{Resource: "pods"}, "web-1")
	if _, err := f.gateway.PodLog(f.ctx, model.ResourceApplication, f.app, ref, PodLogQuery{}); !errors.Is(err, ErrPodNotFound) {
		t.Errorf("err = %v, want ErrPodNotFound", err)
	}
	engine.createErr = apierrors.NewServiceUnavailable("cluster east: dial tcp: i/o timeout")
	if _, err := f.gateway.PodEvents(f.ctx, model.ResourceApplication, f.app, ref); !errors.Is(err, ErrPodsUnavailable) {
		t.Errorf("err = %v, want ErrPodsUnavailable", err)
	}
}

func TestPodEventsOfAWorkspacePod(t *testing.T) {
	seen := metav1.NewTime(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	engine := &fakeEngine{
		items:  []clusterv1alpha1.ClusterPod{clusterPod("west", "batch-1")},
		events: []clusterv1alpha1.ClusterPodEvent{{Type: "Warning", Reason: "BackOff", Message: "Back-off restarting", Count: 7, LastTime: &seen, Source: "kubelet"}},
	}
	f := newActionFixture(t, engine.funcs())
	out, err := f.gateway.PodEvents(f.ctx, model.ResourceWorkspace, f.workspace, PodRef{Cluster: "west", Name: "batch-1"})
	requireNoError(t, err)
	if len(out) != 1 || out[0].Reason != "BackOff" || out[0].Count != 7 || out[0].LastSeenAt == nil || !out[0].LastSeenAt.Equal(seen.Time) || out[0].FirstSeenAt != nil {
		t.Errorf("events = %+v", out)
	}
	if req := engine.created.(*clusterv1alpha1.ClusterPodEvents).Spec; req.Cluster != "west" || req.Namespace != "tenant" || req.Pod != "batch-1" {
		t.Errorf("request = %+v", req)
	}
}
