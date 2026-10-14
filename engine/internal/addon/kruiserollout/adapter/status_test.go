package adapter

import (
	"testing"

	apps "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestKruiseStatusNormalization(t *testing.T) {
	for _, branch := range []string{"canaryStatus", "blueGreenStatus"} {
		for _, phase := range []string{"Healthy", "Progressing", "Initial", "Failed"} {
			t.Run(branch+phase, func(t *testing.T) {
				u := &unstructured.Unstructured{Object: map[string]interface{}{"status": map[string]interface{}{"phase": phase, branch: map[string]interface{}{"currentStepIndex": int64(2), "currentStepState": "StepPaused", "canaryReplicas": int64(3), "canaryReadyReplicas": int64(2), "updatedReplicas": int64(4), "updatedReadyReplicas": int64(3), "message": "provider-message", "lastUpdateTime": "2026-10-13T01:00:00Z"}}}}
				s := normalizeKruiseStatus(u)
				require.Equal(t, int32(1), s.CurrentStep)
				require.Equal(t, "provider-message", s.Message)
				require.False(t, s.LastUpdateTime.IsZero())
				if phase == "Healthy" {
					require.Equal(t, apps.RolloutPhaseSucceeded, s.Phase)
				}
				if phase == "Progressing" {
					require.Equal(t, apps.RolloutPhasePaused, s.Phase)
				}
				if branch == "canaryStatus" {
					require.Equal(t, int32(3), s.CandidateReplicas)
					require.Equal(t, int32(2), s.ReadyReplicas)
				} else {
					require.Equal(t, int32(4), s.CandidateReplicas)
					require.Equal(t, int32(3), s.ReadyReplicas)
				}
			})
		}
	}
}
