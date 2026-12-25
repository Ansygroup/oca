// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

(function () {
  "use strict";
  const views = { idle: document.getElementById("view-idle"), all: document.getElementById("view-all"), live: document.getElementById("view-live") };
  const state = { vms: [], view: "idle", connection: null, liveId: null, nonce: 0, cursorEvents: null };

  function stripBootstrapTokenFromAddressBar() {
    const current = new URL(globalThis.location.href);
    if (!current.searchParams.has("bootstrap")) return;
    current.searchParams.delete("bootstrap");
    globalThis.history.replaceState({}, "", `${current.pathname}${current.search}${current.hash}`);
  }

  const hour = new Date().getHours();
  document.getElementById("greeting").textContent = hour < 12 ? "Good morning." : hour < 18 ? "Good afternoon." : "Good evening.";

  function renderClock() {
    const now = new Date();
    const clock = document.getElementById("clock");
    clock.textContent = now.toLocaleTimeString([], { hour: "numeric", minute: "2-digit" });
    clock.dateTime = now.toISOString();
  }
  renderClock();
  setInterval(renderClock, 30000);

  // Word-boundary tokens only: "inactive" must not read as active, and
  // an unreachable or degraded desktop needs the user, never "quiet".
  function needsYou(vm) { return /\b(unreachable|degraded|offline|error|failed|failure|blocked|waiting|approval)\b/i.test(String(vm.status || "")); }
  function isWorking(vm) { return /\b(running|working|busy|active)\b/i.test(String(vm.status || "")); }
  function isUnreachable(vm) { return /\bunreachable\b/i.test(String(vm.status || "")); }

  function summaryText() {
    const total = state.vms.length;
    const need = state.vms.filter(needsYou).length;
    const working = state.vms.filter((vm) => !needsYou(vm) && isWorking(vm)).length;
    if (total === 0) return "No desktops yet";
    const parts = [`${total} desktop${total === 1 ? "" : "s"}`];
    if (working > 0) parts.push(`${working} working`);
    if (need > 0) parts.push(`${need} needs you`);
    if (working === 0 && need === 0) parts.push("all quiet");
    return parts.join(" · ");
  }

  function renderStatus() {
    const need = state.vms.filter(needsYou).length;
    const working = state.vms.some((vm) => !needsYou(vm) && isWorking(vm));
    const el = document.getElementById("status-text");
    el.innerHTML = "";
    // The pill stays one line on a phone: total plus the one state that
    // matters most. The full breakdown lives in the Everything subtitle.
    const total = state.vms.length;
    const workingCount = state.vms.filter((vm) => !needsYou(vm) && isWorking(vm)).length;
    const summary = total === 0 ? "No desktops yet"
      : `${total} desktop${total === 1 ? "" : "s"} · ${need > 0 ? `${need} needs you` : workingCount > 0 ? `${workingCount} working` : "all quiet"}`;
    const marker = need > 0 ? ` · ${need} needs you` : "";
    if (marker && summary.endsWith(marker)) {
      el.append(summary.slice(0, -marker.length));
      const s = document.createElement("span");
      s.className = "need";
      s.textContent = marker;
      el.appendChild(s);
    } else {
      el.textContent = summary;
    }
    const dot = document.getElementById("status-dot");
    dot.className = `pulse${need > 0 ? " need" : working ? "" : " quiet"}`;
    document.getElementById("all-sub").textContent = summaryText();
    // The hero line follows the same counts as the pill: it must never
    // claim desktops are working while one is unreachable or none exist.
    const heroSub = document.getElementById("hero-sub");
    const first = total === 0 ? "No desktops yet."
      : need > 0 ? `${need === 1 ? "A desktop needs" : `${need} desktops need`} you.`
      : working ? "Your desktops are working."
      : "All quiet.";
    heroSub.innerHTML = "";
    heroSub.append(first, document.createElement("br"), "Nothing here until you ask.");
  }

  function rowFor(vm) {
    const row = document.createElement("button");
    row.className = "row";
    row.type = "button";
    const name = vm.displayName || vm.id;
    const detail = [vm.status, vm.desktopType].filter(Boolean).join(" · ");
    row.setAttribute("aria-label", detail ? `${name}, ${detail}. Show desktop` : `${name}. Show desktop`);
    const dot = document.createElement("span");
    dot.className = "sdot";
    dot.setAttribute("aria-hidden", "true");
    dot.style.background = needsYou(vm) ? "#c93400" : isWorking(vm) ? "#248a3d" : "#8e8e93";
    const t = document.createElement("span");
    t.className = "t";
    const b = document.createElement("b");
    b.textContent = name;
    const s = document.createElement("span");
    s.className = "s";
    s.textContent = detail;
    t.append(b, s);
    const chev = document.createElement("span");
    chev.className = "chev";
    chev.setAttribute("aria-hidden", "true");
    chev.innerHTML = '<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.4" stroke-linecap="round" stroke-linejoin="round" focusable="false"><path d="m9 5 7 7-7 7"/></svg>';
    row.append(dot, t, chev);
    row.addEventListener("click", () => showLive(vm));
    return row;
  }

  function renderGroups() {
    const root = document.getElementById("groups");
    root.innerHTML = "";
    const buckets = [
      ["Needs you", state.vms.filter(needsYou)],
      ["Working", state.vms.filter((vm) => !needsYou(vm) && isWorking(vm))],
      ["Quiet", state.vms.filter((vm) => !needsYou(vm) && !isWorking(vm))],
    ];
    for (const [label, vms] of buckets) {
      if (vms.length === 0) continue;
      const gl = document.createElement("div");
      gl.className = "glabel";
      gl.textContent = label;
      const group = document.createElement("div");
      group.className = "group";
      vms.forEach((vm) => group.appendChild(rowFor(vm)));
      root.append(gl, group);
    }
    if (state.vms.length === 0) {
      const empty = document.createElement("div");
      empty.className = "empty";
      const title = document.createElement("b");
      title.textContent = "No desktops registered yet.";
      empty.append(title, "This page refreshes on its own when one appears.");
      root.appendChild(empty);
    }
  }

  // Agent cursor overlay.
  //
  // Real events only, never invented motion. While a desktop is live
  // the page subscribes to /api/vm-cursor-events (SSE); the server
  // extracts pointer positions from the linked sandbox task's
  // persisted events (controller execution.desktop_coordinates and
  // screenshot cursor positions), so a point appears exactly when the
  // agent acted, with a click ring for click/press actions. No linked
  // sandbox, no active task, or no pointer action means no cursor.
  //
  // Points arrive as desktop_px. They are mapped onto the VNC
  // framebuffer (canvas.width/height are framebuffer pixels) when the
  // point lies inside it; otherwise the event's frame bounds (virtual
  // screen or capture bounds) normalize it, and a point outside both
  // is dropped rather than clamped into a false position. The manual
  // entry points remain for local checks:
  //   window.dispatchEvent(new CustomEvent("oca:agent-cursor", {
  //     detail: { x, y, space: "desktop_px", width, height, action: "click" }
  //   }))
  //   window.OCACursor.show({ x: 0.5, y: 0.5, space: "normalized" })
  // The cursor hides itself after a few seconds without events so a
  // stale position is never presented as live.
  const cursorEl = document.getElementById("agent-cursor");
  const cursorState = { timer: 0, point: null };

  function normalizeCursorPoint(detail) {
    if (!detail || typeof detail !== "object") return null;
    const src = detail.point && typeof detail.point === "object" ? detail.point : detail;
    const x = Number(src.x);
    const y = Number(src.y);
    if (!Number.isFinite(x) || !Number.isFinite(y)) return null;
    const space = String(src.space || detail.space || "normalized");
    let fx;
    let fy;
    if (space === "normalized" || space === "fraction") {
      fx = x;
      fy = y;
    } else if (space === "desktop_px") {
      // Prefer the framebuffer actually on screen: its pixel size is
      // the desktop the viewer sees. A point outside it (multi-display
      // offset, stale geometry) falls back to the event's frame
      // bounds, and is dropped if it fits neither.
      const canvas = document.querySelector("#live-surface canvas");
      if (canvas && canvas.width > 0 && canvas.height > 0
          && x >= 0 && x <= canvas.width && y >= 0 && y <= canvas.height) {
        fx = x / canvas.width;
        fy = y / canvas.height;
      } else if (detail.frame && typeof detail.frame === "object") {
        const frame = detail.frame;
        const fw = Number(frame.width);
        const fh = Number(frame.height);
        if (!Number.isFinite(fw) || !Number.isFinite(fh) || fw <= 0 || fh <= 0) return null;
        fx = (x - Number(frame.x || 0)) / fw;
        fy = (y - Number(frame.y || 0)) / fh;
        if (fx < 0 || fx > 1 || fy < 0 || fy > 1) return null;
      } else {
        const width = Number(detail.width || detail.frameWidth || src.width);
        const height = Number(detail.height || detail.frameHeight || src.height);
        if (!Number.isFinite(width) || !Number.isFinite(height) || width <= 0 || height <= 0) return null;
        fx = x / width;
        fy = y / height;
        if (fx < 0 || fx > 1 || fy < 0 || fy > 1) return null;
      }
    } else {
      const width = Number(detail.width || detail.frameWidth || src.width);
      const height = Number(detail.height || detail.frameHeight || src.height);
      if (!Number.isFinite(width) || !Number.isFinite(height) || width <= 0 || height <= 0) return null;
      fx = x / width;
      fy = y / height;
    }
    if (!Number.isFinite(fx) || !Number.isFinite(fy)) return null;
    return { fx: Math.min(1, Math.max(0, fx)), fy: Math.min(1, Math.max(0, fy)) };
  }

  function placeAgentCursor() {
    if (!cursorState.point || !cursorEl) return;
    const screen = cursorEl.parentElement;
    const screenRect = screen.getBoundingClientRect();
    // noVNC letterboxes the framebuffer inside the surface when
    // scaleViewport is on; map onto the canvas, not the whole screen.
    const canvas = document.querySelector("#live-surface canvas");
    const frameRect = canvas && canvas.getBoundingClientRect().width > 0 ? canvas.getBoundingClientRect() : screenRect;
    const px = frameRect.left - screenRect.left + cursorState.point.fx * frameRect.width;
    const py = frameRect.top - screenRect.top + cursorState.point.fy * frameRect.height;
    cursorEl.style.transform = `translate(${px.toFixed(1)}px, ${py.toFixed(1)}px)`;
  }

  function hideAgentCursor() {
    if (cursorState.timer) globalThis.clearTimeout(cursorState.timer);
    cursorState.timer = 0;
    cursorState.point = null;
    if (cursorEl) {
      cursorEl.hidden = true;
      cursorEl.classList.remove("clicking");
    }
  }

  function showAgentCursor(detail) {
    if (state.view !== "live" || !cursorEl) return false;
    const point = normalizeCursorPoint(detail);
    if (!point) return false;
    cursorState.point = point;
    cursorEl.hidden = false;
    placeAgentCursor();
    const action = String((detail && detail.action) || "");
    if (action === "click" || action === "press" || action === "double_click") {
      cursorEl.classList.remove("clicking");
      void cursorEl.offsetWidth; // restart the ring animation
      cursorEl.classList.add("clicking");
    }
    if (cursorState.timer) globalThis.clearTimeout(cursorState.timer);
    cursorState.timer = globalThis.setTimeout(hideAgentCursor, 4000);
    return true;
  }

  globalThis.addEventListener("oca:agent-cursor", (event) => { showAgentCursor(event.detail); });
  globalThis.addEventListener("resize", () => { if (cursorEl && !cursorEl.hidden) placeAgentCursor(); });
  globalThis.OCACursor = {
    show: showAgentCursor,
    click: (detail) => showAgentCursor({ ...(detail || {}), action: "click" }),
    hide: hideAgentCursor,
  };

  function disconnectCursorEvents() {
    if (state.cursorEvents) state.cursorEvents.close();
    state.cursorEvents = null;
  }

  function connectCursorEvents(vmId) {
    disconnectCursorEvents();
    if (typeof globalThis.EventSource !== "function" || !vmId) return;
    const source = new globalThis.EventSource(`/api/vm-cursor-events?id=${encodeURIComponent(vmId)}`);
    state.cursorEvents = source;
    source.onmessage = (event) => {
      if (state.cursorEvents !== source || state.liveId !== vmId) return;
      let message;
      try { message = JSON.parse(event.data); } catch { return; }
      if (message && message.type === "cursor") showAgentCursor(message);
    };
    // EventSource reconnects on its own; a hard failure just leaves
    // the overlay without events, which is the honest idle state.
    source.onerror = () => {};
  }

  function setLiveState(stateName, text) {
    const indicator = document.getElementById("live-indicator");
    indicator.dataset.state = stateName;
    document.getElementById("live-indicator-text").textContent = text;
    // The subtitle makes the same claim as the badge, so it follows the
    // same state: "Watching OCA work" only while actually connected.
    document.getElementById("live-sub").textContent =
      stateName === "live" ? "Watching OCA work · view only · its cursor appears when it acts"
      : stateName === "connecting" ? "Connecting · view only"
      : "Not connected · view only when live";
  }

  function disconnect() {
    hideAgentCursor();
    disconnectCursorEvents();
    if (state.connection && typeof state.connection.disconnect === "function") state.connection.disconnect();
    state.connection = null;
    state.liveId = null;
  }

  async function connectViewer(vm, nonce) {
    const surface = document.getElementById("live-surface");
    const status = document.getElementById("live-status");
    surface.innerHTML = "";
    status.hidden = false;
    // Every unavailable state is decided before any request is made, so
    // Show me on an unreachable or unsupported desktop stays silent in
    // the console: no password fetch, no cursor stream, no socket.
    if (isUnreachable(vm)) { status.textContent = "This desktop is unreachable."; setLiveState("idle", "Unavailable"); return; }
    if (!vm.desktopHost || !vm.desktopPort) { status.textContent = "Desktop endpoint unavailable"; setLiveState("idle", "Unavailable"); return; }
    if (vm.desktopType !== "vnc") { status.textContent = `Desktop type ${vm.desktopType || "unknown"} is not supported yet. Only VNC desktops can be watched here.`; setLiveState("idle", "Unavailable"); return; }
    if (typeof globalThis.RFB !== "function") { status.textContent = "noVNC bundle failed to load"; setLiveState("idle", "Unavailable"); return; }
    if (!vm.hasDesktopPassword) { status.textContent = "Desktop password unavailable"; setLiveState("idle", "Unavailable"); return; }
    setLiveState("connecting", "Connecting");
    try {
      const res = await fetch(`/api/vm-desktop-password?id=${encodeURIComponent(vm.id)}`);
      if (!res.ok) throw new Error((await res.text()).trim() || "Failed to load desktop credentials");
      const payload = await res.json();
      if (!payload.desktopPassword) throw new Error("Desktop password unavailable");
      if (nonce !== state.nonce) return;
      connectCursorEvents(vm.id);
      const scheme = globalThis.location.protocol === "https:" ? "wss" : "ws";
      const target = `${scheme}://${globalThis.location.host}/ws/vm?id=${encodeURIComponent(vm.id)}`;
      const connection = new globalThis.RFB(surface, target, { credentials: { password: payload.desktopPassword } });
      connection.viewOnly = true;
      connection.scaleViewport = true;
      connection.resizeSession = true;
      connection.addEventListener("connect", () => { status.hidden = true; setLiveState("live", "Live"); });
      connection.addEventListener("disconnect", () => {
        if (state.connection === connection) { state.connection = null; hideAgentCursor(); status.hidden = false; status.textContent = "Disconnected"; setLiveState("idle", "Disconnected"); }
      });
      state.connection = connection;
      state.liveId = vm.id;
      status.textContent = "Connecting…";
    } catch (err) {
      status.hidden = false;
      status.textContent = err instanceof Error ? err.message : String(err);
      setLiveState("idle", "Unavailable");
    }
  }

  const headings = { idle: "greeting", all: "all-title", live: "live-title" };

  function setView(view, moveFocus) {
    state.view = view;
    state.nonce += 1;
    if (view !== "live") { disconnect(); setLiveState("idle", "Not connected"); }
    for (const [name, el] of Object.entries(views)) el.hidden = name !== view;
    document.querySelectorAll(".chip").forEach((c) => {
      const active = c.dataset.view === view;
      c.classList.toggle("on", active);
      c.setAttribute("aria-pressed", String(active));
    });
    if (moveFocus) document.getElementById(headings[view]).focus({ preventScroll: true });
  }

  function showLive(vm) {
    const target = vm || state.vms.find(needsYou) || state.vms[0];
    setView("live", true);
    if (!target) {
      disconnect();
      document.getElementById("live-title").textContent = "Desktop";
      document.getElementById("live-addr").textContent = "";
      document.getElementById("live-status").hidden = false;
      document.getElementById("live-status").textContent = "No desktops registered yet.";
      setLiveState("idle", "No desktop");
      return;
    }
    document.getElementById("live-title").textContent = target.displayName || target.id;
    document.getElementById("live-addr").textContent = `${target.desktopHost || ""}${target.desktopPort ? ":" + target.desktopPort : ""}`;
    state.liveId = target.id;
    void connectViewer(target, state.nonce);
  }

  async function loadVMs() {
    const res = await fetch("/api/vms");
    if (!res.ok) throw new Error("Failed to load VM inventory");
    state.vms = await res.json();
    renderStatus();
    renderGroups();
  }

  document.querySelectorAll(".chip").forEach((chip) => {
    chip.addEventListener("click", () => {
      if (chip.dataset.view === "live") showLive();
      else setView(chip.dataset.view, true);
    });
  });
  document.getElementById("status-pill").addEventListener("click", () => setView("all", true));
  document.addEventListener("keydown", (event) => {
    if (event.key === "Escape" && state.view !== "idle") setView("idle", true);
  });

  stripBootstrapTokenFromAddressBar();
  setView("idle");
  loadVMs().catch((err) => {
    const message = err instanceof Error ? err.message : String(err);
    document.getElementById("status-text").textContent = message;
    document.getElementById("all-sub").textContent = message;
    document.getElementById("status-dot").className = "pulse need";
  });
  setInterval(() => { loadVMs().catch(() => {}); }, 15000);
})();
