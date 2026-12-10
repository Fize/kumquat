/*
Copyright 2025.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

// Package overrides resolves the per-cluster view of an Application: which
// overrides select a cluster, and what they do to containers and configs.
package overrides

import (
	"fmt"

	appsv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
)

// Matching returns the overrides selecting a cluster, in declaration order.
func Matching(app *appsv1alpha1.Application, clusterLabels map[string]string) ([]appsv1alpha1.PolicyOverride, error) {
	var out []appsv1alpha1.PolicyOverride
	for _, override := range app.Spec.Overrides {
		matches, err := matchesCluster(override.ClusterSelector, clusterLabels)
		if err != nil {
			return nil, err
		}
		if matches {
			out = append(out, override)
		}
	}
	return out, nil
}

func matchesCluster(selector *metav1.LabelSelector, clusterLabels map[string]string) (bool, error) {
	if selector == nil {
		return true, nil
	}
	s, err := metav1.LabelSelectorAsSelector(selector)
	if err != nil {
		return false, err
	}
	return s.Matches(labels.Set(clusterLabels)), nil
}

// ApplyContainers applies the container overrides of every matching override
// to the pod spec. A later override wins over an earlier one.
func ApplyContainers(spec *corev1.PodSpec, matching []appsv1alpha1.PolicyOverride) error {
	for _, override := range matching {
		for _, co := range override.Containers {
			container := findContainer(spec, co.Name)
			if container == nil {
				return fmt.Errorf("override targets unknown container %q", co.Name)
			}
			applyContainer(container, co)
		}
	}
	return nil
}

func findContainer(spec *corev1.PodSpec, name string) *corev1.Container {
	for i := range spec.Containers {
		if spec.Containers[i].Name == name {
			return &spec.Containers[i]
		}
	}
	return nil
}

func applyContainer(c *corev1.Container, o appsv1alpha1.ContainerOverride) {
	if o.Image != "" {
		c.Image = o.Image
	}
	if len(o.Command) > 0 {
		c.Command = append([]string(nil), o.Command...)
	}
	if len(o.Args) > 0 {
		c.Args = append([]string(nil), o.Args...)
	}
	if len(o.Env) > 0 {
		c.Env = MergeEnv(c.Env, o.Env)
	}
	if o.Resources != nil {
		c.Resources = *o.Resources.DeepCopy()
	}
}

// MergeEnv replaces variables of the same name in place and appends new ones.
func MergeEnv(current, overrides []corev1.EnvVar) []corev1.EnvVar {
	out := append([]corev1.EnvVar(nil), current...)
	for _, o := range overrides {
		replaced := false
		for i := range out {
			if out[i].Name == o.Name {
				out[i] = *o.DeepCopy()
				replaced = true
				break
			}
		}
		if !replaced {
			out = append(out, *o.DeepCopy())
		}
	}
	return out
}

// Configs returns the application's configs with the data of every matching
// config override merged in key by key.
func Configs(app *appsv1alpha1.Application, matching []appsv1alpha1.PolicyOverride) ([]appsv1alpha1.ApplicationConfig, error) {
	out := make([]appsv1alpha1.ApplicationConfig, len(app.Spec.Configs))
	index := make(map[string]int, len(app.Spec.Configs))
	for i, c := range app.Spec.Configs {
		out[i] = *c.DeepCopy()
		index[c.Name] = i
	}
	for _, override := range matching {
		for _, co := range override.Configs {
			i, ok := index[co.Name]
			if !ok {
				return nil, fmt.Errorf("override targets unknown config %q", co.Name)
			}
			if len(co.Data) > 0 && out[i].Data == nil {
				out[i].Data = map[string]string{}
			}
			for k, v := range co.Data {
				out[i].Data[k] = v
			}
			if len(co.BinaryData) > 0 && out[i].BinaryData == nil {
				out[i].BinaryData = map[string][]byte{}
			}
			for k, v := range co.BinaryData {
				out[i].BinaryData[k] = append([]byte(nil), v...)
			}
		}
	}
	return out, nil
}
