package service

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/fize/kumquat/apiserver/pkg/dto"
	appsv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	storagev1alpha1 "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
	workspacev1alpha1 "github.com/fize/kumquat/engine/pkg/apis/workspace/v1alpha1"
	"github.com/fize/kumquat/engine/pkg/constants"
	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// annotationRestartedAt on the pod template restarts every pod when it
// changes; it carries ApplicationDesired.RestartedAt.
const annotationRestartedAt = "kumquat.io/restartedAt"

func selectorToEngine(in *dto.LabelSelector) *metav1.LabelSelector {
	if in == nil {
		return nil
	}
	out := &metav1.LabelSelector{MatchLabels: in.MatchLabels, MatchExpressions: make([]metav1.LabelSelectorRequirement, len(in.MatchExpressions))}
	for i := range in.MatchExpressions {
		out.MatchExpressions[i] = metav1.LabelSelectorRequirement{Key: in.MatchExpressions[i].Key, Operator: metav1.LabelSelectorOperator(in.MatchExpressions[i].Operator), Values: in.MatchExpressions[i].Values}
	}
	return out
}

func selectorFromEngine(in *metav1.LabelSelector) *dto.LabelSelector {
	if in == nil {
		return nil
	}
	out := &dto.LabelSelector{MatchLabels: in.MatchLabels, MatchExpressions: make([]dto.LabelSelectorRequirement, len(in.MatchExpressions))}
	for i := range in.MatchExpressions {
		out.MatchExpressions[i] = dto.LabelSelectorRequirement{Key: in.MatchExpressions[i].Key, Operator: string(in.MatchExpressions[i].Operator), Values: in.MatchExpressions[i].Values}
	}
	return out
}

// podFieldPaths maps the pod fields an environment variable may read to their
// Downward API paths.
var podFieldPaths = map[string]string{
	dto.PodFieldName:           "metadata.name",
	dto.PodFieldNamespace:      "metadata.namespace",
	dto.PodFieldIP:             "status.podIP",
	dto.PodFieldNodeName:       "spec.nodeName",
	dto.PodFieldServiceAccount: "spec.serviceAccountName",
}

func envToEngine(in []dto.EnvironmentVariable) []corev1.EnvVar {
	out := make([]corev1.EnvVar, len(in))
	for i, env := range in {
		out[i].Name = env.Name
		switch {
		case env.ValueFrom == nil:
			out[i].Value = env.Value
		case env.ValueFrom.Secret != nil:
			ref := &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: env.ValueFrom.Secret.Name}, Key: env.ValueFrom.Secret.Key}
			if env.ValueFrom.Secret.Optional {
				optional := true
				ref.Optional = &optional
			}
			out[i].ValueFrom = &corev1.EnvVarSource{SecretKeyRef: ref}
		default:
			out[i].ValueFrom = &corev1.EnvVarSource{FieldRef: &corev1.ObjectFieldSelector{APIVersion: "v1", FieldPath: podFieldPaths[env.ValueFrom.Pod]}}
		}
	}
	return out
}

func envFromEngine(in []corev1.EnvVar) ([]dto.EnvironmentVariable, error) {
	out := make([]dto.EnvironmentVariable, len(in))
	for i, env := range in {
		out[i].Name = env.Name
		from := env.ValueFrom
		switch {
		case from == nil:
			out[i].Value = env.Value
		case from.SecretKeyRef != nil && from.ConfigMapKeyRef == nil && from.FieldRef == nil && from.ResourceFieldRef == nil:
			ref := from.SecretKeyRef
			out[i].ValueFrom = &dto.EnvValueSource{Secret: &dto.SecretKeyRef{Name: ref.Name, Key: ref.Key}}
			if ref.Optional != nil {
				out[i].ValueFrom.Secret.Optional = *ref.Optional
			}
		case from.FieldRef != nil && from.SecretKeyRef == nil && from.ConfigMapKeyRef == nil && from.ResourceFieldRef == nil:
			field := ""
			for name, path := range podFieldPaths {
				if path == from.FieldRef.FieldPath {
					field = name
				}
			}
			if field == "" {
				return nil, fmt.Errorf("environment %q reads unsupported pod field %q", env.Name, from.FieldRef.FieldPath)
			}
			out[i].ValueFrom = &dto.EnvValueSource{Pod: field}
		default:
			return nil, fmt.Errorf("environment %q must use a value, a secret or a pod field", env.Name)
		}
	}
	return out, nil
}

