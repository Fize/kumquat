package rollout

import (
	"math"
	"testing"

	apps "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/util/intstr"
)

func TestValidateTargetCanaryRoundsPercentagesUpWithoutOverflow(t *testing.T) {
	tests := []struct {
		name     string
		replicas int32
		percent  string
		resolved int32
	}{
		{name: "one replica at one percent", replicas: 1, percent: "1%", resolved: 1},
		{name: "one replica at one hundred percent", replicas: 1, percent: "100%", resolved: 1},
		{name: "two replicas at one percent", replicas: 2, percent: "1%", resolved: 1},
		{name: "three replicas at thirty four percent", replicas: 3, percent: "34%", resolved: 2},
		{name: "four replicas at twenty percent", replicas: 4, percent: "20%", resolved: 1},
		{name: "maximum replicas at one percent", replicas: math.MaxInt32, percent: "1%", resolved: 21_474_837},
		{name: "maximum replicas at one hundred percent", replicas: math.MaxInt32, percent: "100%", resolved: math.MaxInt32},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			percentage := apps.CanaryStep{Replicas: intstr.FromString(tt.percent)}
			exact := apps.CanaryStep{Replicas: intstr.FromInt32(tt.resolved)}

			for _, steps := range [][]apps.CanaryStep{{percentage, exact}, {exact, percentage}} {
				strategy := &apps.RolloutStrategy{Canary: &apps.CanaryStrategy{Steps: steps}}
				require.NoError(t, ValidateTargetCanary(strategy, tt.replicas))
			}
		})
	}
}

func TestValidateTargetCanaryComparesResolvedReplicaCounts(t *testing.T) {
	t.Run("different percentages resolving equally do not decrease", func(t *testing.T) {
		strategy := &apps.RolloutStrategy{Canary: &apps.CanaryStrategy{Steps: []apps.CanaryStep{
			{Replicas: intstr.FromString("50%")},
			{Replicas: intstr.FromString("1%")},
		}}}
		require.NoError(t, ValidateTargetCanary(strategy, 2))
	})

	t.Run("resolved percentage decrease is rejected", func(t *testing.T) {
		strategy := &apps.RolloutStrategy{Canary: &apps.CanaryStrategy{Steps: []apps.CanaryStep{
			{Replicas: intstr.FromString("100%")},
			{Replicas: intstr.FromString("34%")},
		}}}
		require.ErrorContains(t, ValidateTargetCanary(strategy, 3), "decrease from 3 to 2")
	})
}
