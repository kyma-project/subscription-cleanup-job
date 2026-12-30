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

type Type string

type Cleaner interface {
	Do() error
}

func NewSecretBindingCleaner(context context.Context,
	kubernetesInterface kubernetes.Interface,
	secretBindingsClient dynamic.ResourceInterface,
	shootClient dynamic.ResourceInterface,
	market model.Market,
	providerFactory cloudprovider.ProviderFactory) Cleaner {

	return &secretBindingCleaner{
		kubernetesInterface:  kubernetesInterface,
		secretBindingsClient: secretBindingsClient,
		providerFactory:      providerFactory,
		shootClient:          shootClient,
		context:              context,
		market:               market,
	}
}

type secretBindingCleaner struct {
	kubernetesInterface  kubernetes.Interface
	secretBindingsClient dynamic.ResourceInterface
	providerFactory      cloudprovider.ProviderFactory
	shootClient          dynamic.ResourceInterface
	context              context.Context
	market               model.Market
}

func (p *secretBindingCleaner) Do() error {
	logrus.Info("Started releasing resources")
	secretBindings, err := p.getSecretBindingsToRelease()
	if err != nil {
		return err
	}
	for _, secretBinding := range secretBindings {
		guard, err := newBindingGuard(p.context, p.secretBindingsClient, p.shootClient, secretBinding, "secretRef")
		if err != nil {
			logrus.Errorf("Cannot protect '%s' secret binding during cleanup: %s", secretBinding.GetName(), err.Error())
			continue
		}

		if err := guard.Verify(); err != nil {
			if errors.Is(err, errBindingInUse) {
				logrus.Warnf("Cannot release secret binding: %s. Still in use: %s", secretBinding.GetName(), err.Error())
			} else {
				logrus.Errorf("Failed to verify '%s' secret binding before cleanup: %s", secretBinding.GetName(), err.Error())
			}
			continue
		}

		err = p.releaseSecretBindingResources(secretBinding, p.market, guard.Check)
		if err != nil {
			logrus.Errorf("Failed to release resources for '%s' secret binding: %s", secretBinding.GetName(), err.Error())
			continue
		}
		err = guard.ReturnToPool()
		if err != nil {
			logrus.Errorf("Failed returning '%s' secret binding to the pool: %s", secretBinding.GetName(), err.Error())
			continue
		}
		logrus.Infof("Resources released for '%s' secret binding", secretBinding.GetName())
	}

	logrus.Info("Finished releasing resources")
	return nil
}

func (p *secretBindingCleaner) releaseSecretBindingResources(secretBinding unstructured.Unstructured, market model.Market, guard cloudprovider.Guard) error {
	hyperscalerType, err := model.NewHyperscalerType(secretBinding.GetLabels()["hyperscalerType"])
	if err != nil {
		return fmt.Errorf("starting releasing resources: %w", err)
	}

	secret, err := p.getBoundSecret(secretBinding)
	if err != nil {
		return fmt.Errorf("getting referenced secret: %w", err)
	}

	cleaner, err := p.providerFactory.New(hyperscalerType, secret.Data, market)
	if err != nil {
		return fmt.Errorf("initializing cloud provider cleaner: %w", err)
	}

	return cleaner.Do(guard)
}

func (p *secretBindingCleaner) getBoundSecret(sb unstructured.Unstructured) (*apiv1.Secret, error) {
	return getSecretReferencedByBinding(p.context, p.kubernetesInterface, sb, "secretRef")
}

func (p *secretBindingCleaner) getSecretBindingsToRelease() ([]unstructured.Unstructured, error) {
	labelSelector := fmt.Sprintf("dirty=true")

	return getSecretBindings(p.context, p.secretBindingsClient, labelSelector)
}

func getSecretBindings(ctx context.Context, secretBindingsClient dynamic.ResourceInterface, labelSelector string) ([]unstructured.Unstructured, error) {
	secrets, err := secretBindingsClient.List(ctx, metav1.ListOptions{
		LabelSelector: labelSelector,
	})
	if err != nil {
		return nil, fmt.Errorf("listing secrets bindings for LabelSelector: %s: %w", labelSelector, err)
	}

	return secrets.Items, nil
}