// fileModeToEngine parses an octal permission such as "0644".
func fileModeToEngine(field, in string) (*int32, error) {
	if in == "" {
		return nil, nil
	}
	mode, err := strconv.ParseInt(in, 8, 32)
	if err != nil || mode < 0 || mode > 0o777 {
		return nil, fmt.Errorf("%s: %q is not an octal permission between 0000 and 0777", field, in)
	}
	out := int32(mode)
	return &out, nil
}

func fileModeFromEngine(in *int32) string {
	if in == nil {
		return ""
	}
	return fmt.Sprintf("%04o", *in)
}

func configsToEngine(in []dto.Config) ([]appsv1alpha1.ApplicationConfig, error) {
	var out []appsv1alpha1.ApplicationConfig
	for i, c := range in {
		mode, err := fileModeToEngine(fmt.Sprintf("configs[%d].mode", i), c.Mode)
		if err != nil {
			return nil, err
		}
		out = append(out, appsv1alpha1.ApplicationConfig{Name: c.Name, Type: appsv1alpha1.ConfigType(c.Type), Data: c.Data, BinaryData: c.BinaryData, Path: c.Path, Mode: mode, Containers: c.Containers})
	}
	return out, nil
}

func configsFromEngine(in []appsv1alpha1.ApplicationConfig) []dto.Config {
	var out []dto.Config
	for _, c := range in {
		out = append(out, dto.Config{Name: c.Name, Type: string(c.Type), Data: c.Data, BinaryData: c.BinaryData, Path: c.Path, Mode: fileModeFromEngine(c.Mode), Containers: c.Containers})
	}
	return out
}

func secretsToEngine(in []dto.SecretMount) ([]appsv1alpha1.SecretMount, error) {
	var out []appsv1alpha1.SecretMount
	for i, s := range in {
		mode, err := fileModeToEngine(fmt.Sprintf("secrets[%d].mode", i), s.Mode)
		if err != nil {
			return nil, err
		}
		out = append(out, appsv1alpha1.SecretMount{Name: s.Name, Path: s.Path, Mode: mode, Optional: s.Optional, Containers: s.Containers})
	}
	return out, nil
}

func secretsFromEngine(in []appsv1alpha1.SecretMount) []dto.SecretMount {
	var out []dto.SecretMount
	for _, s := range in {
		out = append(out, dto.SecretMount{Name: s.Name, Path: s.Path, Mode: fileModeFromEngine(s.Mode), Optional: s.Optional, Containers: s.Containers})
	}
	return out
}

func overridesToEngine(in []dto.PolicyOverride) ([]appsv1alpha1.PolicyOverride, error) {
	var out []appsv1alpha1.PolicyOverride
	for i, override := range in {
		item := appsv1alpha1.PolicyOverride{ClusterSelector: selectorToEngine(override.ClusterSelector)}
		for j, c := range override.Containers {
			resources, err := requirementsToEngine(fmt.Sprintf("overrides[%d].containers[%d].resources", i, j), c.Resources)
			if err != nil {
				return nil, err
			}
			item.Containers = append(item.Containers, appsv1alpha1.ContainerOverride{Name: c.Name, Image: c.Image, Env: envToEngine(c.Env), Resources: resources, Command: c.Command, Args: c.Args})
		}
		for _, c := range override.Configs {
			item.Configs = append(item.Configs, appsv1alpha1.ConfigOverride{Name: c.Name, Data: c.Data, BinaryData: c.BinaryData})
		}
		out = append(out, item)
	}
	return out, nil
}

func overridesFromEngine(in []appsv1alpha1.PolicyOverride) ([]dto.PolicyOverride, error) {
	var out []dto.PolicyOverride
	for _, override := range in {
		item := dto.PolicyOverride{ClusterSelector: selectorFromEngine(override.ClusterSelector)}
		for _, c := range override.Containers {
			env, err := envFromEngine(c.Env)
			if err != nil {
				return nil, err
			}
			item.Containers = append(item.Containers, dto.ContainerOverride{Name: c.Name, Image: c.Image, Env: env, Resources: requirementsFromEngine(c.Resources), Command: c.Command, Args: c.Args})
		}
		for _, c := range override.Configs {
			item.Configs = append(item.Configs, dto.ConfigOverride{Name: c.Name, Data: c.Data, BinaryData: c.BinaryData})
		}
		out = append(out, item)
	}
	return out, nil
}

