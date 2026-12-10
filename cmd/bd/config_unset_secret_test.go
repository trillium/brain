package main

import (
	"context"
	"reflect"
	"testing"

	"github.com/steveyegge/beads/internal/storage"
	"github.com/steveyegge/beads/issueops"
)

// storedSettingsDouble answers GetSetting from the settings it was given and
// records UnsetSetting calls. Its nil embedded interface makes any other
// settings operation panic.
type storedSettingsDouble struct {
	issueops.WorkspaceConfig
	stored map[string]string
	unset  []string
}

func (d *storedSettingsDouble) GetSetting(_ context.Context, req issueops.GetSettingRequest) (issueops.SettingResult, error) {
	return issueops.SettingResult{Key: req.Key, Value: d.stored[req.Key]}, nil
}

func (d *storedSettingsDouble) UnsetSetting(_ context.Context, req issueops.UnsetSettingRequest) (issueops.UnsetSettingResult, error) {
	d.unset = append(d.unset, req.Key)
	delete(d.stored, req.Key)
	return issueops.UnsetSettingResult{Key: req.Key}, nil
}

// storedSettingsStore hands out the settings double. Its nil embedded store
// makes any operation outside WorkspaceConfig panic.
type storedSettingsStore struct {
	storage.DoltStorage
	settings *storedSettingsDouble
}

func (s *storedSettingsStore) WorkspaceConfig() (issueops.WorkspaceConfig, error) {
	return s.settings, nil
}

// notion.token moved from the database to config.yaml, so 'bd config unset
// notion.token' no longer reaches the database through the ordinary route.
// This is the step that still deletes the copy an older bd stored there, which
// would otherwise keep syncing to Dolt remotes.
func TestUnsetSecretDatabaseCopy(t *testing.T) {
	tests := []struct {
		name        string
		key         string
		stored      map[string]string
		wantDeleted bool
		wantUnset   []string
		wantStored  map[string]string
	}{
		{
			name:        "deletes a secret an older bd stored in the database",
			key:         "notion.token",
			stored:      map[string]string{"notion.token": "secret_left-by-older-bd", "notion.data_source_id": "ds_123"},
			wantDeleted: true,
			wantUnset:   []string{"notion.token"},
			wantStored:  map[string]string{"notion.data_source_id": "ds_123"},
		},
		{
			name:       "writes nothing when the database holds no copy",
			key:        "github.token",
			stored:     map[string]string{"github.repo": "octo/repo"},
			wantStored: map[string]string{"github.repo": "octo/repo"},
		},
		{
			name:       "leaves a non-secret YAML-only key's row alone",
			key:        "routing.mode",
			stored:     map[string]string{"routing.mode": "maintainer"},
			wantStored: map[string]string{"routing.mode": "maintainer"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			saveAndRestoreGlobals(t)
			oldDidWrite := commandDidWrite.Load()
			t.Cleanup(func() { commandDidWrite.Store(oldDidWrite) })
			settings := &storedSettingsDouble{stored: tt.stored}
			store = &storedSettingsStore{settings: settings}
			setStoreActive(true)

			deleted, err := unsetSecretDatabaseCopy(tt.key)
			if err != nil {
				t.Fatalf("unsetSecretDatabaseCopy(%q) error: %v", tt.key, err)
			}
			if deleted != tt.wantDeleted {
				t.Errorf("deleted = %v, want %v", deleted, tt.wantDeleted)
			}
			if !reflect.DeepEqual(settings.unset, tt.wantUnset) {
				t.Errorf("unset calls = %v, want %v", settings.unset, tt.wantUnset)
			}
			if !reflect.DeepEqual(settings.stored, tt.wantStored) {
				t.Errorf("stored settings = %v, want %v", settings.stored, tt.wantStored)
			}
		})
	}
}
