// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vm

import (
	"context"
	"fmt"
	"strings"
	"time"

	"ansy/oca/internal/strutil"
)

type addProgressReporter func(string)

type vmAddWorkflow struct {
	manager                  *Manager
	opts                     AddOptions
	progress                 addProgressReporter
	detail                   addProgressReporter
	requestedServicesVersion string
	address                  string
	multipassDetails         *MultipassDetails
	totalSteps               int
	now                      time.Time
}

func newAddReporters(opts AddOptions) (addProgressReporter, addProgressReporter) {
	progress := func(message string) {
		if opts.Progress != nil {
			opts.Progress(message)
		}
	}
	detail := func(message string) {
		if opts.Verbose && opts.Progress != nil {
			opts.Progress("  [detail] " + message)
		}
	}
	return progress, detail
}

func (m *Manager) prepareAddManager() error {
	if m == nil {
		return fmt.Errorf("manager is required")
	}
	if m.Store == nil {
		return fmt.Errorf("store is required")
	}
	if m.Now == nil {
		m.Now = time.Now
	}
	return nil
}

func newVMAddWorkflow(m *Manager, opts AddOptions, progress, detail addProgressReporter) *vmAddWorkflow {
	return &vmAddWorkflow{
		manager:                  m,
		opts:                     opts,
		progress:                 progress,
		detail:                   detail,
		requestedServicesVersion: strings.TrimSpace(opts.NOCAServicesVersion),
		address:                  opts.Address,
		totalSteps:               addTotalSteps(opts.Kind),
	}
}

func addTotalSteps(kind Kind) int {
	if kind == KindBYOVM || kind == KindLocal {
		return 5
	}
	return 3
}

func (w *vmAddWorkflow) run(ctx context.Context) (Record, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if w.opts.Kind == KindLocal {
		release, err := w.manager.Store.reserveLocalAdd(ctx)
		if err != nil {
			return Record{}, err
		}
		defer release()
	}
	if err := w.initialize(ctx); err != nil {
		return Record{}, err
	}
	if w.opts.Kind == KindBYOVM || w.opts.Kind == KindLocal {
		return w.addBYOVM(ctx)
	}
	return w.addDesktopVM(ctx)
}

func (w *vmAddWorkflow) initialize(ctx context.Context) error {
	if err := w.manager.Store.EnsureNameAvailable(w.opts.DisplayName, ""); err != nil {
		return err
	}
	if w.opts.Kind == KindLocal {
		if err := w.initializeLocal(); err != nil {
			return err
		}
		w.progress("[1/5] Using the local machine (SSH bypassed)")
		w.now = w.manager.Now()
		return nil
	}
	if w.manager.Validator == nil {
		return fmt.Errorf("validator is required")
	}
	if err := w.resolveMultipassTarget(ctx); err != nil {
		return err
	}

	w.progress(fmt.Sprintf("[1/%d] Validating SSH connectivity to %s:%d", w.totalSteps, w.address, w.opts.Port))
	if err := w.manager.Validator.Validate(ctx, w.address, w.opts.Port, w.opts.Username, w.opts.Password); err != nil {
		return err
	}
	w.progress("[OK] SSH connectivity validated")
	w.now = w.manager.Now()
	return nil
}

func (w *vmAddWorkflow) resolveMultipassTarget(ctx context.Context) error {
	if w.opts.Kind != KindMultipass {
		return nil
	}
	if w.manager.Multipass == nil {
		return fmt.Errorf("multipass client is required")
	}
	if w.opts.InstanceName == "" {
		return fmt.Errorf("multipass vm add requires an instance name")
	}
	info, err := w.manager.Multipass.Info(ctx, w.opts.InstanceName)
	if err != nil {
		return err
	}
	w.address = info.IPv4
	w.multipassDetails = &MultipassDetails{InstanceName: w.opts.InstanceName}
	return nil
}

func (w *vmAddWorkflow) addBYOVM(ctx context.Context) (Record, error) {
	serviceAuthToken := randomSecret(defaultServiceAuthTokenLen)
	if err := w.validateServiceDependencies(); err != nil {
		return Record{}, err
	}

	connection := w.connection()
	if w.opts.Kind == KindLocal {
		w.progress("[2/5] Detecting local platform")
	} else {
		w.progress("[2/5] Detecting target platform over SSH")
	}
	platform, err := w.manager.PlatformDetector.Detect(ctx, connection)
	if err != nil {
		return Record{}, err
	}
	w.progress(fmt.Sprintf("[OK] Target platform detected: %s", platform))
	if isMacOSServicePlatform(platform) {
		w.progress(macOSPermissionsNotice)
	}
	serviceTLS, err := generateServiceTLSMaterial(w.address, w.manager.Now())
	if err != nil {
		return Record{}, fmt.Errorf("generate service TLS certificate: %w", err)
	}

	active, checked, err := w.refreshActiveServices(ctx, connection, platform, serviceAuthToken, serviceTLS)
	if err != nil {
		return Record{}, err
	}
	if active {
		record := w.serviceRecord(platform, serviceAuthToken, "")
		return w.registerServiceRecord(record, serviceTLS)
	}
	return w.deployServices(ctx, connection, platform, serviceAuthToken, serviceTLS, checked)
}

