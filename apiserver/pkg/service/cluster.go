package service

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/fize/kumquat/apiserver/pkg/model"
	clusterv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/cluster/v1alpha1"
	"gorm.io/gorm"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type ClusterService struct {
	k8sClient client.Client
	db        *gorm.DB
}

func NewClusterService(k8sClient client.Client, db ...*gorm.DB) *ClusterService {
	svc := &ClusterService{k8sClient: k8sClient}
	if len(db) > 0 {
		svc.db = db[0]
	}
	return svc
}

func (s *ClusterService) resolveClusterName(ctx context.Context, idOrName string) string {
	if s.db == nil {
		return idOrName
	}
	var r model.ResourceRecord
	if err := s.db.WithContext(ctx).Where("id = ? AND kind = ?", idOrName, model.ResourceCluster).First(&r).Error; err == nil && r.EngineName != "" {
		return r.EngineName
	}
	return idOrName
}

type ListClustersRequest struct {
	State          string
	ConnectionMode string
	Limit          int64
	Continue       string
}

type ListClustersResponse struct {
	Items    []clusterv1alpha1.Cluster `json:"items"`
	Continue string                    `json:"continue,omitempty"`
}

func (s *ClusterService) List(ctx context.Context, req *ListClustersRequest) (*ListClustersResponse, error) {
	clusterList := &clusterv1alpha1.ClusterList{}
	opts := []client.ListOption{}
	if req.Limit > 0 {
		opts = append(opts, client.Limit(req.Limit))
	}
	if req.Continue != "" {
		opts = append(opts, client.Continue(req.Continue))
	}

	if err := s.k8sClient.List(ctx, clusterList, opts...); err != nil {
		return nil, wrapK8sError(err, "failed to list clusters")
	}

	// Filter
	var filtered []clusterv1alpha1.Cluster
	for _, cluster := range clusterList.Items {
		if req.State != "" && string(cluster.Status.State) != req.State {
			continue
		}
		if req.ConnectionMode != "" && string(cluster.Spec.ConnectionMode) != req.ConnectionMode {
			continue
		}
		filtered = append(filtered, cluster)
	}

	return &ListClustersResponse{
		Items:    filtered,
		Continue: clusterList.Continue,
	}, nil
}

// Get gets single cluster details
func (s *ClusterService) Get(ctx context.Context, name string) (*clusterv1alpha1.Cluster, error) {
	name = s.resolveClusterName(ctx, name)
	cluster := &clusterv1alpha1.Cluster{}
	if err := s.k8sClient.Get(ctx, client.ObjectKey{Name: name}, cluster); err != nil {
		return nil, wrapK8sError(err, fmt.Sprintf("failed to get cluster %s", name))
	}
	return cluster, nil
}

// Delete deletes cluster
func (s *ClusterService) Delete(ctx context.Context, name string) error {
	name = s.resolveClusterName(ctx, name)
	cluster := &clusterv1alpha1.Cluster{}
	cluster.Name = name
	if err := s.k8sClient.Delete(ctx, cluster); err != nil {
		return wrapK8sError(err, fmt.Sprintf("failed to delete cluster %s", name))
	}
	return nil
}

// UpdateClusterAddonsRequest update cluster addons request
type UpdateClusterAddonsRequest struct {
	Name   string
	Addons []clusterv1alpha1.ClusterAddon
}

// UpdateAddons updates cluster addons configuration
func (s *ClusterService) UpdateAddons(ctx context.Context, req *UpdateClusterAddonsRequest) error {
	clusterName := s.resolveClusterName(ctx, req.Name)
	patchData, _ := json.Marshal(map[string]interface{}{
		"spec": map[string]interface{}{
			"addons": req.Addons,
		},
	})
	patch := client.RawPatch(types.MergePatchType, patchData)

	cluster := &clusterv1alpha1.Cluster{}
	cluster.Name = clusterName

	if err := s.k8sClient.Patch(ctx, cluster, patch); err != nil {
		return wrapK8sError(err, fmt.Sprintf("failed to update cluster addons %s", req.Name))
	}
	return nil
}

// GetClusterAddons gets cluster addons configuration
func (s *ClusterService) GetClusterAddons(ctx context.Context, name string) ([]clusterv1alpha1.ClusterAddon, []clusterv1alpha1.AddonStatus, error) {
	cluster, err := s.Get(ctx, name)
	if err != nil {
		return nil, nil, err
	}
	return cluster.Spec.Addons, cluster.Status.AddonStatus, nil
}