// resourcesToEngine parses quantities; field names the list for errors.
func resourcesToEngine(field string, in dto.ResourceList) (corev1.ResourceList, error) {
	if len(in) == 0 {
		return nil, nil
	}
	out := make(corev1.ResourceList, len(in))
	for name, value := range in {
		if name == "" {
			return nil, fmt.Errorf("%s: resource name is empty", field)
		}
		q, err := resource.ParseQuantity(value)
		if err != nil {
			return nil, fmt.Errorf("%s.%s: %q is not a quantity such as 500m or 1Gi", field, name, value)
		}
		out[corev1.ResourceName(name)] = q
	}
	return out, nil
}

func resourcesFromEngine(in corev1.ResourceList) dto.ResourceList {
	if len(in) == 0 {
		return nil
	}
	out := make(dto.ResourceList, len(in))
	for name, q := range in {
		out[string(name)] = q.String()
	}
	return out
}

func requirementsToEngine(field string, in *dto.ResourceRequirements) (*corev1.ResourceRequirements, error) {
	if in == nil {
		return nil, nil
	}
	requests, err := resourcesToEngine(field+".requests", in.Requests)
	if err != nil {
		return nil, err
	}
	limits, err := resourcesToEngine(field+".limits", in.Limits)
	if err != nil {
		return nil, err
	}
	return &corev1.ResourceRequirements{Requests: requests, Limits: limits}, nil
}

func requirementsFromEngine(in *corev1.ResourceRequirements) *dto.ResourceRequirements {
	if in == nil {
		return nil
	}
	return &dto.ResourceRequirements{Requests: resourcesFromEngine(in.Requests), Limits: resourcesFromEngine(in.Limits)}
}

func termToEngine(in dto.ClusterSelectorTerm) corev1.NodeSelectorTerm {
	out := corev1.NodeSelectorTerm{MatchExpressions: make([]corev1.NodeSelectorRequirement, len(in.MatchExpressions))}
	for i, e := range in.MatchExpressions {
		out.MatchExpressions[i] = corev1.NodeSelectorRequirement{Key: e.Key, Operator: corev1.NodeSelectorOperator(e.Operator), Values: e.Values}
	}
	return out
}

func termFromEngine(in corev1.NodeSelectorTerm) (dto.ClusterSelectorTerm, error) {
	if len(in.MatchFields) > 0 {
		return dto.ClusterSelectorTerm{}, fmt.Errorf("clusterAffinity matchFields are unsupported")
	}
	out := dto.ClusterSelectorTerm{MatchExpressions: make([]dto.ClusterSelectorRequirement, len(in.MatchExpressions))}
	for i, e := range in.MatchExpressions {
		out.MatchExpressions[i] = dto.ClusterSelectorRequirement{Key: e.Key, Operator: string(e.Operator), Values: e.Values}
	}
	return out, nil
}

var selectorOperators = map[string]bool{"In": true, "NotIn": true, "Exists": true, "DoesNotExist": true, "Gt": true, "Lt": true}

func affinityToEngine(in *dto.ClusterAffinity) (*corev1.NodeAffinity, error) {
	if in == nil {
		return nil, nil
	}
	check := func(term dto.ClusterSelectorTerm) error {
		if len(term.MatchExpressions) == 0 {
			return fmt.Errorf("clusterAffinity: a term needs at least one expression")
		}
		for _, e := range term.MatchExpressions {
			if e.Key == "" || !selectorOperators[e.Operator] {
				return fmt.Errorf("clusterAffinity: expression %q has operator %q; use In, NotIn, Exists, DoesNotExist, Gt or Lt", e.Key, e.Operator)
			}
		}
		return nil
	}
	out := &corev1.NodeAffinity{}
	if len(in.Required) > 0 {
		out.RequiredDuringSchedulingIgnoredDuringExecution = &corev1.NodeSelector{}
		for _, term := range in.Required {
			if err := check(term); err != nil {
				return nil, err
			}
			out.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms = append(out.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms, termToEngine(term))
		}
	}
	for _, p := range in.Preferred {
		if p.Weight < 1 || p.Weight > 100 {
			return nil, fmt.Errorf("clusterAffinity: preference weight %d is outside 1-100", p.Weight)
		}
		if err := check(p.Preference); err != nil {
			return nil, err
		}
		out.PreferredDuringSchedulingIgnoredDuringExecution = append(out.PreferredDuringSchedulingIgnoredDuringExecution, corev1.PreferredSchedulingTerm{Weight: p.Weight, Preference: termToEngine(p.Preference)})
	}
	return out, nil
}