func (w *vmAddWorkflow) validateServiceDependencies() error {
	if w.manager.PlatformDetector == nil {
		return fmt.Errorf("platform detector is required")
	}
	if w.manager.ServicePackages == nil {
		return fmt.Errorf("service packages manager is required")
	}
	if w.manager.ServiceInstaller == nil {
		return fmt.Errorf("service installer is required")
	}
	return nil
}

func (w *vmAddWorkflow) refreshActiveServices(ctx context.Context, connection SSHConnectionInfo, platform, serviceAuthToken string, serviceTLS *ServiceTLSMaterial) (bool, bool, error) {
	if isRequestedDevelopmentServiceVersion(w.requestedServicesVersion) {
		return false, false, nil
	}
	if w.manager.ServiceStatusChecker == nil {
		return false, false, nil
	}
	w.progress(fmt.Sprintf("[3/5] Checking NOCA services status on %s", w.targetDescription()))
	active, err := w.manager.ServiceStatusChecker.ServicesActive(ctx, ServiceStatusOptions{
		Connection: connection,
		Platform:   platform,
	})
	if err != nil {
		return false, true, fmt.Errorf("check NOCA services status: %w", err)
	}
	if !active {
		w.progress("[OK] NOCA services are not currently running; deployment required")
		return false, true, nil
	}
	w.progress("[OK] NOCA services are already running; refreshing service auth token")
	refresher, ok := w.manager.ServiceInstaller.(ServiceAuthRefresher)
	if !ok {
		return false, true, fmt.Errorf("service installer does not support refreshing NOCA service auth")
	}
	err = refresher.RefreshServiceAuth(ctx, ServiceAuthOptions{
		SecureCredentials: w.manager.Store.Secrets != nil,
		Connection:        connection,
		Platform:          platform,
		ServiceAuthToken:  serviceAuthToken,
		ServiceTLS:        serviceTLS,
		Progress:          w.serviceProgress(),
	})
	return err == nil, true, err
}

func (w *vmAddWorkflow) deployServices(ctx context.Context, connection SSHConnectionInfo, platform, serviceAuthToken string, serviceTLS *ServiceTLSMaterial, statusChecked bool) (Record, error) {
	if w.requestedServicesVersion == "" {
		w.requestedServicesVersion = "latest"
	}
	w.detail(fmt.Sprintf("Requested NOCA services version: %s", w.requestedServicesVersion))
	w.reportServiceResolutionStart(platform, statusChecked)
	ref, err := ensureServicePackage(ctx, w.manager.ServicePackages, platform, w.requestedServicesVersion, w.serviceProgress())
	if err != nil {
		return Record{}, err
	}
	w.reportResolvedServicePackage(ref, statusChecked)
	w.reportServiceInstallStart(ref, statusChecked)
	if err := w.manager.ServiceInstaller.Install(ctx, InstallOptions{
		SecureCredentials: w.manager.Store.Secrets != nil,
		Connection:        connection,
		Package:           ref,
		ServiceAuthToken:  serviceAuthToken,
		ServiceTLS:        serviceTLS,
		Progress:          w.serviceProgress(),
	}); err != nil {
		return Record{}, err
	}
	if statusChecked {
		w.progress("[OK] NOCA services package deployed")
	} else {
		w.progress("[OK] NOCA services package installed")
	}
	record := w.serviceRecord(platform, serviceAuthToken, ref.Version)
	return w.registerServiceRecord(record, serviceTLS)
}

func (w *vmAddWorkflow) reportServiceResolutionStart(platform string, statusChecked bool) {
	if statusChecked {
		w.progress(fmt.Sprintf("[4/5] Deploying NOCA services package (platform=%s, version=%s)", platform, w.requestedServicesVersion))
		w.progress("  - Resolving NOCA services package")
		return
	}
	w.progress(fmt.Sprintf("[3/5] Resolving NOCA services package (platform=%s, version=%s)", platform, w.requestedServicesVersion))
}

func (w *vmAddWorkflow) reportResolvedServicePackage(ref ServicePackageRef, statusChecked bool) {
	if statusChecked {
		w.progress(fmt.Sprintf("  - NOCA services package resolved: %s", ref.FileName))
	} else {
		w.progress(fmt.Sprintf("[OK] NOCA services package resolved: %s", ref.FileName))
	}
	w.detail(fmt.Sprintf("Resolved NOCA services version: %s", ref.Version))
	w.detail(fmt.Sprintf("NOCA services package cache path: %s", ref.LocalPath))
}

func (w *vmAddWorkflow) reportServiceInstallStart(ref ServicePackageRef, statusChecked bool) {
	if statusChecked {
		w.progress(fmt.Sprintf("  - Installing NOCA services package on %s", w.targetDescription()))
	} else {
		w.progress(fmt.Sprintf("[4/5] Installing NOCA services package on %s", w.targetDescription()))
	}
	w.detail(fmt.Sprintf("Installing package %s from %s", ref.FileName, ref.LocalPath))
}

