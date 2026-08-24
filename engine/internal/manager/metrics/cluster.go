package metrics

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"sigs.k8s.io/controller-runtime/pkg/metrics"
)

var (
	ClusterConnectionState = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Namespace: "kumquat",
			Subsystem: "cluster",
			Name:      "connection_state",
			Help:      "Current connection state of managed clusters (1=Ready, 0 otherwise).",
		},
		[]string{"cluster"},
	)

	HeartbeatLatency = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Namespace: "kumquat",
			Subsystem: "cluster",
			Name:      "heartbeat_latency_seconds",
			Help:      "Seconds since last heartbeat received from each cluster.",
		},
		[]string{"cluster"},
	)

	TunnelConnections = prometheus.NewGauge(
		prometheus.GaugeOpts{
			Namespace: "kumquat",
			Subsystem: "tunnel",
			Name:      "connections",
			Help:      "Current number of active tunnel connections from edge clusters.",
		},
	)

	TunnelReconnectTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "kumquat",
			Subsystem: "tunnel",
			Name:      "reconnect_total",
			Help:      "Total number of tunnel reconnection attempts.",
		},
		[]string{"cluster", "result"},
	)
)

var (
	ManagedClusterTotal = prometheus.NewGauge(
		prometheus.GaugeOpts{
			Namespace: "kumquat",
			Subsystem: "cluster",
			Name:      "managed_total",
			Help:      "Total number of managed clusters.",
		},
	)
)

func init() {
	metrics.Registry.MustRegister(
		ClusterConnectionState,
		HeartbeatLatency,
		TunnelConnections,
		TunnelReconnectTotal,
		ManagedClusterTotal,
	)
}

func SetClusterConnectionState(cluster string, ready bool) {
	v := 0.0
	if ready {
		v = 1.0
	}
	ClusterConnectionState.WithLabelValues(cluster).Set(v)
}

func SetHeartbeatLatency(cluster string, d time.Duration) {
	HeartbeatLatency.WithLabelValues(cluster).Set(d.Seconds())
}

func IncrTunnelConnections(delta float64) {
	TunnelConnections.Add(delta)
}

func RecordTunnelReconnect(cluster, result string) {
	TunnelReconnectTotal.WithLabelValues(cluster, result).Inc()
}

func RemoveClusterMetrics(cluster string) {
	ClusterConnectionState.DeleteLabelValues(cluster)
	HeartbeatLatency.DeleteLabelValues(cluster)
	TunnelReconnectTotal.DeletePartialMatch(prometheus.Labels{"cluster": cluster})
}

func SetManagedClusterTotal(count int) {
	ManagedClusterTotal.Set(float64(count))
}
