// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package managedgateway

import (
	"errors"
	"fmt"
	"os"

	"ansy/oca/internal/config"
	"ansy/oca/internal/operationjournal"
)

const (
	destroyOperationResourceKind = "openshell-gateway"
	destroyOperationAction       = "destroy"
	destroyOperationPhase        = "state"
)

type destroyOperationPayload struct {
	Manifest Manifest `yaml:"manifest"`
}

func destroyOperationStore() operationjournal.Store {
	return operationjournal.NewStore(config.OperationsDir())
}

func destroyOperationResourceID() (string, error) {
	root, err := canonicalGatewayRoot(false)
	if err != nil {
		return "", err
	}
	return hashString(root), nil
}

func destroyOperationPath() (string, error) {
	resourceID, err := destroyOperationResourceID()
	if err != nil {
		return "", err
	}
	return destroyOperationStore().Path(destroyOperationResourceKind, resourceID)
}

// LoadDestroyOperation loads structurally validated final-destruction intent.
// Recorded gateway files are deliberately not read because some or all of them
// may already have been removed when teardown was interrupted.
func LoadDestroyOperation() (Manifest, error) {
	_, manifest, err := loadDestroyOperation()
	return manifest, err
}

func loadDestroyOperation() (operationjournal.Record, Manifest, error) {
	resourceID, err := destroyOperationResourceID()
	if err != nil {
		return operationjournal.Record{}, Manifest{}, err
	}
	record, err := destroyOperationStore().Load(destroyOperationResourceKind, resourceID)
	if err != nil {
		return operationjournal.Record{}, Manifest{}, err
	}
	if record.Action != destroyOperationAction || record.Phase != destroyOperationPhase || record.Status != operationjournal.StatusInProgress {
		return operationjournal.Record{}, Manifest{}, errors.New("gateway operation record does not describe final destruction")
	}
	var payload destroyOperationPayload
	if err := record.DecodePayload(&payload); err != nil {
		return operationjournal.Record{}, Manifest{}, err
	}
	if err := validateDestroyOperationManifest(payload.Manifest, resourceID); err != nil {
		return operationjournal.Record{}, Manifest{}, err
	}
	return record, payload.Manifest, nil
}

// SaveDestroyOperation durably publishes final-destruction intent without
// replacing an operation for another gateway. The gateway mutation lock
// serializes normal callers; create-only journal publication also fails closed
// if state is introduced outside that lock.
func SaveDestroyOperation(value Manifest) error {
	resourceID, err := destroyOperationResourceID()
	if err != nil {
		return err
	}
	if err := validateDestroyOperationManifest(value, resourceID); err != nil {
		return err
	}
	_, existing, err := loadDestroyOperation()
	if err == nil {
		if !sameDestroyTarget(existing, value) {
			return errors.New("gateway destroy operation belongs to a different managed gateway")
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	record, err := operationjournal.NewRecord(
		destroyOperationResourceKind,
		resourceID,
		destroyOperationAction,
		destroyOperationPhase,
		destroyOperationPayload{Manifest: value},
	)
	if err != nil {
		return err
	}
	if err := destroyOperationStore().Create(record); err != nil {
		return fmt.Errorf("publish gateway destroy operation: %w", err)
	}
	return nil
}

func validateDestroyOperationManifest(value Manifest, resourceID string) error {
	if err := value.Validate(); err != nil {
		return fmt.Errorf("validate gateway destroy operation: %w", err)
	}
	if value.Lifecycle != LifecycleDestroying || value.DestroyStage != DestroyStageState {
		return errors.New("gateway destroy operation requires the final state stage")
	}
	if value.GatewayRootHash != resourceID {
		return errors.New("gateway destroy operation resource does not match the canonical gateway root")
	}
	return nil
}

func sameDestroyTarget(a, b Manifest) bool {
	return a.Name == b.Name &&
		a.Endpoint == b.Endpoint &&
		a.Port == b.Port &&
		a.GatewayRootHash == b.GatewayRootHash &&
		a.ServiceManager == b.ServiceManager &&
		a.ServiceIdentity == b.ServiceIdentity &&
		a.DatabasePath == b.DatabasePath &&
		a.CreatedAt.Equal(b.CreatedAt)
}

// RemoveDestroyOperation durably clears final-destruction intent only after the
// managed gateway directory has been completely removed.
func RemoveDestroyOperation() error {
	record, _, err := loadDestroyOperation()
	if err != nil {
		return err
	}
	return destroyOperationStore().Remove(record.Resource.Kind, record.Resource.ID, record.OperationID)
}
