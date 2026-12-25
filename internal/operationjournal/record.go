// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package operationjournal

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

const (
	SchemaVersion    = 1
	StatusInProgress = "in_progress"
)

type Resource struct {
	Kind string `yaml:"kind"`
	ID   string `yaml:"id"`
}

// Record is the resource-agnostic envelope for one active, recoverable
// operation. Resource owners strictly decode and validate Payload.
type Record struct {
	SchemaVersion int       `yaml:"schema_version"`
	OperationID   string    `yaml:"operation_id"`
	Resource      Resource  `yaml:"resource"`
	Action        string    `yaml:"action"`
	Phase         string    `yaml:"phase"`
	Status        string    `yaml:"status"`
	CreatedAt     time.Time `yaml:"created_at"`
	UpdatedAt     time.Time `yaml:"updated_at"`
	Payload       yaml.Node `yaml:"payload"`
}

func NewRecord(resourceKind, resourceID, action, phase string, payload any) (Record, error) {
	operationID, err := newOperationID()
	if err != nil {
		return Record{}, err
	}
	var payloadNode yaml.Node
	if err := payloadNode.Encode(payload); err != nil {
		return Record{}, fmt.Errorf("encode operation payload: %w", err)
	}
	now := time.Now().UTC()
	record := Record{
		SchemaVersion: SchemaVersion,
		OperationID:   operationID,
		Resource:      Resource{Kind: resourceKind, ID: resourceID},
		Action:        action,
		Phase:         phase,
		Status:        StatusInProgress,
		CreatedAt:     now,
		UpdatedAt:     now,
		Payload:       payloadNode,
	}
	if err := record.Validate(); err != nil {
		return Record{}, err
	}
	return record, nil
}

func newOperationID() (string, error) {
	value := make([]byte, 16)
	if _, err := rand.Read(value); err != nil {
		return "", fmt.Errorf("generate operation ID: %w", err)
	}
	return hex.EncodeToString(value), nil
}

func (r Record) Validate() error {
	if r.SchemaVersion != SchemaVersion {
		return fmt.Errorf("unsupported operation schema %d", r.SchemaVersion)
	}
	if !validOperationID(r.OperationID) {
		return errors.New("invalid operation ID")
	}
	if !validKind(r.Resource.Kind) {
		return errors.New("invalid operation resource kind")
	}
	if !validResourceID(r.Resource.ID) {
		return errors.New("invalid operation resource ID")
	}
	if !validKind(r.Action) {
		return errors.New("invalid operation action")
	}
	if !validKind(r.Phase) {
		return errors.New("invalid operation phase")
	}
	if r.Status != StatusInProgress {
		return errors.New("invalid operation status")
	}
	if r.CreatedAt.IsZero() || r.UpdatedAt.IsZero() || r.UpdatedAt.Before(r.CreatedAt) {
		return errors.New("invalid operation timestamps")
	}
	payload := &r.Payload
	if payload.Kind == yaml.DocumentNode && len(payload.Content) == 1 {
		payload = payload.Content[0]
	}
	if payload.Kind != yaml.MappingNode {
		return errors.New("operation payload must be a mapping")
	}
	return nil
}

func (r Record) DecodePayload(destination any) error {
	if destination == nil {
		return errors.New("operation payload destination is required")
	}
	data, err := yaml.Marshal(&r.Payload)
	if err != nil {
		return fmt.Errorf("encode operation payload for decoding: %w", err)
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(destination); err != nil {
		return fmt.Errorf("decode operation payload: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("decode operation payload: trailing data")
	}
	return nil
}

func validOperationID(value string) bool {
	if len(value) != 32 || value != strings.ToLower(value) {
		return false
	}
	decoded, err := hex.DecodeString(value)
	return err == nil && len(decoded) == 16
}

func validKind(value string) bool {
	if len(value) < 1 || len(value) > 64 || !isLowerAlphaNumeric(value[0]) || !isLowerAlphaNumeric(value[len(value)-1]) {
		return false
	}
	for i := range len(value) {
		if !isLowerAlphaNumeric(value[i]) && value[i] != '-' {
			return false
		}
	}
	return true
}

func validResourceID(value string) bool {
	if len(value) < 1 || len(value) > 128 || value == "." || value == ".." {
		return false
	}
	for i := range len(value) {
		c := value[i]
		if !isAlphaNumeric(c) && c != '-' && c != '_' && c != '.' {
			return false
		}
	}
	return true
}

func isLowerAlphaNumeric(value byte) bool {
	return value >= 'a' && value <= 'z' || value >= '0' && value <= '9'
}

func isAlphaNumeric(value byte) bool {
	return isLowerAlphaNumeric(value) || value >= 'A' && value <= 'Z'
}
