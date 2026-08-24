package framework

type PluginConfig struct {
	Name    string
	Weight  int64
	Enabled bool
	Args    map[string]interface{}
}

type SchedulerConfig struct {
	FilterPlugins     []PluginConfig
	ScorePlugins      []PluginConfig
	Strategy          string
	SpreadConstraints *SpreadConstraints
}

type SpreadConstraints struct {
	MaxClusters int
	MinReplicas int32
}

const (
	StrategySingleCluster = "SingleCluster"
	StrategySpread        = "Spread"

	AnnotationSchedulerStrategy = "apps.kumquat.io/scheduler-strategy"
)

func DefaultSchedulerConfig() *SchedulerConfig {
	return &SchedulerConfig{
		Strategy: StrategySpread,
		FilterPlugins: []PluginConfig{
			{Name: "Health", Enabled: true},
			{Name: "Affinity", Enabled: true},
			{Name: "TaintToleration", Enabled: true},
			{Name: "Capacity", Enabled: true},
			{Name: "VolumeRestriction", Enabled: true},
		},
		ScorePlugins: []PluginConfig{
			{Name: "Affinity", Enabled: true, Weight: 1},
			{Name: "Resource", Enabled: true, Weight: 1},
		},
		SpreadConstraints: &SpreadConstraints{
			MaxClusters: 5,
			MinReplicas: 1,
		},
	}
}
