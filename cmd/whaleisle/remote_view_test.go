package main

import (
	"os"
	"path/filepath"
	"testing"

	"whaleisle/internal/credentials"
	"whaleisle/internal/store/phonedevices"
	"whaleisle/internal/ui/settings"
)

func TestRemoteModelSnapshotsPhoneDevicesWithoutLoadingCredentials(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, credentials.FileName)
	if err := os.WriteFile(path, []byte(`{"remoteDevices":[{"id":"phone-one","name":"Pixel","token":"fixture-token"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	store := phonedevices.NewShared(dir)
	if err := store.Reload(); err != nil {
		t.Fatal(err)
	}
	// If remoteModel performed its own credentials read, it would now see the
	// replacement file. The model must snapshot only the already owned store.
	if err := os.WriteFile(path, []byte(`{"remoteDevices":[{"id":"phone-two","name":"Replacement"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}

	state := &mainState{remotePhoneDevices: store}
	model := state.remoteModel(settings.SectionRemoteWorkspace)
	if !model.PhoneDevices.Loaded {
		t.Fatal("remote model dropped the loaded phone-device snapshot")
	}
	leftovers := model.PhoneDevices.Status.Leftovers
	if len(leftovers) != 1 || leftovers[0].ID != "phone-one" || leftovers[0].Name != "Pixel" {
		t.Fatalf("remote model reloaded or dropped leftovers: %+v", leftovers)
	}
	if model.PhoneDevices.OnForgetLocal == nil {
		t.Fatal("remote model did not expose the local-only forget action")
	}
	if model.PhoneEditor == nil {
		t.Fatal("remote model did not retain the phone confirmation editor")
	}
}
