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

  function disconnect() {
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
        if (state.connection === connection) { state.connection = null; status.hidden = false; status.textContent = "Disconnected"; }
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
