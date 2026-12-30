package job

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"
	machineryv1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/kubernetes/fake"
)

func TestGetSecretReferencedByBinding(t *testing.T) {
	const bindingNamespace = "garden-kyma"

	newBinding := func(refField string, ref map[string]interface{}) unstructured.Unstructured {
		obj := map[string]interface{}{
			"metadata": map[string]interface{}{"name": "binding", "namespace": bindingNamespace},
		}
		if ref != nil {
			obj[refField] = ref
		}
		return unstructured.Unstructured{Object: obj}
	}

	ownSecret := &v1.Secret{ObjectMeta: machineryv1.ObjectMeta{Name: "own", Namespace: bindingNamespace}}
	foreignSecret := &v1.Secret{ObjectMeta: machineryv1.ObjectMeta{Name: "foreign", Namespace: "other-tenant"}}

	tests := []struct {
		name     string
		refField string
		ref      map[string]interface{}
		errPart  string
	}{
		{name: "secretRef in binding namespace", refField: "secretRef",
			ref: map[string]interface{}{"name": "own", "namespace": bindingNamespace}},
		{name: "credentialsRef in binding namespace", refField: "credentialsRef",
			ref: map[string]interface{}{"apiVersion": "v1", "kind": "Secret", "name": "own", "namespace": bindingNamespace}},
		{name: "secretRef in foreign namespace", refField: "secretRef",
			ref:     map[string]interface{}{"name": "foreign", "namespace": "other-tenant"},
			errPart: "differs from the binding namespace"},
		{name: "credentialsRef in foreign namespace", refField: "credentialsRef",
			ref:     map[string]interface{}{"kind": "Secret", "name": "foreign", "namespace": "other-tenant"},
			errPart: "differs from the binding namespace"},
		{name: "empty namespace", refField: "secretRef",
			ref:     map[string]interface{}{"name": "own"},
			errPart: "differs from the binding namespace"},
		{name: "credentialsRef with WorkloadIdentity kind", refField: "credentialsRef",
			ref:     map[string]interface{}{"apiVersion": "security.gardener.cloud/v1alpha1", "kind": "WorkloadIdentity", "name": "own", "namespace": bindingNamespace},
			errPart: "unsupported"},
		{name: "missing name", refField: "secretRef",
			ref:     map[string]interface{}{"namespace": bindingNamespace},
			errPart: "has no name"},
		{name: "missing ref", refField: "secretRef", ref: nil, errPart: "has no secretRef"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			client := fake.NewClientset(ownSecret, foreignSecret)

			secret, err := getSecretReferencedByBinding(context.Background(), client, newBinding(tc.refField, tc.ref), tc.refField)

			if tc.errPart != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.errPart)
				assert.Nil(t, secret)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, "own", secret.Name)
		})
	}
}

func TestForeignNamespaceSecretIsNeverFetched(t *testing.T) {
	client := fake.NewClientset(&v1.Secret{ObjectMeta: machineryv1.ObjectMeta{Name: "foreign", Namespace: "other-tenant"}})
	binding := unstructured.Unstructured{Object: map[string]interface{}{
		"metadata":       map[string]interface{}{"name": "b", "namespace": "garden-kyma"},
		"credentialsRef": map[string]interface{}{"kind": "Secret", "name": "foreign", "namespace": "other-tenant"},
	}}

	_, err := getSecretReferencedByBinding(context.Background(), client, binding, "credentialsRef")

	require.Error(t, err)
	for _, a := range client.Actions() {
		assert.NotEqual(t, "get", a.GetVerb(), "no Secret must be read for a cross-namespace reference")
	}
}
