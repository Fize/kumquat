package addon

import (
	"context"
	"errors"

	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// ErrPrerequisitesNotMet indicates that the addon cannot proceed because
// its prerequisites (e.g., required config values) are not yet available.
// Controllers should return this error instead of silently returning nil
// when they skip installation due to missing prerequisites.
var ErrPrerequisitesNotMet = errors.New("addon prerequisites not met")

type AddonConfig struct {
	ClusterName string
	Config      map[string]string
	Client      client.Client
	APIReader   client.Reader
}

type Addon interface {
	Name() string
	ManagerController(mgr ctrl.Manager) (AddonController, error)
	AgentController(mgr ctrl.Manager) (AddonController, error)
	Manifests() []runtime.Object
}

type AddonController interface {
	Reconcile(ctx context.Context, config AddonConfig) error
	Cleanup(ctx context.Context, config AddonConfig) error
}
