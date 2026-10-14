package rollout

import (
	"context"
	"errors"
	"fmt"

	apps "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	appsv1 "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const OwnerLabel = "rollouts.kumquat.io/application-uid"
const ApplicationAnnotation = "rollouts.kumquat.io/application"

var ErrRecoveryRequired = errors.New("native Service recovery pending")

type Target struct {
	Client   client.Client
	Cluster  string
	Desired  *appsv1.Deployment
	Replicas int32
}

// Adapter executes one target; the Coordinator owns cross-cluster order.
type Adapter interface {
	RequiresDesiredDeployment() bool
	OwnsCanonicalWorkload() bool
	Preflight(context.Context, *apps.Application, Target) error
	Reconcile(context.Context, *apps.Application, Target) error
	Observe(context.Context, *apps.Application, Target) (*apps.RolloutStatus, error)
	Delete(context.Context, *apps.Application, Target) error
	OwnedState(context.Context, *apps.Application, Target) (bool, error)
}

func Owns(obj client.Object, app *apps.Application) bool {
	return app.UID != "" && obj.GetLabels()[OwnerLabel] == string(app.UID) && obj.GetAnnotations()[ApplicationAnnotation] == app.Namespace+"/"+app.Name
}
func ValidateTargetCanary(s *apps.RolloutStrategy, replicas int32) error {
	if s == nil || s.Canary == nil {
		return nil
	}
	if replicas < 1 {
		return fmt.Errorf("canary requires positive target replicas")
	}
	previous := int32(0)
	for i, step := range s.Canary.Steps {
		n := step.Replicas.IntVal
		if step.Replicas.Type == intstr.String {
			pct, err := apps.ReplicaValue(step.Replicas)
			if err != nil {
				return err
			}
			n = int32((int64(replicas)*int64(pct) + 99) / 100)
		}
		if n < 1 || n > replicas {
			return fmt.Errorf("step %d replicas exceed target count %d", i+1, replicas)
		}
		if n < previous {
			return fmt.Errorf("step %d resolved replicas decrease from %d to %d", i+1, previous, n)
		}
		previous = n
	}
	return nil
}
