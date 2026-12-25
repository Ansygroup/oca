// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
)

const maxRouterAPIKeyBytes = 8192

func setRouterAPIKeyFromStdin(cmd *cobra.Command, envName string) error {
	if envName == "" {
		return errors.New("--api-key-stdin requires --api-key-env (or a provider with a default env var)")
	}
	input, err := io.ReadAll(io.LimitReader(cmd.InOrStdin(), maxRouterAPIKeyBytes+1))
	if err != nil {
		// A reader's error may contain fragments of its sensitive input.
		return errors.New("read API key from stdin failed")
	}
	if len(input) > maxRouterAPIKeyBytes {
		return fmt.Errorf("API key input exceeds %d bytes", maxRouterAPIKeyBytes)
	}
	raw := string(input)
	end := len(raw)
	// Allow one trailing LF or CRLF; validate all preceding input unchanged.
	if strings.HasSuffix(raw, "\r\n") {
		end -= 2
	} else if strings.HasSuffix(raw, "\n") {
		end--
	}
	if strings.ContainsAny(raw[:end], "\x00\r\n") {
		return errors.New("API key input must contain one non-empty line")
	}
	key := raw[:end]
	if strings.TrimSpace(key) == "" {
		return errors.New("API key input must contain one non-empty line")
	}
	if err := os.Setenv(envName, key); err != nil {
		return errors.New("set API key environment variable failed")
	}
	return nil
}
