package application

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"path"
	"reflect"
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/fize/kumquat/engine/internal/manager/application/overrides"
	appsv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	"github.com/fize/kumquat/engine/pkg/util/labels"
)

const (
	// ConfigLabel names the application config a ConfigMap renders.
	ConfigLabel = "apps.kumquat.io/config"
	// ConfigHashLabel is the content hash a ConfigMap is named after.
	ConfigHashLabel = "apps.kumquat.io/config-hash"
	// ClusterEnv carries the member cluster name into every container.
	ClusterEnv = "KUMQUAT_CLUSTER"

	configVolumePrefix = "kq-cfg-"
	secretVolumePrefix = "kq-sec-"
	defaultConfigMode  = int32(0o644)
	defaultSecretMode  = int32(0o400)
)

// renderedConfig is one config as a cluster sees it: overrides merged and the
// ConfigMap it becomes.
type renderedConfig struct {
	appsv1alpha1.ApplicationConfig
	ConfigMap *corev1.ConfigMap
}

// renderConfigs merges the matching overrides into the application's configs
// and builds their immutable, content-addressed ConfigMaps.
func renderConfigs(app *appsv1alpha1.Application, matching []appsv1alpha1.PolicyOverride) ([]renderedConfig, error) {
	configs, err := overrides.Configs(app, matching)
	if err != nil {
		return nil, err
	}
	out := make([]renderedConfig, len(configs))
	immutable := true
	for i, c := range configs {
		hash, err := configHash(c)
		if err != nil {
			return nil, err
		}
		cm := &corev1.ConfigMap{
			TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "ConfigMap"},
			ObjectMeta: metav1.ObjectMeta{Name: app.Name + "-" + c.Name + "-" + hash, Namespace: app.Namespace},
			Data:       c.Data,
			BinaryData: c.BinaryData,
			Immutable:  &immutable,
		}
		labels.CopyBusinessIdentity(cm, app)
		cm.Labels[ConfigLabel] = c.Name
		cm.Labels[ConfigHashLabel] = hash
		out[i] = renderedConfig{ApplicationConfig: c, ConfigMap: cm}
	}
	return out, nil
}

// configHash is stable across map ordering: encoding/json sorts map keys.
func configHash(c appsv1alpha1.ApplicationConfig) (string, error) {
	raw, err := json.Marshal(struct {
		Data       map[string]string `json:"data,omitempty"`
		BinaryData map[string][]byte `json:"binaryData,omitempty"`
	}{c.Data, c.BinaryData})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])[:10], nil
}

func injectsInto(containers []string, name string) bool {
	if len(containers) == 0 {
		return true
	}
	for _, c := range containers {
		if c == name {
			return true
		}
	}
	return false
}

// secretVolumeName fits any Secret name into a volume name, which must be a
// DNS label while Secret names may be longer and contain dots.
func secretVolumeName(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return secretVolumePrefix + hex.EncodeToString(sum[:])[:10]
}

// finalizePodTemplate turns the application's pod template into the one a
// cluster runs: container overrides, configs, secrets and the cluster name.
func finalizePodTemplate(tpl *corev1.PodTemplateSpec, app *appsv1alpha1.Application, clusterName string, matching []appsv1alpha1.PolicyOverride, configs []renderedConfig) error {
	spec := &tpl.Spec
	if err := overrides.ApplyContainers(spec, matching); err != nil {
		return err
	}
	for _, c := range configs {
		switch c.Type {
		case appsv1alpha1.ConfigTypeEnv:
			for i := range spec.Containers {
				if injectsInto(c.Containers, spec.Containers[i].Name) {
					spec.Containers[i].EnvFrom = append(spec.Containers[i].EnvFrom, corev1.EnvFromSource{ConfigMapRef: &corev1.ConfigMapEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: c.ConfigMap.Name}}})
				}
			}
		case appsv1alpha1.ConfigTypeFile:
			mode := defaultConfigMode
			if c.Mode != nil {
				mode = *c.Mode
			}
			volume := configVolumePrefix + c.Name
			spec.Volumes = append(spec.Volumes, corev1.Volume{Name: volume, VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{
				LocalObjectReference: corev1.LocalObjectReference{Name: c.ConfigMap.Name}, DefaultMode: &mode}}})
			keys := make([]string, 0, len(c.Data)+len(c.BinaryData))
			for k := range c.Data {
				keys = append(keys, k)
			}
			for k := range c.BinaryData {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for i := range spec.Containers {
				if !injectsInto(c.Containers, spec.Containers[i].Name) {
					continue
				}
				// One subPath mount per key keeps the rest of the directory
				// the image ships. subPath never refreshes, which is fine:
				// the ConfigMap is immutable and changes roll out new pods.
				for _, k := range keys {
					spec.Containers[i].VolumeMounts = append(spec.Containers[i].VolumeMounts, corev1.VolumeMount{
						Name: volume, MountPath: path.Join(c.MountPath(), k), SubPath: k, ReadOnly: true})
				}
			}
		default:
			return fmt.Errorf("config %s has unsupported type %q", c.Name, c.Type)
		}
	}
	for _, s := range app.Spec.Secrets {
		mode := defaultSecretMode
		if s.Mode != nil {
			mode = *s.Mode
		}
		volume := secretVolumeName(s.Name)
		source := &corev1.SecretVolumeSource{SecretName: s.Name, DefaultMode: &mode}
		if s.Optional {
			optional := true
			source.Optional = &optional
		}
		spec.Volumes = append(spec.Volumes, corev1.Volume{Name: volume, VolumeSource: corev1.VolumeSource{Secret: source}})
		for i := range spec.Containers {
			if injectsInto(s.Containers, spec.Containers[i].Name) {
				// A whole-directory mount lets kubelet sync rotated Secrets.
				spec.Containers[i].VolumeMounts = append(spec.Containers[i].VolumeMounts, corev1.VolumeMount{Name: volume, MountPath: s.Path, ReadOnly: true})
			}
		}
	}
	for i := range spec.Containers {
		spec.Containers[i].Env = overrides.MergeEnv(spec.Containers[i].Env, []corev1.EnvVar{{Name: ClusterEnv, Value: clusterName}})
	}
	return nil
}

