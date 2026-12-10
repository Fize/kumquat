package service

import (
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/fize/kumquat/apiserver/pkg/dto"
	"k8s.io/apimachinery/pkg/util/validation"
)

const (
	// reservedEnvPrefix belongs to variables the platform injects, such as
	// KUMQUAT_CLUSTER.
	reservedEnvPrefix = "KUMQUAT_"
	// defaultConfigDir holds file configs without a path; it matches the
	// Engine's DefaultConfigPath.
	defaultConfigDir = "/etc/kumquat"
	// maxConfigNameLength leaves room for the volume name prefix.
	maxConfigNameLength = 40
	maxConfigBytes      = 256 << 10
	maxTotalConfigBytes = 512 << 10
)

// forbiddenMountRoots are system directories a mount must not shadow.
var forbiddenMountRoots = []string{"/proc", "/sys", "/dev", "/var/run/secrets"}

// validateApplication checks what the Engine types cannot: environment
// sources, configs, secret mounts, overrides and where their files land.
func validateApplication(in dto.ApplicationDesired) error {
	containers := map[string]bool{}
	for i, c := range in.Template.Containers {
		if containers[c.Name] {
			return fmt.Errorf("template.containers[%d].name: duplicate container %q", i, c.Name)
		}
		containers[c.Name] = true
		if err := validateEnv(fmt.Sprintf("template.containers[%d].env", i), c.Env); err != nil {
			return err
		}
	}

	configs := map[string]dto.Config{}
	for i, c := range in.Configs {
		if err := validateConfig(fmt.Sprintf("configs[%d]", i), c, containers); err != nil {
			return err
		}
		if _, dup := configs[c.Name]; dup {
			return fmt.Errorf("configs[%d].name: duplicate config %q", i, c.Name)
		}
		configs[c.Name] = c
	}

	secrets := map[string]bool{}
	for i, s := range in.Secrets {
		field := fmt.Sprintf("secrets[%d]", i)
		if errs := validation.IsDNS1123Subdomain(s.Name); len(errs) > 0 {
			return fmt.Errorf("%s.name: %s", field, strings.Join(errs, "; "))
		}
		if secrets[s.Name] {
			return fmt.Errorf("%s.name: duplicate secret %q", field, s.Name)
		}
		secrets[s.Name] = true
		if err := validateMountDir(field+".path", s.Path); err != nil {
			return err
		}
		if _, err := fileModeToEngine(field+".mode", s.Mode); err != nil {
			return err
		}
		if err := validateContainerScope(field+".containers", s.Containers, containers); err != nil {
			return err
		}
	}

	// Overrides may add keys, so files and sizes count them too.
	keys := map[string]map[string]int{}
	for name, c := range configs {
		keys[name] = map[string]int{}
		for k, v := range c.Data {
			keys[name][k] = len(k) + len(v)
		}
		for k, v := range c.BinaryData {
			keys[name][k] = len(k) + len(v)
		}
	}
	for i, o := range in.Overrides {
		for j, c := range o.Containers {
			field := fmt.Sprintf("overrides[%d].containers[%d]", i, j)
			if !containers[c.Name] {
				return fmt.Errorf("%s.name: unknown container %q", field, c.Name)
			}
			if err := validateEnv(field+".env", c.Env); err != nil {
				return err
			}
		}
		for j, c := range o.Configs {
			field := fmt.Sprintf("overrides[%d].configs[%d]", i, j)
			base, ok := configs[c.Name]
			if !ok {
				return fmt.Errorf("%s.name: unknown config %q", field, c.Name)
			}
			if err := validateConfigKeys(field, base.Type, c.Data, c.BinaryData); err != nil {
				return err
			}
			for k, v := range c.Data {
				keys[c.Name][k] += len(k) + len(v)
			}
			for k, v := range c.BinaryData {
				keys[c.Name][k] += len(k) + len(v)
			}
		}
	}

	total := 0
	envKeys := map[string]string{}
	var files []string
	for _, c := range in.Configs {
		size := 0
		for _, n := range keys[c.Name] {
			size += n
		}
		if size > maxConfigBytes {
			return fmt.Errorf("config %s: %d bytes with overrides exceed the %d byte limit", c.Name, size, maxConfigBytes)
		}
		total += size
		names := make([]string, 0, len(keys[c.Name]))
		for k := range keys[c.Name] {
			names = append(names, k)
		}
		sort.Strings(names)
		for _, k := range names {
			if c.Type == dto.ConfigTypeEnv {
				if other, dup := envKeys[k]; dup {
					return fmt.Errorf("config %s: variable %s is also set by config %s", c.Name, k, other)
				}
				envKeys[k] = c.Name
				continue
			}
			files = append(files, path.Join(configDir(c), k))
		}
	}
	if total > maxTotalConfigBytes {
		return fmt.Errorf("configs: %d bytes with overrides exceed the %d byte limit", total, maxTotalConfigBytes)
	}
	return validateMountLayout(files, in.Secrets)
}

func configDir(c dto.Config) string {
	if c.Path != "" {
		return c.Path
	}
	return defaultConfigDir + "/" + c.Name
}

