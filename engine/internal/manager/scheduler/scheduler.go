package scheduler

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/fize/kumquat/engine/internal/manager/scheduler/cache"
	"github.com/fize/kumquat/engine/internal/manager/scheduler/framework"
	"github.com/fize/kumquat/engine/internal/manager/scheduler/metrics"
	"github.com/fize/kumquat/engine/internal/manager/scheduler/plugins/affinity"
	"github.com/fize/kumquat/engine/internal/manager/scheduler/plugins/capacity"
	"github.com/fize/kumquat/engine/internal/manager/scheduler/plugins/health"
	"github.com/fize/kumquat/engine/internal/manager/scheduler/plugins/resource"
	"github.com/fize/kumquat/engine/internal/manager/scheduler/plugins/taint"
	"github.com/fize/kumquat/engine/internal/manager/scheduler/plugins/topology"
	"github.com/fize/kumquat/engine/internal/manager/scheduler/plugins/volumerestriction"
	"github.com/fize/kumquat/engine/internal/manager/scheduler/queue"
	appsv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	clusterv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
	"github.com/fize/kumquat/engine/pkg/constants"
	"github.com/fize/kumquat/engine/pkg/observability"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

const DefaultTopologyKey = "topology.kubernetes.io/zone"

type Scheduler struct {
	client client.Client
	cache  cache.Cache
	queue  queue.SchedulingQueue

	framework framework.Framework
	config    *framework.SchedulerConfig
}

func NewScheduler(client client.Client, cache cache.Cache, queue queue.SchedulingQueue) *Scheduler {
	return NewSchedulerWithConfig(client, cache, queue, nil)
}

func NewSchedulerWithConfig(client client.Client, cache cache.Cache, queue queue.SchedulingQueue, config *framework.SchedulerConfig) *Scheduler {
	if config == nil {
		config = framework.DefaultSchedulerConfig()
	}

	filterPlugins := make([]framework.FilterPlugin, 0)
	for _, pc := range config.FilterPlugins {
		if !pc.Enabled {
			continue
		}
		var pl framework.Plugin
		switch pc.Name {
		case "Health":
			pl = health.New()
		case "Affinity":
			pl = affinity.New()
		case "TaintToleration":
			pl = taint.New()
		case "Capacity":
			pl = capacity.New()
		case "VolumeRestriction":
			pl = volumerestriction.New()
		}
		if pl != nil {
			if fp, ok := pl.(framework.FilterPlugin); ok {
				filterPlugins = append(filterPlugins, fp)
			}
		}
	}

	scorePlugins := make([]framework.ScorePlugin, 0)
	for _, pc := range config.ScorePlugins {
		if !pc.Enabled {
			continue
		}
		var pl framework.Plugin
		switch pc.Name {
		case "Affinity":
			pl = affinity.New()
		case "Resource":
			if strategy, ok := pc.Args["strategy"].(string); ok {
				pl = resource.NewWithStrategy(strategy)
			} else {
				pl = resource.New()
			}
		case "TopologySpread":
			if key, ok := pc.Args["topologyKey"].(string); ok {
				pl = topology.NewWithTopologyKey(key)
			} else {
				pl = topology.New()
			}
		}
		if pl != nil {
			if sp, ok := pl.(framework.ScorePlugin); ok {
				scorePlugins = append(scorePlugins, sp)
			}
		}
	}

	fw := framework.NewFrameworkWithConfig(filterPlugins, scorePlugins, config)

	return &Scheduler{
		client:    client,
		cache:     cache,
		queue:     queue,
		framework: fw,
		config:    config,
	}
}

func (s *Scheduler) Run(ctx context.Context) {
	logger := log.FromContext(ctx)
	logger.Info("Starting scheduler")

	// Pop blocks on an empty queue and does not watch ctx; closing the queue
	// unblocks it so the scheduler stops with the manager instead of holding
	// up shutdown (and the leader lease) until the grace period runs out.
	go func() {
		<-ctx.Done()
		s.queue.Close()
	}()
	wait.UntilWithContext(ctx, s.scheduleOne, time.Second)

	logger.Info("Stopping scheduler")
}

