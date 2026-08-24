package metrics

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"sigs.k8s.io/controller-runtime/pkg/metrics"
)

var (
	WorkloadDeployTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "kumquat",
			Subsystem: "application",
			Name:      "workload_deploy_total",
			Help:      "Total number of workload deployment operations.",
		},
		[]string{"application", "cluster", "kind", "result"},
	)

	WorkloadDeployDuration = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Namespace: "kumquat",
			Subsystem: "application",
			Name:      "workload_deploy_duration_seconds",
			Help:      "Duration of workload deployment operations in seconds.",
			Buckets:   []float64{0.1, 0.5, 1, 2, 5, 10, 30, 60, 120},
		},
		[]string{"application", "cluster", "kind"},
	)

	StatusSyncTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "kumquat",
			Subsystem: "application",
			Name:      "status_sync_total",
			Help:      "Total number of application status sync operations.",
		},
		[]string{"application", "cluster", "result"},
	)

	ApplicationHealthPhase = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Namespace: "kumquat",
			Subsystem: "application",
			Name:      "health_phase",
			Help:      "Current health phase of applications. 1 means the application is in this phase.",
		},
		[]string{"application", "phase"},
	)
)

var (
	ManagedApplicationTotal = prometheus.NewGauge(
		prometheus.GaugeOpts{
			Namespace: "kumquat",
			Subsystem: "application",
			Name:      "managed_total",
			Help:      "Total number of managed applications.",
		},
	)
)

func init() {
	metrics.Registry.MustRegister(
		WorkloadDeployTotal,
		WorkloadDeployDuration,
		StatusSyncTotal,
		ApplicationHealthPhase,
		ManagedApplicationTotal,
	)
}

func RecordWorkloadDeploy(application, cluster, kind, result string, duration time.Duration) {
	WorkloadDeployTotal.WithLabelValues(application, cluster, kind, result).Inc()
	WorkloadDeployDuration.WithLabelValues(application, cluster, kind).Observe(duration.Seconds())
}

func RecordStatusSync(application, cluster, result string) {
	StatusSyncTotal.WithLabelValues(application, cluster, result).Inc()
}

func SetApplicationHealthPhase(application, phase string) {
	ApplicationHealthPhase.WithLabelValues(application, phase).Set(1)
}

func ClearApplicationHealthPhase(application string) {
	ApplicationHealthPhase.DeletePartialMatch(prometheus.Labels{"application": application})
}

func SetManagedApplicationTotal(count int) {
	ManagedApplicationTotal.Set(float64(count))
}