func affinityFromEngine(in *corev1.NodeAffinity) (*dto.ClusterAffinity, error) {
	if in == nil {
		return nil, nil
	}
	out := &dto.ClusterAffinity{}
	if r := in.RequiredDuringSchedulingIgnoredDuringExecution; r != nil {
		for _, term := range r.NodeSelectorTerms {
			t, err := termFromEngine(term)
			if err != nil {
				return nil, err
			}
			out.Required = append(out.Required, t)
		}
	}
	for _, p := range in.PreferredDuringSchedulingIgnoredDuringExecution {
		t, err := termFromEngine(p.Preference)
		if err != nil {
			return nil, err
		}
		out.Preferred = append(out.Preferred, dto.WeightedClusterSelectorTerm{Weight: p.Weight, Preference: t})
	}
	return out, nil
}

// rolloutToEngine converts through JSON: both types share their JSON shape,
// and Engine's decoder rejects unknown members.
func rolloutToEngine(in *dto.RolloutStrategy, workload appsv1alpha1.WorkloadGVK) (*appsv1alpha1.RolloutStrategy, error) {
	if in == nil {
		return nil, nil
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	out := &appsv1alpha1.RolloutStrategy{}
	if err := json.Unmarshal(raw, out); err != nil {
		return nil, fmt.Errorf("rolloutStrategy: %w", err)
	}
	if err := out.Validate(workload); err != nil {
		return nil, fmt.Errorf("rolloutStrategy: %w", err)
	}
	return out, nil
}

func rolloutFromEngine(in *appsv1alpha1.RolloutStrategy) (*dto.RolloutStrategy, error) {
	if in == nil {
		return nil, nil
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	out := &dto.RolloutStrategy{}
	if err := json.Unmarshal(raw, out); err != nil {
		return nil, err
	}
	return out, nil
}

func podTemplateToEngine(in dto.PodTemplate) corev1.PodTemplateSpec {
	containers := make([]corev1.Container, len(in.Containers))
	for i, c := range in.Containers {
		containers[i] = corev1.Container{Name: c.Name, Image: c.Image, Command: c.Command, Args: c.Args, Env: envToEngine(c.Env)}
		if r, err := requirementsToEngine("resources", c.Resources); err == nil && r != nil {
			containers[i].Resources = *r
		}
	}
	return corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: in.Labels}, Spec: corev1.PodSpec{Containers: containers}}
}

func podTemplateFromEngine(in corev1.PodTemplateSpec) (dto.PodTemplate, error) {
	out := dto.PodTemplate{Labels: in.Labels, Containers: make([]dto.Container, len(in.Spec.Containers))}
	for i, c := range in.Spec.Containers {
		env, err := envFromEngine(c.Env)
		if err != nil {
			return dto.PodTemplate{}, err
		}
		out.Containers[i] = dto.Container{Name: c.Name, Image: c.Image, Command: c.Command, Args: c.Args, Env: env}
		if len(c.Resources.Requests) > 0 || len(c.Resources.Limits) > 0 {
			out.Containers[i].Resources = requirementsFromEngine(&c.Resources)
		}
	}
	if !apiequality.Semantic.DeepEqual(in, podTemplateToEngine(out)) {
		return dto.PodTemplate{}, fmt.Errorf("PodTemplate contains fields outside the versioned API capability")
	}
	return out, nil
}

// validatePodTemplate checks what podTemplateToEngine cannot report.
func validatePodTemplate(in dto.PodTemplate) error {
	for _, c := range in.Containers {
		if _, err := requirementsToEngine("containers["+c.Name+"].resources", c.Resources); err != nil {
			return err
		}
	}
	return nil
}

