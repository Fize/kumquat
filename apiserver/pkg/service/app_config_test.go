package service

import (
	"strings"
	"testing"

	"github.com/fize/kumquat/apiserver/pkg/dto"
)

func configuredApp() dto.ApplicationDesired {
	return dto.ApplicationDesired{
		Workload: dto.WorkloadRef{APIVersion: "apps/v1", Kind: "Deployment"},
		Template: dto.PodTemplate{Containers: []dto.Container{
			{Name: "app", Image: "nginx", Env: []dto.EnvironmentVariable{{Name: "MODE", Value: "prod"}}},
			{Name: "sidecar", Image: "envoy"},
		}},
		Configs: []dto.Config{
			{Name: "runtime", Type: dto.ConfigTypeEnv, Data: map[string]string{"LOG_LEVEL": "info"}},
			{Name: "nginx", Type: dto.ConfigTypeFile, Path: "/etc/nginx", Data: map[string]string{"nginx.conf": "events {}"}},
		},
		Secrets: []dto.SecretMount{{Name: "app-tls", Path: "/etc/tls"}},
	}
}

func TestValidateApplicationAcceptsAFullConfiguration(t *testing.T) {
	in := configuredApp()
	in.Template.Containers[0].Env = append(in.Template.Containers[0].Env,
		dto.EnvironmentVariable{Name: "EMPTY"},
		dto.EnvironmentVariable{Name: "TOKEN", ValueFrom: &dto.EnvValueSource{Secret: &dto.SecretKeyRef{Name: "db", Key: "token"}}},
		dto.EnvironmentVariable{Name: "NODE", ValueFrom: &dto.EnvValueSource{Pod: dto.PodFieldNodeName}})
	in.Configs = append(in.Configs, dto.Config{Name: "scripts", Type: dto.ConfigTypeFile, Mode: "755", BinaryData: map[string][]byte{"tool": {1}}, Containers: []string{"app"}})
	in.Overrides = []dto.PolicyOverride{{
		Containers: []dto.ContainerOverride{{Name: "sidecar", Image: "envoy:2"}},
		Configs:    []dto.ConfigOverride{{Name: "runtime", Data: map[string]string{"LOG_LEVEL": "debug"}}},
	}}
	if err := validateApplication(in); err != nil {
		t.Fatal(err)
	}
}

