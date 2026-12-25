// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vm

import "time"

type Kind string

const (
	KindMultipass Kind = "multipass"
	KindBYOVM     Kind = "byovm"
	KindLocal     Kind = "local"
)

type Status string

const (
	StatusReady       Status = "ready"
	StatusStopped     Status = "stopped"
	StatusUnreachable Status = "unreachable"
)

type ServiceTransport string

const (
	ServiceTransportHTTPS ServiceTransport = "https"
)

type ServiceLifecycleState string

const (
	ServiceStateRunning     ServiceLifecycleState = "running"
	ServiceStateDegraded    ServiceLifecycleState = "degraded"
	ServiceStatePartial     ServiceLifecycleState = "partial"
	ServiceStateStopped     ServiceLifecycleState = "stopped"
	ServiceStateConflict    ServiceLifecycleState = "conflict"
	ServiceStateUnreachable ServiceLifecycleState = "unreachable"
	ServiceStateError       ServiceLifecycleState = "error"
)

type ServiceProcessStatus struct {
	Name           string `json:"name"`
	Port           int    `json:"port"`
	ProcessID      int    `json:"process_id,omitempty"`
	ExecutablePath string `json:"executable_path,omitempty"`
	Listening      bool   `json:"listening"`
	Owned          bool   `json:"owned"`
	Live           bool   `json:"live"`
	Ready          bool   `json:"ready"`
	Diagnostic     string `json:"diagnostic,omitempty"`
}

type ServiceLifecycleStatus struct {
	VM          string                 `json:"vm,omitempty"`
	Platform    string                 `json:"platform"`
	Version     string                 `json:"version,omitempty"`
	ActiveStage string                 `json:"active_stage,omitempty"`
	State       ServiceLifecycleState  `json:"state"`
	Services    []ServiceProcessStatus `json:"services"`
	Diagnostic  string                 `json:"diagnostic,omitempty"`
	Error       string                 `json:"error,omitempty"`
}

type MultipassDetails struct {
	InstanceName string `yaml:"instance_name"`
	CPUs         int    `yaml:"cpus"`
	Memory       string `yaml:"memory"`
	Disk         string `yaml:"disk"`
}

type Record struct {
	CredentialRef       string            `yaml:"credential_ref,omitempty"`
	ID                  string            `yaml:"id"`
	Kind                Kind              `yaml:"kind"`
	DisplayName         string            `yaml:"display_name"`
	Address             string            `yaml:"address"`
	Port                int               `yaml:"port"`
	Username            string            `yaml:"username"`
	Password            string            `yaml:"password"`
	DesktopType         string            `yaml:"desktop_type,omitempty"`
	DesktopHost         string            `yaml:"desktop_host,omitempty"`
	DesktopPort         int               `yaml:"desktop_port,omitempty"`
	DesktopPassword     string            `yaml:"desktop_password,omitempty"`
	DesktopWebURL       string            `yaml:"desktop_web_url,omitempty"`
	ServiceAuthToken    string            `yaml:"service_auth_token,omitempty"`
	ServicePlatform     string            `yaml:"service_platform,omitempty"`
	NOCAServicesVersion string            `yaml:"noca_services_version,omitempty"`
	ServiceTransport    ServiceTransport  `yaml:"service_transport,omitempty"`
	WindowsPythonPath   string            `yaml:"windows_python_path,omitempty"`
	OS                  string            `yaml:"os"`
	Status              Status            `yaml:"status"`
	CreatedAt           time.Time         `yaml:"created_at"`
	UpdatedAt           time.Time         `yaml:"updated_at"`
	Multipass           *MultipassDetails `yaml:"multipass,omitempty"`
}

type CreateProgressKind string

const (
	CreateProgressMilestone CreateProgressKind = "milestone"
	CreateProgressDetail    CreateProgressKind = "detail"
	CreateProgressStart     CreateProgressKind = "start"
	CreateProgressFinish    CreateProgressKind = "finish"
	CreateProgressStatistic CreateProgressKind = "statistic"
)

type CreateProgressStage string

const (
	CreateProgressStageCheckMultipass   CreateProgressStage = "check_multipass"
	CreateProgressStagePrepareCloudInit CreateProgressStage = "prepare_cloud_init"
	CreateProgressStageLaunchVM         CreateProgressStage = "launch_vm"
	CreateProgressStageProvisionGuest   CreateProgressStage = "provision_guest"
	CreateProgressStageDeployServices   CreateProgressStage = "deploy_services"
	CreateProgressStageCloneVM          CreateProgressStage = "clone_vm"
	CreateProgressStageDiscoverIP       CreateProgressStage = "discover_ip"
	CreateProgressStageValidateSSH      CreateProgressStage = "validate_ssh"
	CreateProgressStageSaveRegistry     CreateProgressStage = "save_registry"
	CreateProgressStageCleanupVM        CreateProgressStage = "cleanup_vm"
)

type CreateProgressEvent struct {
	Kind    CreateProgressKind
	Stage   CreateProgressStage
	Message string
}

type CreateProgressFunc func(CreateProgressEvent)

type CreateOptions struct {
	NOCAServicesVersion string
	Progress            CreateProgressFunc
}

type AddProgressFunc func(string)

type AddOptions struct {
	Kind                Kind
	DisplayName         string
	Address             string
	Port                int
	Username            string
	Password            string
	OS                  string
	InstanceName        string
	NOCAServicesVersion string
	Verbose             bool
	Progress            AddProgressFunc
}