func applicationSpec(in dto.ApplicationDesired) (appsv1alpha1.ApplicationSpec, error) {
	if err := validatePodTemplate(in.Template); err != nil {
		return appsv1alpha1.ApplicationSpec{}, err
	}
	template := podTemplateToEngine(in.Template)
	if in.RestartedAt != nil {
		template.Annotations = map[string]string{annotationRestartedAt: in.RestartedAt.UTC().Format(time.RFC3339)}
	}
	raw, err := json.Marshal(template)
	if err != nil {
		return appsv1alpha1.ApplicationSpec{}, err
	}
	spec := appsv1alpha1.ApplicationSpec{Workload: appsv1alpha1.WorkloadGVK{APIVersion: in.Workload.APIVersion, Kind: in.Workload.Kind}, Selector: selectorToEngine(in.Selector), Replicas: in.Replicas, Template: runtime.RawExtension{Raw: raw}, Schedule: in.Schedule, Suspend: in.Suspend}
	if in.JobAttributes != nil {
		spec.JobAttributes = &appsv1alpha1.JobAttributes{Completions: in.JobAttributes.Completions, Parallelism: in.JobAttributes.Parallelism, BackoffLimit: in.JobAttributes.BackoffLimit, TTLSecondsAfterFinished: in.JobAttributes.TTLSecondsAfterFinished, SuccessfulJobsHistoryLimit: in.JobAttributes.SuccessfulJobsHistoryLimit, FailedJobsHistoryLimit: in.JobAttributes.FailedJobsHistoryLimit}
	}
	if spec.ClusterAffinity, err = affinityToEngine(in.ClusterAffinity); err != nil {
		return appsv1alpha1.ApplicationSpec{}, err
	}
	for _, tol := range in.ClusterTolerations {
		spec.ClusterTolerations = append(spec.ClusterTolerations, corev1.Toleration{Key: tol.Key, Operator: corev1.TolerationOperator(tol.Operator), Value: tol.Value, Effect: corev1.TaintEffect(tol.Effect), TolerationSeconds: tol.TolerationSeconds})
	}
	if spec.Overrides, err = overridesToEngine(in.Overrides); err != nil {
		return appsv1alpha1.ApplicationSpec{}, err
	}
	if spec.Configs, err = configsToEngine(in.Configs); err != nil {
		return appsv1alpha1.ApplicationSpec{}, err
	}
	if spec.Secrets, err = secretsToEngine(in.Secrets); err != nil {
		return appsv1alpha1.ApplicationSpec{}, err
	}
	if in.Resiliency != nil {
		spec.Resiliency = &appsv1alpha1.ResiliencyPolicy{MinAvailable: in.Resiliency.MinAvailable, MaxUnavailable: in.Resiliency.MaxUnavailable}
	}
	if spec.RolloutStrategy, err = rolloutToEngine(in.RolloutStrategy, spec.Workload); err != nil {
		return appsv1alpha1.ApplicationSpec{}, err
	}
	return spec, nil
}

// applicationSpecEqual compares specs semantically. The template is a raw
// JSON extension that Kubernetes stores re-serialized (keys sorted, empty
// values pruned), so its bytes never match what the API marshaled.
func applicationSpecEqual(live, expected appsv1alpha1.ApplicationSpec) (bool, error) {
	var liveTemplate, expectedTemplate corev1.PodTemplateSpec
	if err := json.Unmarshal(live.Template.Raw, &liveTemplate); err != nil {
		return false, nil
	}
	if err := json.Unmarshal(expected.Template.Raw, &expectedTemplate); err != nil {
		return false, err
	}
	live.Template, expected.Template = runtime.RawExtension{}, runtime.RawExtension{}
	return apiequality.Semantic.DeepEqual(liveTemplate, expectedTemplate) && apiequality.Semantic.DeepEqual(live, expected), nil
}

