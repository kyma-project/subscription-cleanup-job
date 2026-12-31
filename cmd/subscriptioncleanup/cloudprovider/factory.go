package cloudprovider

import (
	"fmt"
	"github.com/kyma-project/subscription-cleanup-job/cmd/subscriptioncleanup/model"
)

// Guard is invoked by a ResourceCleaner right before every destructive step. A non-nil error means
// the account must not be touched any more (for example a Shoot started using the binding or the
// binding was replaced meanwhile) and the cleaner has to stop and return that error.
type Guard func() error

// Check runs the guard; a nil guard allows everything.
func (g Guard) Check() error {
	if g == nil {
		return nil
	}
	return g()
}

type ResourceCleaner interface {
	Do(guard Guard) error
}

//go:generate mockery --name=ProviderFactory
type ProviderFactory interface {
	New(hyperscalerType model.HyperscalerType, secretData map[string][]byte, market model.Market) (ResourceCleaner, error)
}

type providerFactory struct{}

func NewProviderFactory() ProviderFactory {
	return &providerFactory{}
}

func (pf *providerFactory) New(hyperscalerType model.HyperscalerType, secretData map[string][]byte, market model.Market) (ResourceCleaner, error) {
	switch hyperscalerType {
	case model.GCP:
		{
			return NewGCPeResourcesCleaner(secretData), nil
		}
	case model.Azure:
		{
			return NewAzureResourcesCleaner(secretData, market)
		}
	case model.AWS:
		{
			return NewAwsResourcesCleaner(secretData, market)
		}
	case model.Alicloud:
		{
			return NewAliCloudResourcesCleaner(secretData), nil
		}
	default:
		return nil, fmt.Errorf("unknown hyperscaler type")
	}
}
