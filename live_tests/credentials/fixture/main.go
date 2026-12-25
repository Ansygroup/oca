// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// This executable is a synthetic TLS/auth fixture, not a desktop-service build.
package main

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

func main() {
	ports := map[string]int{"computer-interaction-service": 8000, "browser-use-service": 8001, "terminal-use-service": 8002}
	port := ports[filepath.Base(os.Args[0])]
	if port == 0 {
		os.Exit(2)
	}
	server := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		candidate := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		digest := sha256.Sum256([]byte(candidate))
		expected := "sha256:" + hex.EncodeToString(digest[:])
		raw, err := os.ReadFile(os.Getenv("NOCA_SERVICE_AUTH_TOKEN_FILE"))
		if err != nil {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		allowed := false
		for _, line := range strings.Split(string(raw), "\n") {
			if subtle.ConstantTimeCompare([]byte(line), []byte(expected)) == 1 {
				allowed = true
			}
		}
		if !allowed {
			http.Error(w, "denied", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintln(w, `{"status":"ready","fixture":"credential-runtime"}`)
	})
	if http.ListenAndServeTLS(fmt.Sprintf("127.0.0.1:%d", port), os.Getenv("NOCA_SERVICE_TLS_CERT_FILE"), os.Getenv("NOCA_SERVICE_TLS_KEY_FILE"), server) != nil {
		os.Exit(1)
	}
}
