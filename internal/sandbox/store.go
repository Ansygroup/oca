// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/gofrs/flock"
	"go.yaml.in/yaml/v3"

	"ansy/oca/internal/openshell"
	"ansy/oca/internal/sandboxpkg"
	"ansy/oca/internal/tui"
)

type Record struct {
	RelayPID           int                    `yaml:"relay_pid,omitempty"`
	ID                 string                 `yaml:"id"`
	Mode               string                 `yaml:"mode"`
	CreatedAt          time.Time              `yaml:"created_at"`
	UpdatedAt          time.Time              `yaml:"updated_at"`
	NOCAVersion        string                 `yaml:"noca_version"`
	OpenShellVersion   string                 `yaml:"openshell_version"`
	SandboxPackage     string                 `yaml:"sandbox_package"`
	SandboxPackageHash string                 `yaml:"sandbox_package_hash"`
	SandboxBaseImage   string                 `yaml:"sandbox_base_image,omitempty"`
	HostPlatform       string                 `yaml:"host_platform"`
	State              string                 `yaml:"state"`
	LastRefreshAt      time.Time              `yaml:"last_refresh_at"`
	LinkedVM           string                 `yaml:"linked_vm,omitempty"`
	LinkedVMHost       string                 `yaml:"linked_vm_host,omitempty"`
	LinkedAt           time.Time              `yaml:"linked_at,omitempty"`
	AgentRuntime       string                 `yaml:"agent_runtime,omitempty"`
	ParserEnabled      bool                   `yaml:"parser_enabled,omitempty"`
	Lite               bool                   `yaml:"lite,omitempty"`
	ActiveTaskID       string                 `yaml:"active_task_id,omitempty"`
	ActiveTaskRunsDir  string                 `yaml:"active_task_runs_dir,omitempty"`
	LastTaskStartAt    time.Time              `yaml:"last_task_start_at,omitempty"`
	OpenShellObjectID  string                 `yaml:"openshell_object_id,omitempty"`
	Workspace          string                 `yaml:"workspace,omitempty"`
	GatewayName        string                 `yaml:"gateway_name,omitempty"`
	GatewayEndpoint    string                 `yaml:"gateway_endpoint,omitempty"`
	InstallationID     string                 `yaml:"installation_id,omitempty"`
	OwnershipLabels    OwnershipLabelSnapshot `yaml:"ownership_labels,omitempty"`

	ImageVerificationSkipped bool `yaml:"image_verification_skipped,omitempty"`
}

func (r Record) ManagedGatewayWorkspace(name, endpoint string) (string, error) {
	recordedName := strings.TrimSpace(r.GatewayName)
	recordedEndpoint := strings.TrimSpace(r.GatewayEndpoint)
	if (recordedName == "") != (recordedEndpoint == "") {
		return "", fmt.Errorf("sandbox %q has an incomplete gateway binding", r.ID)
	}
	if recordedName != "" && (recordedName != strings.TrimSpace(name) || recordedEndpoint != strings.TrimSpace(endpoint)) {
		return "", fmt.Errorf("sandbox %q gateway binding does not match the NOCA-managed gateway", r.ID)
	}
	workspace := strings.TrimSpace(r.Workspace)
	if workspace == "" {
		workspace = "default"
	}
	return workspace, nil
}

type OwnershipLabelSnapshot struct {
	ManagedBy      string `yaml:"managed_by,omitempty"`
	InstallationID string `yaml:"installation_id,omitempty"`
}

type registryFile struct {
	Sandboxes []Record `yaml:"sandboxes"`
}

type Store struct {
	path string
}

var (
	sandboxRegistryLockAcquireTimeout = 2 * time.Second
	sandboxRegistryLockPollInterval   = 10 * time.Millisecond
	sandboxCreateRollbackTimeout      = 30 * time.Second
	sandboxRegistryGates              sync.Map
)

type sandboxRegistryPathGate struct {
	ch chan struct{}
}

func newSandboxRegistryPathGate() *sandboxRegistryPathGate {
	ch := make(chan struct{}, 1)
	ch <- struct{}{}
	return &sandboxRegistryPathGate{ch: ch}
}

