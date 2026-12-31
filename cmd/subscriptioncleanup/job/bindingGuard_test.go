package job

import (
	"context"
	"testing"
	"time"

	"github.com/kyma-project/subscription-cleanup-job/cmd/subscriptioncleanup/cloudprovider"
	"github.com/kyma-project/subscription-cleanup-job/cmd/subscriptioncleanup/cloudprovider/mocks"
	"github.com/kyma-project/subscription-cleanup-job/cmd/subscriptioncleanup/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/kyma-project/kyma-environment-broker/common/gardener"
)

// funcCleaner is a cloud cleaner whose behavior is defined by the test. It is what runs "for minutes"
// in production, so tests use it to change the cluster while the cleanup is in progress.
type funcCleaner func(guard cloudprovider.Guard) error

func (f funcCleaner) Do(guard cloudprovider.Guard) error { return f(guard) }

type guardFixture struct {
	gardener   *dynamicfake.FakeDynamicClient
	bindings   dynamic.ResourceInterface
	shoots     dynamic.ResourceInterface
	binding    *unstructured.Unstructured
	refField   string
	newCleaner func(cleaner funcCleaner) Cleaner
}

func newBinding(gvk schema.GroupVersionKind, refField, secretName, uid, tenant string) *unstructured.Unstructured {
	b := &unstructured.Unstructured{Object: map[string]interface{}{
		"metadata": map[string]interface{}{
			"name":      "binding1",
			"namespace": namespace,
			"uid":       uid,
			"labels": map[string]interface{}{
				"tenantName":      tenant,
				"hyperscalerType": "azure",
				"dirty":           "true",
			},
		},
		refField: map[string]interface{}{
			"name":      secretName,
			"namespace": namespace,
		},
		"provider": map[string]interface{}{"type": "azure"},
	}}
	b.SetGroupVersionKind(gvk)
	return b
}

func newShootUsing(field, binding string) *unstructured.Unstructured {
	shoot := &unstructured.Unstructured{Object: map[string]interface{}{
		"metadata": map[string]interface{}{"name": "new-shoot", "namespace": namespace},
		"spec":     map[string]interface{}{field: binding},
		"status":   map[string]interface{}{},
	}}
	shoot.SetGroupVersionKind(shootGVK)
	return shoot
}

// newGuardFixture builds a cleaner (SecretBinding or CredentialsBinding flavor) for one dirty binding.
func newGuardFixture(t *testing.T, credentials bool) *guardFixture {
	t.Helper()
	previous := guardInterval
	guardInterval = 0 // verify on every guard call
	t.Cleanup(func() { guardInterval = previous })

	f := &guardFixture{}
	resource, gvk := gardener.SecretBindingResource, secretBindingGVK
	f.refField = "secretRef"
	if credentials {
		resource, gvk, f.refField = gardener.CredentialsBindingResource, credentialBindingGVK, "credentialsRef"
	}

	f.binding = newBinding(gvk, f.refField, "secret1", "uid-original", "tenant1")
	f.gardener = newFakeGardener(f.binding)
	f.bindings = f.gardener.Resource(resource).Namespace(namespace)
	f.shoots = f.gardener.Resource(gardener.ShootResource).Namespace(namespace)

	secret := &v1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "secret1", Namespace: namespace},
		Data:       map[string][]byte{"clientID": []byte("c"), "clientSecret": []byte("s"), "subscriptionID": []byte("1"), "tenantID": []byte("t")},
	}
	f.newCleaner = func(cleaner funcCleaner) Cleaner {
		factory := &mocks.ProviderFactory{}
		factory.On("New", model.Azure, mock.Anything).Return(cleaner, nil)
		if credentials {
			return NewCredentialBindingCleaner(context.Background(), fake.NewClientset(secret), f.bindings, f.shoots, model.GlobalMarket, factory)
		}
		return NewSecretBindingCleaner(context.Background(), fake.NewClientset(secret), f.bindings, f.shoots, model.GlobalMarket, factory)
	}
	return f
}

