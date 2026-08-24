package kruiserollout

import (
	"github.com/fize/kumquat/engine/internal/addon"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
)

func init() {
	addon.Register(&KruiseRolloutAddon{})
}

type KruiseRolloutAddon struct{}

func (a *KruiseRolloutAddon) Name() string {
	return AddonName
}

func (a *KruiseRolloutAddon) ManagerController(mgr ctrl.Manager) (addon.AddonController, error) {
	return &ManagerController{}, nil
}

func (a *KruiseRolloutAddon) AgentController(mgr ctrl.Manager) (addon.AddonController, error) {
	return &AgentController{}, nil
}

func (a *KruiseRolloutAddon) Manifests() []runtime.Object {
	return []runtime.Object{}
}
