// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vm

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gofrs/flock"
)

func TestStoreUpsertListGetDeleteRoundTrip(t *testing.T) {
	store := NewFileStore(filepath.Join(t.TempDir(), "vms.yaml"))
	now := time.Date(2026, 4, 13, 15, 0, 0, 0, time.UTC)

	record := Record{
		ID:          "vm-alpha",
		Kind:        KindMultipass,
		DisplayName: "vm-alpha",
		Address:     "10.0.0.4",
		Port:        22,
		Username:    "noca-abcd",
		Password:    "secret",
		OS:          "ubuntu-24.04",
		Status:      StatusReady,
		CreatedAt:   now,
		UpdatedAt:   now,
		Multipass:   &MultipassDetails{InstanceName: "vm-alpha", CPUs: 6, Memory: "8G", Disk: "40G"},
	}

	if err := store.Upsert(record); err != nil {
		t.Fatalf("Upsert() error = %v", err)
	}

	updated := record
	updated.Address = "10.0.0.5"
	updated.Port = 2200
	updated.Status = StatusStopped
	updated.UpdatedAt = now.Add(2 * time.Hour)
	if err := store.Upsert(updated); err != nil {
		t.Fatalf("second Upsert() error = %v", err)
	}

	got, err := store.Get("vm-alpha")
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if got.Address != "10.0.0.5" {
		t.Fatalf("Get().Address = %q, want %q", got.Address, "10.0.0.5")
	}
	if got.Port != 2200 {
		t.Fatalf("Get().Port = %d, want %d", got.Port, 2200)
	}
	if got.Status != StatusStopped {
		t.Fatalf("Get().Status = %q, want %q", got.Status, StatusStopped)
	}
	if got.UpdatedAt != updated.UpdatedAt {
		t.Fatalf("Get().UpdatedAt = %v, want %v", got.UpdatedAt, updated.UpdatedAt)
	}

	records, err := store.List()
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("len(List()) = %d, want 1", len(records))
	}
	if records[0].Address != "10.0.0.5" {
		t.Fatalf("List()[0].Address = %q, want %q", records[0].Address, "10.0.0.5")
	}

	if err := store.Delete("vm-alpha"); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	records, err = store.List()
	if err != nil {
		t.Fatalf("List() after delete error = %v", err)
	}
	if len(records) != 0 {
		t.Fatalf("len(List()) after delete = %d, want 0", len(records))
	}
}

func TestStoreRoundTripPreservesDesktopMetadata(t *testing.T) {
	store := NewFileStore(filepath.Join(t.TempDir(), "vms.yaml"))
	now := time.Date(2026, 4, 14, 9, 0, 0, 0, time.UTC)

	record := Record{
		ID:              "vm-alpha",
		Kind:            KindMultipass,
		DisplayName:     "vm-alpha",
		Address:         "192.168.64.8",
		Port:            22,
		Username:        "ubuntu",
		Password:        "ssh-secret",
		DesktopType:     "vnc",
		DesktopHost:     "192.168.64.8",
		DesktopPort:     5901,
		DesktopPassword: "vnc-secret",
		DesktopWebURL:   "http://192.168.64.8:6080/vnc.html?autoconnect=true&resize=scale",
		Status:          StatusReady,
		CreatedAt:       now,
		UpdatedAt:       now,
	}

	if err := store.Upsert(record); err != nil {
		t.Fatalf("Upsert() error = %v", err)
	}

	got, err := store.Get("vm-alpha")
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if got.DesktopType != "vnc" || got.DesktopHost != "192.168.64.8" || got.DesktopPort != 5901 || got.DesktopPassword != "vnc-secret" || got.DesktopWebURL != "http://192.168.64.8:6080/vnc.html?autoconnect=true&resize=scale" {
		t.Fatalf("desktop metadata = %#v, want explicit VNC fields", got)
	}
}

