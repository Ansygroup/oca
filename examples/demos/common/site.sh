#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
#
# Sourced inside the VM by the two web demos.

# Stop only a previous instance of this demo before replacing any files.
stop_demo_site() {
  local port="$1" listeners pid
  shift
  listeners="$(ss -H -ltnp "sport = :$port")"
  [ -n "$listeners" ] || return 0

  if [[ "$listeners" =~ pid=([0-9]+), ]]; then
    pid="${BASH_REMATCH[1]}"
    if cmp -s "/proc/$pid/cmdline" <(printf '%s\0' "$@"); then
      kill "$pid"
      for _ in {1..50}; do
        listeners="$(ss -H -ltn "sport = :$port")"
        [ -n "$listeners" ] || return 0
        sleep 0.1
      done
    fi
  fi
  echo "Port $port is in use. Free it before retrying setup." >&2
  return 1
}

# An HTTP response alone could come from a different process on the same port.
start_demo_site() {
  local port="$1" log="$2" pid
  shift 2
  nohup setsid "$@" </dev/null >"$log" 2>&1 &
  pid=$!
  for _ in {1..30}; do
    kill -0 "$pid" 2>/dev/null || break
    if ss -H -ltnp "sport = :$port" | grep -Fq "pid=$pid," &&
       curl --noproxy '*' --max-time 2 -fsS -o /dev/null "http://localhost:$port/" 2>/dev/null; then
      return 0
    fi
    sleep 1
  done
  kill "$pid" 2>/dev/null || true
  echo "Demo server failed on port $port. Check $log and free the port before retrying." >&2
  return 1
}