func (g *sandboxRegistryPathGate) acquire(ctx context.Context) error {
	select {
	case <-g.ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (g *sandboxRegistryPathGate) release() {
	select {
	case g.ch <- struct{}{}:
	default:
	}
}

type PackageManager interface {
	EnsureExtracted(sandboxpkg.PackageConfig) (sandboxpkg.ExtractedPackage, error)
}

type RegistryPreparer interface {
	PrepareRegistryForImage(context.Context, string, sandboxpkg.PullPolicy) (sandboxpkg.RegistrySession, error)
}

type Runtime interface {
	CurrentCompatibility() openshell.Compatibility
	EnsureBinary(context.Context) (string, error)
	Run(context.Context, ...string) (openshell.Result, error)
}

type sandboxOwnedCreator interface {
	CreateSandboxOwnedWithEnv(context.Context, string, string, map[string]string, map[string]string) (openshell.Result, error)
}

type managedGatewayIdentityProvider interface {
	ManagedGatewayIdentity() (string, string)
}

type Manager struct {
	Store            *Store
	Runtime          Runtime
	RuntimeForRecord func(Record) (Runtime, error)
	Packages         PackageManager
	RegistryPreparer RegistryPreparer
	Stdout           io.Writer
	Now              func() time.Time
	IDGenerator      func() string
	LookupMCPHost    func(context.Context, string) ([]netip.Addr, error)
}

func (m *Manager) runtimeForRecord(record Record) (Runtime, error) {
	if m.RuntimeForRecord != nil {
		return m.RuntimeForRecord(record)
	}
	if m.Runtime == nil {
		return nil, errors.New("sandbox runtime is required")
	}
	return m.Runtime, nil
}

type CreateOptions struct {
	Name       string
	Codex      bool
	AgentImage string
	BaseTag    string
	PullPolicy sandboxpkg.PullPolicy
	AWS        bool
	Lite       bool
	Parser     bool

	SkipImageVerification bool
}

type View struct {
	Record          Record
	OpenShellOutput string
	Drifted         bool
}

type liveSandbox struct {
	ID        string
	ObjectID  string
	Workspace string
	State     string
	Labels    map[string]string
}

type sandboxInventoryKey struct {
	Workspace string
	Name      string
}

func normalizedSandboxWorkspace(workspace string) string {
	workspace = strings.TrimSpace(workspace)
	if workspace == "" {
		return "default"
	}
	return workspace
}

func inventoryKeyForRecord(record Record) sandboxInventoryKey {
	return sandboxInventoryKey{Workspace: normalizedSandboxWorkspace(record.Workspace), Name: record.ID}
}

func inventoryKeyForLiveSandbox(live liveSandbox) sandboxInventoryKey {
	return sandboxInventoryKey{Workspace: live.Workspace, Name: live.ID}
}

func liveSandboxMatchesRecord(live liveSandbox, record Record) bool {
	if inventoryKeyForLiveSandbox(live) != inventoryKeyForRecord(record) {
		return false
	}
	if record.OpenShellObjectID != "" && live.ObjectID != record.OpenShellObjectID {
		return false
	}
	if record.OwnershipLabels.ManagedBy != "" && live.Labels[ManagedByLabel] != record.OwnershipLabels.ManagedBy {
		return false
	}
	if record.OwnershipLabels.InstallationID != "" && live.Labels[InstallationLabel] != record.OwnershipLabels.InstallationID {
		return false
	}
	return true
}

var ansiEscapePattern = regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]`)
var sandboxNamePattern = regexp.MustCompile(`^[a-z0-9](?:[-a-z0-9]*[a-z0-9])?$`)

const openshellSandboxNameMaxLength = 19

type OpenShellError struct {
	Err    error
	Output string
}

func (e *OpenShellError) Error() string {
	return e.Err.Error()
}

func (e *OpenShellError) Unwrap() error {
	return e.Err
}

func NewStore(path string) *Store {
	return &Store{path: path}
}

func (s *Store) LoadRegistry() ([]Record, error) {
	bytes, err := os.ReadFile(s.path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read sandbox registry: %w", err)
	}

	var data registryFile
	if err := yaml.Unmarshal(bytes, &data); err != nil {
		return nil, fmt.Errorf("decode sandbox registry: %w", err)
	}

	return data.Sandboxes, nil
}

func (s *Store) SaveRegistry(records []Record) error {
	return s.withRegistryLock(func() error {
		return s.saveRegistryLocked(records)
	})
}

func (s *Store) saveRegistryLocked(records []Record) error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return fmt.Errorf("create sandbox registry directory: %w", err)
	}

	bytes, err := yaml.Marshal(registryFile{Sandboxes: records})
	if err != nil {
		return fmt.Errorf("encode sandbox registry: %w", err)
	}

	if err := atomicOwnerWrite(s.path, bytes); err != nil {
		return fmt.Errorf("write sandbox registry: %w", err)
	}

	return nil
}

func (s *Store) UpsertSandbox(record Record) error {
	return s.updateRegistry(func(records []Record) ([]Record, error) {
		// Check ownership under the registry lock: per-sandbox locks alone
		// cannot stop two different sandboxes from claiming the same VM.
		for _, current := range records {
			if record.LinkedVM != "" && current.ID != record.ID && current.LinkedVM == record.LinkedVM {
				return nil, fmt.Errorf("vm %s is already linked to sandbox %s; unlink it first", record.LinkedVM, current.ID)
			}
		}
		found := false
		for idx := range records {
			if records[idx].ID == record.ID {
				records[idx] = record
				found = true
				break
			}
		}
		if !found {
			records = append(records, record)
		}

		return records, nil
	})
}

func (s *Store) insertSandbox(record Record) error {
	return s.updateRegistry(func(records []Record) ([]Record, error) {
		for _, current := range records {
			if current.ID == record.ID {
				return nil, fmt.Errorf("sandbox %q already exists in the local registry", record.ID)
			}
		}
		return append(records, record), nil
	})
}

func (s *Store) DeleteSandbox(id string) error {
	return s.updateRegistry(func(records []Record) ([]Record, error) {
		filtered := make([]Record, 0, len(records))
		for _, record := range records {
			if record.ID != id {
				filtered = append(filtered, record)
			}
		}

		return filtered, nil
	})
}

func (s *Store) updateSandbox(id string, update func(*Record) error) (Record, error) {
	var updated Record
	err := s.updateRegistry(func(records []Record) ([]Record, error) {
		for idx := range records {
			if records[idx].ID != id {
				continue
			}
			if err := update(&records[idx]); err != nil {
				return nil, err
			}
			updated = records[idx]
			return records, nil
		}
		return nil, fmt.Errorf("sandbox %q was not found in the local registry", id)
	})
	return updated, err
}

func (s *Store) updateSandboxGeneration(expected Record, update func(*Record) error) (Record, error) {
	var updated Record
	err := s.updateRegistry(func(records []Record) ([]Record, error) {
		for idx := range records {
			if records[idx].ID != expected.ID {
				continue
			}
			if !records[idx].CreatedAt.Equal(expected.CreatedAt) || records[idx].InstallationID != expected.InstallationID {
				return nil, fmt.Errorf("sandbox %q registry record changed during creation", expected.ID)
			}
			if err := update(&records[idx]); err != nil {
				return nil, err
			}
			updated = records[idx]
			return records, nil
		}
		return nil, fmt.Errorf("sandbox %q creation record is missing from the local registry", expected.ID)
	})
	return updated, err
}

func (s *Store) deleteSandboxGeneration(expected Record) error {
	return s.updateRegistry(func(records []Record) ([]Record, error) {
		filtered := make([]Record, 0, len(records))
		for _, record := range records {
			if record.ID != expected.ID {
				filtered = append(filtered, record)
				continue
			}
			if !record.CreatedAt.Equal(expected.CreatedAt) || record.InstallationID != expected.InstallationID {
				return nil, fmt.Errorf("sandbox %q registry record changed during creation", expected.ID)
			}
		}
		return filtered, nil
	})
}

func (s *Store) updateRegistry(update func([]Record) ([]Record, error)) error {
	return s.withRegistryLock(func() error {
		records, err := s.LoadRegistry()
		if err != nil {
			return err
		}
		updated, err := update(records)
		if err != nil {
			return err
		}
		return s.saveRegistryLocked(updated)
	})
}

func (s *Store) withRegistryLock(fn func() error) error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return fmt.Errorf("create sandbox registry directory: %w", err)
	}

	lockPath := s.path + ".lock"
	gate := sandboxRegistryGateForPath(lockPath)
	ctx, cancel := context.WithTimeout(context.Background(), sandboxRegistryLockAcquireTimeout)
	defer cancel()

	if err := gate.acquire(ctx); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("acquire sandbox registry gate: timed out after %s", sandboxRegistryLockAcquireTimeout)
		}
		return fmt.Errorf("acquire sandbox registry gate: %w", err)
	}
	defer gate.release()

	lock := flock.New(lockPath, flock.SetPermissions(0o600))
	locked, err := lock.TryLockContext(ctx, sandboxRegistryLockPollInterval)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("acquire sandbox registry lock: timed out after %s", sandboxRegistryLockAcquireTimeout)
		}
		return fmt.Errorf("acquire sandbox registry lock: %w", err)
	}
	if !locked {
		return fmt.Errorf("acquire sandbox registry lock: timed out after %s", sandboxRegistryLockAcquireTimeout)
	}
	defer func() { _ = lock.Unlock() }()

	return fn()
}

func sandboxRegistryGateForPath(path string) *sandboxRegistryPathGate {
	canonical := filepath.Clean(path)
	if existing, ok := sandboxRegistryGates.Load(canonical); ok {
		return existing.(*sandboxRegistryPathGate)
	}

	gate := newSandboxRegistryPathGate()
	actual, _ := sandboxRegistryGates.LoadOrStore(canonical, gate)
	return actual.(*sandboxRegistryPathGate)
}

func (s *Store) GetSandbox(id string) (Record, error) {
	records, err := s.LoadRegistry()
	if err != nil {
		return Record{}, err
	}

	for _, record := range records {
		if record.ID == id {
			return record, nil
		}
	}

	return Record{}, fmt.Errorf("sandbox %q was not found in the local registry", id)
}

func (s *Store) ListSandboxes() ([]Record, error) {
	return s.LoadRegistry()
}

func NewManager(store *Store, runtime Runtime, packages PackageManager, stdout io.Writer) *Manager {
	nameGenerator := tui.NewNameGenerator()
	return &Manager{
		Store:    store,
		Runtime:  runtime,
		Packages: packages,
		RegistryPreparer: func() RegistryPreparer {
			if preparer, ok := packages.(RegistryPreparer); ok {
				return preparer
			}
			return nil
		}(),
		Stdout: stdout,
		Now:    time.Now,
		IDGenerator: func() string {
			return nameGenerator.SandboxName()
		},
	}
}

func (m *Manager) CreateManaged(ctx context.Context, opts CreateOptions) (View, error) {
	return newManagedSandboxCreation(m, opts).run(ctx)
}

type sandboxCreationRecovery struct {
	record          Record
	provenObjectID  string
	createSucceeded bool
}

func validateOwnedSandboxIdentity(identity createdSandbox, expected Record) error {
	if identity.ID == "" || identity.Name != expected.ID || identity.Workspace != expected.Workspace {
		return errors.New("sandbox identity did not match the creation intent")
	}
	if identity.Labels[ManagedByLabel] != expected.OwnershipLabels.ManagedBy || identity.Labels[InstallationLabel] != expected.OwnershipLabels.InstallationID {
		return errors.New("sandbox ownership labels did not match the creation intent")
	}
	return nil
}

func (m *Manager) rollbackFailedSandboxCreation(recovery sandboxCreationRecovery) error {
	cleanupCtx, cancel := context.WithTimeout(context.Background(), sandboxCreateRollbackTimeout)
	defer cancel()

	expected := recovery.record
	result, getErr := m.Runtime.Run(cleanupCtx, "--workspace", expected.Workspace, "sandbox", "get", expected.ID, "--output", "json")
	if getErr != nil {
		return m.handleMissingRecoverySandbox(expected, result, getErr)
	}

	identity, ok := parseCreatedSandbox(result.Stdout)
	if err := m.validateRecoveryIdentity(recovery, identity, ok); err != nil {
		return err
	}
	if err := m.recordVerifiedRecoveryIdentity(expected, identity); err != nil {
		return fmt.Errorf("record verified sandbox %q before automatic cleanup: %w", expected.ID, err)
	}
	return m.deleteRecoveredSandbox(cleanupCtx, expected)
}

func (m *Manager) handleMissingRecoverySandbox(expected Record, result openshell.Result, getErr error) error {
	if !isMissingSandbox(getErr, result) {
		return fmt.Errorf("automatic cleanup could not verify sandbox %q; creation recovery record retained: %w", expected.ID, getErr)
	}
	if err := m.Store.deleteSandboxGeneration(expected); err != nil {
		return fmt.Errorf("created sandbox is absent but remove creation recovery record: %w", err)
	}
	return nil
}

func (m *Manager) validateRecoveryIdentity(recovery sandboxCreationRecovery, identity createdSandbox, parsed bool) error {
	expected := recovery.record
	if !parsed || identity.ID == "" || identity.Name != expected.ID || identity.Workspace != expected.Workspace {
		return fmt.Errorf("automatic cleanup received an invalid identity for sandbox %q; creation recovery record retained", expected.ID)
	}
	if identity.Labels[ManagedByLabel] != expected.OwnershipLabels.ManagedBy || identity.Labels[InstallationLabel] != expected.OwnershipLabels.InstallationID {
		return m.removeForeignRecoveryRecord(expected)
	}
	if recovery.provenObjectID == "" && !recovery.createSucceeded {
		return fmt.Errorf("automatic cleanup could not prove that owned sandbox %q came from the failed create command; creation recovery record retained", expected.ID)
	}
	if recovery.provenObjectID != "" && identity.ID != recovery.provenObjectID {
		return fmt.Errorf("automatic cleanup refused to delete sandbox %q because object identity changed from %s to %s; creation recovery record retained", expected.ID, recovery.provenObjectID, identity.ID)
	}
	return nil
}

func (m *Manager) removeForeignRecoveryRecord(expected Record) error {
	removeErr := m.Store.deleteSandboxGeneration(expected)
	foreignErr := fmt.Errorf("automatic cleanup did not delete same-name sandbox %q because its ownership labels did not match; creation recovery record removed", expected.ID)
	if removeErr != nil {
		return errors.Join(foreignErr, fmt.Errorf("remove creation recovery record: %w", removeErr))
	}
	return foreignErr
}

func (m *Manager) recordVerifiedRecoveryIdentity(expected Record, identity createdSandbox) error {
	_, err := m.Store.updateSandboxGeneration(expected, func(current *Record) error {
		current.OpenShellObjectID = identity.ID
		current.Workspace = identity.Workspace
		current.State = "creating"
		current.UpdatedAt = m.Now()
		current.LastRefreshAt = current.UpdatedAt
		return nil
	})
	return err
}

func (m *Manager) deleteRecoveredSandbox(ctx context.Context, expected Record) error {
	result, err := m.Runtime.Run(ctx, "--workspace", expected.Workspace, "sandbox", "delete", expected.ID)
	if err != nil && !isMissingSandbox(err, result) {
		return fmt.Errorf("automatic cleanup failed to delete sandbox %q; creation recovery record retained: %w", expected.ID, err)
	}
	if err := openshell.WaitSandboxDeletion(ctx, m.Runtime, result, expected.ID, "--workspace", expected.Workspace); err != nil {
		return err
	}
	if err := m.Store.deleteSandboxGeneration(expected); err != nil {
		return fmt.Errorf("sandbox %q was removed but remove creation recovery record: %w", expected.ID, err)
	}
	return nil
}

func baseImageForCreateOptions(opts CreateOptions) string {
	if image := strings.TrimSpace(opts.AgentImage); image != "" {
		return sandboxpkg.AgentImageRef(image, opts.BaseTag)
	}
	if opts.AWS {
		if opts.Codex {
			return sandboxpkg.CodexSandboxBaseImage
		}
		return sandboxpkg.AWSSandboxBaseImage
	}
	if opts.Codex {
		return sandboxpkg.CodexSandboxBaseImage
	}
	if strings.TrimSpace(opts.BaseTag) != "" {
		return sandboxpkg.AgentImageForTag(opts.BaseTag)
	}
	return ""
}

func selectedBaseImageForCreateOptions(opts CreateOptions) string {
	if image := baseImageForCreateOptions(opts); image != "" {
		return image
	}
	return sandboxpkg.DefaultSandboxBaseImage
}

func agentRuntimeForCreateOptions(opts CreateOptions) string {
	if opts.Codex {
		return "codex"
	}
	// Lite sandboxes run the native agent's lite-* commands.
	return sandboxpkg.RuntimeNative
}

func (m *Manager) printf(format string, args ...any) {
	if m.Stdout == nil {
		return
	}
	_, _ = fmt.Fprintf(m.Stdout, format, args...)
}

func (m *Manager) createOwnedSandbox(ctx context.Context, id, packagePath string, env, labels map[string]string) (openshell.Result, error) {
	if runtime, ok := m.Runtime.(sandboxOwnedCreator); ok {
		return runtime.CreateSandboxOwnedWithEnv(ctx, id, packagePath, env, labels)
	}
	return openshell.Result{}, errors.New("sandbox runtime cannot create a sandbox with immutable ownership labels")
}

type createdSandbox struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	Workspace string            `json:"workspace"`
	Phase     string            `json:"phase"`
	Labels    map[string]string `json:"labels"`
}

func parseCreatedSandbox(raw string) (createdSandbox, bool) {
	var value createdSandbox
	if json.Unmarshal([]byte(strings.TrimSpace(raw)), &value) == nil && value.Name != "" {
		return value, true
	}
	var wrapped struct {
		Sandbox createdSandbox `json:"sandbox"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(raw)), &wrapped) == nil && wrapped.Sandbox.Name != "" {
		return wrapped.Sandbox, true
	}
	return createdSandbox{}, false
}

