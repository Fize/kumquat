package adapter

import (
	contract "github.com/fize/kumquat/engine/internal/manager/rollout"

	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	apps "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const routingClaimKey = "rollouts.kumquat.io/routing-claim"

// RoutingClaimStore only reads/writes the controller's Hub status subresource.
// Target namespaces, ConfigMaps and caller-supplied status are never authority.
type RoutingClaimStore struct {
	Client client.Client
	Reader client.Reader
}

func planHash(u *unstructured.Unstructured) string {
	raw, _ := json.Marshal(u.Object["spec"])
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
func validDigest(value string) bool {
	raw, err := hex.DecodeString(value)
	return err == nil && len(raw) == 32 && value == hex.EncodeToString(raw)
}
func validateRoutingClaim(app *apps.Application, c apps.RoutingClaim) error {
	if _, err := schema.ParseGroupVersion(c.APIVersion); err != nil {
		return fmt.Errorf("invalid routing claim GVK")
	}
	if c.Kind == "Service" && c.APIVersion != "v1" || c.Kind == "Ingress" && c.APIVersion != "networking.k8s.io/v1" {
		return fmt.Errorf("invalid routing claim GVK")
	}
	if c.ApplicationUID != string(app.UID) || c.ApplicationUID == "" || c.Namespace != app.Namespace || c.Cluster == "" || c.APIVersion == "" || !contract.RoutingKindAllowed(c.Kind) || c.Name == "" || c.UID == "" || !validDigest(c.Token) || !validDigest(c.Plan) {
		return fmt.Errorf("invalid authoritative routing claim identity/token")
	}
	if c.State != "Prepared" && c.State != "Active" && c.State != "Releasing" {
		return fmt.Errorf("invalid authoritative routing claim state")
	}
	return nil
}
func (s *RoutingClaimStore) load(ctx context.Context, app *apps.Application) (*apps.Application, error) {
	if s == nil || s.Client == nil {
		return nil, fmt.Errorf("hub routing claim store is not initialized")
	}
	reader := s.Reader
	if reader == nil {
		reader = s.Client
	}
	hub := &apps.Application{}
	if err := reader.Get(ctx, client.ObjectKeyFromObject(app), hub); err != nil {
		return nil, err
	}
	if hub.UID == "" || hub.UID != app.UID {
		return nil, fmt.Errorf("hub Application UID changed")
	}
	seen := map[string]bool{}
	for _, claim := range hub.Status.RoutingClaims {
		if err := validateRoutingClaim(hub, claim); err != nil {
			return nil, err
		}
		key := claim.Cluster + "/" + claim.APIVersion + "/" + claim.Kind + "/" + claim.Namespace + "/" + claim.Name + "/" + claim.UID
		if seen[key] {
			return nil, fmt.Errorf("duplicate authoritative routing claim")
		}
		seen[key] = true
	}
	return hub, nil
}
func (s *RoutingClaimStore) update(ctx context.Context, app *apps.Application, change func(*apps.Application) error) error {
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		hub, err := s.load(ctx, app)
		if err != nil {
			return err
		}
		if err := change(hub); err != nil {
			return err
		}
		if err := s.Client.Status().Update(ctx, hub); err != nil {
			return err
		}
		app.Status.RoutingClaims = append([]apps.RoutingClaim(nil), hub.Status.RoutingClaims...)
		return nil
	})
}
func (s *RoutingClaimStore) records(ctx context.Context, app *apps.Application, cluster string) ([]apps.RoutingClaim, error) {
	if cluster == "" {
		return nil, fmt.Errorf("routing claims require target cluster ID")
	}
	hub, err := s.load(ctx, app)
	if err != nil {
		return nil, err
	}
	var out []apps.RoutingClaim
	for _, c := range hub.Status.RoutingClaims {
		if c.Cluster == cluster {
			out = append(out, c)
		}
	}
	return out, nil
}
func (s *RoutingClaimStore) Has(ctx context.Context, app *apps.Application, cluster string) (bool, error) {
	records, err := s.records(ctx, app, cluster)
	return len(records) > 0, err
}
func sameClaimObject(c apps.RoutingClaim, u *unstructured.Unstructured, cluster string) bool {
	return c.Cluster == cluster && c.Namespace == u.GetNamespace() && c.APIVersion == u.GetAPIVersion() && c.Kind == u.GetKind() && c.Name == u.GetName() && c.UID == string(u.GetUID())
}
func sameClaim(a, b apps.RoutingClaim) bool {
	return a.Cluster == b.Cluster && a.Namespace == b.Namespace && a.APIVersion == b.APIVersion && a.Kind == b.Kind && a.Name == b.Name && a.UID == b.UID && a.Token == b.Token && a.Plan == b.Plan
}
func (s *RoutingClaimStore) prepare(ctx context.Context, app *apps.Application, t contract.Target, objects []*unstructured.Unstructured, plan string) ([]apps.RoutingClaim, error) {
	if t.Cluster == "" {
		return nil, fmt.Errorf("routing claims require target cluster ID")
	}
	var prepared []apps.RoutingClaim
	err := s.update(ctx, app, func(hub *apps.Application) error {
		if hub.Generation != app.Generation {
			return apierrors.NewConflict(schema.GroupResource{Group: "apps.kumquat.io", Resource: "applications"}, app.Name, fmt.Errorf("application plan changed"))
		}
		prepared = nil
		for _, obj := range objects {
			if obj.GetUID() == "" || obj.GetNamespace() != app.Namespace || !contract.RoutingKindAllowed(obj.GetKind()) {
				return fmt.Errorf("routing claim requires exact UID and supported routing GVK")
			}
			var claim apps.RoutingClaim
			found := -1
			for i, c := range hub.Status.RoutingClaims {
				if sameClaimObject(c, obj, t.Cluster) {
					claim = c
					found = i
					break
				}
			}
			if found < 0 {
				token := make([]byte, 32)
				if _, err := rand.Read(token); err != nil {
					return err
				}
				claim = apps.RoutingClaim{ApplicationUID: string(hub.UID), Cluster: t.Cluster, Namespace: obj.GetNamespace(), APIVersion: obj.GetAPIVersion(), Kind: obj.GetKind(), Name: obj.GetName(), UID: string(obj.GetUID()), Token: hex.EncodeToString(token), State: "Prepared"}
				if obj.GetKind() == "Service" {
					selector, found, err := unstructured.NestedStringMap(obj.Object, "spec", "selector")
					if err != nil {
						return err
					}
					if found {
						claim.OriginalServiceSelector = selector
					}
				}
			}
			claim.Plan = plan
			if claim.State == "Releasing" {
				claim.State = "Prepared"
			}
			if found < 0 {
				hub.Status.RoutingClaims = append(hub.Status.RoutingClaims, claim)
			} else {
				hub.Status.RoutingClaims[found] = claim
			}
			prepared = append(prepared, claim)
		}
		return nil
	})
	return prepared, err
}

