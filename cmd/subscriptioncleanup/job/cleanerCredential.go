package job

import (
	"context"
	"errors"
	"fmt"

	"github.com/kyma-project/subscription-cleanup-job/cmd/subscriptioncleanup/cloudprovider"
	"github.com/kyma-project/subscription-cleanup-job/cmd/subscriptioncleanup/model"
	"github.com/sirupsen/logrus"
	apiv1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
)

func NewCredentialBindingCleaner(context context.Context,
	kubernetesInterface kubernetes.Interface,
	credentialBindingsClient dynamic.ResourceInterface,
	shootClient dynamic.ResourceInterface,
	market model.Market,
	providerFactory cloudprovider.ProviderFactory) Cleaner {

	return &credentialCleaner{
		kubernetesInterface:      kubernetesInterface,
		credentialBindingsClient: credentialBindingsClient,
		providerFactory:          providerFactory,
		shootClient:              shootClient,
		context:                  context,
		market:                   market,
	}
}

type credentialCleaner struct {
	kubernetesInterface      kubernetes.Interface
	credentialBindingsClient dynamic.ResourceInterface
	providerFactory          cloudprovider.ProviderFactory
	shootClient              dynamic.ResourceInterface
	context                  context.Context
	market                   model.Market
}

func (p *credentialCleaner) Do() error {
	logrus.Infof("Started releasing credential binding resources")
	credentialBindings, err := p.getCredentialBindingsToRelease()
	if err != nil {
		return err
	}
	for _, credentialBinding := range credentialBindings {
		guard, err := newBindingGuard(p.context, p.credentialBindingsClient, p.shootClient, credentialBinding, "credentialsRef")
		if err != nil {
			logrus.Errorf("Cannot protect '%s' credential binding during cleanup: %s", credentialBinding.GetName(), err.Error())
			continue
		}

		if err := guard.Verify(); err != nil {
			if errors.Is(err, errBindingInUse) {
				logrus.Infof("Credential binding '%s' cannot be released yet: %s", credentialBinding.GetName(), err.Error())
			} else {
				logrus.Errorf("Failed to verify '%s' credential binding before cleanup: %s", credentialBinding.GetName(), err.Error())
			}
			continue
		}

		err = p.releaseCredentialBindingResources(credentialBinding, p.market, guard.Check)
		if err != nil {
			logrus.Errorf("Failed to release resources for '%s' credential binding: %s", credentialBinding.GetName(), err.Error())
			continue
		}
		err = guard.ReturnToPool()
		if err != nil {
			logrus.Errorf("Failed returning '%s' credential binding to the pool: %s", credentialBinding.GetName(), err.Error())
			continue
		}
		logrus.Infof("Resources released for '%s' credential binding", credentialBinding.GetName())
	}

	logrus.Info("Finished releasing resources")
	return nil
}

func (p *credentialCleaner) getCredentialBindingsToRelease() ([]unstructured.Unstructured, error) {
	labelSelector := fmt.Sprintf("dirty=true")

	return getCredentialBindings(p.context, p.credentialBindingsClient, labelSelector)
}

func getCredentialBindings(ctx context.Context, credentialBindingsClient dynamic.ResourceInterface, labelSelector string) ([]unstructured.Unstructured, error) {
	credentials, err := credentialBindingsClient.List(ctx, metav1.ListOptions{
		LabelSelector: labelSelector,
	})
	if err != nil {
		return nil, fmt.Errorf("listing credential bindings for LabelSelector: %s: %w", labelSelector, err)
	}

	return credentials.Items, nil
}

func (p *credentialCleaner) releaseCredentialBindingResources(credentialBinding unstructured.Unstructured, market model.Market, guard cloudprovider.Guard) error {
	providerType, ok, err := unstructured.NestedString(credentialBinding.Object, "provider", "type")
	if err != nil || !ok {
		return fmt.Errorf("provider.type field not found or invalid")
	}

	hyperscalerType, err := model.NewHyperscalerType(providerType)
	if err != nil {
		return err
	}

	secret, err := p.getBoundSecret(credentialBinding)
	if err != nil {
		return fmt.Errorf("getting referenced secret: %w", err)
	}

	cleaner, err := p.providerFactory.New(hyperscalerType, secret.Data, market)
	if err != nil {
		return fmt.Errorf("initializing cloud provider cleaner: %w", err)
	}

	return cleaner.Do(guard)
}

func (p *credentialCleaner) getBoundSecret(binding unstructured.Unstructured) (*apiv1.Secret, error) {
	return getSecretReferencedByBinding(p.context, p.kubernetesInterface, binding, "credentialsRef")
}
