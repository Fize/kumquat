package clusterpod

import (
	"context"
	"errors"
	"testing"

	clusterv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/cluster/v1alpha1"
	storagev1alpha1 "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/internalversion"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

type fakeSource map[string]struct {
	reader client.Reader
	synced bool
	err    error
}

func (f fakeSource) Pods(_ context.Context, cluster string) (client.Reader, bool, error) {
	s := f[cluster]
	return s.reader, s.synced, s.err
}

func pod(ns, name, node string, phase corev1.PodPhase, lbls map[string]string) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, Labels: lbls},
		Spec:       corev1.PodSpec{NodeName: node, Containers: []corev1.Container{{Name: "app", Image: "nginx"}}},
		Status: corev1.PodStatus{Phase: phase,
			Conditions:        []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
			ContainerStatuses: []corev1.ContainerStatus{{Name: "app", Ready: true, RestartCount: 2, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}}},
	}
}

func cluster(name string, mode storagev1alpha1.ClusterConnectionMode, adopted bool, state storagev1alpha1.ClusterState) *storagev1alpha1.ManagedCluster {
	return &storagev1alpha1.ManagedCluster{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec:       storagev1alpha1.ManagedClusterSpec{ConnectionMode: mode, Adopted: adopted},
		Status:     storagev1alpha1.ManagedClusterStatus{State: state},
	}
}

func newREST(t *testing.T) *REST {
	t.Helper()
	scheme := runtime.NewScheme()
	_ = storagev1alpha1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	hub := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		cluster("a", storagev1alpha1.ClusterConnectionModeHub, false, storagev1alpha1.ClusterReady),
		cluster("b", storagev1alpha1.ClusterConnectionModeEdge, true, storagev1alpha1.ClusterOffline),
		cluster("c", storagev1alpha1.ClusterConnectionModeHub, false, storagev1alpha1.ClusterReady),
		cluster("d", storagev1alpha1.ClusterConnectionModeHub, false, storagev1alpha1.ClusterReady),
		cluster("pending-edge", storagev1alpha1.ClusterConnectionModeEdge, false, storagev1alpha1.ClusterPending),
	).Build()
	app := map[string]string{"kumquat.io/application-id": "application_1"}
	a := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		pod("shop", "web-2", "n1", corev1.PodRunning, app),
		pod("shop", "web-1", "n2", corev1.PodRunning, app),
		pod("shop", "batch", "n1", corev1.PodSucceeded, nil),
		pod("other", "x", "n1", corev1.PodPending, nil),
	).Build()
	b := fake.NewClientBuilder().WithScheme(scheme).WithObjects(pod("shop", "web-3", "e1", corev1.PodRunning, app)).Build()
	return NewREST(hub, fakeSource{
		"a": {reader: a, synced: true},
		"b": {reader: b, synced: true},
		"c": {synced: false, reader: a},
		"d": {err: errors.New("cluster d is not connected via tunnel")},
	})
}

