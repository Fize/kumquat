package service

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/fize/kumquat/apiserver/pkg/model"
	clusterv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/cluster/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

// fakeEngine answers clusterpods lists like Engine: ordered items, offset
// continue tokens and the remaining count. It records the last request.
type fakeEngine struct {
	items []clusterv1alpha1.ClusterPod
	err   error
	last  client.ListOptions
	// Answers to log and event requests, and the last request.
	log       clusterv1alpha1.ClusterPodLogStatus
	events    []clusterv1alpha1.ClusterPodEvent
	createErr error
	created   client.Object
}

func (e *fakeEngine) funcs() interceptor.Funcs {
	return interceptor.Funcs{Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
		switch o := obj.(type) {
		case *clusterv1alpha1.ClusterPodLog:
			e.created = o.DeepCopy()
			o.Status = e.log
		case *clusterv1alpha1.ClusterPodEvents:
			e.created = o.DeepCopy()
			o.Status.Items = e.events
		default:
			return c.Create(ctx, obj, opts...)
		}
		return e.createErr
	}, List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
		out, ok := list.(*clusterv1alpha1.ClusterPodList)
		if !ok {
			return c.List(ctx, list, opts...)
		}
		if e.err != nil {
			return e.err
		}
		e.last = client.ListOptions{}
		e.last.ApplyOptions(opts)
		start := 0
		if e.last.Continue != "" {
			start, _ = strconv.Atoi(e.last.Continue)
		}
		start = min(start, len(e.items))
		end := len(e.items)
		if e.last.Limit > 0 && start+int(e.last.Limit) < end {
			end = start + int(e.last.Limit)
		}
		out.Items = e.items[start:end]
		out.Sources = []clusterv1alpha1.ClusterPodSource{{Cluster: "east", Synced: true}, {Cluster: "west", Stale: true, Synced: true, Message: ""}}
		if end < len(e.items) {
			n := int64(len(e.items) - end)
			out.RemainingItemCount = &n
		}
		return nil
	}}
}

// sortedFields renders a field selector with its requirements in order.
func sortedFields(o client.ListOptions) string {
	var parts []string
	for _, r := range o.FieldSelector.Requirements() {
		parts = append(parts, r.Field+"="+r.Value)
	}
	sort.Strings(parts)
	return strings.Join(parts, ",")
}

func clusterPod(cluster, name string) clusterv1alpha1.ClusterPod {
	yes := true
	return clusterv1alpha1.ClusterPod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "tenant", Name: name, OwnerReferences: []metav1.OwnerReference{{Kind: "ReplicaSet", Name: "web-abc", Controller: &yes}}},
		Cluster:    cluster,
		Spec:       clusterv1alpha1.ClusterPodSpec{NodeName: "n1", Containers: []clusterv1alpha1.ClusterPodContainer{{Name: "app", Image: "nginx:1"}, {Name: "sidecar", Image: "envoy"}}},
		Status: clusterv1alpha1.ClusterPodStatus{Phase: "Running", ContainerStatuses: []clusterv1alpha1.ClusterPodContainerStatus{
			{Name: "app", State: "Waiting", Reason: "CrashLoopBackOff", RestartCount: 4},
		}},
	}
}

func TestApplicationPodsQueryEngineByIdentityAndPage(t *testing.T) {
	engine := &fakeEngine{items: []clusterv1alpha1.ClusterPod{clusterPod("east", "web-1"), clusterPod("east", "web-2"), clusterPod("west", "web-3")}}
	f := newActionFixture(t, engine.funcs())

	page, err := f.gateway.Pods(f.ctx, model.ResourceApplication, f.app, PodQuery{Phase: "Running", Page: 1, Size: 2})
	requireNoError(t, err)
	if got := sortedFields(engine.last); got != "metadata.namespace=tenant,status.phase=Running" {
		t.Errorf("field selector = %q", got)
	}
	if got := engine.last.LabelSelector.String(); got != "kumquat.io/application-id="+f.app {
		t.Errorf("label selector = %q", got)
	}
	if page.Total != 3 || len(page.List) != 2 || len(page.Sources) != 2 || !page.Sources[1].Stale {
		t.Fatalf("page = %+v", page)
	}
	pod := page.List[0]
	if pod.Reason != "CrashLoopBackOff" || pod.Restarts != 4 || pod.ReadyContainers != 0 || pod.Owner == nil || pod.Owner.Kind != "ReplicaSet" {
		t.Errorf("pod = %+v", pod)
	}
	if len(pod.Containers) != 2 || pod.Containers[0].Image != "nginx:1" || pod.Containers[1].Name != "sidecar" || pod.Containers[1].State != "" {
		t.Errorf("containers = %+v; containers without status are listed too", pod.Containers)
	}

	second, err := f.gateway.Pods(f.ctx, model.ResourceApplication, f.app, PodQuery{Page: 2, Size: 2})
	requireNoError(t, err)
	if engine.last.Continue != "2" || second.Total != 3 || len(second.List) != 1 || second.List[0].Name != "web-3" {
		t.Fatalf("second page = %+v (continue %q)", second, engine.last.Continue)
	}
	beyond, err := f.gateway.Pods(f.ctx, model.ResourceApplication, f.app, PodQuery{Page: 5, Size: 2})
	requireNoError(t, err)
	if beyond.Total != 3 || len(beyond.List) != 0 {
		t.Fatalf("past the last page = %+v", beyond)
	}
}

