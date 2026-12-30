package job

import (
	"context"
	"testing"

	"github.com/kyma-project/kyma-environment-broker/common/gardener"
	"github.com/kyma-project/subscription-cleanup-job/cmd/subscriptioncleanup/cloudprovider"
	"github.com/kyma-project/subscription-cleanup-job/cmd/subscriptioncleanup/cloudprovider/mocks"
	"github.com/kyma-project/subscription-cleanup-job/cmd/subscriptioncleanup/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"
	machineryv1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"
)

var (
	namespace        = "test_gardener"
	shootGVK         = schema.GroupVersionKind{Group: "core.gardener.cloud", Version: "v1beta1", Kind: "Shoot"}
	secretBindingGVK = schema.GroupVersionKind{Group: "core.gardener.cloud", Version: "v1beta1", Kind: "SecretBinding"}
)

func TestCleanerJob(t *testing.T) {
	t.Run("should return secret binding to the secrets pool", func(t *testing.T) {
		//given
		secret := &v1.Secret{
			ObjectMeta: machineryv1.ObjectMeta{
				Name: "secret1", Namespace: namespace,
			},
			Data: map[string][]byte{
				"credentials":    []byte("secret1"),
				"clientID":       []byte("tenant1"),
				"clientSecret":   []byte("secret"),
				"subscriptionID": []byte("12344"),
				"tenantID":       []byte("tenant1"),
			},
		}
		secretBinding := &unstructured.Unstructured{
			Object: map[string]interface{}{
				"metadata": map[string]interface{}{
					"name":      "secretBinding1",
					"namespace": namespace,
					"labels": map[string]interface{}{
						"tenantName":      "tenant1",
						"hyperscalerType": "azure",
						"dirty":           "true",
					},
				},
				"secretRef": map[string]interface{}{
					"name":      "secret1",
					"namespace": namespace,
				},
			},
		}
		secretBinding.SetGroupVersionKind(secretBindingGVK)

		mockClient := fake.NewSimpleClientset(secret)

		gardenerFake := newFakeGardener(secretBinding)
		mockSecretBindings := gardenerFake.Resource(gardener.SecretBindingResource).Namespace(namespace)
		mockShoots := gardenerFake.Resource(gardener.ShootResource).Namespace(namespace)

		resCleaner := &azureMockResourceCleaner{}
		providerFactory := &mocks.ProviderFactory{}
		providerFactory.On("New", model.Azure, mock.Anything).Return(resCleaner, nil)

		cleaner := NewSecretBindingCleaner(context.Background(), mockClient, mockSecretBindings, mockShoots, model.ChineseMarket, providerFactory)

		//when
		err := cleaner.Do()

		//then
		require.NoError(t, err)
		cleanedSecretBinding, err := mockSecretBindings.Get(context.Background(), secretBinding.GetName(), machineryv1.GetOptions{})
		require.NoError(t, err)

		assert.Equal(t, "", cleanedSecretBinding.GetLabels()["dirty"])
		assert.Equal(t, "", cleanedSecretBinding.GetLabels()["tenantName"])
	})

	t.Run("should not return secret binding to the secrets pool when secret is still in use", func(t *testing.T) {
		//given
		secret := &v1.Secret{
			ObjectMeta: machineryv1.ObjectMeta{
				Name: "secret1", Namespace: namespace,
			},
			Data: map[string][]byte{
				"credentials":    []byte("secret1"),
				"clientID":       []byte("tenant1"),
				"clientSecret":   []byte("secret"),
				"subscriptionID": []byte("12344"),
				"tenantID":       []byte("tenant1"),
			},
		}
		secretBinding := &unstructured.Unstructured{
			Object: map[string]interface{}{
				"metadata": map[string]interface{}{
					"name":      "secretBinding1",
					"namespace": namespace,
					"labels": map[string]interface{}{
						"tenantName":      "tenant1",
						"hyperscalerType": "azure",
						"dirty":           "true",
					},
				},
				"secretRef": map[string]interface{}{
					"name":      "secret1",
					"namespace": namespace,
				},
			},
		}
		secretBinding.SetGroupVersionKind(secretBindingGVK)

		shoot := &unstructured.Unstructured{
			Object: map[string]interface{}{
				"metadata": map[string]interface{}{
					"name":      "some-name",
					"namespace": namespace,
				},
				"spec": map[string]interface{}{
					"secretBindingName": secretBinding.GetName(),
				},
				"status": map[string]interface{}{},
			},
		}
		shoot.SetGroupVersionKind(shootGVK)

		mockClient := fake.NewSimpleClientset(secret)

		gardenerFake := newFakeGardener(secretBinding, shoot)
		mockSecretBindings := gardenerFake.Resource(gardener.SecretBindingResource).Namespace(namespace)
		mockShoots := gardenerFake.Resource(gardener.ShootResource).Namespace(namespace)

		resCleaner := &azureMockResourceCleaner{}
		providerFactory := &mocks.ProviderFactory{}
		providerFactory.On("New", model.Azure, mock.Anything).Return(resCleaner, nil)

		cleaner := NewSecretBindingCleaner(context.Background(), mockClient, mockSecretBindings, mockShoots, model.ChineseMarket, providerFactory)

		//when
		err := cleaner.Do()

		//then
		require.NoError(t, err)
		cleanedSecretBinding, err := mockSecretBindings.Get(context.Background(), secretBinding.GetName(), machineryv1.GetOptions{})
		require.NoError(t, err)

		assert.Equal(t, "true", cleanedSecretBinding.GetLabels()["dirty"])
		assert.Equal(t, "tenant1", cleanedSecretBinding.GetLabels()["tenantName"])
	})

	t.Run("should not return secret binding to the secrets pool when credential binding is still in use", func(t *testing.T) {
		//given
		secret := &v1.Secret{
			ObjectMeta: machineryv1.ObjectMeta{
				Name: "credential-secret1", Namespace: namespace,
			},
			Data: map[string][]byte{
				"credentials":    []byte("secret1"),
				"clientID":       []byte("tenant1"),
				"clientSecret":   []byte("secret"),
				"subscriptionID": []byte("12344"),
				"tenantID":       []byte("tenant1"),
			},
		}
		credentialBinding := &unstructured.Unstructured{
			Object: map[string]interface{}{
				"metadata": map[string]interface{}{
					"name":      "credentialBinding1",
					"namespace": namespace,
					"labels": map[string]interface{}{
						"tenantName":      "tenant1",
						"hyperscalerType": "azure",
						"dirty":           "true",
					},
				},
				"credentialsRef": map[string]interface{}{
					"name":      "credential-secret1",
					"namespace": namespace,
				},
			},
		}
		credentialBinding.SetGroupVersionKind(credentialBindingGVK)

		shoot := &unstructured.Unstructured{
			Object: map[string]interface{}{
				"metadata": map[string]interface{}{
					"name":      "some-name",
					"namespace": namespace,
				},
				"spec": map[string]interface{}{
					"credentialsBindingName": credentialBinding.GetName(),
				},
				"status": map[string]interface{}{},
			},
		}
		shoot.SetGroupVersionKind(shootGVK)

		mockClient := fake.NewClientset(secret)

		gardenerFake := newFakeGardener(credentialBinding, shoot)
		mockCredentialBindings := gardenerFake.Resource(gardener.CredentialsBindingResource).Namespace(namespace)
		mockShoots := gardenerFake.Resource(gardener.ShootResource).Namespace(namespace)

		resCleaner := &azureMockResourceCleaner{}
		providerFactory := &mocks.ProviderFactory{}
		providerFactory.On("New", model.Azure, mock.Anything).Return(resCleaner, nil)

		cleaner := NewSecretBindingCleaner(context.Background(), mockClient, mockCredentialBindings, mockShoots, model.ChineseMarket, providerFactory)

		//when
		err := cleaner.Do()

		//then
		require.NoError(t, err)
		cleanedBinding, err := mockCredentialBindings.Get(context.Background(), credentialBinding.GetName(), machineryv1.GetOptions{})
		require.NoError(t, err)

		assert.Equal(t, "true", cleanedBinding.GetLabels()["dirty"])
		assert.Equal(t, "tenant1", cleanedBinding.GetLabels()["tenantName"])
	})
}

type azureMockResourceCleaner struct {
	error error
}

func (am *azureMockResourceCleaner) Do(guard cloudprovider.Guard) error {
	if err := guard.Check(); err != nil {
		return err
	}
	return am.error
}

// newFakeGardener creates a fake Gardener client. Like the API server, it gives every object a UID,
// because the cleaners need it to recognize the binding they started with.
func newFakeGardener(objects ...runtime.Object) *dynamicfake.FakeDynamicClient {
	for _, obj := range objects {
		if u, ok := obj.(*unstructured.Unstructured); ok && u.GetUID() == "" {
			u.SetUID(types.UID(u.GetKind() + "-" + u.GetName() + "-uid"))
		}
	}
	return gardener.NewDynamicFakeClient(objects...)
}
