package application

import (
	"fmt"
	"math"

	appsv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
)

type GlobalReplicaCalculator struct{}

func NewGlobalReplicaCalculator() *GlobalReplicaCalculator {
	return &GlobalReplicaCalculator{}
}

type ClusterReplicaAssignment struct {
	ClusterName    string
	TotalReplicas  int32
	CanaryReplicas int32
	StableReplicas int32
	ClusterIndex   int
}

func (c *GlobalReplicaCalculator) CalculateReplicas(
	globalPercent int32,
	totalReplicas int32,
	topology []appsv1alpha1.ClusterTopology,
	distribution *appsv1alpha1.GlobalReplicaDistribution,
) (map[string]ClusterReplicaAssignment, error) {
	if len(topology) == 0 {
		return nil, fmt.Errorf("topology cannot be empty")
	}

	globalCanaryReplicas := int32(math.Ceil(float64(totalReplicas) * float64(globalPercent) / 100.0))

	if distribution == nil {
		return c.calculateProportional(globalCanaryReplicas, topology), nil
	}

	switch distribution.Mode {
	case appsv1alpha1.DistributionModeEqual:
		return c.calculateEqual(globalCanaryReplicas, topology), nil
	case appsv1alpha1.DistributionModeWeighted:
		return c.calculateWeighted(globalCanaryReplicas, topology, distribution.ClusterWeights)
	case appsv1alpha1.DistributionModeSequential:
		return c.calculateSequential(globalCanaryReplicas, topology)
	default:
		return nil, fmt.Errorf("unknown distribution mode: %s", distribution.Mode)
	}
}

func (c *GlobalReplicaCalculator) calculateProportional(
	globalCanaryReplicas int32,
	topology []appsv1alpha1.ClusterTopology,
) map[string]ClusterReplicaAssignment {
	result := make(map[string]ClusterReplicaAssignment)

	var totalReplicas int32
	for _, t := range topology {
		totalReplicas += t.Replicas
	}

	remainingCanary := globalCanaryReplicas
	for i, t := range topology {
		clusterCanary := int32(math.Ceil(float64(globalCanaryReplicas) * float64(t.Replicas) / float64(totalReplicas)))
		if i == len(topology)-1 {
			// Last cluster gets remaining to avoid rounding issues
			clusterCanary = remainingCanary
		}
		if clusterCanary > t.Replicas {
			clusterCanary = t.Replicas
		}
		remainingCanary -= clusterCanary

		result[t.Name] = ClusterReplicaAssignment{
			ClusterName:    t.Name,
			TotalReplicas:  t.Replicas,
			CanaryReplicas: clusterCanary,
			StableReplicas: t.Replicas - clusterCanary,
			ClusterIndex:   i,
		}
	}

	return result
}

func (c *GlobalReplicaCalculator) calculateEqual(
	globalCanaryReplicas int32,
	topology []appsv1alpha1.ClusterTopology,
) map[string]ClusterReplicaAssignment {
	result := make(map[string]ClusterReplicaAssignment)

	canaryPerCluster := globalCanaryReplicas / int32(len(topology))
	remaining := globalCanaryReplicas % int32(len(topology))

	for i, t := range topology {
		clusterCanary := canaryPerCluster
		if i < int(remaining) {
			clusterCanary++
		}
		if clusterCanary > t.Replicas {
			clusterCanary = t.Replicas
		}

		result[t.Name] = ClusterReplicaAssignment{
			ClusterName:    t.Name,
			TotalReplicas:  t.Replicas,
			CanaryReplicas: clusterCanary,
			StableReplicas: t.Replicas - clusterCanary,
			ClusterIndex:   i,
		}
	}

	return result
}

func (c *GlobalReplicaCalculator) calculateWeighted(
	globalCanaryReplicas int32,
	topology []appsv1alpha1.ClusterTopology,
	weights []appsv1alpha1.ClusterReplicaWeight,
) (map[string]ClusterReplicaAssignment, error) {
	result := make(map[string]ClusterReplicaAssignment)

	weightMap := make(map[string]int32)
	var totalWeight int32
	for _, w := range weights {
		weightMap[w.ClusterName] = w.Weight
		totalWeight += w.Weight
	}

	if totalWeight == 0 {
		return c.calculateEqual(globalCanaryReplicas, topology), nil
	}

	remainingCanary := globalCanaryReplicas
	for i, t := range topology {
		weight := weightMap[t.Name]
		clusterCanary := int32(math.Ceil(float64(globalCanaryReplicas) * float64(weight) / float64(totalWeight)))
		if i == len(topology)-1 {
			clusterCanary = remainingCanary
		}
		if clusterCanary > t.Replicas {
			clusterCanary = t.Replicas
		}
		remainingCanary -= clusterCanary

		result[t.Name] = ClusterReplicaAssignment{
			ClusterName:    t.Name,
			TotalReplicas:  t.Replicas,
			CanaryReplicas: clusterCanary,
			StableReplicas: t.Replicas - clusterCanary,
			ClusterIndex:   i,
		}
	}

	return result, nil
}

func (c *GlobalReplicaCalculator) calculateSequential(
	globalCanaryReplicas int32,
	topology []appsv1alpha1.ClusterTopology,
) (map[string]ClusterReplicaAssignment, error) {
	result := make(map[string]ClusterReplicaAssignment)

	for i, t := range topology {
		var clusterCanary int32
		var clusterStable int32

		if i == 0 {
			clusterCanary = globalCanaryReplicas
			if clusterCanary > t.Replicas {
				clusterCanary = t.Replicas
			}
			clusterStable = t.Replicas - clusterCanary
		} else {
			clusterCanary = 0
			clusterStable = t.Replicas
		}

		result[t.Name] = ClusterReplicaAssignment{
			ClusterName:    t.Name,
			TotalReplicas:  t.Replicas,
			CanaryReplicas: clusterCanary,
			StableReplicas: clusterStable,
			ClusterIndex:   i,
		}
	}

	return result, nil
}

func (c *GlobalReplicaCalculator) CalculateGlobalProgress(
	assignments map[string]ClusterReplicaAssignment,
	totalReplicas int32,
) int32 {
	var updatedReplicas int32
	for _, assignment := range assignments {
		updatedReplicas += assignment.CanaryReplicas
	}

	if totalReplicas == 0 {
		return 0
	}
	return int32(float64(updatedReplicas) * 100.0 / float64(totalReplicas))
}