func TestStoreGetAndDeleteFallBackToDisplayName(t *testing.T) {
	store := NewFileStore(filepath.Join(t.TempDir(), "vms.yaml"))

	if err := store.Upsert(Record{
		ID:          "vm-1779218584750381000",
		Kind:        KindMultipass,
		DisplayName: "vm-alpha",
		Address:     "192.168.64.8",
		Port:        22,
		Username:    "ubuntu",
		Status:      StatusReady,
		Multipass:   &MultipassDetails{InstanceName: "vm-alpha"},
	}); err != nil {
		t.Fatalf("Upsert() error = %v", err)
	}

	got, err := store.Get("vm-alpha")
	if err != nil {
		t.Fatalf("Get(display name) error = %v", err)
	}
	if got.ID != "vm-1779218584750381000" {
		t.Fatalf("Get(display name).ID = %q, want original ID", got.ID)
	}

	if err := store.Delete("vm-alpha"); err != nil {
		t.Fatalf("Delete(display name) error = %v", err)
	}
	records, err := store.List()
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(records) != 0 {
		t.Fatalf("len(List()) = %d, want 0", len(records))
	}
}

func TestStoreGetAndDeletePreferIDOverDisplayName(t *testing.T) {
	store := NewFileStore(filepath.Join(t.TempDir(), "vms.yaml"))
	records := []Record{
		{ID: "vm-alpha", Kind: KindBYOVM, DisplayName: "friendly-name", Address: "10.0.0.1"},
		{ID: "vm-beta", Kind: KindBYOVM, DisplayName: "vm-alpha", Address: "10.0.0.2"},
	}
	if err := store.Save(records); err != nil {
		t.Fatalf("Save() error = %v", err)
	}

	got, err := store.Get("vm-alpha")
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if got.ID != "vm-alpha" {
		t.Fatalf("Get().ID = %q, want vm-alpha", got.ID)
	}

	if err := store.Delete("vm-alpha"); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	remaining, err := store.List()
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(remaining) != 1 || remaining[0].ID != "vm-beta" {
		t.Fatalf("remaining records = %#v, want only vm-beta", remaining)
	}
}

func TestStoreDeleteAmbiguousDisplayNameReturnsError(t *testing.T) {
	store := NewFileStore(filepath.Join(t.TempDir(), "vms.yaml"))
	records := []Record{
		{ID: "vm-alpha", Kind: KindBYOVM, DisplayName: "shared-name", Address: "10.0.0.1"},
		{ID: "vm-beta", Kind: KindBYOVM, DisplayName: "shared-name", Address: "10.0.0.2"},
	}
	if err := store.Save(records); err != nil {
		t.Fatalf("Save() error = %v", err)
	}

	err := store.Delete("shared-name")
	if err == nil {
		t.Fatal("Delete() error = nil, want ambiguous display name")
	}
	if !strings.Contains(err.Error(), `vm name "shared-name" matches multiple records`) {
		t.Fatalf("Delete() error = %q, want ambiguous display name", err)
	}
	remaining, err := store.List()
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(remaining) != 2 {
		t.Fatalf("len(List()) = %d, want 2", len(remaining))
	}
}

