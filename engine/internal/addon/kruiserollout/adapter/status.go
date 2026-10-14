package adapter

import (
	apps "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func normalizeKruiseStatus(u *unstructured.Unstructured) *apps.RolloutStatus {
	s := &apps.RolloutStatus{}
	phase, _, _ := unstructured.NestedString(u.Object, "status", "phase")
	switch phase {
	case "Healthy":
		s.Phase = apps.RolloutPhaseSucceeded
	case "Initial":
		s.Phase = apps.RolloutPhaseInitial
	case "Progressing":
		s.Phase = apps.RolloutPhaseProgressing
	case "Paused":
		s.Phase = apps.RolloutPhasePaused
	case "Failed", "Terminating":
		s.Phase = apps.RolloutPhaseFailed
	default:
		s.Phase = apps.RolloutPhaseInitial
	}
	branch := "canaryStatus"
	if _, found, _ := unstructured.NestedMap(u.Object, "status", "blueGreenStatus"); found {
		branch = "blueGreenStatus"
	}
	step, _, _ := unstructured.NestedInt64(u.Object, "status", branch, "currentStepIndex")
	if step > 0 {
		s.CurrentStep = int32(step - 1)
	}
	state, _, _ := unstructured.NestedString(u.Object, "status", branch, "currentStepState")
	if state == "StepPaused" && s.Phase == apps.RolloutPhaseProgressing {
		s.Phase = apps.RolloutPhasePaused
	}
	count := func(name string) int32 {
		n, _, _ := unstructured.NestedInt64(u.Object, "status", branch, name)
		return int32(n)
	}
	if branch == "canaryStatus" {
		s.CandidateReplicas = count("canaryReplicas")
		s.ReadyReplicas = count("canaryReadyReplicas")
		s.UpdatedReplicas = s.CandidateReplicas
	} else {
		s.CandidateReplicas = count("updatedReplicas")
		s.UpdatedReplicas = s.CandidateReplicas
		s.ReadyReplicas = count("updatedReadyReplicas")
	}
	s.Message, _, _ = unstructured.NestedString(u.Object, "status", branch, "message")
	if s.Message == "" {
		s.Message, _, _ = unstructured.NestedString(u.Object, "status", "message")
	}
	when, _, _ := unstructured.NestedString(u.Object, "status", branch, "lastUpdateTime")
	if when != "" {
		_ = s.LastUpdateTime.UnmarshalJSON([]byte(`"` + when + `"`))
	} else {
		s.LastUpdateTime = metav1.Now()
	}
	return s
}
