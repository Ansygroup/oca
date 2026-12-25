// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package managedgateway

import (
	"strings"
	"testing"

	"ansy/oca/internal/operationjournal"
)

func TestLoadDestroyOperationRejectsWrongEnvelope(t *testing.T) {
	for _, test := range []struct {
		name   string
		action string
		phase  string
	}{
		{name: "wrong action", action: "start", phase: destroyOperationPhase},
		{name: "wrong phase", action: destroyOperationAction, phase: "service"},
	} {
		t.Run(test.name, func(t *testing.T) {
			manifest := testOwnedManifest(t, "darwin")
			manifest.Lifecycle = LifecycleDestroying
			manifest.DestroyStage = DestroyStageState
			resourceID, err := destroyOperationResourceID()
			if err != nil {
				t.Fatal(err)
			}
			record, err := operationjournal.NewRecord(
				destroyOperationResourceKind,
				resourceID,
				test.action,
				test.phase,
				destroyOperationPayload{Manifest: manifest},
			)
			if err != nil {
				t.Fatal(err)
			}
			if err := destroyOperationStore().Create(record); err != nil {
				t.Fatal(err)
			}
			if _, err := LoadDestroyOperation(); err == nil || !strings.Contains(err.Error(), "does not describe final destruction") {
				t.Fatalf("LoadDestroyOperation() error = %v", err)
			}
		})
	}
}

func TestLoadDestroyOperationRejectsPayloadForAnotherRoot(t *testing.T) {
	manifest := testOwnedManifest(t, "darwin")
	manifest.Lifecycle = LifecycleDestroying
	manifest.DestroyStage = DestroyStageState
	resourceID, err := destroyOperationResourceID()
	if err != nil {
		t.Fatal(err)
	}
	manifest.GatewayRootHash = strings.Repeat("f", 64)
	record, err := operationjournal.NewRecord(
		destroyOperationResourceKind,
		resourceID,
		destroyOperationAction,
		destroyOperationPhase,
		destroyOperationPayload{Manifest: manifest},
	)
	if err != nil {
		t.Fatal(err)
	}
	if err := destroyOperationStore().Create(record); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadDestroyOperation(); err == nil || !strings.Contains(err.Error(), "gateway root hash") {
		t.Fatalf("LoadDestroyOperation() error = %v", err)
	}
}
