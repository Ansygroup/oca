// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sandbox

import (
	"fmt"
	"time"

	"ansy/oca/internal/openshell"
)

func (m *Manager) sandboxListBaseline() ([]Record, map[string]struct{}, error) {
	baseline, err := m.Store.ListSandboxes()
	if err != nil {
		return nil, nil, err
	}
	baselineIDs := make(map[string]struct{}, len(baseline))
	for _, record := range baseline {
		if _, err := m.runtimeForRecord(record); err != nil {
			return nil, nil, err
		}
		baselineIDs[record.ID] = struct{}{}
	}
	return baseline, baselineIDs, nil
}

func (m *Manager) sandboxRecoveryCandidates(liveSandboxes []liveSandbox, baselineIDs map[string]struct{}, now time.Time, compat openshell.Compatibility) ([]Record, error) {
	installationID, installationErr := ReadInstallationID()
	gatewayName, gatewayEndpoint := "", ""
	recoveryCandidates := make([]Record, 0, len(liveSandboxes))
	for _, live := range liveSandboxes {
		if !sandboxEligibleForRecovery(live, baselineIDs, installationID, installationErr) {
			continue
		}
		if gatewayName == "" {
			var err error
			gatewayName, gatewayEndpoint, err = m.activeGatewayIdentity()
			if err != nil {
				return nil, fmt.Errorf("recover managed sandbox gateway binding: %w", err)
			}
		}
		recoveryCandidates = append(recoveryCandidates, recoveredSandboxRecord(live, installationID, gatewayName, gatewayEndpoint, now, compat))
	}
	return recoveryCandidates, nil
}

func sandboxEligibleForRecovery(live liveSandbox, baselineIDs map[string]struct{}, installationID string, installationErr error) bool {
	if _, trackedAtStart := baselineIDs[live.ID]; trackedAtStart {
		return false
	}
	return installationErr == nil &&
		live.Workspace == "default" &&
		live.Labels[ManagedByLabel] == ManagedByValue &&
		live.Labels[InstallationLabel] == installationID
}

func recoveredSandboxRecord(live liveSandbox, installationID, gatewayName, gatewayEndpoint string, now time.Time, compat openshell.Compatibility) Record {
	return Record{
		ID:                live.ID,
		Mode:              "managed",
		CreatedAt:         now,
		UpdatedAt:         now,
		NOCAVersion:       compat.NOCAVersion,
		OpenShellVersion:  compat.OpenShellVersion,
		HostPlatform:      platformForCompat(compat),
		State:             live.State,
		LastRefreshAt:     now,
		OpenShellObjectID: live.ObjectID,
		Workspace:         live.Workspace,
		GatewayName:       gatewayName,
		GatewayEndpoint:   gatewayEndpoint,
		InstallationID:    installationID,
		OwnershipLabels: OwnershipLabelSnapshot{
			ManagedBy:      ManagedByValue,
			InstallationID: installationID,
		},
	}
}

func indexLiveSandboxes(liveSandboxes []liveSandbox) map[sandboxInventoryKey]liveSandbox {
	liveByKey := make(map[sandboxInventoryKey]liveSandbox, len(liveSandboxes))
	for _, live := range liveSandboxes {
		liveByKey[inventoryKeyForLiveSandbox(live)] = live
	}
	return liveByKey
}

func (m *Manager) reconcileSandboxList(baseline []Record, baselineIDs map[string]struct{}, liveByKey map[sandboxInventoryKey]liveSandbox, recoveryCandidates []Record, output string, now time.Time, compat openshell.Compatibility) ([]View, error) {
	views := make([]View, 0, len(baseline)+len(recoveryCandidates))
	err := m.Store.updateRegistry(func(current []Record) ([]Record, error) {
		current, views = reconcileSandboxRecords(current, baselineIDs, liveByKey, recoveryCandidates, output, now, compat, views)
		return current, nil
	})
	if err != nil {
		return nil, err
	}
	return views, nil
}

func reconcileSandboxRecords(current []Record, baselineIDs map[string]struct{}, liveByKey map[sandboxInventoryKey]liveSandbox, recoveryCandidates []Record, output string, now time.Time, compat openshell.Compatibility, views []View) ([]Record, []View) {
	currentIDs := make(map[string]struct{}, len(current)+len(recoveryCandidates))
	for idx := range current {
		currentIDs[current[idx].ID] = struct{}{}
		if _, existedAtStart := baselineIDs[current[idx].ID]; !existedAtStart {
			continue
		}
		matched := refreshSandboxRecord(&current[idx], liveByKey, now, compat)
		views = append(views, View{Record: current[idx], OpenShellOutput: output, Drifted: !matched})
	}
	return appendRecoveryCandidates(current, currentIDs, recoveryCandidates, output, views)
}

func refreshSandboxRecord(record *Record, liveByKey map[sandboxInventoryKey]liveSandbox, now time.Time, compat openshell.Compatibility) bool {
	live, exists := liveByKey[inventoryKeyForRecord(*record)]
	matched := exists && liveSandboxMatchesRecord(live, *record)
	if matched {
		record.State = live.State
		if record.OpenShellObjectID == "" {
			record.OpenShellObjectID = live.ObjectID
		}
		if record.Workspace == "" {
			record.Workspace = live.Workspace
		}
	} else {
		record.State = "missing"
	}
	record.UpdatedAt = now
	record.LastRefreshAt = now
	if record.OpenShellVersion == "" {
		record.OpenShellVersion = compat.OpenShellVersion
	}
	if record.HostPlatform == "" {
		record.HostPlatform = platformForCompat(compat)
	}
	return matched
}

func appendRecoveryCandidates(current []Record, currentIDs map[string]struct{}, recoveryCandidates []Record, output string, views []View) ([]Record, []View) {
	for _, record := range recoveryCandidates {
		if _, exists := currentIDs[record.ID]; exists {
			continue
		}
		current = append(current, record)
		currentIDs[record.ID] = struct{}{}
		views = append(views, View{Record: record, OpenShellOutput: output, Drifted: true})
	}
	return current, views
}
