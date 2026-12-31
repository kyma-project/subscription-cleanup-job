package job

import (
	"context"
	"testing"

	"github.com/kyma-project/kyma-environment-broker/common/gardener"
	"github.com/kyma-project/subscription-cleanup-job/cmd/subscriptioncleanup/cloudprovider"
	"github.com/kyma-project/subscription-cleanup-job/cmd/subscriptioncleanup/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

// With the real provider factory, bindings of hyperscalers without a cleaner must stay dirty
// instead of being handed to the next tenant with their resources still in place.
func TestBindingWithoutCleanerStaysDirty(t *testing.T) {
	for _, provider := range []string{"gcp", "alicloud"} {
		for _, credentials := range []bool{false, true} {
			name := provider + " secret binding"
			if credentials {
				name = provider + " credentials binding"
			}
			t.Run(name, func(t *testing.T) {
				//given
				gvk, refField, resource := secretBindingGVK, "secretRef", gardener.SecretBindingResource
				if credentials {
					gvk, refField, resource = credentialBindingGVK, "credentialsRef", gardener.CredentialsBindingResource
				}
				binding := newBinding(gvk, refField, "secret1", "uid1", "tenant1")
				binding.Object["provider"] = map[string]interface{}{"type": provider}
				labels := binding.GetLabels()
				labels["hyperscalerType"] = provider
				binding.SetLabels(labels)

				g := newFakeGardener(binding)
				bindings := g.Resource(resource).Namespace(namespace)
				shoots := g.Resource(gardener.ShootResource).Namespace(namespace)
				secret := &v1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "secret1", Namespace: namespace}, Data: map[string][]byte{"k": []byte("v")}}

				var cleaner Cleaner
				if credentials {
					cleaner = NewCredentialBindingCleaner(context.Background(), fake.NewClientset(secret), bindings, shoots, model.GlobalMarket, cloudprovider.NewProviderFactory())
				} else {
					cleaner = NewSecretBindingCleaner(context.Background(), fake.NewClientset(secret), bindings, shoots, model.GlobalMarket, cloudprovider.NewProviderFactory())
				}

				//when
				err := cleaner.Do()

				//then
				require.NoError(t, err)
				current, err := bindings.Get(context.Background(), "binding1", metav1.GetOptions{})
				require.NoError(t, err)
				assert.Equal(t, "true", current.GetLabels()["dirty"])
				assert.Equal(t, "tenant1", current.GetLabels()["tenantName"])
			})
		}
	}
}
