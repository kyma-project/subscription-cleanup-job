package job

import (
	"context"
	"fmt"

	apiv1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/kubernetes"
)

// getSecretReferencedByBinding resolves the Secret referenced by a SecretBinding (secretRef)
// or CredentialsBinding (credentialsRef). The reference field is the only thing that differs
// between the two, so both cleaners share this single resolution path.
//
// The reference is untrusted input: whoever can write a binding could otherwise point it at a
// Secret of another tenant (confused deputy) and make the job delete that tenant's cloud account.
// Therefore the Secret must live in the same namespace as the binding itself and, if the
// reference declares a kind, it must be a Secret.
func getSecretReferencedByBinding(ctx context.Context, client kubernetes.Interface, binding unstructured.Unstructured, refField string) (*apiv1.Secret, error) {
	ref, found, err := unstructured.NestedStringMap(binding.Object, refField)
	if err != nil {
		return nil, fmt.Errorf("reading %s of binding '%s': %w", refField, binding.GetName(), err)
	}
	if !found {
		return nil, fmt.Errorf("binding '%s' has no %s", binding.GetName(), refField)
	}

	if kind := ref["kind"]; kind != "" && kind != "Secret" {
		return nil, fmt.Errorf("%s of binding '%s' references unsupported kind '%s', only Secret is allowed", refField, binding.GetName(), kind)
	}
	if apiVersion := ref["apiVersion"]; apiVersion != "" && apiVersion != "v1" {
		return nil, fmt.Errorf("%s of binding '%s' references unsupported apiVersion '%s', only v1 is allowed", refField, binding.GetName(), apiVersion)
	}

	name, namespace := ref["name"], ref["namespace"]
	if name == "" {
		return nil, fmt.Errorf("%s of binding '%s' has no name", refField, binding.GetName())
	}
	if namespace != binding.GetNamespace() {
		return nil, fmt.Errorf("%s of binding '%s' points to namespace '%s', which differs from the binding namespace '%s'",
			refField, binding.GetName(), namespace, binding.GetNamespace())
	}

	secret, err := client.CoreV1().Secrets(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("getting %s/%s secret: %w", namespace, name, err)
	}
	return secret, nil
}