func (m *Manager) activeGatewayIdentity() (string, string, error) {
	runtime, ok := m.Runtime.(managedGatewayIdentityProvider)
	if !ok {
		return "", "", errors.New("sandbox runtime has no managed gateway binding")
	}
	name, endpoint := runtime.ManagedGatewayIdentity()
	if strings.TrimSpace(name) == "" || strings.TrimSpace(endpoint) == "" {
		return "", "", errors.New("managed gateway identity is incomplete")
	}
	return name, endpoint, nil
}

func (m *Manager) allocateID(requested string) (string, error) {
	const maxAttempts = 32

	requested = strings.TrimSpace(requested)
	if requested != "" {
		if err := validateSandboxName(requested); err != nil {
			return "", err
		}
		if available, err := m.sandboxNameAvailable(requested); err != nil {
			return "", err
		} else if !available {
			return "", fmt.Errorf("sandbox name %q already exists in the local registry", requested)
		}
		return requested, nil
	}

	for range maxAttempts {
		id := m.IDGenerator()
		if id == "" {
			return "", errors.New("sandbox ID generator returned an empty name")
		}
		if len(id) > openshellSandboxNameMaxLength {
			return "", fmt.Errorf("generated sandbox name %q exceeds OpenShell maximum length %d", id, openshellSandboxNameMaxLength)
		}
		available, err := m.sandboxNameAvailable(id)
		if err != nil {
			return "", err
		}
		if available {
			return id, nil
		}
	}

	return "", fmt.Errorf("failed to generate a unique sandbox name after %d attempts", maxAttempts)
}