func (s *Scheduler) scheduleOne(ctx context.Context) {
	logger := observability.TraceLogger(ctx, log.FromContext(ctx))
	startTime := time.Now()
	var scheduleResult string = "error"

	metrics.SetQueueLength(s.queue.Len())

	app, err := s.queue.Pop()
	if err != nil {
		logger.Error(err, "Failed to pop application from queue")
		return
	}

	ctx, span := observability.Tracer().Start(ctx, "Scheduler.ScheduleOne",
		trace.WithAttributes(
			attribute.String("application.name", app.Name),
		),
	)
	defer span.End()

	defer func() {
		s.queue.Done(app)
		metrics.RecordSchedulingAttempt(scheduleResult, time.Since(startTime))
	}()

	logger.Info("Attempting to schedule application", "application", app.Name)

	snapshot := s.cache.Snapshot()
	if len(snapshot.Clusters) == 0 {
		logger.Info("No clusters available", "application", app.Name)
		scheduleResult = "unschedulable"
		s.markUnschedulable(ctx, app, "no cluster is ready to receive applications")
		s.requeue(app, fmt.Errorf("no clusters available"))
		return
	}

	candidateClusters := s.prefilterByAffinity(app, snapshot)

	state := framework.NewCycleState()
	feasibleClusters := make([]*clusterv1alpha1.ManagedCluster, 0)
	// rejected explains, per cluster, why the application cannot go there.
	rejected := map[string]string{}
	candidates := map[string]bool{}
	for _, clusterInfo := range candidateClusters {
		candidates[clusterInfo.Cluster.Name] = true
	}
	for name := range snapshot.Clusters {
		if !candidates[name] {
			rejected[name] = "does not match the cluster affinity"
		}
	}

	// An application runs in its workspace's namespace, so it can only go
	// where the workspace has provisioned that namespace.
	if s.client != nil {
		ws, err := workspaceOf(ctx, s.client, app.Namespace)
		if err != nil {
			logger.Error(err, "Failed to look up the workspace", "application", app.Name)
			s.requeue(app, err)
			return
		}
		if ws != nil {
			ready := provisioned(ws)
			kept := candidateClusters[:0:0]
			for _, clusterInfo := range candidateClusters {
				if ready[clusterInfo.Cluster.Name] {
					kept = append(kept, clusterInfo)
				} else {
					rejected[clusterInfo.Cluster.Name] = fmt.Sprintf("workspace %s is not provisioned on this cluster", ws.Name)
				}
			}
			candidateClusters = kept
		}
	}

	for _, clusterInfo := range candidateClusters {
		cluster := clusterInfo.Cluster
		status := s.framework.RunFilterPlugins(ctx, state, app, cluster)
		if status.IsSuccess() {
			feasibleClusters = append(feasibleClusters, cluster)
		} else {
			rejected[cluster.Name] = status.Message
			logger.V(1).Info("Cluster filtered out", "cluster", cluster.Name, "reason", status.Message)
		}
	}

	metrics.RecordFilterResults(len(candidateClusters), len(feasibleClusters))

	if len(feasibleClusters) == 0 {
		logger.Info("No feasible clusters found", "application", app.Name)
		scheduleResult = "unschedulable"
		s.markUnschedulable(ctx, app, unschedulableMessage(rejected))
		s.requeue(app, fmt.Errorf("no feasible clusters found"))
		return
	}

	existingPlacements := s.gatherExistingPlacements(ctx, snapshot)
	topologyKey := s.getTopologyKey()
	allClusters := s.getAllClustersFromSnapshot(snapshot)
	topology.UpdateTopologyDistribution(state, allClusters, existingPlacements, topologyKey)

	scores, status := s.framework.RunScorePlugins(ctx, state, app, feasibleClusters)
	if !status.IsSuccess() {
		logger.Error(nil, "Failed to score clusters", "reason", status.Message)
		s.requeue(app, fmt.Errorf("scoring failed: %s", status.Message))
		return
	}

	var placement []appsv1alpha1.ClusterTopology

	strategy := s.config.Strategy
	if val, ok := app.Annotations[framework.AnnotationSchedulerStrategy]; ok {
		if val == framework.StrategySpread || val == framework.StrategySingleCluster {
			strategy = val
		}
	}

	if strategy == framework.StrategySpread {
		if app.Spec.Workload.Kind == "StatefulSet" {
			placement = s.selectClustersStatefulSetWaterfill(app, scores, snapshot)
		} else {
			placement = s.selectClustersSpread(app, scores, snapshot)
		}
	} else {
		selectedCluster := s.selectCluster(scores)
		replicas := int32(1)
		if app.Spec.Replicas != nil {
			replicas = *app.Spec.Replicas
		}
		placement = []appsv1alpha1.ClusterTopology{
			{
				Name:     selectedCluster,
				Replicas: replicas,
			},
		}
	}

	if len(placement) == 0 {
		logger.Info("No clusters selected", "application", app.Name)
		scheduleResult = "unschedulable"
		s.markUnschedulable(ctx, app, "no cluster has room for the requested replicas")
		s.requeue(app, fmt.Errorf("no clusters selected"))
		return
	}

	if err := s.bind(ctx, app, placement); err != nil {
		logger.Error(err, "Failed to bind application", "application", app.Name)
		s.requeue(app, err)
		return
	}

	for _, p := range placement {
		if err := s.cache.AssumeApplication(app, p.Name, p.Replicas); err != nil {
			logger.Error(err, "Failed to assume application in cache", "cluster", p.Name)
		}
	}

	s.queue.Forget(app)
	scheduleResult = "success"
	logger.Info("Successfully scheduled application", "application", app.Name, "placement", placement)
}

