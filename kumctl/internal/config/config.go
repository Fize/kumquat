package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

type Settings struct {
	CurrentContext string              `json:"currentContext"`
	Contexts       map[string]Endpoint `json:"contexts"`
}

type Endpoint struct {
	Server string `json:"server"`
	Token  string `json:"token,omitempty"`
}

func ConfigPath() string {
	if p := os.Getenv("KUMQUAT_CONFIG"); p != "" {
		return p
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "kumquat", "config.json")
}

func Load() (*Settings, error) {
	s := &Settings{
		Contexts: make(map[string]Endpoint),
	}
	b, err := os.ReadFile(ConfigPath())
	if err != nil {
		if os.IsNotExist(err) {
			return s, nil
		}
		return nil, fmt.Errorf("failed to read config: %w", err)
	}
	if err := json.Unmarshal(b, s); err != nil {
		return nil, fmt.Errorf("failed to parse config: %w", err)
	}
	if s.Contexts == nil {
		s.Contexts = make(map[string]Endpoint)
	}
	return s, nil
}

func Save(s *Settings) error {
	path := ConfigPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("failed to create config directory: %w", err)
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal config: %w", err)
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".config-*")
	if err != nil {
		return fmt.Errorf("failed to create config file: %w", err)
	}
	defer os.Remove(file.Name())
	if _, err := file.Write(b); err != nil {
		_ = file.Close()
		return fmt.Errorf("failed to write config file: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("failed to close config file: %w", err)
	}
	if err := os.Rename(file.Name(), path); err != nil {
		return fmt.Errorf("failed to replace config file: %w", err)
	}
	return nil
}

func ResolveEndpoint(s *Settings, contextName, serverFlag, tokenFlag string) (server, token string) {
	server = serverFlag
	token = tokenFlag

	if server == "" {
		server = os.Getenv("KUMQUAT_API_URL")
	}
	if token == "" {
		token = os.Getenv("KUMQUAT_TOKEN")
	}

	selected := contextName
	if selected == "" && s != nil {
		selected = s.CurrentContext
	}

	if s != nil && selected != "" {
		if ep, ok := s.Contexts[selected]; ok {
			if server == "" {
				server = ep.Server
			}
			if token == "" {
				token = ep.Token
			}
		}
	}

	if server == "" {
		server = "http://127.0.0.1:8080"
	}
	return server, token
}