func validateSandboxName(name string) error {
	if name == "" {
		return errors.New("sandbox name cannot be empty")
	}
	if len(name) > openshellSandboxNameMaxLength {
		return fmt.Errorf("sandbox name %q exceeds OpenShell maximum length %d", name, openshellSandboxNameMaxLength)
	}
	if !sandboxNamePattern.MatchString(name) {
		return fmt.Errorf("sandbox name %q must contain only lowercase letters, digits, and hyphens, and must start and end with a letter or digit", name)
	}
	return nil
}

func (m *Manager) sandboxNameAvailable(id string) (bool, error) {
	if _, err := m.Store.GetSandbox(id); err != nil {
		if strings.Contains(err.Error(), "was not found in the local registry") {
			return true, nil
		}
		return false, err
	}
	return false, nil
}

func (m *Manager) Destroy(ctx context.Context, id string) error {
	record, err := m.Store.GetSandbox(id)
	if err != nil {
		return err
	}
	runtime, err := m.runtimeForRecord(record)
	if err != nil {
		return err
	}

	result, err := runtime.Run(ctx, "sandbox", "delete", id)
	if err != nil && !isMissingSandbox(err, result) {
		return &OpenShellError{Err: err, Output: combineOpenShellOutput(result)}
	}

	if err := openshell.WaitSandboxDeletion(ctx, runtime, result, id); err != nil {
		return err
	}
	return m.Store.DeleteSandbox(id)
}