// requiredSecrets lists the Secrets a pod spec cannot start without.
func requiredSecrets(spec *corev1.PodSpec) []string {
	set := map[string]bool{}
	for _, v := range spec.Volumes {
		if v.Secret != nil && (v.Secret.Optional == nil || !*v.Secret.Optional) {
			set[v.Secret.SecretName] = true
		}
	}
	for _, c := range append(append([]corev1.Container(nil), spec.InitContainers...), spec.Containers...) {
		for _, e := range c.Env {
			if ref := e.ValueFrom; ref != nil && ref.SecretKeyRef != nil && (ref.SecretKeyRef.Optional == nil || !*ref.SecretKeyRef.Optional) {
				set[ref.SecretKeyRef.Name] = true
			}
		}
		for _, e := range c.EnvFrom {
			if e.SecretRef != nil && (e.SecretRef.Optional == nil || !*e.SecretRef.Optional) {
				set[e.SecretRef.Name] = true
			}
		}
	}
	out := make([]string, 0, len(set))
	for name := range set {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// checkSecrets reports required Secrets missing from the cluster. It reads
// metadata only: the manager never holds Secret data.
func checkSecrets(ctx context.Context, cli client.Client, namespace string, names []string) error {
	var missing []string
	for _, name := range names {
		meta := &metav1.PartialObjectMetadata{}
		meta.SetGroupVersionKind(corev1.SchemeGroupVersion.WithKind("Secret"))
		if err := cli.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, meta); err != nil {
			if errors.IsNotFound(err) {
				missing = append(missing, name)
				continue
			}
			return fmt.Errorf("check secret %s: %w", name, err)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("missing secret %s", strings.Join(missing, ", "))
	}
	return nil
}

// ensureConfigs creates the cluster's ConfigMaps. They are immutable and named
// after their content, so an existing one with the same name already holds
// the right data.
func ensureConfigs(ctx context.Context, cli client.Client, configs []renderedConfig) error {
	for _, c := range configs {
		desired := c.ConfigMap.DeepCopy()
		if err := cli.Create(ctx, desired); err == nil {
			continue
		} else if !errors.IsAlreadyExists(err) {
			return fmt.Errorf("apply config %s: %w", c.Name, err)
		}
		live := &corev1.ConfigMap{}
		if err := cli.Get(ctx, client.ObjectKeyFromObject(c.ConfigMap), live); err != nil {
			return fmt.Errorf("apply config %s: %w", c.Name, err)
		}
		if !sameData(live, c.ConfigMap) {
			return fmt.Errorf("apply config %s: ConfigMap %s exists with different data", c.Name, live.Name)
		}
	}
	return nil
}

func sameData(a, b *corev1.ConfigMap) bool {
	return (len(a.Data) == 0 && len(b.Data) == 0 || reflect.DeepEqual(a.Data, b.Data)) &&
		(len(a.BinaryData) == 0 && len(b.BinaryData) == 0 || reflect.DeepEqual(a.BinaryData, b.BinaryData))
}

func applicationID(app *appsv1alpha1.Application) (string, error) {
	id := app.GetLabels()[labels.ApplicationIDKey]
	if id == "" {
		return "", errors.NewBadRequest("application-id label is required to manage configs")
	}
	return id, nil
}

// listConfigMaps lists the ConfigMaps the platform rendered for an application.
func listConfigMaps(ctx context.Context, cli client.Client, app *appsv1alpha1.Application) ([]corev1.ConfigMap, error) {
	id, err := applicationID(app)
	if err != nil {
		return nil, err
	}
	var list corev1.ConfigMapList
	if err := cli.List(ctx, &list, client.InNamespace(app.Namespace), client.MatchingLabels{labels.ApplicationIDKey: id}, client.HasLabels{ConfigLabel}); err != nil {
		return nil, err
	}
	return list.Items, nil
}

// gcConfigs deletes ConfigMaps no pod uses any more. Pods, not health, decide:
// that is right for rolling, canary and batch releases and for Jobs alike. The
// newest superseded version of each config stays for a quick rollback.
func gcConfigs(ctx context.Context, cli client.Client, app *appsv1alpha1.Application, current []renderedConfig) error {
	if app.GetLabels()[labels.ApplicationIDKey] == "" {
		return nil
	}
	items, err := listConfigMaps(ctx, cli, app)
	if err != nil {
		return err
	}
	keep := map[string]bool{}
	for _, c := range current {
		keep[c.ConfigMap.Name] = true
	}
	stale := map[string][]corev1.ConfigMap{}
	for _, item := range items {
		if !keep[item.Name] {
			stale[item.Labels[ConfigLabel]] = append(stale[item.Labels[ConfigLabel]], item)
		}
	}
	if len(stale) == 0 {
		return nil
	}
	id, _ := applicationID(app)
	var pods corev1.PodList
	if err := cli.List(ctx, &pods, client.InNamespace(app.Namespace), client.MatchingLabels{labels.ApplicationIDKey: id}); err != nil {
		return err
	}
	used := map[string]bool{}
	for i := range pods.Items {
		for _, name := range configMapsOf(&pods.Items[i].Spec) {
			used[name] = true
		}
	}
	var errs []error
	for _, group := range stale {
		sort.Slice(group, func(i, j int) bool {
			if !group[i].CreationTimestamp.Equal(&group[j].CreationTimestamp) {
				return group[j].CreationTimestamp.Before(&group[i].CreationTimestamp)
			}
			return group[i].Name > group[j].Name
		})
		for _, item := range group[1:] {
			if used[item.Name] {
				continue
			}
			if err := cli.Delete(ctx, &item); err != nil && !errors.IsNotFound(err) {
				errs = append(errs, fmt.Errorf("delete config %s: %w", item.Name, err))
			}
		}
	}
	return stderrors.Join(errs...)
}

// configMapsOf lists every ConfigMap a pod spec reads.
func configMapsOf(spec *corev1.PodSpec) []string {
	var out []string
	for _, v := range spec.Volumes {
		if v.ConfigMap != nil {
			out = append(out, v.ConfigMap.Name)
		}
		if v.Projected != nil {
			for _, s := range v.Projected.Sources {
				if s.ConfigMap != nil {
					out = append(out, s.ConfigMap.Name)
				}
			}
		}
	}
	for _, c := range append(append([]corev1.Container(nil), spec.InitContainers...), spec.Containers...) {
		for _, e := range c.EnvFrom {
			if e.ConfigMapRef != nil {
				out = append(out, e.ConfigMapRef.Name)
			}
		}
		for _, e := range c.Env {
			if e.ValueFrom != nil && e.ValueFrom.ConfigMapKeyRef != nil {
				out = append(out, e.ValueFrom.ConfigMapKeyRef.Name)
			}
		}
	}
	return out
}

// deleteConfigs removes every ConfigMap of the application from a cluster and
// fails while any is left, so callers keep their finalizer or retry.
func deleteConfigs(ctx context.Context, cli client.Client, app *appsv1alpha1.Application) error {
	if app.GetLabels()[labels.ApplicationIDKey] == "" {
		return nil
	}
	items, err := listConfigMaps(ctx, cli, app)
	if err != nil {
		return err
	}
	for i := range items {
		if err := cli.Delete(ctx, &items[i]); err != nil && !errors.IsNotFound(err) {
			return fmt.Errorf("delete config %s: %w", items[i].Name, err)
		}
	}
	if left, err := listConfigMaps(ctx, cli, app); err != nil {
		return err
	} else if len(left) > 0 {
		return fmt.Errorf("config cleanup pending")
	}
	return nil
}