func (f *guardFixture) labels(t *testing.T) map[string]string {
	t.Helper()
	b, err := f.bindings.Get(context.Background(), "binding1", metav1.GetOptions{})
	require.NoError(t, err)
	return b.GetLabels()
}

// replaceBinding deletes the binding and creates another one with the same name, as if the account
// pool recreated it for somebody else while the job was busy.
func (f *guardFixture) replaceBinding(t *testing.T) {
	t.Helper()
	require.NoError(t, f.bindings.Delete(context.Background(), "binding1", metav1.DeleteOptions{}))
	replacement := newBinding(f.binding.GroupVersionKind(), f.refField, "secret1", "uid-replacement", "tenant2")
	_, err := f.bindings.Create(context.Background(), replacement, metav1.CreateOptions{})
	require.NoError(t, err)
}

func TestBindingGuardDuringCleanup(t *testing.T) {
	for _, flavor := range []struct {
		name        string
		credentials bool
		shootField  string
	}{
		{"secret binding", false, "secretBindingName"},
		{"credentials binding", true, "credentialsBindingName"},
	} {
		t.Run(flavor.name, func(t *testing.T) {
			t.Run("stops cleaning and keeps the binding dirty when a shoot starts using it", func(t *testing.T) {
				//given
				f := newGuardFixture(t, flavor.credentials)
				var guardErr error
				destroyed := false
				cleaner := f.newCleaner(func(guard cloudprovider.Guard) error {
					require.NoError(t, guard.Check()) // first resource: still free
					_, err := f.shoots.Create(context.Background(), newShootUsing(flavor.shootField, "binding1"), metav1.CreateOptions{})
					require.NoError(t, err)

					guardErr = guard.Check() // next resource: the shoot exists now
					if guardErr != nil {
						return guardErr
					}
					destroyed = true
					return nil
				})

				//when
				err := cleaner.Do()

				//then
				require.NoError(t, err)
				assert.ErrorIs(t, guardErr, errBindingInUse)
				assert.False(t, destroyed, "nothing may be destroyed after the shoot appeared")
				assert.Equal(t, "true", f.labels(t)["dirty"], "binding must stay dirty, it was not cleaned")
				assert.Equal(t, "tenant1", f.labels(t)["tenantName"])
			})

			t.Run("stops cleaning when the binding was replaced", func(t *testing.T) {
				//given
				f := newGuardFixture(t, flavor.credentials)
				var guardErr error
				cleaner := f.newCleaner(func(guard cloudprovider.Guard) error {
					f.replaceBinding(t)
					guardErr = guard.Check()
					return guardErr
				})

				//when
				err := cleaner.Do()

				//then
				require.NoError(t, err)
				assert.ErrorIs(t, guardErr, errBindingChanged)
				assert.Equal(t, "tenant2", f.labels(t)["tenantName"], "replacement must be left alone")
				assert.Equal(t, "true", f.labels(t)["dirty"])
			})

			t.Run("does not return a replacement binding to the pool", func(t *testing.T) {
				//given a cleaner which finishes without noticing the replacement
				f := newGuardFixture(t, flavor.credentials)
				cleaner := f.newCleaner(func(guard cloudprovider.Guard) error {
					f.replaceBinding(t)
					return nil
				})

				//when
				err := cleaner.Do()

				//then
				require.NoError(t, err)
				assert.Equal(t, "true", f.labels(t)["dirty"], "the uncleaned replacement must not be released")
				assert.Equal(t, "tenant2", f.labels(t)["tenantName"])
			})

			t.Run("returns the binding to the pool when nothing changed", func(t *testing.T) {
				//given
				f := newGuardFixture(t, flavor.credentials)
				cleaner := f.newCleaner(func(guard cloudprovider.Guard) error {
					require.NoError(t, guard.Check())
					return nil
				})

				//when
				err := cleaner.Do()

				//then
				require.NoError(t, err)
				assert.NotContains(t, f.labels(t), "dirty")
				assert.NotContains(t, f.labels(t), "tenantName")
				assert.Equal(t, "azure", f.labels(t)["hyperscalerType"], "other labels are kept")
			})
		})
	}
}

