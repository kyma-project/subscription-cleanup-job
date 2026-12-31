package cloudprovider

import (
	"context"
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
	}, nil
}

func (ac azureResourceCleaner) Do(guard Guard) error {
	ctx := context.Background()
	pager := ac.azureClient.NewListPager(nil)

	for pager.More() {
		nextResult, err := pager.NextPage(ctx)
		if err != nil {
			return err
		}

		for _, resourceGroup := range nextResult.Value {
			if resourceGroup.Name != nil {
				if err := guard.Check(); err != nil {
					return fmt.Errorf("stopped before deleting resource group '%s': %w", *resourceGroup.Name, err)
				}
				log.Infof("Deleting resource group '%s'", *resourceGroup.Name)
				future, err := ac.azureClient.BeginDelete(ctx, *resourceGroup.Name, nil)
				if err != nil {
					log.Errorf("failed to init resource group '%s' deletion", *resourceGroup.Name)
					continue
				}

				_, err = future.PollUntilDone(ctx, nil)
				if err != nil {
					log.Errorf("failed to remove resource group '%s', %s: ", *resourceGroup.Name, err.Error())
				}
			}
		}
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
