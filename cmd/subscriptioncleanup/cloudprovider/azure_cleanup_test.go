package cloudprovider

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeResourceGroups struct {
	groups    []string
	listErr   error
	deleteErr map[string]error
	deleted   []string
}

func (f *fakeResourceGroups) list(context.Context) ([]string, error) { return f.groups, f.listErr }

func (f *fakeResourceGroups) delete(_ context.Context, name string) error {
	if err := f.deleteErr[name]; err != nil {
		return err
	}
	f.deleted = append(f.deleted, name)
	return nil
}

func TestAzureCleanerDo(t *testing.T) {
	t.Run("deletes all resource groups", func(t *testing.T) {
		api := &fakeResourceGroups{groups: []string{"rg1", "rg2"}}

		err := azureResourceCleaner{api: api}.Do(nil)

		require.NoError(t, err)
		assert.Equal(t, []string{"rg1", "rg2"}, api.deleted)
	})

	t.Run("succeeds for a subscription without resource groups", func(t *testing.T) {
		assert.NoError(t, azureResourceCleaner{api: &fakeResourceGroups{}}.Do(nil))
	})

	t.Run("reports a failed deletion but still deletes the other resource groups", func(t *testing.T) {
		boom := errors.New("scope locked")
		api := &fakeResourceGroups{groups: []string{"rg1", "rg2", "rg3"}, deleteErr: map[string]error{"rg2": boom}}

		err := azureResourceCleaner{api: api}.Do(nil)

		require.Error(t, err, "a subscription with leftover resources must not be reported as clean")
		assert.ErrorIs(t, err, boom)
		assert.Contains(t, err.Error(), "rg2")
		assert.Contains(t, err.Error(), "1 of 3")
		assert.Equal(t, []string{"rg1", "rg3"}, api.deleted)
	})

	t.Run("reports every failed deletion", func(t *testing.T) {
		e1, e2 := errors.New("e1"), errors.New("e2")
		api := &fakeResourceGroups{groups: []string{"rg1", "rg2"}, deleteErr: map[string]error{"rg1": e1, "rg2": e2}}

		err := azureResourceCleaner{api: api}.Do(nil)

		assert.ErrorIs(t, err, e1)
		assert.ErrorIs(t, err, e2)
	})

	t.Run("fails when resource groups cannot be listed", func(t *testing.T) {
		listErr := errors.New("forbidden")

		err := azureResourceCleaner{api: &fakeResourceGroups{listErr: listErr}}.Do(nil)

		assert.ErrorIs(t, err, listErr)
	})

	t.Run("stops when the guard refuses and keeps earlier failures", func(t *testing.T) {
		boom, stop := errors.New("scope locked"), errors.New("shoot appeared")
		api := &fakeResourceGroups{groups: []string{"rg1", "rg2", "rg3"}, deleteErr: map[string]error{"rg1": boom}}
		calls := 0
		guard := Guard(func() error {
			calls++
			if calls == 2 {
				return stop
			}
			return nil
		})

		err := azureResourceCleaner{api: api}.Do(guard)

		assert.ErrorIs(t, err, stop)
		assert.ErrorIs(t, err, boom)
		assert.Empty(t, api.deleted, "nothing may be deleted after the guard refused")
	})
}