func TestStoreSaveDoesNotPersistLinkedSandboxField(t *testing.T) {
	store := NewFileStore(filepath.Join(t.TempDir(), "vms.yaml"))
	now := time.Date(2026, 4, 14, 9, 0, 0, 0, time.UTC)

	record := Record{
		ID:          "vm-alpha",
		Kind:        KindMultipass,
		DisplayName: "vm-alpha",
		Address:     "192.168.64.8",
		Port:        22,
		Username:    "ubuntu",
		Status:      StatusReady,
		CreatedAt:   now,
		UpdatedAt:   now,
	}

	if err := store.Upsert(record); err != nil {
		t.Fatalf("Upsert() error = %v", err)
	}

	data, err := os.ReadFile(filepath.Join(filepath.Dir(store.path), "vms.yaml"))
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	if strings.Contains(string(data), "linked_sandbox") {
		t.Fatalf("registry should not persist linked sandbox metadata:\n%s", string(data))
	}
}
func TestStoreDeleteMissingReturnsNotFoundAndPreservesRegistry(t *testing.T) {
	store := NewFileStore(filepath.Join(t.TempDir(), "vms.yaml"))
	now := time.Date(2026, 4, 13, 15, 0, 0, 0, time.UTC)

	if err := store.Upsert(Record{
		ID:          "vm-alpha",
		Kind:        KindBYOVM,
		DisplayName: "vm-alpha",
		Address:     "10.0.0.4",
		Port:        22,
		Username:    "ubuntu",
		Status:      StatusReady,
		CreatedAt:   now,
		UpdatedAt:   now,
	}); err != nil {
		t.Fatalf("seed Upsert() error = %v", err)
	}

	err := store.Delete("vm-missing")
	if err == nil {
		t.Fatal("Delete() error = nil, want not found")
	}
	if !strings.Contains(err.Error(), `vm "vm-missing" was not found in the local registry`) {
		t.Fatalf("Delete() error = %q, want not found message", err)
	}

	records, listErr := store.List()
	if listErr != nil {
		t.Fatalf("List() error = %v", listErr)
	}
	if len(records) != 1 {
		t.Fatalf("len(List()) = %d, want 1", len(records))
	}
	if records[0].ID != "vm-alpha" {
		t.Fatalf("List()[0].ID = %q, want vm-alpha", records[0].ID)
	}
}

func TestStoreSaveUsesRestrictivePermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vms.yaml")
	store := NewFileStore(path)

	if err := store.Save([]Record{{ID: "vm-alpha", Kind: KindBYOVM, DisplayName: "vm-alpha", Port: 22}}); err != nil {
		t.Fatalf("Save() error = %v", err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat() error = %v", err)
	}

	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("mode = %o, want 0600", got)
	}
}

func TestStoreSaveSeparatesAndHydratesCredentials(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "vms.yaml")
	store := NewFileStore(path)
	record := Record{
		ID:               "vm-alpha",
		Kind:             KindBYOVM,
		DisplayName:      "vm-alpha",
		Address:          "10.0.0.4",
		Port:             22,
		Username:         "ubuntu",
		Password:         "ssh-secret",
		DesktopPassword:  "vnc-secret",
		ServiceAuthToken: "service-secret",
	}

	if err := store.Save([]Record{record}); err != nil {
		t.Fatalf("Save() error = %v", err)
	}

	registryData, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile(vms.yaml) error = %v", err)
	}
	for _, secret := range []string{"ssh-secret", "vnc-secret", "service-secret"} {
		if strings.Contains(string(registryData), secret) {
			t.Fatalf("vms.yaml contains credential material %q:\n%s", secret, registryData)
		}
	}

	credentialData, err := os.ReadFile(filepath.Join(dir, "credentials.json"))
	if err != nil {
		t.Fatalf("ReadFile(credentials.json) error = %v", err)
	}
	var file credentialFile
	if err := json.Unmarshal(credentialData, &file); err != nil {
		t.Fatalf("Unmarshal(credentials.json) error = %v", err)
	}
	if got := file.VMs[record.ID]; got != credentialsFromRecord(record) {
		t.Fatalf("stored credentials = %#v, want credentials from record", got)
	}

	loaded, err := store.Get(record.ID)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if loaded.Password != record.Password || loaded.DesktopPassword != record.DesktopPassword || loaded.ServiceAuthToken != record.ServiceAuthToken {
		t.Fatalf("hydrated credentials = %#v, want original credentials", credentialsFromRecord(loaded))
	}
}

