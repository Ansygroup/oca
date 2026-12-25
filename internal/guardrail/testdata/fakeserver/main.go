// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"net/http"
	"os"
)

func main() {
	port := "8000"
	for i, arg := range os.Args {
		if arg == "--port" && i+1 < len(os.Args) {
			port = os.Args[i+1]
		}
	}
	http.HandleFunc("/v1/rails/configs", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[{"id":"noca-input"}]`))
	})
	http.HandleFunc("/v1/checks", func(w http.ResponseWriter, _ *http.Request) {
		if os.Getenv("FAKE_GUARDRAIL_FAIL_CHECK") == "1" {
			_, _ = w.Write([]byte(`{"status":"failed","content":"Hello"}`))
			return
		}
		_, _ = w.Write([]byte(`{"status":"passed","content":"Hello"}`))
	})
	if err := http.ListenAndServe("127.0.0.1:"+port, nil); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