func validateEnv(field string, envs []dto.EnvironmentVariable) error {
	seen := map[string]bool{}
	for i, env := range envs {
		f := fmt.Sprintf("%s[%d]", field, i)
		if errs := validation.IsEnvVarName(env.Name); len(errs) > 0 {
			return fmt.Errorf("%s.name: %s", f, strings.Join(errs, "; "))
		}
		if strings.HasPrefix(env.Name, reservedEnvPrefix) {
			return fmt.Errorf("%s.name: the %s prefix is reserved for the platform", f, reservedEnvPrefix)
		}
		if seen[env.Name] {
			return fmt.Errorf("%s.name: duplicate variable %s", f, env.Name)
		}
		seen[env.Name] = true
		from := env.ValueFrom
		if from == nil {
			continue
		}
		if env.Value != "" {
			return fmt.Errorf("%s: set either value or valueFrom, not both", f)
		}
		switch {
		case from.Secret != nil && from.Pod != "":
			return fmt.Errorf("%s.valueFrom: set either secret or pod, not both", f)
		case from.Secret != nil:
			if from.Secret.Name == "" || from.Secret.Key == "" {
				return fmt.Errorf("%s.valueFrom.secret: name and key are required", f)
			}
		case from.Pod != "":
			if _, ok := podFieldPaths[from.Pod]; !ok {
				return fmt.Errorf("%s.valueFrom.pod: %q is not one of name, namespace, ip, nodeName, serviceAccount", f, from.Pod)
			}
		default:
			return fmt.Errorf("%s.valueFrom: set secret or pod", f)
		}
	}
	return nil
}

func validateConfig(field string, c dto.Config, containers map[string]bool) error {
	if errs := validation.IsDNS1123Label(c.Name); len(errs) > 0 {
		return fmt.Errorf("%s.name: %s", field, strings.Join(errs, "; "))
	}
	if len(c.Name) > maxConfigNameLength {
		return fmt.Errorf("%s.name: must be at most %d characters", field, maxConfigNameLength)
	}
	switch c.Type {
	case dto.ConfigTypeEnv:
		if c.Path != "" || c.Mode != "" {
			return fmt.Errorf("%s: path and mode apply only to file configs", field)
		}
	case dto.ConfigTypeFile:
		if c.Path != "" {
			if err := validateMountDir(field+".path", c.Path); err != nil {
				return err
			}
		}
		if _, err := fileModeToEngine(field+".mode", c.Mode); err != nil {
			return err
		}
	default:
		return fmt.Errorf("%s.type: %q must be env or file", field, c.Type)
	}
	if err := validateConfigKeys(field, c.Type, c.Data, c.BinaryData); err != nil {
		return err
	}
	return validateContainerScope(field+".containers", c.Containers, containers)
}

func validateConfigKeys(field, configType string, data map[string]string, binary map[string][]byte) error {
	if configType == dto.ConfigTypeEnv && len(binary) > 0 {
		return fmt.Errorf("%s.binaryData: applies only to file configs", field)
	}
	for k := range binary {
		if _, dup := data[k]; dup {
			return fmt.Errorf("%s: key %s is in both data and binaryData", field, k)
		}
	}
	keys := make([]string, 0, len(data)+len(binary))
	for k := range data {
		keys = append(keys, k)
	}
	for k := range binary {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if configType == dto.ConfigTypeEnv {
			if errs := validation.IsEnvVarName(k); len(errs) > 0 {
				return fmt.Errorf("%s: key %s: %s", field, k, strings.Join(errs, "; "))
			}
			if strings.HasPrefix(k, reservedEnvPrefix) {
				return fmt.Errorf("%s: key %s: the %s prefix is reserved for the platform", field, k, reservedEnvPrefix)
			}
			continue
		}
		if errs := validation.IsConfigMapKey(k); len(errs) > 0 {
			return fmt.Errorf("%s: key %s: %s", field, k, strings.Join(errs, "; "))
		}
	}
	return nil
}

func validateContainerScope(field string, names []string, containers map[string]bool) error {
	for _, name := range names {
		if !containers[name] {
			return fmt.Errorf("%s: unknown container %q", field, name)
		}
	}
	return nil
}

// validateMountDir accepts a clean absolute directory outside system paths.
func validateMountDir(field, dir string) error {
	if !strings.HasPrefix(dir, "/") {
		return fmt.Errorf("%s: %q must be an absolute path", field, dir)
	}
	if path.Clean(dir) != dir {
		return fmt.Errorf("%s: %q must be a clean path without '..' or a trailing slash", field, dir)
	}
	if dir == "/" {
		return fmt.Errorf("%s: cannot mount over /", field)
	}
	for _, root := range forbiddenMountRoots {
		if within(dir, root) {
			return fmt.Errorf("%s: %q is inside the system directory %s", field, dir, root)
		}
	}
	return nil
}

// within reports whether p is root or below it.
func within(p, root string) bool {
	return p == root || strings.HasPrefix(p, root+"/")
}

// validateMountLayout keeps every mounted file and directory apart: no two
// config files share a path, and a Secret directory, which hides everything
// beneath it, overlaps no file and no other Secret.
func validateMountLayout(files []string, secrets []dto.SecretMount) error {
	seen := map[string]bool{}
	for _, f := range files {
		if seen[f] {
			return fmt.Errorf("config file %s is mounted twice", f)
		}
		seen[f] = true
	}
	var errs []error
	for i, s := range secrets {
		for _, f := range files {
			if within(f, s.Path) || within(s.Path, f) {
				errs = append(errs, fmt.Errorf("secrets[%d].path: %s overlaps config file %s", i, s.Path, f))
				break
			}
		}
		for j := range secrets[:i] {
			if within(s.Path, secrets[j].Path) || within(secrets[j].Path, s.Path) {
				errs = append(errs, fmt.Errorf("secrets[%d].path: %s overlaps secrets[%d].path %s", i, s.Path, j, secrets[j].Path))
			}
		}
	}
	return errors.Join(errs...)
}