// applicationDesired maps an Engine spec back to the API's desired state. It
// fails when the spec uses anything the API cannot express, so that adopting
// it never drops configuration.
func applicationDesired(in appsv1alpha1.ApplicationSpec) (dto.ApplicationDesired, error) {
	var template corev1.PodTemplateSpec
	if err := json.Unmarshal(in.Template.Raw, &template); err != nil {
		return dto.ApplicationDesired{}, err
	}
	var restartedAt *time.Time
	if value, ok := template.Annotations[annotationRestartedAt]; ok {
		at, err := time.Parse(time.RFC3339, value)
		if err != nil {
			return dto.ApplicationDesired{}, fmt.Errorf("pod template annotation %s: %w", annotationRestartedAt, err)
		}
		restartedAt = &at
		stripped := make(map[string]string, len(template.Annotations))
		for k, v := range template.Annotations {
			if k != annotationRestartedAt {
				stripped[k] = v
			}
		}
		template.Annotations = stripped
		if len(stripped) == 0 {
			template.Annotations = nil
		}
	}
	pod, err := podTemplateFromEngine(template)
	if err != nil {
		return dto.ApplicationDesired{}, err
	}
	out := dto.ApplicationDesired{Workload: dto.WorkloadRef{APIVersion: in.Workload.APIVersion, Kind: in.Workload.Kind}, Selector: selectorFromEngine(in.Selector), Replicas: in.Replicas, Template: pod, Schedule: in.Schedule, Suspend: in.Suspend, RestartedAt: restartedAt}
	if in.JobAttributes != nil {
		out.JobAttributes = &dto.JobAttributes{Completions: in.JobAttributes.Completions, Parallelism: in.JobAttributes.Parallelism, BackoffLimit: in.JobAttributes.BackoffLimit, TTLSecondsAfterFinished: in.JobAttributes.TTLSecondsAfterFinished, SuccessfulJobsHistoryLimit: in.JobAttributes.SuccessfulJobsHistoryLimit, FailedJobsHistoryLimit: in.JobAttributes.FailedJobsHistoryLimit}
	}
	if out.ClusterAffinity, err = affinityFromEngine(in.ClusterAffinity); err != nil {
		return dto.ApplicationDesired{}, err
	}
	for _, tol := range in.ClusterTolerations {
		out.ClusterTolerations = append(out.ClusterTolerations, dto.Toleration{Key: tol.Key, Operator: string(tol.Operator), Value: tol.Value, Effect: string(tol.Effect), TolerationSeconds: tol.TolerationSeconds})
	}
	if out.Overrides, err = overridesFromEngine(in.Overrides); err != nil {
		return dto.ApplicationDesired{}, err
	}
	out.Configs = configsFromEngine(in.Configs)
	out.Secrets = secretsFromEngine(in.Secrets)
	if in.Resiliency != nil {
		out.Resiliency = &dto.ResiliencyPolicy{MinAvailable: in.Resiliency.MinAvailable, MaxUnavailable: in.Resiliency.MaxUnavailable}
	}
	if out.RolloutStrategy, err = rolloutFromEngine(in.RolloutStrategy); err != nil {
		return dto.ApplicationDesired{}, err
	}
	rebuilt, err := applicationSpec(out)
	if err != nil {
		return dto.ApplicationDesired{}, err
	}
	equal, err := applicationSpecEqual(rebuilt, in)
	if err != nil {
		return dto.ApplicationDesired{}, err
	}
	if !equal {
		return dto.ApplicationDesired{}, fmt.Errorf("ApplicationSpec contains fields outside the versioned API capability")
	}
	return out, nil
}

func constraintsToEngine(in *dto.WorkspaceConstraints) (*workspacev1alpha1.WorkspaceConstraints, error) {
	if in == nil {
		return nil, nil
	}
	out := &workspacev1alpha1.WorkspaceConstraints{}
	if in.Quota != nil {
		hard, err := resourcesToEngine("resourceConstraints.quota.hard", in.Quota.Hard)
		if err != nil {
			return nil, err
		}
		out.Quota = &corev1.ResourceQuotaSpec{Hard: hard}
	}
	if in.LimitRange != nil {
		out.LimitRange = &corev1.LimitRangeSpec{}
		for i, item := range in.LimitRange.Limits {
			field := fmt.Sprintf("resourceConstraints.limitRange.limits[%d]", i)
			switch item.Type {
			case string(corev1.LimitTypeContainer), string(corev1.LimitTypePod), string(corev1.LimitTypePersistentVolumeClaim):
			default:
				return nil, fmt.Errorf("%s.type %q must be Container, Pod or PersistentVolumeClaim", field, item.Type)
			}
			limit := corev1.LimitRangeItem{Type: corev1.LimitType(item.Type)}
			for _, part := range []struct {
				name string
				in   dto.ResourceList
				out  *corev1.ResourceList
			}{{"max", item.Max, &limit.Max}, {"min", item.Min, &limit.Min}, {"default", item.Default, &limit.Default}, {"defaultRequest", item.DefaultRequest, &limit.DefaultRequest}, {"maxLimitRequestRatio", item.MaxLimitRequestRatio, &limit.MaxLimitRequestRatio}} {
				list, err := resourcesToEngine(field+"."+part.name, part.in)
				if err != nil {
					return nil, err
				}
				*part.out = list
			}
			out.LimitRange.Limits = append(out.LimitRange.Limits, limit)
		}
	}
	return out, nil
}