func TestReturnToPoolPatchIsBoundToTheCleanedObject(t *testing.T) {
	//given a guard created for the original binding, and a replacement which looks identical
	f := newGuardFixture(t, false)
	guard, err := newBindingGuard(context.Background(), f.bindings, f.shoots, *f.binding, f.refField)
	require.NoError(t, err)
	require.NoError(t, f.bindings.Delete(context.Background(), "binding1", metav1.DeleteOptions{}))
	lookalike := newBinding(f.binding.GroupVersionKind(), f.refField, "secret1", "uid-lookalike", "tenant1")
	_, err = f.bindings.Create(context.Background(), lookalike, metav1.CreateOptions{})
	require.NoError(t, err)

	//when the patch is applied directly, as if the replacement appeared right after the last check
	patch, err := guard.returnToPoolPatch(map[string]string{"tenantName": "tenant1", "hyperscalerType": "azure", "dirty": "true"})
	require.NoError(t, err)
	_, err = f.bindings.Patch(context.Background(), "binding1", types.JSONPatchType, patch, metav1.PatchOptions{})

	//then the API server refuses it, even though dirty and tenantName are the same
	require.Error(t, err)
	assert.Equal(t, "true", f.labels(t)["dirty"])
	assert.Equal(t, "tenant1", f.labels(t)["tenantName"])
}

func TestBindingGuardVerify(t *testing.T) {
	mutations := map[string]func(b *unstructured.Unstructured){
		"dirty label removed": func(b *unstructured.Unstructured) { b.SetLabels(map[string]string{"tenantName": "tenant1"}) },
		"tenant changed": func(b *unstructured.Unstructured) {
			b.SetLabels(map[string]string{"tenantName": "other", "dirty": "true"})
		},
		"reference redirected": func(b *unstructured.Unstructured) {
			_ = unstructured.SetNestedField(b.Object, "other-secret", "secretRef", "name")
		},
	}
	for name, mutate := range mutations {
		t.Run(name, func(t *testing.T) {
			//given
			f := newGuardFixture(t, false)
			guard, err := newBindingGuard(context.Background(), f.bindings, f.shoots, *f.binding, f.refField)
			require.NoError(t, err)
			require.NoError(t, guard.Verify())

			current, err := f.bindings.Get(context.Background(), "binding1", metav1.GetOptions{})
			require.NoError(t, err)
			mutate(current)
			_, err = f.bindings.Update(context.Background(), current, metav1.UpdateOptions{})
			require.NoError(t, err)

			//when
			err = guard.Verify()

			//then
			assert.ErrorIs(t, err, errBindingChanged)
		})
	}

	t.Run("binding deleted", func(t *testing.T) {
		f := newGuardFixture(t, false)
		guard, err := newBindingGuard(context.Background(), f.bindings, f.shoots, *f.binding, f.refField)
		require.NoError(t, err)
		require.NoError(t, f.bindings.Delete(context.Background(), "binding1", metav1.DeleteOptions{}))

		assert.Error(t, guard.Verify())
	})

	t.Run("binding without UID is refused", func(t *testing.T) {
		f := newGuardFixture(t, false)
		noUID := f.binding.DeepCopy()
		noUID.SetUID("")

		_, err := newBindingGuard(context.Background(), f.bindings, f.shoots, *noUID, f.refField)

		assert.Error(t, err)
	})
}

