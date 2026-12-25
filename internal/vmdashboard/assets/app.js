// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

(function () {
  "use strict";
  const views = { idle: document.getElementById("view-idle"), all: document.getElementById("view-all"), live: document.getElementById("view-live") };
  const state = { vms: [], view: "idle", connection: null, liveId: null, nonce: 0 };

  function stripBootstrapTokenFromAddressBar() {
    const current = new URL(globalThis.location.href);
    if (!current.searchParams.has("bootstrap")) return;
    current.searchParams.delete("bootstrap");
    globalThis.history.replaceState({}, "", `${current.pathname}${current.search}${current.hash}`);
  }

  const hour = new Date().getHours();
  document.getElementById("greeting").textContent = hour < 12 ? "Good morning." : hour < 18 ? "Good afternoon." : "Good evening.";

  function needsYou(vm) { return /wait|approval|blocked|error|fail/i.test(String(vm.status || "")); }
  function isWorking(vm) { return /run|work|busy|active/i.test(String(vm.status || "")); }

  function renderStatus() {
    const total = state.vms.length;
    const need = state.vms.filter(needsYou).length;
    const el = document.getElementById("status-text");
    if (total === 0) { el.textContent = "No desktops yet"; return; }
    el.innerHTML = "";
    el.append(`${total} desktop${total === 1 ? "" : "s"} working`);
    if (need > 0) {
      const s = document.createElement("span");
      s.className = "need";
      s.textContent = ` · ${need} needs you`;
      el.appendChild(s);
    }
    document.getElementById("all-sub").textContent = `${total} desktops${need ? ` · ${need} needs you` : ""}`;
  }

  function rowFor(vm) {
    const row = document.createElement("button");
    row.className = "row";
    row.type = "button";
    const dot = document.createElement("span");
    dot.className = "sdot";
    dot.style.background = needsYou(vm) ? "#ff9f0a" : isWorking(vm) ? "#30d158" : "#aeaeb2";
    const t = document.createElement("span");
    t.className = "t";
    const b = document.createElement("b");
    b.textContent = vm.displayName || vm.id;
    const s = document.createElement("span");
    s.textContent = [vm.status, vm.desktopType].filter(Boolean).join(" · ");
    t.append(b, s);
    const chev = document.createElement("span");
    chev.className = "chev";
    chev.textContent = "›";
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
      const gl = document.createElement("div");
      gl.className = "glabel";
      gl.textContent = "No desktops registered yet.";
      root.appendChild(gl);
    }
  }

  // Agent cursor overlay.
  //
  // Honest limit: the dashboard API today (/api/vms + /ws/vm) carries no
  // pointer-position events. The VNC stream can carry the cursor *shape*
  // (rendered as your local cursor) and some servers draw the remote
  // cursor into the framebuffer, but neither gives this page a labelled
  // agent position. The agent itself records structured action points
  // (interaction_models: capture_px/model_px/desktop_px/display_px);
  // wiring those task events into the dashboard is a later batch.
  //
  // Until then this layer only consumes real point events delivered to
  // the page, and never invents motion:
  //   window.dispatchEvent(new CustomEvent("oca:agent-cursor", {
  //     detail: { x, y, space: "desktop_px", width, height, action: "click" }
  //   }))
  //   window.OCACursor.show({ x: 0.5, y: 0.5, space: "normalized" })
  // Spaces: "normalized" (0-1 fractions), or a *_px space with the
  // frame width/height the point was measured in. The cursor hides
  // itself after a few seconds without events so a stale position is
  // never presented as live.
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

  function disconnect() {
    hideAgentCursor();
    if (state.connection && typeof state.connection.disconnect === "function") state.connection.disconnect();
    state.connection = null;
    state.liveId = null;
  }

  async function connectViewer(vm, nonce) {
    const surface = document.getElementById("live-surface");
    const status = document.getElementById("live-status");
    surface.innerHTML = "";
    status.hidden = false;
    if (!vm.desktopHost || !vm.desktopPort) { status.textContent = "Desktop endpoint unavailable"; return; }
    if (vm.desktopType !== "vnc") { status.textContent = `Desktop type ${vm.desktopType || "unknown"} is not supported yet`; return; }
    if (typeof globalThis.RFB !== "function") { status.textContent = "noVNC bundle failed to load"; return; }
    try {
      const res = await fetch(`/api/vm-desktop-password?id=${encodeURIComponent(vm.id)}`);
      if (!res.ok) throw new Error("Failed to load desktop credentials");
      const payload = await res.json();
      if (!payload.desktopPassword) throw new Error("Desktop password unavailable");
      if (nonce !== state.nonce) return;
      const scheme = globalThis.location.protocol === "https:" ? "wss" : "ws";
      const target = `${scheme}://${globalThis.location.host}/ws/vm?id=${encodeURIComponent(vm.id)}`;
      const connection = new globalThis.RFB(surface, target, { credentials: { password: payload.desktopPassword } });
      connection.viewOnly = true;
      connection.scaleViewport = true;
      connection.resizeSession = true;
      connection.addEventListener("connect", () => { status.hidden = true; });
      connection.addEventListener("disconnect", () => {
        if (state.connection === connection) { state.connection = null; hideAgentCursor(); status.hidden = false; status.textContent = "Disconnected"; }
      });
      state.connection = connection;
      state.liveId = vm.id;
      status.textContent = "Connecting…";
    } catch (err) {
      status.hidden = false;
      status.textContent = err instanceof Error ? err.message : String(err);
    }
  }

  function setView(view) {
    state.view = view;
    state.nonce += 1;
    if (view !== "live") disconnect();
    for (const [name, el] of Object.entries(views)) el.hidden = name !== view;
    document.querySelectorAll(".chip").forEach((c) => c.classList.toggle("on", c.dataset.view === view));
  }

  function showLive(vm) {
    const target = vm || state.vms.find(needsYou) || state.vms[0];
    setView("live");
    if (!target) {
      document.getElementById("live-title").textContent = "Desktop";
      document.getElementById("live-status").textContent = "No desktops registered yet.";
      return;
    }
    document.getElementById("live-title").textContent = target.displayName || target.id;
    document.getElementById("live-addr").textContent = `${target.desktopHost || ""}${target.desktopPort ? ":" + target.desktopPort : ""}`;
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
      else setView(chip.dataset.view);
    });
  });
  document.getElementById("status-pill").addEventListener("click", () => setView("all"));

  stripBootstrapTokenFromAddressBar();
  setView("idle");
  loadVMs().catch((err) => {
    document.getElementById("status-text").textContent = err instanceof Error ? err.message : String(err);
  });
  setInterval(() => { loadVMs().catch(() => {}); }, 15000);
})();
