package kumquat

import (
	contract "github.com/fize/kumquat/engine/internal/manager/rollout"

	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"time"

	apps "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	identities "github.com/fize/kumquat/engine/pkg/util/labels"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	klabels "k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const nativeStateKey = "rollouts.kumquat.io/progress"
const nativeRevisionLabel = "rollouts.kumquat.io/revision"

type nativeProgress struct {
	Type            apps.RolloutType        `json:"type,omitempty"`
	SwitchedAt      *time.Time              `json:"switchedAt,omitempty"`
	Revision        string                  `json:"revision"`
	Step            int32                   `json:"step"`
	Phase           apps.RolloutStatusPhase `json:"phase"`
	PauseStarted    *time.Time              `json:"pauseStarted,omitempty"`
	PromotedAt      *time.Time              `json:"promotedAt,omitempty"`
	ActiveService   string                  `json:"activeService,omitempty"`
	PreviewService  string                  `json:"previewService,omitempty"`
	ActiveSelector  map[string]string       `json:"activeSelector,omitempty"`
	PreviewSelector map[string]string       `json:"previewSelector,omitempty"`
}
type KumquatAdapter struct {
	Now    func() time.Time
	DryRun func(context.Context, client.Client, *appsv1.Deployment) error
}

func (a *KumquatAdapter) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}
func revision(d *appsv1.Deployment) string {
	raw, _ := json.Marshal(d.Spec.Template)
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:])[:12]
}
func nativeName(app *apps.Application, suffix string) string {
	base := app.Name
	if len(base) > 40 {
		base = base[:40]
	}
	h := sha256.Sum256([]byte(app.Name))
	return base + "-" + hex.EncodeToString(h[:])[:8] + suffix
}
func ownedDeployment(app *apps.Application, d *appsv1.Deployment) {
	d.OwnerReferences = nil
	identities.CopyBusinessIdentity(d, app)
	if d.Labels == nil {
		d.Labels = map[string]string{}
	}
	d.Labels[contract.OwnerLabel] = string(app.UID)
	if d.Annotations == nil {
		d.Annotations = map[string]string{}
	}
	d.Annotations[contract.ApplicationAnnotation] = app.Namespace + "/" + app.Name
}
func copyDeployment(app *apps.Application, d *appsv1.Deployment, name, rev string, n int32) *appsv1.Deployment {
	out := d.DeepCopy()
	out.ObjectMeta = metav1.ObjectMeta{Name: name, Namespace: app.Namespace}
	out.Status = appsv1.DeploymentStatus{}
	ownedDeployment(app, out)
	out.Spec.Replicas = &n
	out.Spec.Selector = out.Spec.Selector.DeepCopy()
	if out.Spec.Selector.MatchLabels == nil {
		out.Spec.Selector.MatchLabels = map[string]string{}
	}
	out.Spec.Selector.MatchLabels[nativeRevisionLabel] = rev
	if out.Spec.Template.Labels == nil {
		out.Spec.Template.Labels = map[string]string{}
	}
	out.Spec.Template.Labels[nativeRevisionLabel] = rev
	return out
}
func getProgress(d *appsv1.Deployment) (nativeProgress, error) {
	var p nativeProgress
	if raw := d.Annotations[nativeStateKey]; raw != "" {
		if e := json.Unmarshal([]byte(raw), &p); e != nil {
			return p, fmt.Errorf("invalid native rollout progress: %w", e)
		}
	}
	if p.Step < 0 {
		return p, fmt.Errorf("invalid negative native step")
	}
	if p.Revision != "" {
		switch p.Phase {
		case apps.RolloutPhaseInitial, apps.RolloutPhaseProgressing, apps.RolloutPhasePaused, apps.RolloutPhaseSucceeded, apps.RolloutPhaseFailed:
		default:
			return p, fmt.Errorf("invalid persisted native phase")
		}
	}
	return p, nil
}
func persistNative(ctx context.Context, c client.Client, d *appsv1.Deployment, p nativeProgress) error {
	raw, e := json.Marshal(p)
	if e != nil {
		return e
	}
	if d.Annotations == nil {
		d.Annotations = map[string]string{}
	}
	d.Annotations[nativeStateKey] = string(raw)
	return c.Update(ctx, d, &client.UpdateOptions{Raw: &metav1.UpdateOptions{FieldValidation: "Strict"}})
}
func nativeReady(d *appsv1.Deployment, n int32) bool {
	return d.Status.ObservedGeneration >= d.Generation && d.Status.UpdatedReplicas >= n && d.Status.AvailableReplicas >= n
}
func nativeFailed(d *appsv1.Deployment) error {
	for _, c := range d.Status.Conditions {
		if c.Type == appsv1.DeploymentProgressing && c.Status == corev1.ConditionFalse && c.Reason == "ProgressDeadlineExceeded" {
			return fmt.Errorf("deployment %s readiness failed: %s", d.Name, c.Message)
		}
	}
	return nil
}
func (a *KumquatAdapter) Preflight(ctx context.Context, app *apps.Application, t contract.Target) error {
	if e := app.Spec.RolloutStrategy.Validate(app.Spec.Workload); e != nil {
		return e
	}
	if err := nativeRoutingResources(ctx, app, t); err != nil {
		return err
	}
	if t.Desired == nil || t.Desired.Spec.Selector == nil || len(t.Desired.Spec.Selector.MatchLabels) == 0 {
		return fmt.Errorf("native Deployment requires a nonempty matchLabels selector")
	}
	if t.Desired.Spec.Replicas == nil || *t.Desired.Spec.Replicas < 1 {
		return fmt.Errorf("native rollout requires positive replicas")
	}
	if t.Desired.Spec.Selector.MatchLabels[nativeRevisionLabel] != "" || t.Desired.Spec.Template.Labels[nativeRevisionLabel] != "" {
		return fmt.Errorf("native revision label is adapter-owned")
	}
	providerResource := &unstructured.Unstructured{}
	providerResource.SetAPIVersion("rollouts.kruise.io/v1beta1")
	providerResource.SetKind("Rollout")
	providerResource.SetName(app.Name)
	providerResource.SetNamespace(app.Namespace)
	if err := t.Client.Get(ctx, client.ObjectKeyFromObject(providerResource), providerResource); err == nil {
		return fmt.Errorf("remove the existing Kruise Rollout before using Kumquat")
	} else if !apierrors.IsNotFound(err) && !meta.IsNoMatchError(err) {
		return err
	}
	if err := contract.ValidateTargetCanary(app.Spec.RolloutStrategy, *t.Desired.Spec.Replicas); err != nil {
		return err
	}
	selector, err := metav1.LabelSelectorAsSelector(t.Desired.Spec.Selector)
	if err != nil || !selector.Matches(klabels.Set(t.Desired.Spec.Template.Labels)) {
		return fmt.Errorf("deployment selector does not match template")
	}
	for k, v := range t.Desired.Spec.Selector.MatchLabels {
		if t.Desired.Spec.Template.Labels[k] != v {
			return fmt.Errorf("deployment selector does not match template")
		}
	}
	live := &appsv1.Deployment{}
	e := t.Client.Get(ctx, client.ObjectKeyFromObject(t.Desired), live)
	if e != nil && !apierrors.IsNotFound(e) {
		return e
	}
	if e == nil {
		if live.Annotations[contract.ApplicationAnnotation] != "" && !contract.Owns(live, app) {
			return fmt.Errorf("canonical Deployment belongs to another rollout")
		}
		if !reflect.DeepEqual(live.Spec.Selector, t.Desired.Spec.Selector) {
			return fmt.Errorf("native rollout cannot change immutable selector")
		}
		progress, err := getProgress(live)
		if err != nil {
			return err
		}
		if progress.Type != "" && progress.Type != app.Spec.RolloutStrategy.Type && progress.Phase != apps.RolloutPhaseSucceeded && progress.Phase != apps.RolloutPhaseInitial {
			return fmt.Errorf("finish the active native rollout before changing its type")
		}
	}
	if b := app.Spec.RolloutStrategy.BlueGreen; b != nil {
		for _, name := range []string{b.ActiveService, b.PreviewService} {
			if name == "" {
				continue
			}
			svc := &corev1.Service{}
			if e := t.Client.Get(ctx, client.ObjectKey{Namespace: app.Namespace, Name: name}, svc); e != nil {
				return fmt.Errorf("BlueGreen service %s: %w", name, e)
			}
			for key, value := range svc.Spec.Selector {
				if key != nativeRevisionLabel && t.Desired.Spec.Template.Labels[key] != value {
					return fmt.Errorf("BlueGreen service %s selects a different workload", name)
				}
			}
			if svc.Annotations[contract.ApplicationAnnotation] != "" && !contract.Owns(svc, app) {
				return fmt.Errorf("BlueGreen service %s belongs to another rollout", name)
			}
			if svc.Spec.Type == corev1.ServiceTypeExternalName || len(svc.Spec.Selector) == 0 {
				return fmt.Errorf("BlueGreen service %s must select pods", name)
			}
			if a.DryRun == nil {
				probe := svc.DeepCopy()
				probe.Spec.Selector[nativeRevisionLabel] = revision(t.Desired)
				if err := t.Client.Update(ctx, probe, client.DryRunAll, &client.UpdateOptions{Raw: &metav1.UpdateOptions{FieldValidation: "Strict"}}); err != nil {
					return err
				}
			}
		}
	}
	desired := t.Desired.DeepCopy()
	ownedDeployment(app, desired)
	if a.DryRun != nil {
		return a.DryRun(ctx, t.Client, desired)
	}
	if apierrors.IsNotFound(e) {
		if e = t.Client.Create(ctx, desired, client.DryRunAll, &client.CreateOptions{Raw: &metav1.CreateOptions{FieldValidation: "Strict"}}); e != nil {
			return e
		}
	} else {
		desired.ResourceVersion = live.ResourceVersion
		desired.Finalizers = live.Finalizers
		desired.Status = live.Status
		if e = t.Client.Update(ctx, desired, client.DryRunAll, &client.UpdateOptions{Raw: &metav1.UpdateOptions{FieldValidation: "Strict"}}); e != nil {
			return e
		}
	}
	candidate := copyDeployment(app, t.Desired, nativeName(app, "-candidate"), revision(t.Desired), 0)
	existing := &appsv1.Deployment{}
	e = t.Client.Get(ctx, client.ObjectKeyFromObject(candidate), existing)
	if apierrors.IsNotFound(e) {
		return t.Client.Create(ctx, candidate, client.DryRunAll, &client.CreateOptions{Raw: &metav1.CreateOptions{FieldValidation: "Strict"}})
	}
	if e != nil {
		return e
	}
	if !contract.Owns(existing, app) {
		return fmt.Errorf("foreign native candidate Deployment")
	}
	candidate.ResourceVersion = existing.ResourceVersion
	candidate.Status = existing.Status
	candidate.Finalizers = existing.Finalizers
	return t.Client.Update(ctx, candidate, client.DryRunAll, &client.UpdateOptions{Raw: &metav1.UpdateOptions{FieldValidation: "Strict"}})
}
func nativeScale(ctx context.Context, c client.Client, d *appsv1.Deployment, n int32) error {
	if d.Spec.Replicas != nil && *d.Spec.Replicas == n {
		return nil
	}
	d.Spec.Replicas = &n
	return c.Update(ctx, d, &client.UpdateOptions{Raw: &metav1.UpdateOptions{FieldValidation: "Strict"}})
}
func nativeService(ctx context.Context, c client.Client, app *apps.Application, name, rev string) error {
	if name == "" {
		return nil
	}
	s := &corev1.Service{}
	if e := c.Get(ctx, client.ObjectKey{Name: name, Namespace: app.Namespace}, s); e != nil {
		return e
	}
	if !contract.AuthorizedRouting(s, app) {
		return fmt.Errorf("foreign service rollout ownership")
	}
	if s.Spec.Selector == nil {
		return fmt.Errorf("service %s has no selector", name)
	}
	if s.Spec.Selector[nativeRevisionLabel] == rev && contract.Owns(s, app) {
		return nil
	}
	s.Spec.Selector[nativeRevisionLabel] = rev
	if s.Labels == nil {
		s.Labels = map[string]string{}
	}
	identities.CopyBusinessIdentity(s, app)
	s.Labels[contract.OwnerLabel] = string(app.UID)
	if s.Annotations == nil {
		s.Annotations = map[string]string{}
	}
	s.Annotations[contract.ApplicationAnnotation] = app.Namespace + "/" + app.Name
	return c.Update(ctx, s, &client.UpdateOptions{Raw: &metav1.UpdateOptions{FieldValidation: "Strict"}})
}
func ensureNativeDeployment(ctx context.Context, c client.Client, app *apps.Application, desired *appsv1.Deployment) (*appsv1.Deployment, error) {
	live := &appsv1.Deployment{}
	e := c.Get(ctx, client.ObjectKeyFromObject(desired), live)
	if apierrors.IsNotFound(e) {
		e = c.Create(ctx, desired, &client.CreateOptions{Raw: &metav1.CreateOptions{FieldValidation: "Strict"}})
		return desired, e
	}
	if e != nil {
		return nil, e
	}
	if !contract.Owns(live, app) {
		return nil, fmt.Errorf("refusing foreign Deployment %s", live.Name)
	}
	if !nativeTemplateMatches(live.Spec.Template, desired.Spec.Template) {
		return nil, fmt.Errorf("existing candidate revision does not match desired plan")
	}
	return live, nil
}
func (a *KumquatAdapter) Reconcile(ctx context.Context, app *apps.Application, t contract.Target) error {
	return retry.OnError(retry.DefaultRetry, func(err error) bool { return apierrors.IsConflict(err) || apierrors.IsAlreadyExists(err) }, func() error { return a.reconcile(ctx, app, t) })
}
func (a *KumquatAdapter) reconcile(ctx context.Context, app *apps.Application, t contract.Target) error {
	if err := nativeRoutingResources(ctx, app, t); err != nil {
		return err
	}
	s := app.Spec.RolloutStrategy
	desired := t.Desired
	rev := revision(desired)
	live := &appsv1.Deployment{}
	e := t.Client.Get(ctx, client.ObjectKeyFromObject(desired), live)
	if apierrors.IsNotFound(e) {
		initial := desired.DeepCopy()
		ownedDeployment(app, initial)
		if initial.Spec.Template.Labels == nil {
			initial.Spec.Template.Labels = map[string]string{}
		}
		initial.Spec.Template.Labels[nativeRevisionLabel] = rev
		raw, _ := json.Marshal(nativeProgress{Type: s.Type, Revision: rev, Phase: apps.RolloutPhaseInitial})
		initial.Annotations[nativeStateKey] = string(raw)
		return t.Client.Create(ctx, initial, &client.CreateOptions{Raw: &metav1.CreateOptions{FieldValidation: "Strict"}})
	}
	if e != nil {
		return e
	}
	if e = nativeFailed(live); e != nil {
		return e
	}
	p, e := getProgress(live)
	if e != nil {
		return e
	}
	n := int32(1)
	if desired.Spec.Replicas != nil {
		n = *desired.Spec.Replicas
	}
	if n < 1 {
		return fmt.Errorf("native rollout requires positive desired replicas")
	}
	if p.Revision == rev && (p.Phase == apps.RolloutPhaseSucceeded || p.Phase == apps.RolloutPhaseInitial) {
		if p.Phase == apps.RolloutPhaseInitial && nativeReady(live, n) {
			p.Phase = apps.RolloutPhaseSucceeded
			return persistNative(ctx, t.Client, live, p)
		}
		return nativeScale(ctx, t.Client, live, n)
	}
	if p.Revision != "" && p.Revision != rev && p.Phase != apps.RolloutPhaseSucceeded && p.Phase != apps.RolloutPhaseInitial {
		return fmt.Errorf("finish current native rollout before changing the candidate revision")
	}
	if p.Revision != rev {
		p = nativeProgress{Type: s.Type, Revision: rev, Phase: apps.RolloutPhaseProgressing}
		ownedDeployment(app, live)
		if b := s.BlueGreen; b != nil {
			active := &corev1.Service{}
			if e = t.Client.Get(ctx, client.ObjectKey{Namespace: app.Namespace, Name: b.ActiveService}, active); e != nil {
				return e
			}
			p.ActiveSelector = active.Spec.Selector
			p.ActiveService = b.ActiveService
			p.PreviewService = b.PreviewService
			if b.PreviewService != "" {
				preview := &corev1.Service{}
				if e = t.Client.Get(ctx, client.ObjectKey{Namespace: app.Namespace, Name: b.PreviewService}, preview); e != nil {
					return e
				}
				p.PreviewSelector = preview.Spec.Selector
			}
		}
		return persistNative(ctx, t.Client, live, p)
	}
	if s.Control != nil && s.Control.Paused {
		p.Phase = apps.RolloutPhasePaused
		return persistNative(ctx, t.Client, live, p)
	}
	if p.PromotedAt != nil {
		if !nativeReady(live, n) {
			return nil
		}
		if e = deleteNativeDeployment(ctx, t.Client, app, nativeName(app, "-candidate")); e != nil {
			return e
		}
		p.Phase = apps.RolloutPhaseSucceeded
		return persistNative(ctx, t.Client, live, p)
	}
	if s.Type == apps.RolloutTypeBlueGreen && p.SwitchedAt == nil {
		stableRev := live.Spec.Template.Labels[nativeRevisionLabel]
		if stableRev == "" {
			stableRev = revision(live)
			if live.Spec.Template.Labels == nil {
				live.Spec.Template.Labels = map[string]string{}
			}
			live.Spec.Template.Labels[nativeRevisionLabel] = stableRev
			return t.Client.Update(ctx, live)
		}
		stableCount := int32(1)
		if live.Spec.Replicas != nil {
			stableCount = *live.Spec.Replicas
		}
		if !nativeReady(live, stableCount) {
			return nil
		}
		if err := nativeService(ctx, t.Client, app, s.BlueGreen.ActiveService, stableRev); err != nil {
			return err
		}
		service := &corev1.Service{}
		if err := t.Client.Get(ctx, client.ObjectKey{Name: s.BlueGreen.ActiveService, Namespace: app.Namespace}, service); err != nil {
			return err
		}
		if !contract.Owns(service, app) || service.Spec.Selector[nativeRevisionLabel] != stableRev {
			return fmt.Errorf("waiting for stable active Service isolation")
		}
	}
	candidate, e := ensureNativeDeployment(ctx, t.Client, app, copyDeployment(app, desired, nativeName(app, "-candidate"), rev, 0))
	if e != nil {
		return e
	}
	if e = nativeFailed(candidate); e != nil {
		return e
	}

	target := n
	if s.Type == apps.RolloutTypeCanary {
		if p.Step < 0 || int(p.Step) >= len(s.Canary.Steps) {
			return fmt.Errorf("invalid persisted native step")
		}
		r := s.Canary.Steps[p.Step].Replicas
		target = r.IntVal
		if r.Type == intstr.String {
			pct, _ := apps.ReplicaValue(r)
			target = int32((int64(n)*int64(pct) + 99) / 100)
		}
		if target > n {
			return fmt.Errorf("canary replicas %d exceed target %d", target, n)
		}
	}
	// Candidate becomes ready before shrinking the stable Deployment.
	if e = nativeScale(ctx, t.Client, candidate, target); e != nil {
		return e
	}
	if !nativeReady(candidate, target) {
		p.Phase = apps.RolloutPhaseProgressing
		return persistNative(ctx, t.Client, live, p)
	}
	if s.Type == apps.RolloutTypeCanary {
		if e = nativeScale(ctx, t.Client, live, n-target); e != nil {
			return e
		}
	} else {
		stableRev := live.Spec.Template.Labels[nativeRevisionLabel]
		if stableRev == "" {
			stableRev = revision(live)
			if live.Spec.Template.Labels == nil {
				live.Spec.Template.Labels = map[string]string{}
			}
			live.Spec.Template.Labels[nativeRevisionLabel] = stableRev
			if e = t.Client.Update(ctx, live); e != nil {
				return e
			}
			return nil
		}
		if p.SwitchedAt == nil {
			if e = nativeService(ctx, t.Client, app, s.BlueGreen.ActiveService, stableRev); e != nil {
				return e
			}
		}
		if e = nativeService(ctx, t.Client, app, s.BlueGreen.PreviewService, rev); e != nil {
			return e
		}
	}
	var pause *apps.RolloutPause
	if s.Type == apps.RolloutTypeCanary {
		pause = s.Canary.Steps[p.Step].Pause
	} else if s.BlueGreen.PromotionPolicy == apps.PromotionManual {
		yes := true
		pause = &apps.RolloutPause{Manual: &yes}
	}
	if pause != nil && p.SwitchedAt == nil {
		approved := s.Control != nil && s.Control.ApprovedStep != nil && *s.Control.ApprovedStep >= p.Step+1
		if pause.Manual != nil && !approved {
			p.Phase = apps.RolloutPhasePaused
			return persistNative(ctx, t.Client, live, p)
		}
		if pause.DurationSeconds != nil && *pause.DurationSeconds > 0 {
			if p.PauseStarted == nil {
				now := a.now()
				p.PauseStarted = &now
				p.Phase = apps.RolloutPhasePaused
				return persistNative(ctx, t.Client, live, p)
			}
			if a.now().Before(p.PauseStarted.Add(time.Duration(*pause.DurationSeconds) * time.Second)) {
				return nil
			}
		}
	}
	if s.Type == apps.RolloutTypeCanary && int(p.Step)+1 < len(s.Canary.Steps) {
		p.Step++
		p.PauseStarted = nil
		p.Phase = apps.RolloutPhaseProgressing
		return persistNative(ctx, t.Client, live, p)
	}
	if s.Type == apps.RolloutTypeBlueGreen {
		if p.SwitchedAt == nil {
			if e = nativeService(ctx, t.Client, app, s.BlueGreen.ActiveService, rev); e != nil {
				return e
			}
			now := a.now()
			p.SwitchedAt = &now
			p.Phase = apps.RolloutPhaseProgressing
			return persistNative(ctx, t.Client, live, p)
		}
		delay := int32(0)
		if s.BlueGreen.ScaleDownDelaySeconds != nil {
			delay = *s.BlueGreen.ScaleDownDelaySeconds
		}
		if a.now().Before(p.SwitchedAt.Add(time.Duration(delay) * time.Second)) {
			return nil
		}
	}
	// Keep the ready candidate serving while the canonical Deployment rolls forward.
	live.Spec.Template = *desired.Spec.Template.DeepCopy()
	if live.Spec.Template.Labels == nil {
		live.Spec.Template.Labels = map[string]string{}
	}
	live.Spec.Template.Labels[nativeRevisionLabel] = rev
	live.Spec.Replicas = &n
	now := a.now()
	p.PromotedAt = &now
	p.Phase = apps.RolloutPhaseProgressing
	return persistNative(ctx, t.Client, live, p)
}
func deleteNativeDeployment(ctx context.Context, c client.Client, app *apps.Application, name string) error {
	d := &appsv1.Deployment{}
	e := c.Get(ctx, client.ObjectKey{Name: name, Namespace: app.Namespace}, d)
	if apierrors.IsNotFound(e) {
		return nil
	}
	if e != nil {
		return e
	}
	if !contract.Owns(d, app) {
		return fmt.Errorf("foreign Deployment %s", name)
	}
	uid := d.UID
	rv := d.ResourceVersion
	e = c.Delete(ctx, d, &client.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid, ResourceVersion: &rv}})
	if e != nil && !apierrors.IsNotFound(e) {
		return e
	}
	e = c.Get(ctx, client.ObjectKeyFromObject(d), d)
	if apierrors.IsNotFound(e) {
		return nil
	}
	if e != nil {
		return e
	}
	return fmt.Errorf("deployment %s cleanup pending", name)
}
func (a *KumquatAdapter) Observe(ctx context.Context, app *apps.Application, t contract.Target) (*apps.RolloutStatus, error) {
	live := &appsv1.Deployment{}
	if e := t.Client.Get(ctx, client.ObjectKey{Name: app.Name, Namespace: app.Namespace}, live); e != nil {
		return nil, e
	}
	p, e := getProgress(live)
	if e != nil {
		return nil, e
	}
	status := &apps.RolloutStatus{Phase: p.Phase, CurrentStep: p.Step, StableReplicas: live.Status.Replicas, UpdatedReplicas: live.Status.UpdatedReplicas, ReadyReplicas: live.Status.ReadyReplicas, LastUpdateTime: metav1.NewTime(a.now())}
	if e = nativeFailed(live); e != nil {
		status.Phase = apps.RolloutPhaseFailed
		status.Message = e.Error()
		return status, e
	}
	candidate := &appsv1.Deployment{}
	e = t.Client.Get(ctx, client.ObjectKey{Name: nativeName(app, "-candidate"), Namespace: app.Namespace}, candidate)
	if e == nil {
		if !contract.Owns(candidate, app) {
			return nil, fmt.Errorf("foreign candidate Deployment")
		}
		status.CandidateReplicas = candidate.Status.Replicas
		status.ReadyReplicas += candidate.Status.ReadyReplicas
		if e = nativeFailed(candidate); e != nil {
			status.Phase = apps.RolloutPhaseFailed
			status.Message = e.Error()
			return status, e
		}
	} else if !apierrors.IsNotFound(e) {
		return nil, e
	}
	return status, nil
}
func (a *KumquatAdapter) Delete(ctx context.Context, app *apps.Application, t contract.Target) error {
	var errs []error
	// Restore only selectors which this adapter owns, retaining all unrelated service fields.
	live := &appsv1.Deployment{}
	e := t.Client.Get(ctx, client.ObjectKey{Name: app.Name, Namespace: app.Namespace}, live)
	if e == nil {
		if contract.Owns(live, app) {
			p, err := getProgress(live)
			if err != nil {
				errs = append(errs, fmt.Errorf("%w: %w", contract.ErrRecoveryRequired, err))
			} else {
				for name, selector := range map[string]map[string]string{p.ActiveService: p.ActiveSelector, p.PreviewService: p.PreviewSelector} {
					if name == "" || selector == nil {
						continue
					}
					svc := &corev1.Service{}
					err = t.Client.Get(ctx, client.ObjectKey{Name: name, Namespace: app.Namespace}, svc)
					if apierrors.IsNotFound(err) {
						continue
					}
					if err != nil {
						errs = append(errs, fmt.Errorf("%w: %w", contract.ErrRecoveryRequired, err))
						continue
					}
					if contract.Owns(svc, app) {
						svc.Spec.Selector = selector
						delete(svc.Labels, contract.OwnerLabel)
						delete(svc.Annotations, contract.ApplicationAnnotation)
						if err = t.Client.Update(ctx, svc); err != nil {
							errs = append(errs, fmt.Errorf("%w: %w", contract.ErrRecoveryRequired, err))
						}
					}
				}
			}
		}
	} else if !apierrors.IsNotFound(e) {
		errs = append(errs, fmt.Errorf("%w: %w", contract.ErrRecoveryRequired, e))
	}
	// Keep the candidate and canonical recovery record until all owned Services are restored.
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	for _, name := range []string{nativeName(app, "-candidate")} {
		if e := deleteNativeDeployment(ctx, t.Client, app, name); e != nil {
			errs = append(errs, e)
		}
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	if live.Name != "" && contract.Owns(live, app) {
		delete(live.Annotations, nativeStateKey)
		delete(live.Annotations, contract.ApplicationAnnotation)
		delete(live.Labels, contract.OwnerLabel)
		if err := t.Client.Update(ctx, live); err != nil {
			return fmt.Errorf("%w: clear native tracking: %w", contract.ErrRecoveryRequired, err)
		}
	}
	return nil
}

// Compare configured fields, allowing Kubernetes to default omitted Pod fields.
func nativeTemplateMatches(live, desired corev1.PodTemplateSpec) bool {
	var a, b interface{}
	x, _ := json.Marshal(live)
	y, _ := json.Marshal(desired)
	_ = json.Unmarshal(x, &a)
	_ = json.Unmarshal(y, &b)
	return configuredSubset(a, b)
}
func configuredSubset(live, desired interface{}) bool {
	switch d := desired.(type) {
	case map[string]interface{}:
		l, ok := live.(map[string]interface{})
		if !ok {
			return false
		}
		for key, value := range d {
			if !configuredSubset(l[key], value) {
				return false
			}
		}
		return true
	case []interface{}:
		l, ok := live.([]interface{})
		if !ok || len(l) != len(d) {
			return false
		}
		for i := range d {
			if !configuredSubset(l[i], d[i]) {
				return false
			}
		}
		return true
	default:
		return reflect.DeepEqual(live, desired)
	}
}

func nativeRoutingResources(ctx context.Context, app *apps.Application, t contract.Target) error {
	if app.Spec.RolloutStrategy == nil || app.Spec.RolloutStrategy.BlueGreen == nil {
		return nil
	}
	for _, name := range []string{app.Spec.RolloutStrategy.BlueGreen.ActiveService, app.Spec.RolloutStrategy.BlueGreen.PreviewService} {
		if name == "" {
			continue
		}
		if _, err := contract.RoutingObject(ctx, t.Client, app, "v1", "Service", name); err != nil {
			return err
		}
	}
	return nil
}

func (a *KumquatAdapter) OwnedState(ctx context.Context, app *apps.Application, t contract.Target) (bool, error) {
	for _, name := range []string{app.Name, nativeName(app, "-candidate")} {
		d := &appsv1.Deployment{}
		err := t.Client.Get(ctx, client.ObjectKey{Name: name, Namespace: app.Namespace}, d)
		if err != nil && !apierrors.IsNotFound(err) && !meta.IsNoMatchError(err) {
			return false, err
		}
		if err == nil && contract.Owns(d, app) && (name != app.Name || d.Annotations[nativeStateKey] != "") {
			return true, nil
		}
	}
	return false, nil
}

func (a *KumquatAdapter) RequiresDesiredDeployment() bool { return true }
func (a *KumquatAdapter) OwnsCanonicalWorkload() bool     { return true }