func BuildVMLinkIndex(records []Record) map[string]string {
	index := make(map[string]string, len(records))
	for _, record := range records {
		vmID := strings.TrimSpace(record.LinkedVM)
		if vmID == "" {
			continue
		}
		index[vmID] = record.ID
	}
	return index
}

func (m *Manager) List(ctx context.Context) ([]View, error) {
	baseline, baselineIDs, err := m.sandboxListBaseline()
	if err != nil {
		return nil, err
	}
	liveSandboxes, output, err := m.listLiveSandboxes(ctx)
	if err != nil {
		return nil, err
	}

	now := m.Now()
	compat := m.Runtime.CurrentCompatibility()
	liveByKey := indexLiveSandboxes(liveSandboxes)
	recoveryCandidates, err := m.sandboxRecoveryCandidates(liveSandboxes, baselineIDs, now, compat)
	if err != nil {
		return nil, err
	}
	return m.reconcileSandboxList(baseline, baselineIDs, liveByKey, recoveryCandidates, output, now, compat)
}
func (m *Manager) Status(ctx context.Context, id string) (View, error) {
	record, err := m.Store.GetSandbox(id)
	if err != nil {
		return View{}, err
	}

	return m.refresh(ctx, record)
}

func (m *Manager) Info(ctx context.Context, id string) (View, error) {
	return m.Status(ctx, id)
}

