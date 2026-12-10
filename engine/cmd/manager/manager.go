package main

import (
	"context"
	"flag"
	"os"
	"strings"
	"time"

	_ "k8s.io/client-go/plugin/pkg/client/auth"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	"sigs.k8s.io/controller-runtime/pkg/metrics"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/webhook"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	_ "github.com/fize/kumquat/engine/internal/addon/kruiserollout"
	kruise "github.com/fize/kumquat/engine/internal/addon/kruiserollout/adapter"
	_ "github.com/fize/kumquat/engine/internal/addon/mcs"
	_ "github.com/fize/kumquat/engine/internal/addon/victoriametrics"
	addoncontroller "github.com/fize/kumquat/engine/internal/manager/addon"
	"github.com/fize/kumquat/engine/internal/manager/apiserver"
	"github.com/fize/kumquat/engine/internal/manager/apiserver/handler"
	"github.com/fize/kumquat/engine/internal/manager/application"
	"github.com/fize/kumquat/engine/internal/manager/cluster"
	rollout "github.com/fize/kumquat/engine/internal/manager/rollout"
	kumquat "github.com/fize/kumquat/engine/internal/manager/rollout/kumquat"
	"github.com/fize/kumquat/engine/internal/manager/scheduler"
	"github.com/fize/kumquat/engine/internal/manager/scheduler/cache"
	"github.com/fize/kumquat/engine/internal/manager/scheduler/framework"
	"github.com/fize/kumquat/engine/internal/manager/scheduler/queue"
	"github.com/fize/kumquat/engine/internal/manager/sharding"
	"github.com/fize/kumquat/engine/internal/manager/workspace"
	apps "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	"github.com/fize/kumquat/engine/pkg/observability"
	"github.com/fize/kumquat/engine/pkg/scheme"
)

var (
	setupLog = ctrl.Log.WithName("setup")
)