func TestStoreLoadMigratesLegacyCredentials(t *testing.T) {
	dir := filepath.Join(t.TempDir(), ".noca")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatalf("Mkdir() error = %v", err)
	}
	path := filepath.Join(dir, "vms.yaml")
	legacy := `vms:
  - id: vm-alpha
    kind: byovm
    display_name: vm-alpha
    address: 10.0.0.4
    port: 22
    username: ubuntu
    password: ssh-secret
    desktop_password: vnc-secret
    service_auth_token: service-secret
`
	if err := os.WriteFile(path, []byte(legacy), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	store := NewFileStore(path)
	records, err := store.Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("len(Load()) = %d, want 1", len(records))
	}
	if got := credentialsFromRecord(records[0]); got != (vmCredentials{SSHPassword: "ssh-secret", DesktopPassword: "vnc-secret", ServiceAuthToken: "service-secret"}) {
		t.Fatalf("migrated credentials = %#v", got)
	}

	registryData, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile(vms.yaml) error = %v", err)
	}
	if strings.Contains(string(registryData), "secret") {
		t.Fatalf("legacy credentials remain in vms.yaml:\n%s", registryData)
	}
	credentialData, err := os.ReadFile(filepath.Join(dir, "credentials.json"))
	if err != nil {
		t.Fatalf("ReadFile(credentials.json) error = %v", err)
	}
	if !strings.Contains(string(credentialData), "service-secret") {
		t.Fatalf("credentials.json does not contain migrated credentials:\n%s", credentialData)
	}

	for name, want := range map[string]os.FileMode{dir: 0o700, path: 0o600, filepath.Join(dir, "credentials.json"): 0o600} {
		info, err := os.Stat(name)
		if err != nil {
			t.Fatalf("Stat(%s) error = %v", name, err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Fatalf("mode(%s) = %o, want %o", name, got, want)
		}
	}
}

func TestStoreLoadPrefersCredentialsFileDuringInterruptedMigration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "vms.yaml")
	legacy := "vms:\n  - id: vm-alpha\n    password: legacy-password\n    service_auth_token: legacy-token\n"
	if err := os.WriteFile(path, []byte(legacy), 0o600); err != nil {
		t.Fatalf("WriteFile(vms.yaml) error = %v", err)
	}
	file := credentialFile{
		VMs: map[string]vmCredentials{
			"vm-alpha": {SSHPassword: "current-password", ServiceAuthToken: "current-token"},
		},
	}
	data, err := json.Marshal(file)
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "credentials.json"), data, 0o600); err != nil {
		t.Fatalf("WriteFile(credentials.json) error = %v", err)
	}

	record, err := NewFileStore(path).Get("vm-alpha")
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if record.Password != "current-password" || record.ServiceAuthToken != "current-token" {
		t.Fatalf("credentials = %#v, want credentials.json values", credentialsFromRecord(record))
	}
}

func TestStoreLoadTightensExistingFilePermissions(t *testing.T) {
	dir := t.TempDir()
	registryPath := filepath.Join(dir, "vms.yaml")
	registryData := []byte(`vms:
  - id: vm-alpha
    kind: byovm
    display_name: vm-alpha
    address: 10.0.0.4
    port: 22
    username: ubuntu
`)
	if err := os.WriteFile(registryPath, registryData, 0o644); err != nil {
		t.Fatalf("WriteFile(vms.yaml) error = %v", err)
	}

	credentialsPath := filepath.Join(dir, "credentials.json")
	credentialsData := []byte(`{"vms":{"vm-alpha":{"ssh_password":"ssh-secret","desktop_password":"vnc-secret","service_auth_token":"service-secret"}}}`)
	if err := os.WriteFile(credentialsPath, credentialsData, 0o644); err != nil {
		t.Fatalf("WriteFile(credentials.json) error = %v", err)
	}

	records, err := NewFileStore(registryPath).Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("len(Load()) = %d, want 1", len(records))
	}
	if got := credentialsFromRecord(records[0]); got != (vmCredentials{SSHPassword: "ssh-secret", DesktopPassword: "vnc-secret", ServiceAuthToken: "service-secret"}) {
		t.Fatalf("loaded credentials = %#v, want credentials from credentials.json", got)
	}

	for _, path := range []string{registryPath, credentialsPath} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("Stat(%s) error = %v", path, err)
		}
		if got := info.Mode().Perm(); got != 0o600 {
			t.Fatalf("mode(%s) = %o, want 0600", path, got)
		}
	}

	gotRegistryData, err := os.ReadFile(registryPath)
	if err != nil {
		t.Fatalf("ReadFile(vms.yaml) error = %v", err)
	}
	if string(gotRegistryData) != string(registryData) {
		t.Fatalf("Load() rewrote new-format vms.yaml:\n%s", gotRegistryData)
	}
}