func TestWorkspaceAndClusterPodsFilters(t *testing.T) {
	engine := &fakeEngine{}
	f := newActionFixture(t, engine.funcs())

	_, err := f.gateway.Pods(f.ctx, model.ResourceWorkspace, f.workspace, PodQuery{Cluster: "east", Node: "n1", Page: 1, Size: 20})
	requireNoError(t, err)
	if got := sortedFields(engine.last); got != "cluster=east,metadata.namespace=tenant,spec.nodeName=n1" {
		t.Errorf("workspace field selector = %q", got)
	}
	if engine.last.LabelSelector != nil {
		t.Errorf("workspace pods are not filtered by label: %v", engine.last.LabelSelector)
	}

	requireNoError(t, f.db.Create(&model.ResourceRecord{ID: "cluster_east", Kind: model.ResourceCluster, Name: "east", EngineName: "east", SyncState: "synced"}).Error)
	_, err = f.gateway.Pods(f.ctx, model.ResourceCluster, "cluster_east", PodQuery{Namespace: "kube-system", Name: "coredns-1", Page: 1, Size: 20})
	requireNoError(t, err)
	if got := sortedFields(engine.last); got != "cluster=east,metadata.name=coredns-1,metadata.namespace=kube-system" {
		t.Errorf("cluster field selector = %q", got)
	}
	other, err := f.gateway.Pods(f.ctx, model.ResourceCluster, "cluster_east", PodQuery{Cluster: "west", Page: 1, Size: 20})
	requireNoError(t, err)
	if other.Total != 0 || len(other.List) != 0 {
		t.Errorf("another cluster's filter on a cluster = %+v", other)
	}
}

func TestFleetPodsSpanClusters(t *testing.T) {
	engine := &fakeEngine{items: []clusterv1alpha1.ClusterPod{clusterPod("east", "web-1"), clusterPod("west", "web-2")}}
	f := newActionFixture(t, engine.funcs())

	page, err := f.gateway.FleetPods(f.ctx, PodQuery{Page: 1, Size: 20})
	requireNoError(t, err)
	if got := sortedFields(engine.last); got != "" {
		t.Errorf("unfiltered fleet field selector = %q", got)
	}
	if engine.last.LabelSelector != nil {
		t.Errorf("fleet pods are not filtered by label: %v", engine.last.LabelSelector)
	}
	if page.Total != 2 || len(page.List) != 2 || page.List[1].Cluster != "west" {
		t.Fatalf("page = %+v", page)
	}

	_, err = f.gateway.FleetPods(f.ctx, PodQuery{Cluster: "east", Namespace: "kube-system", Node: "n1", Phase: "Failed", Name: "coredns-1", Page: 1, Size: 20})
	requireNoError(t, err)
	if got := sortedFields(engine.last); got != "cluster=east,metadata.name=coredns-1,metadata.namespace=kube-system,spec.nodeName=n1,status.phase=Failed" {
		t.Errorf("fleet field selector = %q", got)
	}
	if _, err := f.gateway.FleetPods(f.ctx, PodQuery{Node: "Bad_Node", Page: 1, Size: 20}); err == nil || errors.Is(err, ErrPodsUnavailable) {
		t.Errorf("err = %v, want a validation error", err)
	}
}

func TestPodsRejectBadFiltersAndReportEngineErrors(t *testing.T) {
	engine := &fakeEngine{}
	f := newActionFixture(t, engine.funcs())
	for _, q := range []PodQuery{
		{Namespace: "kube-system"},
		{Phase: "Crashing"},
		{Node: "Bad_Node"},
	} {
		q.Page, q.Size = 1, 20
		if _, err := f.gateway.Pods(f.ctx, model.ResourceApplication, f.app, q); err == nil || errors.Is(err, ErrPodsUnavailable) {
			t.Errorf("%+v: err = %v, want a validation error", q, err)
		}
	}
	if _, err := f.gateway.Pods(f.ctx, model.ResourceApplication, "application_missing", PodQuery{Page: 1, Size: 20}); err == nil {
		t.Error("unknown application accepted")
	}
	engine.err = errors.New("the server is currently unable to handle the request")
	if _, err := f.gateway.Pods(f.ctx, model.ResourceWorkspace, f.workspace, PodQuery{Page: 1, Size: 20}); !errors.Is(err, ErrPodsUnavailable) {
		t.Errorf("err = %v, want ErrPodsUnavailable", err)
	}
}