func (m *Manager) refresh(ctx context.Context, record Record) (View, error) {
	runtime, err := m.runtimeForRecord(record)
	if err != nil {
		return View{}, err
	}
	workspace := strings.TrimSpace(record.Workspace)
	if workspace == "" {
		workspace = "default"
	}
	args := sandboxGetArgs(record, workspace)
	result, err := runtime.Run(ctx, args...)
	now := m.Now()
	view := View{
		Record:          record,
		OpenShellOutput: strings.TrimSpace(result.Stdout),
	}

	if err != nil {
		if isMissingSandbox(err, result) {
			return m.missingSandboxView(record, view, now)
		}
		return View{}, &OpenShellError{Err: err, Output: combineOpenShellOutput(result)}
	}

	identity, ok := parseCreatedSandbox(result.Stdout)
	if !validRefreshedSandboxIdentity(identity, ok, record.ID, workspace) {
		return View{}, errors.New("OpenShell sandbox get returned an invalid structured identity")
	}
	updated, err := m.Store.updateSandbox(record.ID, func(current *Record) error {
		return applyRefreshedSandboxIdentity(current, identity, now)
	})
	if err != nil {
		return View{}, err
	}

	view.Record = updated
	return view, nil
}

func sandboxGetArgs(record Record, workspace string) []string {
	args := make([]string, 0, 10)
	if record.GatewayName != "" && record.GatewayEndpoint != "" {
		args = append(args, "--gateway", record.GatewayName, "--gateway-endpoint", record.GatewayEndpoint)
	}
	return append(args, "--workspace", workspace, "sandbox", "get", record.ID, "--output", "json")
}

