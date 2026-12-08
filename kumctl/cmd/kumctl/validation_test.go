package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestInvalidArgumentsNeverRequest(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_, _ = io.WriteString(w, `{"code":0,"data":{}}`)
	}))
	defer srv.Close()
	t.Setenv("KUMQUAT_CONFIG", filepath.Join(t.TempDir(), "config.json"))
	file := filepath.Join(t.TempDir(), "input.json")
	if err := os.WriteFile(file, []byte(`{"name":"probe"}`), 0600); err != nil {
		t.Fatal(err)
	}
	cases := [][]string{
		{"get", "modules", "id", "typo"}, {"get", "modules", "id", "children", "extra"},
		{"get", "applications", "id", "addons"}, {"get", "modules", "id", "--addons"},
		{"get", "modules", "id", "--children", "--permissions"}, {"get", "modules", "id", "typo", "--children"},
		{"get", "projects", "id", "--module", "parent"}, {"get", "modules", "id", "--page", "1"},
		{"create", "modules", "extra", "-f", file}, {"create", "modules", "--addons", "-f", file},
		{"update", "modules", "id", "typo", "-f", file}, {"update", "clusters", "id", "addons", "extra", "-f", file},
		{"update", "modules", "id", "addons", "-f", file}, {"update", "cluster-addons", "id", "typo", "-f", file},
		{"delete", "modules", "id", "extra"}, {"delete", "modules", "id", "--addons"},
		{"adopt", "clusters", "id", "extra"}, {"adopt", "clusters", "id", "--addons"},
		{"login", "extra", "--username", "probe", "--password", "fixture"},
		{"login", "--addons", "--username", "probe", "--password", "fixture"},
		{"login", "--file", file, "--username", "probe", "--password", "fixture"},
		{"auth", "me"}, {"auth", "change-password"},
	}
	for _, args := range cases {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			before := requests.Load()
			var out, stderr strings.Builder
			err := run(append(args, "--server", srv.URL), &out, &stderr)
			if err == nil {
				t.Error("invalid arguments succeeded")
			}
			if requests.Load() != before {
				t.Error("invalid arguments sent HTTP request")
			}
		})
	}
}

func TestConfigurationErrorsNeverRequest(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_, _ = io.WriteString(w, `{"code":0,"data":{"token":"fixture-token"}}`)
	}))
	defer srv.Close()
	for _, fixture := range []string{"malformed", "unreadable", "unknown-context", "invalid-current"} {
		t.Run(fixture, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.json")
			t.Setenv("KUMQUAT_CONFIG", path)
			switch fixture {
			case "malformed":
				if err := os.WriteFile(path, []byte(`{`), 0600); err != nil {
					t.Fatal(err)
				}
			case "unreadable":
				if err := os.Mkdir(path, 0700); err != nil {
					t.Fatal(err)
				}
			case "unknown-context":
				if err := os.WriteFile(path, []byte(`{"contexts":{}}`), 0600); err != nil {
					t.Fatal(err)
				}
			case "invalid-current":
				if err := os.WriteFile(path, []byte(`{"currentContext":"missing","contexts":{}}`), 0600); err != nil {
					t.Fatal(err)
				}
			}
			for _, args := range [][]string{{"get", "modules"}, {"login", "--username", "probe", "--password", "fixture"}, {"config", "use-context", "missing"}, {"config", "delete-context", "missing"}} {
				if fixture == "unknown-context" {
					args = append(args, "--context", "missing")
				}
				before := requests.Load()
				var out, stderr strings.Builder
				if err := run(append(args, "--server", srv.URL), &out, &stderr); err == nil {
					t.Error("invalid configuration succeeded")
				}
				if requests.Load() != before {
					t.Error("invalid configuration sent HTTP request")
				}
			}
		})
	}
}

func TestLoginMustPersistValidToken(t *testing.T) {
	for _, fixture := range []string{"save-failure", "missing-token", "malformed-token", "bootstrap"} {
		t.Run(fixture, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.json")
			t.Setenv("KUMQUAT_CONFIG", path)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if fixture == "save-failure" {
					if err := os.Mkdir(path, 0700); err != nil {
						t.Error(err)
					}
				}
				response := `{"code":0,"data":{"token":"fixture-token"}}`
				if fixture == "missing-token" {
					response = `{"code":0,"data":{}}`
				}
				if fixture == "malformed-token" {
					response = `{"code":0,"data":{"token":1}}`
				}
				_, _ = io.WriteString(w, response)
			}))
			defer srv.Close()
			var out, stderr strings.Builder
			err := run([]string{"login", "--server", srv.URL, "--username", "probe", "--password", "fixture", "-o", "json"}, &out, &stderr)
			if fixture == "bootstrap" {
				if err != nil {
					t.Fatal(err)
				}
				if _, err := os.Stat(path); err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil {
				t.Error("login unexpectedly succeeded")
			}
			if strings.Contains(out.String(), "fixture-token") || strings.Contains(stderr.String(), "successfully") {
				t.Error("login reported success or exposed token without persistence")
			}
		})
	}
}

func TestServerOverrideRetainsContextToken(t *testing.T) {
	var authorization string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authorization = r.Header.Get("Authorization")
		_, _ = io.WriteString(w, `{"code":0,"data":{}}`)
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("KUMQUAT_CONFIG", path)
	t.Setenv("KUMQUAT_TOKEN", "")
	if err := os.WriteFile(path, []byte(`{"currentContext":"prod","contexts":{"prod":{"server":"https://old.invalid","token":"fixture-token"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	var out, stderr strings.Builder
	if err := run([]string{"get", "modules", "--server", srv.URL}, &out, &stderr); err != nil {
		t.Fatal(err)
	}
	if authorization != "Bearer fixture-token" {
		t.Error("server override changed context token inheritance")
	}
}
