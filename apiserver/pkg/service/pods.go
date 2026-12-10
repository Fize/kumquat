package service

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/fize/kumquat/apiserver/pkg/dto"
	"github.com/fize/kumquat/apiserver/pkg/model"
	appsv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	clusterv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/cluster/v1alpha1"
	enginelabels "github.com/fize/kumquat/engine/pkg/util/labels"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// ErrPodsUnavailable means Engine could not answer a pod query.
var ErrPodsUnavailable = errors.New("pods are unavailable")

var podPhases = map[string]bool{"Pending": true, "Running": true, "Succeeded": true, "Failed": true, "Unknown": true}

// PodQuery filters the pods of an application, workspace or cluster. Every
// filter matches exactly; Namespace applies to clusters only, whose pods span
// namespaces.
type PodQuery struct {
	Cluster   string
	Namespace string
	Node      string
	Phase     string
	Name      string
	Page      int
	Size      int
}

func (q PodQuery) validate(kind string) error {
	if q.Namespace != "" && kind != model.ResourceCluster {
		return errors.New("namespace filters only the pods of a cluster")
	}
	if q.Phase != "" && !podPhases[q.Phase] {
		return fmt.Errorf("phase %q is not one of Pending, Running, Succeeded, Failed, Unknown", q.Phase)
	}
	for field, value := range map[string]string{"cluster": q.Cluster, "namespace": q.Namespace, "node": q.Node, "name": q.Name} {
		if value != "" && len(validation.IsDNS1123Subdomain(value)) > 0 {
			return fmt.Errorf("%s %q is not a valid name", field, value)
		}
	}
	return nil
}

// Pods lists one page of the pods of an application, a workspace or a
// cluster from Engine's member-cluster caches.
func (s *ResourceGateway) Pods(ctx context.Context, kind, id string, q PodQuery) (*dto.PodPage, error) {
	if err := q.validate(kind); err != nil {
		return nil, err
	}
	actor := principalFrom(ctx)
	var record model.ResourceRecord
	if err := resourceActive(kindScope(s.db.WithContext(ctx), actor, kind)).Where("id = ? AND kind = ?", id, kind).First(&record).Error; err != nil {
		return nil, err
	}
	page := &dto.PodPage{Page: q.Page, Size: q.Size, List: []dto.Pod{}, Sources: []dto.PodSource{}}
	fields := client.MatchingFields{}
	matching := client.MatchingLabels{}
	switch kind {
	case model.ResourceApplication:
		// The label on the Application, not the record ID: an application
		// Engine reported before the API adopted it keeps its own identity.
		var app appsv1alpha1.Application
		err := s.k8s.Get(ctx, client.ObjectKey{Namespace: record.EngineNamespace, Name: record.EngineName}, &app)
		if apierrors.IsNotFound(err) {
			return page, nil
		}
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrPodsUnavailable, err)
		}
		appID := app.Labels[enginelabels.ApplicationIDKey]
		if appID == "" {
			return page, nil
		}
		fields[clusterv1alpha1.ClusterPodFieldNamespace] = record.EngineNamespace
		matching[enginelabels.ApplicationIDKey] = appID
	case model.ResourceWorkspace:
		fields[clusterv1alpha1.ClusterPodFieldNamespace] = record.EngineNamespace
	case model.ResourceCluster:
		fields[clusterv1alpha1.ClusterPodFieldCluster] = record.EngineName
		if q.Namespace != "" {
			fields[clusterv1alpha1.ClusterPodFieldNamespace] = q.Namespace
		}
	default:
		return nil, fmt.Errorf("unsupported resource kind %q", kind)
	}
	if q.Cluster != "" {
		if kind == model.ResourceCluster && q.Cluster != record.EngineName {
			return page, nil
		}
		fields[clusterv1alpha1.ClusterPodFieldCluster] = q.Cluster
	}
	for field, value := range map[string]string{clusterv1alpha1.ClusterPodFieldNode: q.Node, clusterv1alpha1.ClusterPodFieldPhase: q.Phase, clusterv1alpha1.ClusterPodFieldName: q.Name} {
		if value != "" {
			fields[field] = value
		}
	}

	return s.podPage(ctx, fields, matching, q)
}

// FleetPods lists one page of pods across every member cluster. Clusters sit
// outside the module tree, so the cluster read permission alone gates it.
func (s *ResourceGateway) FleetPods(ctx context.Context, q PodQuery) (*dto.PodPage, error) {
	if err := q.validate(model.ResourceCluster); err != nil {
		return nil, err
	}
	fields := client.MatchingFields{}
	for field, value := range map[string]string{
		clusterv1alpha1.ClusterPodFieldCluster:   q.Cluster,
		clusterv1alpha1.ClusterPodFieldNamespace: q.Namespace,
		clusterv1alpha1.ClusterPodFieldNode:      q.Node,
		clusterv1alpha1.ClusterPodFieldPhase:     q.Phase,
		clusterv1alpha1.ClusterPodFieldName:      q.Name,
	} {
		if value != "" {
			fields[field] = value
		}
	}
	return s.podPage(ctx, fields, client.MatchingLabels{}, q)
}