func TestBindingGuardThrottlesVerification(t *testing.T) {
	//given
	f := newGuardFixture(t, false)
	guard, err := newBindingGuard(context.Background(), f.bindings, f.shoots, *f.binding, f.refField)
	require.NoError(t, err)
	guard.interval = 5 * time.Second
	now := time.Now()
	guard.now = func() time.Time { return now }
	shootLists := func() int {
		n := 0
		for _, a := range f.gardener.Actions() {
			if a.Matches("list", "shoots") {
				n++
			}
		}
		return n
	}

	//when
	for i := 0; i < 3; i++ {
		require.NoError(t, guard.Check())
	}

	//then one verification covers the calls within the interval
	assert.Equal(t, 1, shootLists())

	//when the interval has passed
	now = now.Add(6 * time.Second)
	require.NoError(t, guard.Check())

	//then it verifies again
	assert.Equal(t, 2, shootLists())
}

// racingBindings runs a hook right before the pool-return patch reaches the API server, i.e. after the
// guard's final verification, to act out a concurrent change.
type racingBindings struct {
	dynamic.ResourceInterface
	beforePatch func()
}

func (r racingBindings) Patch(ctx context.Context, name string, pt types.PatchType, data []byte, opts metav1.PatchOptions, subresources ...string) (*unstructured.Unstructured, error) {
	r.beforePatch()
	return r.ResourceInterface.Patch(ctx, name, pt, data, opts, subresources...)
}

// setLabels replaces the labels of the fixture's binding and returns the updated object.
func (f *guardFixture) setLabels(t *testing.T, labels map[string]string) *unstructured.Unstructured {
	t.Helper()
	current, err := f.bindings.Get(context.Background(), "binding1", metav1.GetOptions{})
	require.NoError(t, err)
	current.SetLabels(labels)
	updated, err := f.bindings.Update(context.Background(), current, metav1.UpdateOptions{})
	require.NoError(t, err)
	return updated
}

func TestReturnToPoolWithoutTenantLabel(t *testing.T) {
	t.Run("removes an empty tenantName label as well", func(t *testing.T) {
		//given a dirty binding whose tenantName label exists but is empty
		f := newGuardFixture(t, false)
		binding := f.setLabels(t, map[string]string{"dirty": "true", "tenantName": "", "hyperscalerType": "azure"})
		guard, err := newBindingGuard(context.Background(), f.bindings, f.shoots, *binding, f.refField)
		require.NoError(t, err)

		//when
		require.NoError(t, guard.ReturnToPool())

		//then KEB claims only bindings without a tenantName label, so the empty label must go
		assert.Equal(t, map[string]string{"hyperscalerType": "azure"}, f.labels(t))
	})

	t.Run("is rejected when a tenant is assigned after the final verification", func(t *testing.T) {
		//given a dirty binding without any tenantName label
		f := newGuardFixture(t, false)
		binding := f.setLabels(t, map[string]string{"dirty": "true", "hyperscalerType": "azure"})
		guard, err := newBindingGuard(context.Background(), f.bindings, f.shoots, *binding, f.refField)
		require.NoError(t, err)
		guard.bindingsClient = racingBindings{ResourceInterface: f.bindings, beforePatch: func() {
			f.setLabels(t, map[string]string{"dirty": "true", "hyperscalerType": "azure", "tenantName": "tenant9"})
		}}

		//when
		err = guard.ReturnToPool()

		//then the binding now belongs to somebody else and must not be released
		require.Error(t, err)
		assert.Equal(t, "true", f.labels(t)["dirty"])
		assert.Equal(t, "tenant9", f.labels(t)["tenantName"])
	})

	t.Run("is rejected when the tenant changes after the final verification", func(t *testing.T) {
		//given
		f := newGuardFixture(t, false)
		guard, err := newBindingGuard(context.Background(), f.bindings, f.shoots, *f.binding, f.refField)
		require.NoError(t, err)
		guard.bindingsClient = racingBindings{ResourceInterface: f.bindings, beforePatch: func() {
			f.setLabels(t, map[string]string{"dirty": "true", "hyperscalerType": "azure", "tenantName": "tenant9"})
		}}

		//when
		err = guard.ReturnToPool()

		//then
		require.Error(t, err)
		assert.Equal(t, "tenant9", f.labels(t)["tenantName"])
	})
}