func (s *Scheduler) selectCluster(scores map[string]int64) string {
	var selected string
	var maxScore int64 = -1

	// Sort keys for deterministic behavior
	keys := make([]string, 0, len(scores))
	for k := range scores {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, cluster := range keys {
		score := scores[cluster]
		if score > maxScore {
			maxScore = score
			selected = cluster
		}
	}
	return selected
}

// selectClustersSpread distributes replicas across multiple clusters based on scores.
// During scale-up, replicas on existing clusters are never reduced.
func (s *Scheduler) selectClustersSpread(app *appsv1alpha1.Application, scores map[string]int64, snapshot *cache.Snapshot) []appsv1alpha1.ClusterTopology {
	totalReplicas := int32(1)
	if app.Spec.Replicas != nil {
		totalReplicas = *app.Spec.Replicas
	}

	currentPlacement := make(map[string]int32)
	var currentTotal int32 = 0
	if app.Status.Placement.Topology != nil {
		for _, t := range app.Status.Placement.Topology {
			currentPlacement[t.Name] = t.Replicas
			currentTotal += t.Replicas
		}
	}

	isScaleUp := totalReplicas > currentTotal

	type clusterScore struct {
		name  string
		score int64
	}
	clusterScores := make([]clusterScore, 0, len(scores))
	for name, score := range scores {
		clusterScores = append(clusterScores, clusterScore{name: name, score: score})
	}
	sort.Slice(clusterScores, func(i, j int) bool {
		if clusterScores[i].score == clusterScores[j].score {
			return clusterScores[i].name < clusterScores[j].name
		}
		return clusterScores[i].score > clusterScores[j].score
	})

	maxClusters := s.config.SpreadConstraints.MaxClusters
	if maxClusters <= 0 {
		maxClusters = 5
	}
	if maxClusters > len(clusterScores) {
		maxClusters = len(clusterScores)
	}

	minReplicas := s.config.SpreadConstraints.MinReplicas
	if minReplicas <= 0 {
		minReplicas = 1
	}

	maxUsableClusters := int(totalReplicas / minReplicas)
	if maxUsableClusters < 1 {
		maxUsableClusters = 1
	}

	if maxUsableClusters < maxClusters {
		maxClusters = maxUsableClusters
	}

	candidateMap := make(map[string]bool)
	candidateList := make([]clusterScore, 0)

	for name := range currentPlacement {
		candidateMap[name] = true
		score := scores[name]
		candidateList = append(candidateList, clusterScore{name: name, score: score})
	}

	for _, cs := range clusterScores {
		if len(candidateList) >= maxClusters {
			break
		}
		if !candidateMap[cs.name] {
			candidateMap[cs.name] = true
			candidateList = append(candidateList, cs)
		}
	}

	selectedClusters := candidateList

	weights := make(map[string]float64)
	var totalWeight float64 = 0

	for _, cs := range selectedClusters {
		w := float64(cs.score)
		weights[cs.name] = w
		totalWeight += w
	}

	if totalWeight == 0 {
		totalWeight = float64(len(selectedClusters))
		for i := range selectedClusters {
			weights[selectedClusters[i].name] = 1
		}
	}

	type allocation struct {
		name      string
		score     int64
		current   int32
		quota     int32
		remainder float64
		weight    float64
	}

	allocs := make([]allocation, 0, len(selectedClusters))

	for _, cs := range selectedClusters {
		w := weights[cs.name]
		curr := currentPlacement[cs.name]

		allocs = append(allocs, allocation{
			name:    cs.name,
			score:   cs.score,
			current: curr,
			weight:  w,
			quota:   0,
		})
	}

	if isScaleUp {
		var assignedTotal int32 = 0

		for i := range allocs {
			allocs[i].quota = allocs[i].current
			assignedTotal += allocs[i].quota
		}

		remaining := totalReplicas - assignedTotal

		if remaining > 0 {
			var totalDeficit float64
			deficits := make([]float64, len(allocs))

			for i := range allocs {
				ideal := float64(totalReplicas) * allocs[i].weight / totalWeight
				deficit := math.Max(0, ideal-float64(allocs[i].current))
				deficits[i] = deficit
				totalDeficit += deficit
			}

			useWeights := totalDeficit == 0

			for i := range allocs {
				var share float64
				if useWeights {
					share = float64(remaining) * allocs[i].weight / totalWeight
				} else {
					share = float64(remaining) * deficits[i] / totalDeficit
				}

				q := int32(math.Floor(share))
				allocs[i].quota += q
				allocs[i].remainder = share - float64(q)
				assignedTotal += q
			}

			remaining = totalReplicas - assignedTotal

			sort.Slice(allocs, func(i, j int) bool {
				return allocs[i].remainder > allocs[j].remainder
			})

			for i := 0; i < int(remaining); i++ {
				allocs[i].quota++
			}
		}

	} else {
		idealAllocs := make([]float64, len(allocs))
		for i := range allocs {
			idealAllocs[i] = float64(totalReplicas) * allocs[i].weight / totalWeight
		}

		toReduce := currentTotal - totalReplicas

		surpluses := make([]float64, len(allocs))
		var totalSurplus float64
		for i := range allocs {
			surplus := math.Max(0, float64(allocs[i].current)-idealAllocs[i])
			surpluses[i] = surplus
			totalSurplus += surplus
		}

		for i := range allocs {
			allocs[i].quota = allocs[i].current
		}

		if totalSurplus > 0 {
			for i := range allocs {
				reduction := float64(toReduce) * surpluses[i] / totalSurplus
				r := int32(math.Floor(reduction))
				allocs[i].quota -= r
				allocs[i].remainder = reduction - float64(r)
			}

			var currentAssigned int32
			for _, a := range allocs {
				currentAssigned += a.quota
			}
			stillToReduce := currentAssigned - totalReplicas

			sort.Slice(allocs, func(i, j int) bool {
				return allocs[i].remainder > allocs[j].remainder
			})

			for i := 0; i < int(stillToReduce); i++ {
				allocs[i].quota--
			}
		} else {
			var inverseWeightTotal float64
			for i := range allocs {
				if allocs[i].weight > 0 {
					inverseWeightTotal += 1.0 / allocs[i].weight
				}
			}

			if inverseWeightTotal > 0 {
				for i := range allocs {
					if allocs[i].weight > 0 {
						reduction := float64(toReduce) * (1.0 / allocs[i].weight) / inverseWeightTotal
						r := int32(math.Floor(reduction))
						allocs[i].quota -= r
						allocs[i].remainder = reduction - float64(r)
					}
				}
			}

			var currentAssigned int32
			for _, a := range allocs {
				currentAssigned += a.quota
			}
			stillToReduce := currentAssigned - totalReplicas

			sort.Slice(allocs, func(i, j int) bool {
				return allocs[i].remainder > allocs[j].remainder
			})

			for i := 0; i < int(stillToReduce); i++ {
				allocs[i].quota--
			}
		}

		for i := range allocs {
			if allocs[i].quota < 0 {
				allocs[i].quota = 0
			}
		}
	}

	// Build result
	result := make([]appsv1alpha1.ClusterTopology, 0, len(allocs))
	for _, a := range allocs {
		if a.quota > 0 {
			result = append(result, appsv1alpha1.ClusterTopology{
				Name:     a.name,
				Replicas: a.quota,
			})
		}
	}

	// Sort by Name for deterministic output
	sort.Slice(result, func(i, j int) bool {
		return result[i].Name < result[j].Name
	})

	return result
}

func (s *Scheduler) selectClustersStatefulSetWaterfill(app *appsv1alpha1.Application, scores map[string]int64, snapshot *cache.Snapshot) []appsv1alpha1.ClusterTopology {
	totalReplicas := int32(1)
	if app.Spec.Replicas != nil {
		totalReplicas = *app.Spec.Replicas
	}

	existingPlacement := make(map[string]int32)
	var currentTotal int32 = 0
	if app.Status.Placement.Topology != nil {
		for _, t := range app.Status.Placement.Topology {
			existingPlacement[t.Name] = t.Replicas
			currentTotal += t.Replicas
		}
	}

	clusterNames := make(map[string]struct{})
	for name := range scores {
		clusterNames[name] = struct{}{}
	}
	for name := range existingPlacement {
		clusterNames[name] = struct{}{}
	}

	sortedClusters := make([]string, 0, len(clusterNames))
	for name := range clusterNames {
		sortedClusters = append(sortedClusters, name)
	}
	sort.Strings(sortedClusters)

	newPlacement := make(map[string]int32)
	for name, replicas := range existingPlacement {
		newPlacement[name] = replicas
	}

	if totalReplicas > currentTotal {
		needed := totalReplicas - currentTotal

		startIndex := 0
		for i, name := range sortedClusters {
			if existingPlacement[name] > 0 {
				startIndex = i
			}
		}

		for i := startIndex; i < len(sortedClusters); i++ {
			if needed == 0 {
				break
			}
			name := sortedClusters[i]
			current := newPlacement[name]

			var cap int32 = math.MaxInt32
			if info, ok := snapshot.Clusters[name]; ok {
				calc := capacity.CalculateMaxReplicas(info.Cluster, app)
				if calc >= 0 && calc < int64(math.MaxInt32) {
					cap = int32(calc)
				}
			} else {
				if _, ok := scores[name]; !ok {
					cap = current
				}
			}

			room := cap - current
			if room < 0 {
				room = 0
			}

			take := needed
			if take > room {
				take = room
			}

			newPlacement[name] += take
			needed -= take
		}

		if needed > 0 && len(sortedClusters) > 0 {
			last := sortedClusters[len(sortedClusters)-1]
			newPlacement[last] += needed
		}

	} else if totalReplicas < currentTotal {
		remove := currentTotal - totalReplicas

		for i := len(sortedClusters) - 1; i >= 0; i-- {
			if remove == 0 {
				break
			}
			name := sortedClusters[i]
			current := newPlacement[name]
			if current == 0 {
				continue
			}

			drop := remove
			if drop > current {
				drop = current
			}

			newPlacement[name] -= drop
			remove -= drop
		}
	}

	result := make([]appsv1alpha1.ClusterTopology, 0, len(newPlacement))
	for _, name := range sortedClusters {
		count := newPlacement[name]
		if count > 0 {
			result = append(result, appsv1alpha1.ClusterTopology{
				Name:     name,
				Replicas: count,
			})
		}
	}

	return result
}

func (s *Scheduler) bind(ctx context.Context, app *appsv1alpha1.Application, placement []appsv1alpha1.ClusterTopology) error {
	latestApp := &appsv1alpha1.Application{}
	if err := s.client.Get(ctx, client.ObjectKeyFromObject(app), latestApp); err != nil {
		return err
	}

	latestApp.Status.Placement = appsv1alpha1.PlacementStatus{
		Topology: placement,
	}
	latestApp.Status.SchedulingPhase = appsv1alpha1.Scheduled
	names := make([]string, len(placement))
	for i, p := range placement {
		names[i] = p.Name
	}
	meta.SetStatusCondition(&latestApp.Status.Conditions, metav1.Condition{
		Type:               constants.ConditionScheduled,
		Status:             metav1.ConditionTrue,
		Reason:             "Scheduled",
		Message:            "placed on " + strings.Join(names, ", "),
		ObservedGeneration: latestApp.Generation,
	})

	return s.client.Status().Update(ctx, latestApp)
}

// unschedulableMessage lists why each cluster was ruled out, by cluster name.
func unschedulableMessage(rejected map[string]string) string {
	names := make([]string, 0, len(rejected))
	for name := range rejected {
		names = append(names, name)
	}
	sort.Strings(names)
	reasons := make([]string, len(names))
	for i, name := range names {
		reasons[i] = name + ": " + rejected[name]
	}
	return fmt.Sprintf("no cluster fits (%d checked): %s", len(names), strings.Join(reasons, "; "))
}

// markUnschedulable records why the application waits for a cluster, so the
// API can show it. The status is written only when the reason changed: every
// write wakes the application again.
func (s *Scheduler) markUnschedulable(ctx context.Context, app *appsv1alpha1.Application, message string) {
	latest := &appsv1alpha1.Application{}
	if err := s.client.Get(ctx, client.ObjectKeyFromObject(app), latest); err != nil {
		return
	}
	current := meta.FindStatusCondition(latest.Status.Conditions, constants.ConditionScheduled)
	if current != nil && current.Status == metav1.ConditionFalse && current.Reason == "Unschedulable" && current.Message == message {
		return
	}
	meta.SetStatusCondition(&latest.Status.Conditions, metav1.Condition{
		Type:               constants.ConditionScheduled,
		Status:             metav1.ConditionFalse,
		Reason:             "Unschedulable",
		Message:            message,
		ObservedGeneration: latest.Generation,
	})
	if err := s.client.Status().Update(ctx, latest); err != nil {
		log.FromContext(ctx).V(1).Info("Failed to record why the application is unschedulable", "application", client.ObjectKeyFromObject(app), "err", err)
	}
}

func (s *Scheduler) requeue(app *appsv1alpha1.Application, reason error) {
	logger := log.Log.WithName("scheduler")

	metrics.RecordRetry()

	qInfo := &queue.QueuedApplicationInfo{
		Application: app,
		Attempts:    1,
	}

	s.queue.Requeue(app)

	reasonMsg := "unknown"
	if reason != nil {
		reasonMsg = reason.Error()
	}
	logger.V(1).Info("Application requeued for retry", "application", app.Name, "namespace", app.Namespace, "reason", reasonMsg, "attempts", qInfo.Attempts)
}

// getAllClustersFromSnapshot returns all clusters from the snapshot as a slice.
// This is used for topology distribution calculation which needs all clusters,
// not just the feasible ones.
func (s *Scheduler) getAllClustersFromSnapshot(snapshot *cache.Snapshot) []*clusterv1alpha1.ManagedCluster {
	clusters := make([]*clusterv1alpha1.ManagedCluster, 0, len(snapshot.Clusters))
	for _, info := range snapshot.Clusters {
		clusters = append(clusters, info.Cluster)
	}
	return clusters
}

func (s *Scheduler) gatherExistingPlacements(ctx context.Context, snapshot *cache.Snapshot) []appsv1alpha1.ClusterTopology {
	var placements []appsv1alpha1.ClusterTopology

	appList := &appsv1alpha1.ApplicationList{}
	if err := s.client.List(ctx, appList); err != nil {
		log.FromContext(ctx).Error(err, "Failed to list applications for topology distribution")
	} else {
		for _, app := range appList.Items {
			if app.Status.SchedulingPhase == appsv1alpha1.Scheduled && len(app.Status.Placement.Topology) > 0 {
				placements = append(placements, app.Status.Placement.Topology...)
			}
		}
	}

	// Collect assumed placements, avoiding double-counting with committed applications.
	assumedApps := make(map[string]map[string]int32)
	for clusterName, info := range snapshot.Clusters {
		for appKey, assumed := range info.AssumedApplications {
			if _, ok := assumedApps[appKey]; !ok {
				assumedApps[appKey] = make(map[string]int32)
			}
			assumedApps[appKey][clusterName] = assumed.Replicas
		}
	}

	committedAppKeys := make(map[string]struct{})
	for _, app := range appList.Items {
		if app.Status.SchedulingPhase == appsv1alpha1.Scheduled {
			committedAppKeys[fmt.Sprintf("%s/%s", app.Namespace, app.Name)] = struct{}{}
		}
	}

	for appKey, clusterReplicas := range assumedApps {
		if _, committed := committedAppKeys[appKey]; committed {
			continue
		}
		for clusterName, replicas := range clusterReplicas {
			placements = append(placements, appsv1alpha1.ClusterTopology{
				Name:     clusterName,
				Replicas: replicas,
			})
		}
	}

	return placements
}

func (s *Scheduler) getTopologyKey() string {
	if s.config != nil {
		for _, pc := range s.config.ScorePlugins {
			if pc.Name == "TopologySpread" && pc.Args != nil {
				if key, ok := pc.Args["topologyKey"].(string); ok && key != "" {
					return key
				}
			}
		}
	}
	return DefaultTopologyKey
}

func (s *Scheduler) prefilterByAffinity(app *appsv1alpha1.Application, snapshot *cache.Snapshot) []*cache.ClusterInfo {
	affinity := app.Spec.ClusterAffinity
	if affinity == nil || affinity.RequiredDuringSchedulingIgnoredDuringExecution == nil {
		result := make([]*cache.ClusterInfo, 0, len(snapshot.Clusters))
		for _, info := range snapshot.Clusters {
			result = append(result, info)
		}
		return result
	}

	terms := affinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms
	if len(terms) == 0 {
		return s.getAllClusterInfosFromSnapshot(snapshot)
	}

	var allCandidates map[string]struct{}

	for _, term := range terms {
		if len(term.MatchFields) > 0 {
			return s.getAllClusterInfosFromSnapshot(snapshot)
		}

		termCandidates := s.prefilterByTermUsingIndexer(term, snapshot)
		if termCandidates == nil {
			return s.getAllClusterInfosFromSnapshot(snapshot)
		}

		if allCandidates == nil {
			allCandidates = make(map[string]struct{})
		}
		for _, name := range termCandidates {
			allCandidates[name] = struct{}{}
		}
	}

	if allCandidates == nil {
		return s.getAllClusterInfosFromSnapshot(snapshot)
	}

	result := make([]*cache.ClusterInfo, 0, len(allCandidates))
	for name := range allCandidates {
		if info, ok := snapshot.Clusters[name]; ok {
			result = append(result, info)
		}
	}
	return result
}

func (s *Scheduler) getAllClusterInfosFromSnapshot(snapshot *cache.Snapshot) []*cache.ClusterInfo {
	result := make([]*cache.ClusterInfo, 0, len(snapshot.Clusters))
	for _, info := range snapshot.Clusters {
		result = append(result, info)
	}
	return result
}

func (s *Scheduler) prefilterByTermUsingIndexer(term v1.NodeSelectorTerm, snapshot *cache.Snapshot) []string {
	if len(term.MatchExpressions) == 0 {
		return nil
	}

	var candidateSet map[string]struct{}
	var initialized bool

	for _, expr := range term.MatchExpressions {
		var matches []string

		switch expr.Operator {
		case v1.NodeSelectorOpIn:
			matchSet := make(map[string]struct{})
			for _, val := range expr.Values {
				for _, name := range snapshot.Indexer.GetClustersByLabel(expr.Key, val) {
					matchSet[name] = struct{}{}
				}
			}
			matches = make([]string, 0, len(matchSet))
			for name := range matchSet {
				matches = append(matches, name)
			}

		case v1.NodeSelectorOpExists:
			if simpleIndexer, ok := snapshot.Indexer.(*cache.SimpleIndexer); ok {
				matches = simpleIndexer.GetClustersByLabelKey(expr.Key)
			} else {
				return nil
			}

		default:
			// NotIn, DoesNotExist, Gt, Lt cannot be efficiently indexed; treat as match-all in pre-filter.
			continue
		}

		if !initialized {
			candidateSet = make(map[string]struct{})
			for _, name := range matches {
				candidateSet[name] = struct{}{}
			}
			initialized = true
		} else {
			newSet := make(map[string]struct{})
			for _, name := range matches {
				if _, ok := candidateSet[name]; ok {
					newSet[name] = struct{}{}
				}
			}
			candidateSet = newSet
		}

		if len(candidateSet) == 0 {
			return []string{}
		}
	}

	if !initialized {
		return nil
	}

	result := make([]string, 0, len(candidateSet))
	for name := range candidateSet {
		result = append(result, name)
	}
	return result
}