func list(t *testing.T, r *REST, opts *internalversion.ListOptions) *clusterv1alpha1.ClusterPodList {
	t.Helper()
	out, err := r.List(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	return out.(*clusterv1alpha1.ClusterPodList)
}

func names(l *clusterv1alpha1.ClusterPodList) []string {
	var out []string
	for _, p := range l.Items {
		out = append(out, p.Cluster+"/"+p.Namespace+"/"+p.Name)
	}
	return out
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestListAcrossClustersWithSources(t *testing.T) {
	l := list(t, newREST(t), nil)
	want := []string{"a/other/x", "a/shop/batch", "a/shop/web-1", "a/shop/web-2", "b/shop/web-3"}
	if !equal(names(l), want) {
		t.Fatalf("items = %v, want %v", names(l), want)
	}
	if len(l.Sources) != 4 {
		t.Fatalf("sources = %+v; the unadopted edge cluster must be skipped", l.Sources)
	}
	byName := map[string]clusterv1alpha1.ClusterPodSource{}
	for _, s := range l.Sources {
		byName[s.Cluster] = s
	}
	if s := byName["a"]; !s.Synced || s.Stale {
		t.Errorf("a = %+v", s)
	}
	if s := byName["b"]; !s.Synced || !s.Stale {
		t.Errorf("offline b must be served stale: %+v", s)
	}
	if s := byName["c"]; s.Synced || s.Message == "" {
		t.Errorf("loading c = %+v", s)
	}
	if s := byName["d"]; s.Synced || s.Message != "cluster d is not connected via tunnel" {
		t.Errorf("unreachable d = %+v", s)
	}
	p := l.Items[2]
	if !p.Status.Ready || p.Status.ContainerStatuses[0].State != "Running" || p.Status.ContainerStatuses[0].RestartCount != 2 || p.Spec.Containers[0].Image != "nginx" {
		t.Errorf("summary = %+v", p)
	}
}

func TestListFilters(t *testing.T) {
	r := newREST(t)
	app := labels.SelectorFromSet(labels.Set{"kumquat.io/application-id": "application_1"})
	cases := []struct {
		name   string
		fields string
		labels labels.Selector
		want   []string
	}{
		{"application", "", app, []string{"a/shop/web-1", "a/shop/web-2", "b/shop/web-3"}},
		{"cluster and namespace", "cluster=a,metadata.namespace=shop", nil, []string{"a/shop/batch", "a/shop/web-1", "a/shop/web-2"}},
		{"node", "spec.nodeName=n1", nil, []string{"a/other/x", "a/shop/batch", "a/shop/web-2"}},
		{"phase", "status.phase=Pending", nil, []string{"a/other/x"}},
		{"name", "metadata.name==web-3", nil, []string{"b/shop/web-3"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			opts := &internalversion.ListOptions{LabelSelector: tc.labels}
			if tc.fields != "" {
				opts.FieldSelector = fields.ParseSelectorOrDie(tc.fields)
			}
			if got := names(list(t, r, opts)); !equal(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
	if l := list(t, r, &internalversion.ListOptions{FieldSelector: fields.ParseSelectorOrDie("cluster=b")}); len(l.Sources) != 1 || l.Sources[0].Cluster != "b" {
		t.Errorf("a cluster filter reports only that cluster: %+v", l.Sources)
	}
}

func TestListPages(t *testing.T) {
	r := newREST(t)
	first := list(t, r, &internalversion.ListOptions{Limit: 2})
	if !equal(names(first), []string{"a/other/x", "a/shop/batch"}) || first.Continue != "2" || *first.RemainingItemCount != 3 {
		t.Fatalf("first page = %v continue=%q", names(first), first.Continue)
	}
	last := list(t, r, &internalversion.ListOptions{Limit: 2, Continue: "4"})
	if !equal(names(last), []string{"b/shop/web-3"}) || last.Continue != "" || last.RemainingItemCount != nil {
		t.Fatalf("last page = %v continue=%q", names(last), last.Continue)
	}
	if l := list(t, r, &internalversion.ListOptions{Continue: "99"}); len(l.Items) != 0 {
		t.Fatalf("past the end = %v", names(l))
	}
}

func TestListRejectsUnsupportedSelectors(t *testing.T) {
	r := newREST(t)
	for _, opts := range []*internalversion.ListOptions{
		{FieldSelector: fields.ParseSelectorOrDie("spec.schedulerName=x")},
		{FieldSelector: fields.ParseSelectorOrDie("status.phase!=Running")},
		{Continue: "abc"},
	} {
		if _, err := r.List(context.Background(), opts); !apierrors.IsBadRequest(err) {
			t.Errorf("%+v: err = %v, want BadRequest", opts, err)
		}
	}
}

func TestConvertToTable(t *testing.T) {
	r := newREST(t)
	l := list(t, r, &internalversion.ListOptions{FieldSelector: fields.ParseSelectorOrDie("metadata.name=web-3")})
	table, err := r.ConvertToTable(context.Background(), l, nil)
	if err != nil {
		t.Fatal(err)
	}
	cells := table.Rows[0].Cells
	if cells[0] != "b" || cells[2] != "web-3" || cells[3] != "1/1" || cells[4] != "Running" || cells[5] != int32(2) {
		t.Errorf("cells = %v", cells)
	}
}