func TestValidateApplicationRejects(t *testing.T) {
	big := strings.Repeat("x", maxConfigBytes)
	cases := map[string]struct {
		mutate func(*dto.ApplicationDesired)
		want   string
	}{
		"value and valueFrom": {func(d *dto.ApplicationDesired) {
			d.Template.Containers[0].Env[0].ValueFrom = &dto.EnvValueSource{Pod: dto.PodFieldIP}
		}, "not both"},
		"empty valueFrom": {func(d *dto.ApplicationDesired) {
			d.Template.Containers[0].Env[0] = dto.EnvironmentVariable{Name: "A", ValueFrom: &dto.EnvValueSource{}}
		}, "set secret or pod"},
		"secret and pod": {func(d *dto.ApplicationDesired) {
			d.Template.Containers[0].Env[0] = dto.EnvironmentVariable{Name: "A", ValueFrom: &dto.EnvValueSource{Pod: "ip", Secret: &dto.SecretKeyRef{Name: "s", Key: "k"}}}
		}, "either secret or pod"},
		"secret without key": {func(d *dto.ApplicationDesired) {
			d.Template.Containers[0].Env[0] = dto.EnvironmentVariable{Name: "A", ValueFrom: &dto.EnvValueSource{Secret: &dto.SecretKeyRef{Name: "s"}}}
		}, "name and key are required"},
		"unknown pod field": {func(d *dto.ApplicationDesired) {
			d.Template.Containers[0].Env[0] = dto.EnvironmentVariable{Name: "A", ValueFrom: &dto.EnvValueSource{Pod: "uid"}}
		}, "is not one of"},
		"reserved env name": {func(d *dto.ApplicationDesired) {
			d.Template.Containers[0].Env[0].Name = "KUMQUAT_CLUSTER"
		}, "reserved"},
		"duplicate env": {func(d *dto.ApplicationDesired) {
			d.Template.Containers[0].Env = append(d.Template.Containers[0].Env, dto.EnvironmentVariable{Name: "MODE"})
		}, "duplicate variable"},
		"duplicate container": {func(d *dto.ApplicationDesired) {
			d.Template.Containers[1].Name = "app"
		}, "duplicate container"},
		"bad config name": {func(d *dto.ApplicationDesired) {
			d.Configs[0].Name = "Runtime"
		}, "configs[0].name"},
		"long config name": {func(d *dto.ApplicationDesired) {
			d.Configs[0].Name = strings.Repeat("a", 41)
		}, "at most 40"},
		"duplicate config": {func(d *dto.ApplicationDesired) {
			d.Configs[1].Name = "runtime"
		}, "duplicate config"},
		"unknown type": {func(d *dto.ApplicationDesired) {
			d.Configs[0].Type = "yaml"
		}, "must be env or file"},
		"path on env config": {func(d *dto.ApplicationDesired) {
			d.Configs[0].Path = "/etc/x"
		}, "only to file configs"},
		"binaryData on env config": {func(d *dto.ApplicationDesired) {
			d.Configs[0].BinaryData = map[string][]byte{"A": {1}}
		}, "only to file configs"},
		"bad env key": {func(d *dto.ApplicationDesired) {
			d.Configs[0].Data["1BAD"] = "x"
		}, "key 1BAD"},
		"reserved env key": {func(d *dto.ApplicationDesired) {
			d.Configs[0].Data["KUMQUAT_X"] = "x"
		}, "reserved"},
		"env key in two configs": {func(d *dto.ApplicationDesired) {
			d.Configs = append(d.Configs, dto.Config{Name: "more", Type: dto.ConfigTypeEnv, Data: map[string]string{"LOG_LEVEL": "x"}})
		}, "also set by config"},
		"bad file key": {func(d *dto.ApplicationDesired) {
			d.Configs[1].Data["a b"] = "x"
		}, "key a b"},
		"key in data and binaryData": {func(d *dto.ApplicationDesired) {
			d.Configs[1].BinaryData = map[string][]byte{"nginx.conf": {1}}
		}, "both data and binaryData"},
		"relative path": {func(d *dto.ApplicationDesired) {
			d.Configs[1].Path = "etc/nginx"
		}, "absolute"},
		"unclean path": {func(d *dto.ApplicationDesired) {
			d.Configs[1].Path = "/etc/../nginx"
		}, "clean path"},
		"root path": {func(d *dto.ApplicationDesired) {
			d.Secrets[0].Path = "/"
		}, "cannot mount over /"},
		"system path": {func(d *dto.ApplicationDesired) {
			d.Configs[1].Path = "/var/run/secrets/x"
		}, "system directory"},
		"bad mode": {func(d *dto.ApplicationDesired) {
			d.Configs[1].Mode = "0999"
		}, "octal permission"},
		"unknown container scope": {func(d *dto.ApplicationDesired) {
			d.Configs[1].Containers = []string{"ghost"}
		}, "unknown container"},
		"config file mounted twice": {func(d *dto.ApplicationDesired) {
			d.Configs = append(d.Configs, dto.Config{Name: "other", Type: dto.ConfigTypeFile, Path: "/etc/nginx", Data: map[string]string{"nginx.conf": "y"}})
		}, "mounted twice"},
		"secret over config file": {func(d *dto.ApplicationDesired) {
			d.Secrets[0].Path = "/etc/nginx"
		}, "overlaps config file"},
		"nested secrets": {func(d *dto.ApplicationDesired) {
			d.Secrets = append(d.Secrets, dto.SecretMount{Name: "other", Path: "/etc/tls/inner"})
		}, "overlaps secrets[0]"},
		"duplicate secret": {func(d *dto.ApplicationDesired) {
			d.Secrets = append(d.Secrets, dto.SecretMount{Name: "app-tls", Path: "/etc/other"})
		}, "duplicate secret"},
		"bad secret name": {func(d *dto.ApplicationDesired) {
			d.Secrets[0].Name = "Bad_Name"
		}, "secrets[0].name"},
		"override unknown container": {func(d *dto.ApplicationDesired) {
			d.Overrides = []dto.PolicyOverride{{Containers: []dto.ContainerOverride{{Name: "ghost"}}}}
		}, "unknown container"},
		"override unknown config": {func(d *dto.ApplicationDesired) {
			d.Overrides = []dto.PolicyOverride{{Configs: []dto.ConfigOverride{{Name: "ghost"}}}}
		}, "unknown config"},
		"override env with bad key": {func(d *dto.ApplicationDesired) {
			d.Overrides = []dto.PolicyOverride{{Configs: []dto.ConfigOverride{{Name: "runtime", Data: map[string]string{"1bad": "x"}}}}}
		}, "key 1bad"},
		"override adds a colliding file": {func(d *dto.ApplicationDesired) {
			d.Secrets[0].Path = "/etc/nginx/conf.d"
			d.Overrides = []dto.PolicyOverride{{Configs: []dto.ConfigOverride{{Name: "nginx", Data: map[string]string{"conf.d": "x"}}}}}
		}, "overlaps config file"},
		"config too large": {func(d *dto.ApplicationDesired) {
			d.Configs[1].Data["big"] = big
		}, "byte limit"},
		"configs too large with overrides": {func(d *dto.ApplicationDesired) {
			half := strings.Repeat("x", maxConfigBytes/2)
			d.Configs[1].Data["a"] = half
			d.Overrides = []dto.PolicyOverride{{Configs: []dto.ConfigOverride{{Name: "nginx", Data: map[string]string{"a": half}}}}}
		}, "byte limit"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			in := configuredApp()
			tc.mutate(&in)
			err := validateApplication(in)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err=%v, want it to contain %q", err, tc.want)
			}
		})
	}
}
