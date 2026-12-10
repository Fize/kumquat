package service

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/fize/kumquat/apiserver/pkg/dto"
	"github.com/fize/kumquat/apiserver/pkg/model"
	clusterv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/cluster/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/util/validation"
)

// ErrPodNotFound means the pod is not among those of the resource.
var ErrPodNotFound = errors.New("pod not found")

// PodRef names one pod of an application, workspace or cluster. Namespace
// is needed only for a cluster, whose pods span namespaces.
type PodRef struct {
	Cluster   string
	Namespace string
	Name      string
}

// PodLogQuery picks the container log to read.
type PodLogQuery struct {
	Container string
	Previous  bool
	TailLines int64
}

// pod finds a pod among those of the resource the caller may read, so a log
// or event read never reaches beyond it.
func (s *ResourceGateway) pod(ctx context.Context, kind, id string, ref PodRef) (*dto.Pod, error) {
	if ref.Cluster == "" || ref.Name == "" {
		return nil, errors.New("cluster and pod name are required")
	}
	if kind == model.ResourceCluster && ref.Namespace == "" {
		return nil, errors.New("namespace is required for a pod of a cluster")
	}
	page, err := s.Pods(ctx, kind, id, PodQuery{Cluster: ref.Cluster, Namespace: ref.Namespace, Name: ref.Name, Page: 1, Size: 1})
	if err != nil {
		return nil, err
	}
	if len(page.List) == 0 {
		return nil, ErrPodNotFound
	}
	return &page.List[0], nil
}

// PodLog reads the tail of a container log of one pod of the resource.
func (s *ResourceGateway) PodLog(ctx context.Context, kind, id string, ref PodRef, q PodLogQuery) (*dto.PodLog, error) {
	if q.Container != "" && len(validation.IsDNS1123Label(q.Container)) > 0 {
		return nil, fmt.Errorf("container %q is not a valid name", q.Container)
	}
	if q.TailLines < 0 || q.TailLines > 5000 {
		return nil, errors.New("tailLines must be between 1 and 5000")
	}
	pod, err := s.pod(ctx, kind, id, ref)
	if err != nil {
		return nil, err
	}
	container := q.Container
	if container == "" && len(pod.Containers) > 0 {
		container = pod.Containers[0].Name
	}
	req := &clusterv1alpha1.ClusterPodLog{Spec: clusterv1alpha1.ClusterPodLogSpec{
		Cluster: pod.Cluster, Namespace: pod.Namespace, Pod: pod.Name, Container: container, Previous: q.Previous,
	}}
	if q.TailLines > 0 {
		req.Spec.TailLines = &q.TailLines
	}
	if err := s.k8s.Create(ctx, req); err != nil {
		return nil, memberPodError(err)
	}
	return &dto.PodLog{Container: container, Previous: q.Previous, Content: req.Status.Content, Truncated: req.Status.Truncated}, nil
}

// PodEvents lists the events of one pod of the resource, newest first.
func (s *ResourceGateway) PodEvents(ctx context.Context, kind, id string, ref PodRef) ([]dto.PodEvent, error) {
	pod, err := s.pod(ctx, kind, id, ref)
	if err != nil {
		return nil, err
	}
	req := &clusterv1alpha1.ClusterPodEvents{Spec: clusterv1alpha1.ClusterPodEventsSpec{Cluster: pod.Cluster, Namespace: pod.Namespace, Pod: pod.Name}}
	if err := s.k8s.Create(ctx, req); err != nil {
		return nil, memberPodError(err)
	}
	out := make([]dto.PodEvent, 0, len(req.Status.Items))
	for _, e := range req.Status.Items {
		v := dto.PodEvent{Type: e.Type, Reason: e.Reason, Message: e.Message, Count: e.Count, Source: e.Source}
		if e.FirstTime != nil {
			t := e.FirstTime.Time
			v.FirstSeenAt = &t
		}
		if e.LastTime != nil {
			t := e.LastTime.Time
			v.LastSeenAt = &t
		}
		out = append(out, v)
	}
	return out, nil
}

// memberPodError keeps what the caller can act on: the pod is gone, or the
// container has no log yet (not started, or no previous instance), as a
// request error with the member cluster's message. Everything else means
// Engine or the member cluster could not answer.
func memberPodError(err error) error {
	switch {
	case apierrors.IsNotFound(err):
		return ErrPodNotFound
	case apierrors.IsBadRequest(err):
		return errors.New(err.Error())
	}
	return fmt.Errorf("%w: %v", ErrPodsUnavailable, err)
}

// ParseTailLines reads the tailLines query parameter; empty means Engine's
// default.
func ParseTailLines(v string) (int64, error) {
	if v == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 1 {
		return 0, errors.New("tailLines must be between 1 and 5000")
	}
	return n, nil
}
