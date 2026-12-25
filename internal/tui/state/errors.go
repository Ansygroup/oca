// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package state

import (
	"regexp"
	"strings"
)

var ansiSequencePattern = regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]`)
var (
	sshTargetPattern    = regexp.MustCompile(`\b[[:alnum:]_.-]+@(?:[[:alnum:]-]+\.)*[[:alnum:]-]+(?::[0-9]+)?\b`)
	ipv4AddressPattern  = regexp.MustCompile(`\b(?:[0-9]{1,3}\.){3}[0-9]{1,3}(?::[0-9]+)?\b`)
	hostValuePattern    = regexp.MustCompile(`(?i)\b(host|hostname|address|ip)=\S+`)
	userValuePattern    = regexp.MustCompile(`(?i)\b(user|username)=\S+`)
	passwordPattern     = regexp.MustCompile(`(?i)\b(password|passwd|pass|pwd)(=|:)\S+`)
	userFlagPattern     = regexp.MustCompile(`(?i)--user\s+\S+`)
	hostFlagPattern     = regexp.MustCompile(`(?i)--host\s+\S+`)
	userHomePathPattern = regexp.MustCompile(`(^|[^[:alnum:]])(/Users|/home)/[^/\s]+`)
)

func summarizeLifecycleError(err error) string {
	if err == nil {
		return ""
	}
	msg := compactLifecycleText(err.Error())
	msg = lifecycleErrorDetail(msg)
	if isSSHAuthRejectedError(msg) {
		return "SSH authentication failed: the server rejected the username or password"
	}
	for _, marker := range []string{
		"401 Unauthorized",
		"ssh:",
		"handshake failed",
		"unable to authenticate",
		"connection timed out",
		"local Docker daemon",
		"/var/run/docker.sock",
		"Socket not found",
		"Connection refused",
		"service_binaries_path is not set",
		"multipass",
	} {
		if idx := strings.Index(strings.ToLower(msg), strings.ToLower(marker)); idx >= 0 {
			start := idx - 120
			if start < 0 {
				start = 0
			}
			end := idx + len(marker) + 160
			if end > len(msg) {
				end = len(msg)
			}
			return truncateLifecycleText(msg[start:end], 320)
		}
	}
	return truncateLifecycleText(msg, 320)
}

func isSSHAuthRejectedError(msg string) bool {
	return strings.Contains(strings.ToLower(msg), "unexpected message type 51 (expected 60)")
}

func lifecycleErrorDetail(msg string) string {
	lower := strings.ToLower(msg)
	marker := " failed: exit status "
	idx := strings.Index(lower, marker)
	if idx < 0 {
		return msg
	}
	tail := msg[idx+len(marker):]
	colon := strings.Index(tail, ": ")
	if colon < 0 {
		return msg
	}
	detail := strings.TrimSpace(tail[colon+2:])
	if detail == "" {
		return msg
	}
	return detail
}

func compactLifecycleText(msg string) string {
	msg = ansiSequencePattern.ReplaceAllString(msg, "")
	return redactSensitiveText(strings.Join(strings.Fields(msg), " "))
}

func truncateLifecycleText(msg string, limit int) string {
	if len(msg) <= limit {
		return msg
	}
	if limit <= 3 {
		return msg[:limit]
	}
	head := limit / 2
	tail := limit - head - 3
	return msg[:head] + "..." + msg[len(msg)-tail:]
}

func redactSensitiveText(msg string) string {
	if msg == "" {
		return ""
	}
	msg = sshTargetPattern.ReplaceAllString(msg, "<redacted-ssh-target>")
	msg = hostValuePattern.ReplaceAllString(msg, "$1=<redacted-host>")
	msg = userValuePattern.ReplaceAllString(msg, "$1=<redacted-user>")
	msg = passwordPattern.ReplaceAllString(msg, "$1$2<redacted-credential>")
	msg = userFlagPattern.ReplaceAllString(msg, "--user <redacted-user>")
	msg = hostFlagPattern.ReplaceAllString(msg, "--host <redacted-host>")
	msg = userHomePathPattern.ReplaceAllString(msg, "$1$2/<redacted-user>")
	msg = ipv4AddressPattern.ReplaceAllString(msg, "<redacted-host>")
	return msg
}

func redactSensitiveFields(fields map[string]string) map[string]string {
	if len(fields) == 0 {
		return nil
	}
	out := make(map[string]string, len(fields))
	for key, value := range fields {
		switch strings.ToLower(key) {
		case "host", "hostname", "address", "ip":
			out[key] = "<redacted-host>"
		case "user", "username":
			out[key] = "<redacted-user>"
		case "password", "passwd", "pass", "pwd":
			out[key] = "<redacted-credential>"
		default:
			out[key] = redactSensitiveText(value)
		}
	}
	return out
}
