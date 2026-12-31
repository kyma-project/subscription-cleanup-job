package cloudprovider

import (
	"testing"

	"github.com/kyma-project/subscription-cleanup-job/cmd/subscriptioncleanup/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProviderFactory(t *testing.T) {
	factory := NewProviderFactory()

	for _, hyperscaler := range []model.HyperscalerType{model.GCP, model.Alicloud} {
		t.Run(string(hyperscaler)+" fails closed", func(t *testing.T) {
			cleaner, err := factory.New(hyperscaler, map[string][]byte{"any": []byte("secret")}, model.GlobalMarket)

			require.Error(t, err, "no cleaner exists, so success must not be reported")
			assert.ErrorIs(t, err, ErrCleanupNotImplemented)
			assert.Nil(t, cleaner)
			assert.Contains(t, err.Error(), string(hyperscaler))
		})
	}

	t.Run("azure cleaner is created", func(t *testing.T) {
		cleaner, err := factory.New(model.Azure, map[string][]byte{
			"clientID": []byte("c"), "clientSecret": []byte("s"), "subscriptionID": []byte("1"), "tenantID": []byte("t"),
		}, model.GlobalMarket)

		require.NoError(t, err)
		assert.NotNil(t, cleaner)
	})

	t.Run("aws cleaner is created", func(t *testing.T) {
		cleaner, err := factory.New(model.AWS, map[string][]byte{"accessKeyID": []byte("a"), "secretAccessKey": []byte("b")}, model.GlobalMarket)

		require.NoError(t, err)
		assert.NotNil(t, cleaner)
	})

	t.Run("unknown type is refused", func(t *testing.T) {
		_, err := factory.New(model.HyperscalerType("openstack"), nil, model.GlobalMarket)

		assert.Error(t, err)
		assert.NotErrorIs(t, err, ErrCleanupNotImplemented)
	})
}