func (m *Manager) missingSandboxView(record Record, view View, now time.Time) (View, error) {
	updated, err := m.Store.updateSandbox(record.ID, func(current *Record) error {
		current.State = "missing"
		current.UpdatedAt = now
		current.LastRefreshAt = now
		return nil
	})
	if err != nil {
		return View{}, err
	}
	view.Record = updated
	view.Drifted = true
	return view, nil
}

func validRefreshedSandboxIdentity(identity createdSandbox, parsed bool, recordID, workspace string) bool {
	return parsed && identity.ID != "" && identity.Name == recordID && identity.Workspace == workspace && identity.Phase != ""
}

func applyRefreshedSandboxIdentity(current *Record, identity createdSandbox, now time.Time) error {
	if current.OpenShellObjectID != "" && identity.ID != current.OpenShellObjectID {
		return fmt.Errorf("sandbox %q object identity drifted: live object %s does not match recorded object %s", current.ID, identity.ID, current.OpenShellObjectID)
	}
	if current.OwnershipLabels.ManagedBy != "" && identity.Labels[ManagedByLabel] != current.OwnershipLabels.ManagedBy {
		return fmt.Errorf("sandbox %q managed-by ownership label drifted", current.ID)
	}
	if current.OwnershipLabels.InstallationID != "" && identity.Labels[InstallationLabel] != current.OwnershipLabels.InstallationID {
		return fmt.Errorf("sandbox %q installation ownership label drifted", current.ID)
	}
	current.OpenShellObjectID = identity.ID
	current.Workspace = identity.Workspace
	current.State = strings.ToLower(identity.Phase)
	current.UpdatedAt = now
	current.LastRefreshAt = now
	return nil
}

func deriveState(stdout string) string {
	lower := strings.ToLower(stdout)
	switch {
	case strings.Contains(lower, "running"):
		return "running"
	case strings.Contains(lower, "ready"):
		return "ready"
	case strings.Contains(lower, "created"):
		return "created"
	case strings.Contains(lower, "stopped"):
		return "stopped"
	default:
		return "unknown"
	}
}