func TestStoreDeleteRemovesOnlyMatchingCredentials(t *testing.T) {
	dir := t.TempDir()
	store := NewFileStore(filepath.Join(dir, "vms.yaml"))
	records := []Record{
		{ID: "vm-alpha", DisplayName: "vm-alpha", Password: "alpha-password", ServiceAuthToken: "alpha-token"},
		{ID: "vm-beta", DisplayName: "vm-beta", Password: "beta-password", ServiceAuthToken: "beta-token"},
	}
	if err := store.Save(records); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	if err := store.Delete("vm-alpha"); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}

	data, err := os.ReadFile(filepath.Join(dir, "credentials.json"))
	if err != nil {
		t.Fatalf("ReadFile(credentials.json) error = %v", err)
	}
	var file credentialFile
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if _, exists := file.VMs["vm-alpha"]; exists {
		t.Fatal("credentials for deleted vm-alpha still exist")
	}
	if got := file.VMs["vm-beta"]; got.SSHPassword != "beta-password" || got.ServiceAuthToken != "beta-token" {
		t.Fatalf("vm-beta credentials = %#v, want preserved credentials", got)
	}

	record, err := store.Get("vm-beta")
	if err != nil {
		t.Fatalf("Get(vm-beta) error = %v", err)
	}
	if record.Password != "beta-password" || record.ServiceAuthToken != "beta-token" {
		t.Fatalf("hydrated vm-beta credentials = %#v", credentialsFromRecord(record))
	}
}

func TestStoreSaveBootstrapsMissingDirectory(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "nested", "registry", "vms.yaml")
	store := NewFileStore(path)

	if err := store.Save([]Record{{ID: "vm-alpha", Kind: KindBYOVM, DisplayName: "vm-alpha", Port: 22}}); err != nil {
		t.Fatalf("Save() error = %v", err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat() error = %v", err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("mode = %o, want 0600", got)
	}
	dirInfo, err := os.Stat(filepath.Dir(path))
	if err != nil {
		t.Fatalf("Stat(directory) error = %v", err)
	}
	if got := dirInfo.Mode().Perm(); got != 0o700 {
		t.Fatalf("directory mode = %o, want 0700", got)
	}
	credentialsInfo, err := os.Stat(filepath.Join(filepath.Dir(path), "credentials.json"))
	if err != nil {
		t.Fatalf("Stat(credentials.json) error = %v", err)
	}
	if got := credentialsInfo.Mode().Perm(); got != 0o600 {
		t.Fatalf("credentials mode = %o, want 0600", got)
	}
}