func (s *ResourceGateway) podPage(ctx context.Context, fields client.MatchingFields, matching client.MatchingLabels, q PodQuery) (*dto.PodPage, error) {
	page := &dto.PodPage{Page: q.Page, Size: q.Size, List: []dto.Pod{}, Sources: []dto.PodSource{}}
	offset := (q.Page - 1) * q.Size
	list, err := s.listPods(ctx, fields, matching, offset, q.Size)
	if err != nil {
		return nil, err
	}
	if len(list.Items) == 0 && offset > 0 {
		// Past the last page: count from the start for the total.
		head, err := s.listPods(ctx, fields, matching, 0, 1)
		if err != nil {
			return nil, err
		}
		page.Total = int64(len(head.Items)) + remaining(head)
		page.Sources = podSources(list.Sources)
		return page, nil
	}
	page.Total = int64(offset+len(list.Items)) + remaining(list)
	page.Sources = podSources(list.Sources)
	for i := range list.Items {
		page.List = append(page.List, podView(&list.Items[i]))
	}
	return page, nil
}

func (s *ResourceGateway) listPods(ctx context.Context, fields client.MatchingFields, matching client.MatchingLabels, offset, limit int) (*clusterv1alpha1.ClusterPodList, error) {
	list := &clusterv1alpha1.ClusterPodList{}
	opts := []client.ListOption{fields, client.Limit(int64(limit))}
	if len(matching) > 0 {
		opts = append(opts, matching)
	}
	if offset > 0 {
		opts = append(opts, client.Continue(strconv.Itoa(offset)))
	}
	if err := s.k8s.List(ctx, list, opts...); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrPodsUnavailable, err)
	}
	return list, nil
}

func remaining(list *clusterv1alpha1.ClusterPodList) int64 {
	if list.RemainingItemCount == nil {
		return 0
	}
	return *list.RemainingItemCount
}

func podSources(in []clusterv1alpha1.ClusterPodSource) []dto.PodSource {
	out := make([]dto.PodSource, len(in))
	for i, s := range in {
		out[i] = dto.PodSource{Cluster: s.Cluster, Synced: s.Synced, Stale: s.Stale, Message: s.Message}
		if s.LastKeepAliveTime != nil {
			t := s.LastKeepAliveTime.Time
			out[i].LastHeartbeatAt = &t
		}
	}
	return out
}

func podView(p *clusterv1alpha1.ClusterPod) dto.Pod {
	out := dto.Pod{
		Cluster:    p.Cluster,
		Namespace:  p.Namespace,
		Name:       p.Name,
		Node:       p.Spec.NodeName,
		Phase:      p.Status.Phase,
		Reason:     p.Status.Reason,
		Message:    p.Status.Message,
		Ready:      p.Status.Ready,
		PodIP:      p.Status.PodIP,
		CreatedAt:  p.CreationTimestamp.Time,
		Deleting:   p.DeletionTimestamp != nil,
		Containers: []dto.PodContainer{},
	}
	if p.Status.StartAt != nil {
		t := p.Status.StartAt.Time
		out.StartedAt = &t
	}
	for _, ref := range p.OwnerReferences {
		if ref.Controller != nil && *ref.Controller {
			out.Owner = &dto.PodOwner{Kind: ref.Kind, Name: ref.Name}
		}
	}
	images := map[string]string{}
	for _, c := range p.Spec.Containers {
		images[c.Name] = c.Image
	}
	seen := map[string]bool{}
	for _, cs := range p.Status.ContainerStatuses {
		seen[cs.Name] = true
		out.Containers = append(out.Containers, dto.PodContainer{Name: cs.Name, Image: images[cs.Name], Ready: cs.Ready, Restarts: cs.RestartCount, State: cs.State, Reason: cs.Reason})
		out.Restarts += cs.RestartCount
		if cs.Ready {
			out.ReadyContainers++
		}
		if out.Reason == "" && cs.State != "Running" && cs.Reason != "" {
			out.Reason = cs.Reason
		}
	}
	for _, c := range p.Spec.Containers {
		if !seen[c.Name] {
			out.Containers = append(out.Containers, dto.PodContainer{Name: c.Name, Image: c.Image})
		}
	}
	return out
}