func isMissingSandbox(err error, result openshell.Result) bool {
	combined := strings.ToLower(err.Error() + " " + result.Stdout + " " + result.Stderr)
	return strings.Contains(combined, "sandbox not found") ||
		strings.Contains(combined, "sandbox was not found") ||
		strings.Contains(combined, "no sandbox")
}

func platformForCompat(compat openshell.Compatibility) string {
	host := runtime.GOOS + "-" + runtime.GOARCH
	if _, ok := compat.Assets[host]; ok {
		return host
	}
	return host
}

func combineOpenShellOutput(result openshell.Result) string {
	parts := make([]string, 0, 2)
	if text := strings.TrimSpace(result.Stdout); text != "" {
		parts = append(parts, text)
	}
	if text := strings.TrimSpace(result.Stderr); text != "" {
		parts = append(parts, text)
	}
	return strings.Join(parts, "\n")
}

func (m *Manager) listLiveSandboxes(ctx context.Context) ([]liveSandbox, string, error) {
	result, err := openshell.ListSandboxes(ctx, m.Runtime)
	output := strings.TrimSpace(result.Stdout)
	if err != nil {
		return nil, output, &OpenShellError{Err: err, Output: combineOpenShellOutput(result)}
	}

	sandboxes, parseErr := parseLiveSandboxes(result.Stdout)
	if parseErr != nil {
		return nil, output, parseErr
	}
	return sandboxes, output, nil
}

func parseLiveSandboxes(stdout string) ([]liveSandbox, error) {
	raw := strings.TrimSpace(stripANSI(stdout))
	if raw == "" {
		return nil, errors.New("OpenShell sandbox list returned empty structured output")
	}
	var values []createdSandbox
	if err := json.Unmarshal([]byte(raw), &values); err != nil {
		var wrapped struct {
			Sandboxes []createdSandbox `json:"sandboxes"`
		}
		if wrappedErr := json.Unmarshal([]byte(raw), &wrapped); wrappedErr != nil || wrapped.Sandboxes == nil {
			return nil, fmt.Errorf("parse OpenShell sandbox list JSON: %w", err)
		}
		values = wrapped.Sandboxes
	}
	sandboxes := make([]liveSandbox, 0, len(values))
	seenKeys := make(map[sandboxInventoryKey]struct{}, len(values))
	seenObjectIDs := make(map[string]sandboxInventoryKey, len(values))
	for _, value := range values {
		if value.Name == "" || value.ID == "" || value.Workspace == "" || value.Phase == "" {
			return nil, errors.New("OpenShell sandbox list returned an incomplete sandbox identity")
		}
		key := sandboxInventoryKey{Workspace: value.Workspace, Name: value.Name}
		if _, duplicate := seenKeys[key]; duplicate {
			return nil, fmt.Errorf("OpenShell sandbox list returned duplicate sandbox %q in workspace %q", value.Name, value.Workspace)
		}
		if previous, duplicate := seenObjectIDs[value.ID]; duplicate {
			return nil, fmt.Errorf("OpenShell sandbox list returned object ID %q for both %q/%q and %q/%q", value.ID, previous.Workspace, previous.Name, value.Workspace, value.Name)
		}
		seenKeys[key] = struct{}{}
		seenObjectIDs[value.ID] = key
		sandboxes = append(sandboxes, liveSandbox{
			ID:        value.Name,
			ObjectID:  value.ID,
			Workspace: value.Workspace,
			State:     strings.ToLower(value.Phase),
			Labels:    value.Labels,
		})
	}
	return sandboxes, nil
}

func stripANSI(text string) string {
	return ansiEscapePattern.ReplaceAllString(text, "")
}

// SetRelayPID updates only daemon metadata, never a stale copy of the link.
func (s *Store) SetRelayPID(expected Record, pid int) error {
	_, err := s.updateSandbox(expected.ID, func(current *Record) error {
		if current.OpenShellObjectID != expected.OpenShellObjectID || current.LinkedVM != expected.LinkedVM {
			return fmt.Errorf("relay link changed")
		}
		if pid == 0 && expected.RelayPID != 0 && current.RelayPID != expected.RelayPID {
			return nil
		}
		current.RelayPID = pid
		return nil
	})
	return err
}
