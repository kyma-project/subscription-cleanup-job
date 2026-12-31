package cloudprovider

import (
	"context"
	"errors"
	"fmt"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/kyma-project/subscription-cleanup-job/cmd/subscriptioncleanup/model"

	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"
	log "github.com/sirupsen/logrus"
)

type azureResourceCleaner struct {
	azureClient *armresources.ResourceGroupsClient
	api         resourceGroupsAPI
}

// resourceGroupsAPI is the part of the Azure resource group API the cleaner uses. It exists so the
// deletion and error handling logic can be tested without Azure.
type resourceGroupsAPI interface {
	// list returns the names of all resource groups of the subscription.
	list(ctx context.Context) ([]string, error)
	// delete deletes the resource group and waits until it is gone.
	delete(ctx context.Context, name string) error
}

type armResourceGroups struct {
	client *armresources.ResourceGroupsClient
}

func (a armResourceGroups) list(ctx context.Context) ([]string, error) {
	var names []string
	pager := a.client.NewListPager(nil)
	for pager.More() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		for _, resourceGroup := range page.Value {
			if resourceGroup.Name != nil {
				names = append(names, *resourceGroup.Name)
			}
		}
	}
	return names, nil
}

func (a armResourceGroups) delete(ctx context.Context, name string) error {
	future, err := a.client.BeginDelete(ctx, name, nil)
	if err != nil {
		return fmt.Errorf("failed to init deletion: %w", err)
	}
	if _, err = future.PollUntilDone(ctx, nil); err != nil {
		return fmt.Errorf("failed to remove: %w", err)
	}
	return nil
}

type config struct {
	clientID       string
	clientSecret   string
	subscriptionID string
	tenantID       string
}

func NewAzureResourcesCleaner(secretData map[string][]byte, market model.Market) (ResourceCleaner, error) {
	config, err := toConfig(secretData)
	if err != nil {
		return nil, err
	}

	azureClient, err := NewResourceGroupsClient(config, market)
	if err != nil {
		return nil, err
	}

	return &azureResourceCleaner{
		azureClient: azureClient,
		api:         armResourceGroups{client: azureClient},
	}, nil
}

// Do deletes every resource group of the subscription. A failure does not stop the cleanup of the
// other resource groups, but all failures are returned, so the caller never treats a subscription
// that still contains resources as clean.
func (ac azureResourceCleaner) Do(guard Guard) error {
	ctx := context.Background()

	names, err := ac.api.list(ctx)
	if err != nil {
		return fmt.Errorf("listing resource groups: %w", err)
	}

	var errs []error
	for _, name := range names {
		if err := guard.Check(); err != nil {
			return errors.Join(append(errs, fmt.Errorf("stopped before deleting resource group '%s': %w", name, err))...)
		}

		log.Infof("Deleting resource group '%s'", name)
		if err := ac.api.delete(ctx, name); err != nil {
			log.Errorf("resource group '%s': %s", name, err.Error())
			errs = append(errs, fmt.Errorf("resource group '%s': %w", name, err))
		}
	}

	if len(errs) > 0 {
		return fmt.Errorf("azure cleanup incomplete, %d of %d resource groups not deleted: %w", len(errs), len(names), errors.Join(errs...))
	}

	log.Info("Azure resources cleanup finished successfully!")

	return nil
}

func toConfig(secretData map[string][]byte) (config, error) {
	clientID, exists := secretData["clientID"]
	if !exists {
		return config{}, fmt.Errorf("clientID not provided in the secret")
	}

	clientSecret, exists := secretData["clientSecret"]
	if !exists {
		return config{}, fmt.Errorf("clientSecret not provided in the secret")
	}

	subscriptionID, exists := secretData["subscriptionID"]
	if !exists {
		return config{}, fmt.Errorf("subscriptionID not provided in the secret")
	}

	tenantID, exists := secretData["tenantID"]
	if !exists {
		return config{}, fmt.Errorf("tenantID not provided in the secret")
	}

	return config{
		clientID:       string(clientID),
		clientSecret:   string(clientSecret),
		subscriptionID: string(subscriptionID),
		tenantID:       string(tenantID),
	}, nil
}

func NewResourceGroupsClient(config config, market model.Market) (*armresources.ResourceGroupsClient, error) {
	credentialOptions, clientOptions := GetClientSecretCredentialAndClientOptions(market)

	credential, err := azidentity.NewClientSecretCredential(config.tenantID, config.clientID, config.clientSecret, credentialOptions)
	if err != nil {
		return nil, err
	}

	return armresources.NewResourceGroupsClient(config.subscriptionID, credential, clientOptions)
}

func GetClientSecretCredentialAndClientOptions(market model.Market) (*azidentity.ClientSecretCredentialOptions, *arm.ClientOptions) {
	var credentialOptions *azidentity.ClientSecretCredentialOptions
	var clientOptions *arm.ClientOptions

	if market == model.ChineseMarket {
		credentialOptions = &azidentity.ClientSecretCredentialOptions{
			ClientOptions:            policy.ClientOptions{Cloud: cloud.AzureChina},
			DisableInstanceDiscovery: true, // Recommended for sovereign clouds
		}
		clientOptions = &arm.ClientOptions{
			ClientOptions: policy.ClientOptions{Cloud: cloud.AzureChina},
		}

	}
	return credentialOptions, clientOptions
}