func constraintsFromEngine(in *workspacev1alpha1.WorkspaceConstraints) *dto.WorkspaceConstraints {
	if in == nil {
		return nil
	}
	out := &dto.WorkspaceConstraints{}
	if in.Quota != nil {
		out.Quota = &dto.WorkspaceQuota{Hard: resourcesFromEngine(in.Quota.Hard)}
	}
	if in.LimitRange != nil {
		out.LimitRange = &dto.WorkspaceLimitRange{}
		for _, item := range in.LimitRange.Limits {
			out.LimitRange.Limits = append(out.LimitRange.Limits, dto.LimitRangeItem{Type: string(item.Type), Max: resourcesFromEngine(item.Max), Min: resourcesFromEngine(item.Min), Default: resourcesFromEngine(item.Default), DefaultRequest: resourcesFromEngine(item.DefaultRequest), MaxLimitRequestRatio: resourcesFromEngine(item.MaxLimitRequestRatio)})
		}
	}
	return out
}

func workspaceSpec(in dto.WorkspaceDesired) (workspacev1alpha1.WorkspaceSpec, error) {
	selector := selectorToEngine(in.ClusterSelector)
	if selector == nil && len(in.ClusterMatchLabels) > 0 {
		selector = &metav1.LabelSelector{MatchLabels: in.ClusterMatchLabels}
	}
	constraints, err := constraintsToEngine(in.ResourceConstraints)
	if err != nil {
		return workspacev1alpha1.WorkspaceSpec{}, err
	}
	return workspacev1alpha1.WorkspaceSpec{Name: in.Namespace, ClusterSelector: selector, ResourceConstraints: constraints}, nil
}

func workspaceDesired(in workspacev1alpha1.WorkspaceSpec) dto.WorkspaceDesired {
	return dto.WorkspaceDesired{Namespace: in.Name, ClusterSelector: selectorFromEngine(in.ClusterSelector), ResourceConstraints: constraintsFromEngine(in.ResourceConstraints)}
}

func conditionsFromEngine(in []metav1.Condition, keep func(metav1.Condition) bool) []dto.Condition {
	var out []dto.Condition
	for _, c := range in {
		if keep != nil && !keep(c) {
			continue
		}
		out = append(out, dto.Condition{Type: c.Type, Status: string(c.Status), Reason: c.Reason, Message: c.Message, LastTransitionTime: c.LastTransitionTime.Time})
	}
	return out
}

func applicationObserved(in appsv1alpha1.ApplicationStatus) dto.ApplicationObserved {
	clusters := make([]dto.ClusterApplicationStatus, len(in.ClustersStatus))
	for i, c := range in.ClustersStatus {
		clusters[i] = dto.ClusterApplicationStatus{ClusterName: c.ClusterName, Phase: string(c.Phase), Replicas: c.Replicas, ReadyReplicas: c.ReadyReplicas, AvailableReplicas: c.AvailableReplicas, Message: c.Message}
		if r := c.Rollout; r != nil {
			progress := &dto.RolloutProgress{Phase: string(r.Phase), CurrentStep: r.CurrentStep, CandidateReplicas: r.CandidateReplicas, StableReplicas: r.StableReplicas, UpdatedReplicas: r.UpdatedReplicas, ReadyReplicas: r.ReadyReplicas, Message: r.Message}
			if !r.LastUpdateTime.IsZero() {
				at := r.LastUpdateTime.Time
				progress.LastUpdateTime = &at
			}
			clusters[i].Rollout = progress
		}
	}
	// Each cluster's own status already says how its workload is deployed;
	// the per-cluster conditions repeat it.
	conditions := conditionsFromEngine(in.Conditions, func(c metav1.Condition) bool { return !strings.HasPrefix(c.Type, "ClusterStatus-") })
	return dto.ApplicationObserved{SchedulingPhase: string(in.SchedulingPhase), HealthPhase: string(in.HealthPhase), GlobalReplicas: in.GlobalReplicas, GlobalReadyReplicas: in.GlobalReadyReplicas, Clusters: clusters, Conditions: conditions}
}

