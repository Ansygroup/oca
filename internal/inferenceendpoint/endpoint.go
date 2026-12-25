// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package inferenceendpoint defines the fixed host-local inference contract.
package inferenceendpoint

const (
	Host    = "host.openshell.internal"
	Port    = "8090"
	Listen  = "127.0.0.1:" + Port
	Origin  = "http://" + Host + ":" + Port
	BaseURL = Origin + "/v1"
)
