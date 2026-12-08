package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestConfigLoadAndSave(t *testing.T) {
	tempDir := t.TempDir()
	confPath := filepath.Join(tempDir, "config.json")
	t.Setenv("KUMQUAT_CONFIG", confPath)

	s, err := Load()
	if err != nil {
		t.Fatalf("unexpected load error: %v", err)
	}
	if s.CurrentContext != "" || len(s.Contexts) != 0 {
		t.Fatalf("expected empty config, got %+v", s)
	}

	s.CurrentContext = "dev"
	s.Contexts["dev"] = Endpoint{
		Server: "https://api.dev.test",
		Token:  "test-token",
	}

	if err := Save(s); err != nil {
		t.Fatalf("failed to save config: %v", err)
	}

	loaded, err := Load()
	if err != nil {
		t.Fatalf("failed to load saved config: %v", err)
	}
	if loaded.CurrentContext != "dev" {
		t.Errorf("currentContext = %q, want %q", loaded.CurrentContext, "dev")
	}
	if loaded.Contexts["dev"].Server != "https://api.dev.test" {
		t.Errorf("server = %q, want %q", loaded.Contexts["dev"].Server, "https://api.dev.test")
	}
}

func TestResolveEndpoint(t *testing.T) {
	s := &Settings{
		CurrentContext: "prod",
		Contexts: map[string]Endpoint{
			"prod": {Server: "https://api.prod.test", Token: "prod-tok"},
			"dev":  {Server: "https://api.dev.test", Token: "dev-tok"},
		},
	}

	// 1. Current context default
	server, token := ResolveEndpoint(s, "", "", "")
	if server != "https://api.prod.test" || token != "prod-tok" {
		t.Errorf("got %s, %s; want prod endpoint", server, token)
	}

	// 2. Specific context
	server, token = ResolveEndpoint(s, "dev", "", "")
	if server != "https://api.dev.test" || token != "dev-tok" {
		t.Errorf("got %s, %s; want dev endpoint", server, token)
	}

	// 3. Flag overrides
	server, token = ResolveEndpoint(s, "prod", "https://override.test", "custom-tok")
	if server != "https://override.test" || token != "custom-tok" {
		t.Errorf("got %s, %s; want override endpoint", server, token)
	}
}

func TestSaveTightensExistingPermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("KUMQUAT_CONFIG", path)
	if err := os.WriteFile(path, []byte(`{}`), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if err := Save(&Settings{Contexts: map[string]Endpoint{"test": {Token: "fixture-token"}}}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Errorf("config permissions = %o, want 600", info.Mode().Perm())
	}
}