func TestStoreUpsertRejectsDuplicateDisplayName(t *testing.T) {
	store := NewFileStore(filepath.Join(t.TempDir(), "vms.yaml"))
	now := time.Date(2026, 4, 13, 15, 0, 0, 0, time.UTC)

	if err := store.Upsert(Record{ID: "vm-a", Kind: KindBYOVM, DisplayName: "shared", Port: 22, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("first Upsert() error = %v", err)
	}

	err := store.Upsert(Record{ID: "vm-b", Kind: KindBYOVM, DisplayName: "shared", Port: 22, CreatedAt: now, UpdatedAt: now})
	if err == nil {
		t.Fatal("Upsert() error = nil, want duplicate name error")
	}
}

func TestStoreSameProcessCallsSerialize(t *testing.T) {
	store := NewFileStore(filepath.Join(t.TempDir(), "vms.yaml"))

	release := make(chan struct{})
	firstStarted := make(chan struct{})
	firstDone := make(chan error, 1)
	go func() {
		firstDone <- store.withLock(func() error {
			close(firstStarted)
			<-release
			return nil
		})
	}()
	<-firstStarted

	secondEntered := make(chan struct{})
	secondDone := make(chan error, 1)
	go func() {
		secondDone <- store.withLock(func() error {
			close(secondEntered)
			return nil
		})
	}()

	select {
	case <-secondEntered:
		t.Fatal("second same-process lock entered before the first released")
	case <-time.After(100 * time.Millisecond):
	}

	close(release)

	select {
	case <-secondEntered:
	// Allow the production acquisition deadline plus scheduling overhead on
	// loaded CI hosts; the exclusion assertion above still detects overlap.
	case <-time.After(lockAcquireTimeout + time.Second):
		t.Fatal("second same-process lock did not enter after release")
	}

	if err := <-firstDone; err != nil {
		t.Fatalf("first withLock() error = %v", err)
	}
	if err := <-secondDone; err != nil {
		t.Fatalf("second withLock() error = %v", err)
	}
}

func TestStoreSaveIgnoresLegacyAcquireFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vms.yaml")
	if err := os.WriteFile(path+".acquire", []byte("leftover"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	store := NewFileStore(path)
	if err := store.Save([]Record{{ID: "vm-alpha", Kind: KindBYOVM, DisplayName: "vm-alpha", Port: 22}}); err != nil {
		t.Fatalf("Save() error = %v", err)
	}

	if _, err := os.Stat(path); err != nil {
		t.Fatalf("Stat() error = %v", err)
	}
}

func TestStoreSaveIgnoresLeftoverLockFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vms.yaml")
	if err := os.WriteFile(path+".lock", []byte("leftover"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	store := NewFileStore(path)
	if err := store.Save([]Record{{ID: "vm-alpha", Kind: KindBYOVM, DisplayName: "vm-alpha", Port: 22}}); err != nil {
		t.Fatalf("Save() error = %v", err)
	}

	if _, err := os.Stat(path); err != nil {
		t.Fatalf("Stat() error = %v", err)
	}
}

func TestStoreSaveTimesOutWhenRegistryLockHeld(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vms.yaml")
	lockPath := path + ".lock"
	held := flock.New(lockPath, flock.SetPermissions(0o600))
	locked, err := held.TryLock()
	if err != nil {
		t.Fatalf("TryLock() error = %v", err)
	}
	if !locked {
		t.Fatal("TryLock() = false, want true")
	}
	defer func() {
		_ = held.Unlock()
	}()

	prevTimeout, prevPoll := lockAcquireTimeout, lockPollInterval
	lockAcquireTimeout = 50 * time.Millisecond
	lockPollInterval = 5 * time.Millisecond
	t.Cleanup(func() {
		lockAcquireTimeout = prevTimeout
		lockPollInterval = prevPoll
	})

	store := NewFileStore(path)
	err = store.Save([]Record{{ID: "vm-alpha", Kind: KindBYOVM, DisplayName: "vm-alpha", Port: 22}})
	if err == nil {
		t.Fatal("Save() error = nil, want lock acquisition timeout")
	}
	if !strings.Contains(err.Error(), "timed out after 50ms") {
		t.Fatalf("Save() error = %v, want timeout error", err)
	}
}

func TestStoreSaveTightensExistingPermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vms.yaml")
	if err := os.WriteFile(path, []byte("vms: []\n"), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	store := NewFileStore(path)
	if err := store.Save([]Record{{ID: "vm-alpha", Kind: KindBYOVM, DisplayName: "vm-alpha", Port: 22}}); err != nil {
		t.Fatalf("Save() error = %v", err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat() error = %v", err)
	}

	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("mode = %o, want 0600", got)
	}
}

func TestStoreRejectsDuplicateDisplayName(t *testing.T) {
	store := NewFileStore(filepath.Join(t.TempDir(), "vms.yaml"))
	now := time.Date(2026, 4, 13, 15, 0, 0, 0, time.UTC)

	if err := store.Upsert(Record{ID: "vm-a", Kind: KindBYOVM, DisplayName: "shared", Port: 22, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("first Upsert() error = %v", err)
	}

	err := store.EnsureNameAvailable("shared", "")
	if err == nil {
		t.Fatal("EnsureNameAvailable() error = nil, want duplicate name error")
	}
}