func (w *vmAddWorkflow) serviceProgress() func(string) {
	return func(message string) {
		w.progress("  - " + message)
	}
}

func (w *vmAddWorkflow) connection() SSHConnectionInfo {
	return SSHConnectionInfo{
		Local:    w.opts.Kind == KindLocal,
		Host:     w.address,
		Port:     w.opts.Port,
		Username: w.opts.Username,
		Password: w.opts.Password,
	}
}

func (w *vmAddWorkflow) serviceRecord(platform, serviceAuthToken, version string) Record {
	return Record{
		ID:                  w.opts.DisplayName,
		Kind:                w.opts.Kind,
		DisplayName:         w.opts.DisplayName,
		Address:             w.address,
		Port:                w.opts.Port,
		Username:            w.opts.Username,
		Password:            w.opts.Password,
		ServiceAuthToken:    serviceAuthToken,
		ServicePlatform:     platform,
		NOCAServicesVersion: version,
		ServiceTransport:    ServiceTransportHTTPS,
		OS:                  platform,
		Status:              StatusReady,
		CreatedAt:           w.now,
		UpdatedAt:           w.now,
	}
}

func (w *vmAddWorkflow) registerServiceRecord(record Record, serviceTLS *ServiceTLSMaterial) (Record, error) {
	w.progress(fmt.Sprintf("[5/5] Registering VM %s", record.DisplayName))
	if serviceTLS != nil {
		if err := saveServiceTLSCA(record.ID, serviceTLS.CACertificate); err != nil {
			return Record{}, err
		}
	}
	if err := w.manager.Store.Upsert(record); err != nil {
		return Record{}, err
	}
	w.progress(fmt.Sprintf("[OK] VM %s registered", record.DisplayName))
	return record, nil
}

func (w *vmAddWorkflow) addDesktopVM(ctx context.Context) (Record, error) {
	if w.manager.DesktopProvisioner == nil {
		return Record{}, fmt.Errorf("desktop provisioner is required")
	}
	if w.opts.Kind == KindMultipass {
		w.progress("[note] vm add --kind=multipass only provisions desktop access; use --kind=byovm to deploy NOCA services")
	}
	w.progress(fmt.Sprintf("[2/%d] Provisioning desktop access on %s:%d", w.totalSteps, w.address, w.opts.Port))
	provisioned, err := w.manager.DesktopProvisioner.Provision(ctx, AddOptions{
		Kind:         w.opts.Kind,
		DisplayName:  w.opts.DisplayName,
		Address:      w.address,
		Port:         w.opts.Port,
		Username:     w.opts.Username,
		Password:     w.opts.Password,
		OS:           w.opts.OS,
		InstanceName: w.opts.InstanceName,
		Verbose:      w.opts.Verbose,
		Progress:     w.opts.Progress,
	})
	if err != nil {
		return Record{}, err
	}
	w.progress("[OK] Desktop access provisioned")
	record := w.desktopRecord(provisioned)
	w.progress(fmt.Sprintf("[3/%d] Registering VM %s", w.totalSteps, record.DisplayName))
	if err := w.manager.Store.Upsert(record); err != nil {
		return Record{}, err
	}
	w.progress(fmt.Sprintf("[OK] VM %s registered", record.DisplayName))
	return record, nil
}

func (w *vmAddWorkflow) desktopRecord(provisioned DesktopProvisionResult) Record {
	return Record{
		ID:              w.opts.DisplayName,
		Kind:            w.opts.Kind,
		DisplayName:     w.opts.DisplayName,
		Address:         w.address,
		Port:            w.opts.Port,
		Username:        w.opts.Username,
		Password:        w.opts.Password,
		DesktopType:     provisioned.DesktopType,
		DesktopHost:     provisioned.DesktopHost,
		DesktopPort:     provisioned.DesktopPort,
		DesktopPassword: provisioned.DesktopPassword,
		DesktopWebURL:   desktopWebURLForKind(w.opts.Kind, w.opts.DisplayName, provisioned.DesktopHost),
		OS:              strutil.FirstNonEmpty(provisioned.OS, w.opts.OS),
		Status:          StatusReady,
		CreatedAt:       w.now,
		UpdatedAt:       w.now,
		Multipass:       w.multipassDetails,
	}
}

func ensureServicePackage(ctx context.Context, packages ServicePackageEnsurer, platform, version string, progress ServicePackageProgressFunc) (ServicePackageRef, error) {
	if progressive, ok := packages.(ProgressServicePackageEnsurer); ok {
		return progressive.EnsureWithProgress(ctx, platform, version, progress)
	}
	return packages.Ensure(ctx, platform, version)
}

func (w *vmAddWorkflow) targetDescription() string {
	if w.opts.Kind == KindLocal {
		return "this machine"
	}
	return fmt.Sprintf("%s:%d", w.address, w.opts.Port)
}
