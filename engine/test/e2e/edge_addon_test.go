//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/fize/kumquat/engine/internal/addon"
	"github.com/fize/kumquat/engine/internal/addon/victoriametrics"
	storage "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
	"helm.sh/helm/v3/pkg/release"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// The host fixture injects a real Helm client configured for the independent
// Edge cluster, because the Agent's default client expects to run inside a pod.
type edgeHelmClient struct {
	t                     *testing.T
	ctx                   context.Context
	namespace, kubeconfig string
}

func (c *edgeHelmClient) InstallOrUpgrade(name, chart string, values map[string]interface{}) (*release.Release, error) {
	data, err := json.Marshal(values)
	if err != nil {
		return nil, err
	}
	file := filepath.Join(c.t.TempDir(), "values.json")
	if err := os.WriteFile(file, data, 0600); err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(c.ctx, "helm", "--kubeconfig", c.kubeconfig, "upgrade", "--install", name, chart, "--namespace", c.namespace, "--create-namespace", "--values", file, "--wait", "--timeout", "5m")
	if out, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("Edge Helm install failed: %w: %s", err, out)
	}
	return &release.Release{Name: name}, nil
}
func (c *edgeHelmClient) Uninstall(name string) error {
	cmd := exec.CommandContext(c.ctx, "helm", "--kubeconfig", c.kubeconfig, "uninstall", name, "--namespace", c.namespace)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("Edge Helm uninstall failed: %w: %s", err, out)
	}
	return nil
}
func (e *TestEnvironment) ReconcileEdgeVictoriaMetrics(t *testing.T, name string) {
	t.Helper()
	var cluster storage.ManagedCluster
	if err := e.Client.Get(e.Context(), client.ObjectKey{Name: name}, &cluster); err != nil {
		t.Fatal(err)
	}
	controller := &victoriametrics.AgentController{}
	controller.SetHelmClient(&edgeHelmClient{t: t, ctx: e.Context(), namespace: victoriametrics.VmAgentNamespace, kubeconfig: os.Getenv("KUMQUAT_E2E_EDGE_KUBECONFIG")})
	for _, configured := range cluster.Spec.Addons {
		if configured.Name == victoriametrics.AddonName && configured.Enabled {
			if err := controller.Reconcile(e.Context(), addon.AddonConfig{ClusterName: name, Config: configured.Config, Client: e.EdgeClient}); err != nil {
				t.Fatal(err)
			}
			return
		}
	}
	t.Fatal("Edge VictoriaMetrics addon not enabled")
}
