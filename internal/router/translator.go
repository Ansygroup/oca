// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package router

import "io"

type TranslatedRequest struct {
	Body    []byte
	URL     string
	Headers map[string]string
}

type Translator interface {
	TranslateRequest(body []byte, route Route, provider Provider, path string) (TranslatedRequest, error)
	TranslateResponse(body []byte) ([]byte, error)
	TranslateStream(reader io.Reader) io.Reader
}

func TranslatorForType(providerType string) Translator {
	switch providerType {
	case "anthropic":
		return &AnthropicTranslator{}
	default:
		return &OpenAITranslator{}
	}
}
