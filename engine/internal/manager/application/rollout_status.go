package application

import (
	"context"
	"errors"
	"fmt"

	apps "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
)

type RolloutStatusAggregator struct {
	ClientManager clientManager
	Adapters      map[apps.RolloutProvider]RolloutAdapter
}

func NewRolloutStatusAggregator(cm clientManager, adapters map[apps.RolloutProvider]RolloutAdapter) *RolloutStatusAggregator {
	return &RolloutStatusAggregator{ClientManager: cm, Adapters: adapters}
}
func (a *RolloutStatusAggregator) AggregateRolloutStatus(ctx context.Context, app *apps.Application, clusters []string) error {
	if app.Spec.RolloutStrategy == nil {
		return nil
	}
	adapter := a.Adapters[app.Spec.RolloutStrategy.Provider]
	if adapter == nil {
		return fmt.Errorf("unsupported provider")
	}
	var errs []error
	for _, name := range clusters {
		pending := false
		for _, cs := range app.Status.ClustersStatus {
			if cs.ClusterName == name && cs.Rollout != nil && cs.Rollout.Phase == apps.RolloutPhasePending {
				pending = true
				break
			}
		}
		if pending {
			continue
		}
		cli, e := a.ClientManager.GetClient(ctx, name)
		if e != nil {
			errs = append(errs, e)
			continue
		}
		s, e := adapter.Observe(ctx, app, RolloutTarget{Client: cli, Cluster: name})
		if s != nil {
			a.updateClusterRolloutStatus(app, name, s)
		}
		if e != nil {
			errs = append(errs, e)
		}
	}
	return errors.Join(errs...)
}
func (a *RolloutStatusAggregator) updateClusterRolloutStatus(app *apps.Application, name string, s *apps.RolloutStatus) {
	for i := range app.Status.ClustersStatus {
		if app.Status.ClustersStatus[i].ClusterName == name {
			app.Status.ClustersStatus[i].Rollout = s
			return
		}
	}
	app.Status.ClustersStatus = append(app.Status.ClustersStatus, apps.ClusterStatus{ClusterName: name, Rollout: s})
}