func workspaceObserved(in workspacev1alpha1.WorkspaceStatus) dto.WorkspaceObserved {
	ready := false
	for _, condition := range in.Conditions {
		if condition.Type == "Ready" && condition.Status == metav1.ConditionTrue {
			ready = true
		}
	}
	failed := make([]dto.WorkspaceClusterError, len(in.FailedClusters))
	for i, cluster := range in.FailedClusters {
		failed[i] = dto.WorkspaceClusterError{Name: cluster.Name, Message: cluster.Message, LastTransitionTime: cluster.LastTransitionTime.Time}
	}
	var quota []dto.WorkspaceQuotaUsage
	for _, q := range in.QuotaUsage {
		quota = append(quota, dto.WorkspaceQuotaUsage{Cluster: q.Cluster, Hard: resourcesFromEngine(q.Hard), Used: resourcesFromEngine(q.Used)})
	}
	return dto.WorkspaceObserved{Ready: ready, AppliedClusters: in.AppliedClusters, FailedClusters: failed, Quota: quota, Conditions: conditionsFromEngine(in.Conditions, nil)}
}

// clusterCapacity sums the node counts and resources of a cluster's pools.
func clusterCapacity(status storagev1alpha1.ManagedClusterStatus) (*dto.NodeCount, []dto.ClusterResourceUsage) {
	var nodes *dto.NodeCount
	for _, pool := range status.NodeSummary {
		if nodes == nil {
			nodes = &dto.NodeCount{}
		}
		nodes.Total += pool.TotalNum
		nodes.Ready += pool.ReadyNum
	}
	type sums struct{ allocatable, allocated, allocating resource.Quantity }
	totals := map[corev1.ResourceName]*sums{}
	add := func(list corev1.ResourceList, pick func(*sums) *resource.Quantity) {
		for name, q := range list {
			if totals[name] == nil {
				totals[name] = &sums{}
			}
			pick(totals[name]).Add(q)
		}
	}
	for _, pool := range status.ResourceSummary {
		add(pool.Allocatable, func(s *sums) *resource.Quantity { return &s.allocatable })
		add(pool.Allocated, func(s *sums) *resource.Quantity { return &s.allocated })
		add(pool.Allocating, func(s *sums) *resource.Quantity { return &s.allocating })
	}
	names := make([]string, 0, len(totals))
	for name := range totals {
		names = append(names, string(name))
	}
	sort.Strings(names)
	var resources []dto.ClusterResourceUsage
	for _, name := range names {
		s := totals[corev1.ResourceName(name)]
		usage := dto.ClusterResourceUsage{Name: name, Allocatable: s.allocatable.String(), Allocated: s.allocated.String()}
		if !s.allocating.IsZero() {
			usage.Allocating = s.allocating.String()
		}
		resources = append(resources, usage)
	}
	return nodes, resources
}

func clusterObserved(in storagev1alpha1.ManagedCluster) dto.ClusterObserved {
	var keepalive *time.Time
	if in.Status.LastKeepAliveTime != nil {
		value := in.Status.LastKeepAliveTime.Time
		keepalive = &value
	}
	var labels map[string]string
	if len(in.Labels) > 0 {
		labels = make(map[string]string, len(in.Labels))
		for k, v := range in.Labels {
			labels[k] = v
		}
	}
	mode := in.Spec.ConnectionMode
	if mode == "" {
		mode = storagev1alpha1.ClusterConnectionModeHub
	}
	apiServer := in.Spec.APIServer
	if mode == storagev1alpha1.ClusterConnectionModeEdge && in.Status.APIServerURL != "" {
		apiServer = in.Status.APIServerURL
	}
	nodes, resources := clusterCapacity(in.Status)
	observed := dto.ClusterObserved{ConnectionMode: string(mode), State: string(in.Status.State), APIServer: apiServer, Labels: labels, KubernetesVersion: in.Status.KubernetesVersion, AgentVersion: in.Status.AgentVersion, LastKeepAliveTime: keepalive, Taints: apiTaints(in.Spec.Taints), Nodes: nodes, Resources: resources, Conditions: conditionsFromEngine(in.Status.Conditions, nil)}
	if !in.DeletionTimestamp.IsZero() {
		observed.Deleting = true
		if cond := meta.FindStatusCondition(in.Status.Conditions, constants.ConditionDeletionBlocked); cond != nil && cond.Status == metav1.ConditionTrue {
			observed.DeletionBlocked = cond.Message
		}
	}
	return observed
}
