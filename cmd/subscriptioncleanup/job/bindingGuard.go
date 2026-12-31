package job

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"time"

	"github.com/kyma-project/kyma-environment-broker/common/gardener"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
)

const (
	dirtyLabel      = "dirty"
	tenantNameLabel = "tenantName"
)

// guardInterval limits how often a running cleaner re-verifies the binding; verifying costs a Get
// of the binding and a List of Shoots, so it is not done for every single cloud API call.
// It is a variable only to let tests re-verify on every call.
var guardInterval = 5 * time.Second

var (
	// errBindingInUse means that a Shoot references the binding, so its cloud account must not be cleaned.
	errBindingInUse = errors.New("binding is used by a shoot")
	// errBindingChanged means that the binding is not the object the cleanup was started for.
	errBindingChanged = errors.New("binding changed during cleanup")
)

// bindingGuard protects one SecretBinding or CredentialsBinding against changes that happen while the
// job is cleaning the cloud account behind it.
//
// The cleanup is not atomic: the binding is selected, checked, the account is cleaned for minutes and
// only then the binding is returned to the pool. In between, a Shoot may start using the binding or
// the binding may be deleted and re-created under the same name for another tenant. The guard
//   - remembers the identity of the binding the cleanup was started for (UID, tenant and reference),
//   - re-verifies it, together with the Shoots, before every destructive step (see cloudprovider.Guard),
//   - returns the binding to the pool with a patch which is only applied to that very object.
type bindingGuard struct {
	ctx            context.Context
	bindingsClient dynamic.ResourceInterface
	shootClient    dynamic.ResourceInterface
	refField       string

	name   string
	uid    types.UID
	tenant string
	ref    map[string]string

	interval  time.Duration
	now       func() time.Time
	lastCheck time.Time
}

// newBindingGuard snapshots the binding returned by the dirty=true listing. refField is "secretRef"
// for SecretBindings and "credentialsRef" for CredentialsBindings.
func newBindingGuard(ctx context.Context, bindingsClient, shootClient dynamic.ResourceInterface, binding unstructured.Unstructured, refField string) (*bindingGuard, error) {
	if binding.GetUID() == "" {
		// Fail closed: without the UID a replacement of the binding cannot be detected.
		return nil, fmt.Errorf("binding '%s' has no UID", binding.GetName())
	}
	ref, _, err := unstructured.NestedStringMap(binding.Object, refField)
	if err != nil {
		return nil, fmt.Errorf("reading %s of binding '%s': %w", refField, binding.GetName(), err)
	}

	return &bindingGuard{
		ctx:            ctx,
		bindingsClient: bindingsClient,
		shootClient:    shootClient,
		refField:       refField,
		name:           binding.GetName(),
		uid:            binding.GetUID(),
		tenant:         binding.GetLabels()[tenantNameLabel],
		ref:            ref,
		interval:       guardInterval,
		now:            time.Now,
	}, nil
}

// Verify checks that the cleanup may still proceed: the binding must be the same dirty object as at
// the start and no Shoot may use it. It always talks to the API server.
func (g *bindingGuard) Verify() error {
	_, err := g.verify()
	return err
}

// verify is Verify, additionally returning the binding it has verified.
func (g *bindingGuard) verify() (*unstructured.Unstructured, error) {
	current, err := g.bindingsClient.Get(g.ctx, g.name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("getting binding '%s': %w", g.name, err)
	}
	if current.GetUID() != g.uid {
		return nil, fmt.Errorf("%w: '%s' was replaced (uid %s, expected %s)", errBindingChanged, g.name, current.GetUID(), g.uid)
	}
	labels := current.GetLabels()
	if labels[dirtyLabel] != "true" {
		return nil, fmt.Errorf("%w: '%s' is not dirty any more", errBindingChanged, g.name)
	}
	if labels[tenantNameLabel] != g.tenant {
		return nil, fmt.Errorf("%w: '%s' tenant changed from '%s' to '%s'", errBindingChanged, g.name, g.tenant, labels[tenantNameLabel])
	}
	ref, _, err := unstructured.NestedStringMap(current.Object, g.refField)
	if err != nil {
		return nil, fmt.Errorf("reading %s of binding '%s': %w", g.refField, g.name, err)
	}
	if !maps.Equal(ref, g.ref) {
		return nil, fmt.Errorf("%w: %s of '%s' changed", errBindingChanged, g.refField, g.name)
	}

	if err := g.ensureNotUsedByShoot(); err != nil {
		return nil, err
	}

	return current, nil
}

// Check is the cloudprovider.Guard handed to the cloud cleaners. It verifies at most once per interval.
func (g *bindingGuard) Check() error {
	if !g.lastCheck.IsZero() && g.now().Sub(g.lastCheck) < g.interval {
		return nil
	}
	if err := g.Verify(); err != nil {
		return err
	}
	g.lastCheck = g.now()
	return nil
}

func (g *bindingGuard) ensureNotUsedByShoot() error {
	list, err := g.shootClient.List(g.ctx, metav1.ListOptions{})
	if err != nil {
		return fmt.Errorf("failed to list shoots: %w", err)
	}

	for _, sh := range list.Items {
		shoot := gardener.Shoot{
			Unstructured: sh,
		}
		// Adding additional safety check similar to the one done in https://github.com/kyma-project/kyma-environment-broker/pull/2753
		// We can get rid of logic related to secret bindings after we fully switch to credential bindings
		if shoot.GetSpecCredentialsBindingName() == g.name ||
			shoot.GetSpecSecretBindingName() == g.name {
			return fmt.Errorf("%w: shoot '%s' uses binding '%s'", errBindingInUse, shoot.GetName(), g.name)
		}
	}

	return nil
}

// ReturnToPool makes the binding available for a new tenant by removing the dirty and tenantName
// labels. It verifies the binding one last time and then applies a JSON patch whose test operations
// make the API server reject the change unless the object still is the one that was just verified:
// same UID and exactly the same labels. Testing the whole label set (and not only dirty and
// tenantName) also covers a binding without a tenantName label, where a missing label cannot be
// tested directly, and a tenantName that is present but empty.
//
// A name-only Get+Update could not do that: after the binding is re-created under the same name, Get
// returns the replacement together with its fresh resourceVersion, so the Update would succeed and
// release a binding that was never cleaned.
func (g *bindingGuard) ReturnToPool() error {
	verified, err := g.verify()
	if err != nil {
		return fmt.Errorf("binding '%s' not returned to the pool: %w", g.name, err)
	}

	patch, err := g.returnToPoolPatch(verified.GetLabels())
	if err != nil {
		return err
	}
	if _, err := g.bindingsClient.Patch(g.ctx, g.name, types.JSONPatchType, patch, metav1.PatchOptions{}); err != nil {
		return fmt.Errorf("failed to return binding '%s' to the hyperscaler account pool: %w", g.name, err)
	}

	return nil
}

// returnToPoolPatch builds the patch for a binding that currently has the given labels.
func (g *bindingGuard) returnToPoolPatch(labels map[string]string) ([]byte, error) {
	type op struct {
		Op    string `json:"op"`
		Path  string `json:"path"`
		Value any    `json:"value,omitempty"`
	}

	ops := []op{
		{Op: "test", Path: "/metadata/uid", Value: string(g.uid)},
		{Op: "test", Path: "/metadata/labels", Value: labels},
		{Op: "remove", Path: "/metadata/labels/" + dirtyLabel},
	}
	if _, present := labels[tenantNameLabel]; present {
		ops = append(ops, op{Op: "remove", Path: "/metadata/labels/" + tenantNameLabel})
	}

	return json.Marshal(ops)
}
