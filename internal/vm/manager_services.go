// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vm

import (
	"context"
	"fmt"
	"strings"
)

func (m *Manager) ServicesStatus(ctx context.Context, id string) (ServiceLifecycleStatus, error) {
	return m.runServiceLifecycle(ctx, id, func(ctx context.Context, controller ServiceLifecycleController, opts ServiceLifecycleOptions) (ServiceLifecycleStatus, error) {
		return controller.ObserveServices(ctx, opts)
	})
}

func (m *Manager) ServicesStart(ctx context.Context, id string) (ServiceLifecycleStatus, error) {
	return m.runServiceLifecycle(ctx, id, func(ctx context.Context, controller ServiceLifecycleController, opts ServiceLifecycleOptions) (ServiceLifecycleStatus, error) {
		return controller.StartServices(ctx, opts)
	})
}

func (m *Manager) ServicesStop(ctx context.Context, id string) (ServiceLifecycleStatus, error) {
	return m.runServiceLifecycle(ctx, id, func(ctx context.Context, controller ServiceLifecycleController, opts ServiceLifecycleOptions) (ServiceLifecycleStatus, error) {
		return controller.StopServices(ctx, opts)
	})
}

func (m *Manager) ServicesRestart(ctx context.Context, id string) (ServiceLifecycleStatus, error) {
	return m.runServiceLifecycle(ctx, id, func(ctx context.Context, controller ServiceLifecycleController, opts ServiceLifecycleOptions) (ServiceLifecycleStatus, error) {
		return controller.RestartServices(ctx, opts)
	})
}

type serviceLifecycleOperation func(context.Context, ServiceLifecycleController, ServiceLifecycleOptions) (ServiceLifecycleStatus, error)

func (m *Manager) runServiceLifecycle(ctx context.Context, id string, operation serviceLifecycleOperation) (ServiceLifecycleStatus, error) {
	if m == nil || m.Store == nil {
		err := fmt.Errorf("store is required")
		return serviceLifecycleManagerFailure(id, err), err
	}
	if m.ServiceController == nil {
		err := fmt.Errorf("service lifecycle controller is required")
		return serviceLifecycleManagerFailure(id, err), err
	}
	record, err := m.Store.Get(id)
	if err != nil {
		return serviceLifecycleManagerFailure(id, err), err
	}
	platform := strings.TrimSpace(record.ServicePlatform)
	if platform == "" {
		platform = strings.TrimSpace(record.OS)
	}
	if platform == "" {
		err = fmt.Errorf("VM %q does not record a NOCA service platform", id)
		status := serviceLifecycleManagerFailure(id, err)
		if strings.TrimSpace(record.DisplayName) != "" {
			status.VM = record.DisplayName
		}
		return status, err
	}
	port := record.Port
	if port <= 0 && record.Kind != KindLocal {
		port = defaultSSHPort
	}
	if ctx == nil {
		ctx = context.Background()
	}
	status, err := operation(ctx, m.ServiceController, ServiceLifecycleOptions{
		ServiceAuthToken:  record.ServiceAuthToken,
		SecureCredentials: m.Store.Secrets != nil,
		Connection: SSHConnectionInfo{
			Local: record.Kind == KindLocal,
			Host:  record.Address, Port: port, Username: record.Username, Password: record.Password,
		},
		Platform: platform,
	})
	status.VM = record.DisplayName
	if strings.TrimSpace(status.VM) == "" {
		status.VM = record.ID
	}
	status = normalizeServiceLifecycleError(status, err)
	return status, err
}

func serviceLifecycleManagerFailure(id string, err error) ServiceLifecycleStatus {
	status := ServiceLifecycleStatus{VM: strings.TrimSpace(id), State: ServiceStateError, Services: []ServiceProcessStatus{}}
	if err != nil {
		status.Error = err.Error()
	}
	return status
}

func normalizeServiceLifecycleError(status ServiceLifecycleStatus, err error) ServiceLifecycleStatus {
	if err != nil {
		if status.State == "" {
			status.State = ServiceStateError
		}
		if status.Services == nil {
			status.Services = []ServiceProcessStatus{}
		}
		if status.Error == "" {
			status.Error = err.Error()
		}
	}
	return status
}