func main() {
	var metricsAddr string
	var enableLeaderElection bool
	var probeAddr string
	var heartbeatTimeout time.Duration
	var hubStatusInterval time.Duration
	var tunnelPort int
	var shardID int
	var totalShards int
	var disabledWebhook bool
	var disabledAPIServer bool
	var agentAdoptionGuard bool
	var enabledControllers string
	var schedulerResourceStrategy string
	var otlpEndpoint string
	var otlpInsecure bool
	var traceSampleRate float64

	flag.StringVar(&metricsAddr, "metrics-bind-address", ":8080", "The address the metric endpoint binds to.")
	flag.StringVar(&probeAddr, "health-probe-bind-address", ":8081", "The address the probe endpoint binds to.")
	flag.DurationVar(&heartbeatTimeout, "heartbeat-timeout", 5*time.Minute, "The duration after which a cluster whose status was not refreshed (Edge heartbeat or remote Hub observation) is considered Offline")
	flag.DurationVar(&hubStatusInterval, "hub-status-interval", time.Minute, "Heartbeat interval of the manager's per-cluster status goroutine for remote Hub clusters")
	flag.IntVar(&tunnelPort, "tunnel-port", 443, "The port the tunnel server binds to.")
	flag.BoolVar(&enableLeaderElection, "leader-elect", false,
		"Enable leader election for controller manager. "+
			"Enabling this will ensure there is only one active controller manager.")
	flag.IntVar(&shardID, "shard-id", 0, "The ID of the current shard (0-based).")
	flag.IntVar(&totalShards, "total-shards", 1, "The total number of shards.")
	flag.BoolVar(&disabledWebhook, "disabled-webhook", false, "Disable webhook server")
	flag.BoolVar(&disabledAPIServer, "disabled-apiserver", false, "Disable aggregated apiserver")
	flag.BoolVar(&agentAdoptionGuard, "agent-adoption-guard", false, "Serve the admission check that confines Edge agents to their credential annotations on their own cluster, so they cannot adopt or reconfigure it (webhook server on :9443, certificates in /tmp/k8s-webhook-server/serving-certs)")
	flag.StringVar(&enabledControllers, "enabled-controllers", "", "The controllers to enable (comma separated). Empty means all.")
	flag.StringVar(&schedulerResourceStrategy, "scheduler-resource-strategy", "LeastAllocated", "The resource strategy to use for scheduling (LeastAllocated or MostAllocated).")
	flag.StringVar(&otlpEndpoint, "otlp-endpoint", "", "The OTLP endpoint for trace export (e.g. otel-collector:4317). Empty means tracing disabled.")
	flag.BoolVar(&otlpInsecure, "otlp-insecure", true, "Use insecure connection for OTLP gRPC.")
	flag.Float64Var(&traceSampleRate, "trace-sample-rate", 1.0, "Trace sampling rate (0.0-1.0). Only effective when --otlp-endpoint is set.")
	opts := zap.Options{
		Development: false,
	}
	opts.BindFlags(flag.CommandLine)
	flag.Parse()

	ctrl.SetLogger(zap.New(zap.UseFlagOptions(&opts)))

	if err := observability.InitTracer(observability.Config{
		ServiceName:  "engine-manager",
		OTLPEndpoint: otlpEndpoint,
		OTLPInsecure: otlpInsecure,
		SampleRate:   traceSampleRate,
	}); err != nil {
		setupLog.Error(err, "unable to initialize tracer")
		os.Exit(1)
	}

	if err := observability.InitMeterProvider(observability.Config{
		ServiceName:  "engine-manager",
		OTLPEndpoint: otlpEndpoint,
		OTLPInsecure: otlpInsecure,
		SampleRate:   traceSampleRate,
	}, metrics.Registry); err != nil {
		setupLog.Error(err, "unable to initialize meter provider")
		os.Exit(1)
	}

	mgr, err := ctrl.NewManager(ctrl.GetConfigOrDie(), ctrl.Options{
		Scheme:                 scheme.Scheme,
		Metrics:                metricsserver.Options{BindAddress: metricsAddr},
		HealthProbeBindAddress: probeAddr,
		LeaderElection:         enableLeaderElection,
		LeaderElectionID:       "application-manager.kumquat.io",
		// Hand the lease over on shutdown so a rolling restart does not wait
		// for it to expire. Safe because main exits as soon as Start returns.
		LeaderElectionReleaseOnCancel: true,
	})
	if err != nil {
		setupLog.Error(err, "unable to start manager")
		os.Exit(1)
	}

	if agentAdoptionGuard {
		// Only the agent adoption guard is served here. The webhook server
		// is not a leader-election runnable, so every replica answers.
		mgr.GetWebhookServer().Register(cluster.AdoptionGuardPath, &webhook.Admission{Handler: &cluster.AdoptionGuard{Decoder: admission.NewDecoder(mgr.GetScheme())}})
	}

	tunnelServer := handler.NewRemoteDialerServer(mgr.GetClient())
	clientManager := cluster.NewClientManager(mgr.GetClient(), tunnelServer, os.Getenv("POD_NAMESPACE"))
	shardManager := sharding.NewShardManager(shardID, totalShards)

	isControllerEnabled := func(name string) bool {
		if enabledControllers == "" {
			return true
		}
		return contains(enabledControllers, name)
	}

	if isControllerEnabled("Application") {
		adapters := map[apps.RolloutProvider]rollout.Adapter{
			apps.RolloutProviderKumquat: &kumquat.KumquatAdapter{},
			apps.RolloutProviderKruise:  &kruise.KruiseAdapter{Claims: &kruise.RoutingClaimStore{Client: mgr.GetClient(), Reader: mgr.GetAPIReader()}},
		}
		if err = (&application.ApplicationReconciler{
			RolloutCoordinator: application.NewRolloutCoordinator(clientManager, adapters),
			Client:             mgr.GetClient(),
			Scheme:             mgr.GetScheme(),
			ClientManager:      clientManager,
		}).SetupWithManager(mgr); err != nil {
			setupLog.Error(err, "unable to create controller", "controller", "Application")
			os.Exit(1)
		}
	}

	if isControllerEnabled("ApplicationStatus") {
		if err = (&application.StatusReconciler{
			Client:        mgr.GetClient(),
			Scheme:        mgr.GetScheme(),
			ClientManager: clientManager,
			ShardManager:  shardManager,
		}).SetupWithManager(mgr); err != nil {
			setupLog.Error(err, "unable to create controller", "controller", "ApplicationStatus")
			os.Exit(1)
		}
	}

	if isControllerEnabled("Cluster") {
		hubReporter := &cluster.HubStatusReporter{Client: mgr.GetClient(), Interval: hubStatusInterval, Observe: clientManager.Observe}
		if err := mgr.Add(hubReporter); err != nil {
			setupLog.Error(err, "unable to add hub status reporter")
			os.Exit(1)
		}
		if err = (&cluster.ClusterReconciler{
			Client:            mgr.GetClient(),
			Scheme:            mgr.GetScheme(),
			HeartbeatTimeout:  heartbeatTimeout,
			HubStatusInterval: hubStatusInterval,
			Namespace:         os.Getenv("POD_NAMESPACE"),
			ClientManager:     clientManager,
			HubReporter:       hubReporter,
		}).SetupWithManager(mgr); err != nil {
			setupLog.Error(err, "unable to create controller", "controller", "Cluster")
			os.Exit(1)
		}
	}

	if isControllerEnabled("Workspace") {
		if err = (&workspace.WorkspaceReconciler{
			Client:        mgr.GetClient(),
			Scheme:        mgr.GetScheme(),
			ClientManager: clientManager,
		}).SetupWithManager(mgr); err != nil {
			setupLog.Error(err, "unable to create controller", "controller", "Workspace")
			os.Exit(1)
		}
	}

	if isControllerEnabled("Addon") {
		if err = (&addoncontroller.AddonReconciler{
			Client: mgr.GetClient(),
			Scheme: mgr.GetScheme(),
		}).SetupWithManager(mgr); err != nil {
			setupLog.Error(err, "unable to create controller", "controller", "Addon")
			os.Exit(1)
		}
	}

	if !disabledAPIServer {
		if err := mgr.Add(&apiserver.APIServer{
			Client:       mgr.GetClient(),
			Port:         tunnelPort,
			TunnelServer: tunnelServer,
			Scheme:       mgr.GetScheme(),
			Pods:         clientManager,
			Inspect:      clientManager,
		}); err != nil {
			setupLog.Error(err, "unable to add tunnel server to manager")
			os.Exit(1)
		}
	}

	schedCache := cache.NewCache()
	schedQueue := queue.NewSchedulingQueue()

	schedConfig := framework.DefaultSchedulerConfig()
	if schedulerResourceStrategy != "" {
		for i, plugin := range schedConfig.ScorePlugins {
			if plugin.Name == "Resource" {
				if schedConfig.ScorePlugins[i].Args == nil {
					schedConfig.ScorePlugins[i].Args = make(map[string]interface{})
				}
				schedConfig.ScorePlugins[i].Args["strategy"] = schedulerResourceStrategy
				break
			}
		}
	}

	sched := scheduler.NewSchedulerWithConfig(mgr.GetClient(), schedCache, schedQueue, schedConfig)

	if isControllerEnabled("Scheduler") {
		if err := mgr.Add(&schedulerRunnable{scheduler: sched}); err != nil {
			setupLog.Error(err, "unable to add scheduler to manager")
			os.Exit(1)
		}

		if err := (&scheduler.EventHandler{
			Client: mgr.GetClient(),
			Cache:  schedCache,
			Queue:  schedQueue,
		}).SetupWithManager(mgr); err != nil {
			setupLog.Error(err, "unable to create scheduler event handler")
			os.Exit(1)
		}
	}

	// +kubebuilder:scaffold:builder

	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		setupLog.Error(err, "unable to set up health check")
		os.Exit(1)
	}
	if err := mgr.AddReadyzCheck("readyz", healthz.Ping); err != nil {
		setupLog.Error(err, "unable to set up ready check")
		os.Exit(1)
	}

	setupLog.Info("starting manager")
	if err := mgr.Start(ctrl.SetupSignalHandler()); err != nil {
		setupLog.Error(err, "problem running manager")
		os.Exit(1)
	}
}

// schedulerRunnable implements manager.Runnable interface
type schedulerRunnable struct {
	scheduler *scheduler.Scheduler
}

func (r *schedulerRunnable) Start(ctx context.Context) error {
	r.scheduler.Run(ctx)
	return nil
}

func contains(s, substr string) bool {
	parts := strings.Split(s, ",")
	for _, p := range parts {
		if strings.TrimSpace(p) == substr {
			return true
		}
	}
	return false
}