type stampedRoutingClaim struct {
	Claim         apps.RoutingClaim
	WasOwned      bool
	PreviousToken string
}

func clearRoutingClaim(ctx context.Context, cli client.Client, app *apps.Application, c apps.RoutingClaim, rollback *stampedRoutingClaim) error {
	if err := validateRoutingClaim(app, c); err != nil {
		return err
	}
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		u := &unstructured.Unstructured{}
		u.SetAPIVersion(c.APIVersion)
		u.SetKind(c.Kind)
		err := cli.Get(ctx, client.ObjectKey{Namespace: c.Namespace, Name: c.Name}, u)
		if apierrors.IsNotFound(err) || meta.IsNoMatchError(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if u.GetAPIVersion() != c.APIVersion || u.GetKind() != c.Kind || u.GetNamespace() != c.Namespace || u.GetName() != c.Name {
			return fmt.Errorf("routing claim object scope changed")
		}
		if string(u.GetUID()) != c.UID {
			return nil
		}
		if !contract.Owns(u, app) {
			if u.GetLabels()[contract.OwnerLabel] == string(app.UID) || u.GetAnnotations()[contract.ApplicationAnnotation] == app.Namespace+"/"+app.Name {
				return fmt.Errorf("routing claim identity changed")
			}
			return nil
		}
		if u.GetAnnotations()[routingClaimKey] != c.Token {
			if rollback != nil {
				return nil
			}
			return fmt.Errorf("routing claim token missing or changed")
		}
		labels, annotations := u.GetLabels(), u.GetAnnotations()
		if rollback != nil && rollback.WasOwned {
			if rollback.PreviousToken == "" {
				delete(annotations, routingClaimKey)
			} else {
				annotations[routingClaimKey] = rollback.PreviousToken
			}
		} else {
			delete(labels, contract.OwnerLabel)
			delete(annotations, contract.ApplicationAnnotation)
			delete(annotations, routingClaimKey)
			if c.Kind == "Service" && c.OriginalServiceSelector != nil {
				if err := unstructured.SetNestedStringMap(u.Object, c.OriginalServiceSelector, "spec", "selector"); err != nil {
					return err
				}
			}
		}
		u.SetLabels(labels)
		u.SetAnnotations(annotations)
		return cli.Update(ctx, u, &client.UpdateOptions{Raw: &metav1.UpdateOptions{FieldValidation: "Strict"}})
	})
}
func rollbackRoutingClaims(ctx context.Context, t contract.Target, app *apps.Application, claims []stampedRoutingClaim) error {
	var errs []error
	for _, c := range claims {
		if err := clearRoutingClaim(ctx, t.Client, app, c.Claim, &c); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
func (s *RoutingClaimStore) remove(ctx context.Context, app *apps.Application, claim apps.RoutingClaim) error {
	return s.update(ctx, app, func(hub *apps.Application) error {
		kept := hub.Status.RoutingClaims[:0]
		for _, c := range hub.Status.RoutingClaims {
			if !sameClaim(c, claim) {
				kept = append(kept, c)
			}
		}
		hub.Status.RoutingClaims = kept
		return nil
	})
}
func (s *RoutingClaimStore) setState(ctx context.Context, app *apps.Application, claim apps.RoutingClaim, state string) error {
	return s.update(ctx, app, func(hub *apps.Application) error {
		for i, c := range hub.Status.RoutingClaims {
			if sameClaim(c, claim) {
				hub.Status.RoutingClaims[i].State = state
				return nil
			}
		}
		return fmt.Errorf("authoritative routing claim changed")
	})
}
func (s *RoutingClaimStore) cleanup(ctx context.Context, app *apps.Application, t contract.Target) error {
	records, err := s.records(ctx, app, t.Cluster)
	if err != nil {
		return err
	}
	var errs []error
	for _, c := range records {
		if err := s.setState(ctx, app, c, "Releasing"); err != nil {
			errs = append(errs, err)
			continue
		}
		if err := clearRoutingClaim(ctx, t.Client, app, c, nil); err != nil {
			errs = append(errs, err)
			continue
		}
		if err := s.remove(ctx, app, c); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
func (s *RoutingClaimStore) stamp(ctx context.Context, app *apps.Application, t contract.Target, objects []*unstructured.Unstructured, plan string) ([]stampedRoutingClaim, error) {
	records, err := s.prepare(ctx, app, t, objects, plan)
	if err != nil {
		return nil, err
	}
	var stamped []stampedRoutingClaim
	for _, claim := range records {
		added := false
		err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
			live, err := contract.RoutingObject(ctx, t.Client, app, claim.APIVersion, claim.Kind, claim.Name)
			if err != nil {
				return err
			}
			if string(live.GetUID()) != claim.UID {
				return fmt.Errorf("routing object replaced before stamping")
			}
			if contract.Owns(live, app) && live.GetAnnotations()[routingClaimKey] == claim.Token {
				return nil
			}
			prior := stampedRoutingClaim{Claim: claim, WasOwned: contract.Owns(live, app), PreviousToken: live.GetAnnotations()[routingClaimKey]}
			stampRouting(live, app)
			annotations := live.GetAnnotations()
			annotations[routingClaimKey] = claim.Token
			live.SetAnnotations(annotations)
			if !added {
				stamped = append(stamped, prior)
				added = true
			}
			return t.Client.Update(ctx, live, &client.UpdateOptions{Raw: &metav1.UpdateOptions{FieldValidation: "Strict"}})
		})
		if err != nil {
			return stamped, errors.Join(err, rollbackRoutingClaims(ctx, t, app, stamped))
		}
		if err := s.setState(ctx, app, claim, "Active"); err != nil {
			return stamped, errors.Join(err, rollbackRoutingClaims(ctx, t, app, stamped))
		}
	}
	return stamped, nil
}
func (s *RoutingClaimStore) converge(ctx context.Context, app *apps.Application, t contract.Target, rollout *unstructured.Unstructured, active []*unstructured.Unstructured) error {
	records, err := s.records(ctx, app, t.Cluster)
	if err != nil {
		return err
	}
	observed, found, _ := unstructured.NestedInt64(rollout.Object, "status", "observedGeneration")
	if !found || observed < rollout.GetGeneration() {
		return nil
	}
	digest := planHash(rollout)
	var errs []error
	for _, c := range records {
		used := false
		for _, obj := range active {
			if sameClaimObject(c, obj, t.Cluster) {
				used = true
				break
			}
		}
		if used {
			continue
		}
		hub, err := s.load(ctx, app)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if hub.Generation != app.Generation {
			errs = append(errs, fmt.Errorf("application plan changed during routing retirement"))
			continue
		}
		// Confirm the observed plan is still authoritative immediately before release.
		fresh := NewRolloutBuilder().BuildEmptyRollout(app)
		if err := t.Client.Get(ctx, client.ObjectKeyFromObject(fresh), fresh); err != nil {
			errs = append(errs, err)
			continue
		}
		seen, ok, _ := unstructured.NestedInt64(fresh.Object, "status", "observedGeneration")
		if fresh.GetUID() != rollout.GetUID() || fresh.GetGeneration() != rollout.GetGeneration() || planHash(fresh) != digest || !ok || seen < fresh.GetGeneration() {
			errs = append(errs, fmt.Errorf("routing plan changed during retirement"))
			continue
		}
		if err := s.setState(ctx, app, c, "Releasing"); err != nil {
			errs = append(errs, err)
			continue
		}
		if err := clearRoutingClaim(ctx, t.Client, app, c, nil); err != nil {
			errs = append(errs, err)
			continue
		}
		if err := s.remove(ctx, app, c); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
