// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

(function () {
  const gridSelector = document.getElementById("grid-selector");
  const gridRoot = document.getElementById("dashboard-grid");
  const pageIndicator = document.getElementById("page-indicator");
  const prevPage = document.getElementById("prev-page");
  const nextPage = document.getElementById("next-page");

  const state = { vms: [], grid: "1x1", page: 0, connections: new Map(), placeholderNames: new Map(), renderNonce: 0 };

  const pageSizeForGrid = (grid) => ({ "1x1": 1, "2x2": 4, "3x3": 9 }[grid] || 1);
  const totalPages = () => Math.max(1, Math.ceil(state.vms.length / pageSizeForGrid(state.grid)));

  function stripBootstrapTokenFromAddressBar() {
    const current = new URL(globalThis.location.href);
    if (!current.searchParams.has("bootstrap")) {
      return;
    }
    current.searchParams.delete("bootstrap");
    globalThis.history.replaceState({}, "", `${current.pathname}${current.search}${current.hash}`);
  }

  function disconnectConnections(ids) {
    for (const [id, connection] of state.connections.entries()) {
      if (ids && !ids.has(id)) {
        continue;
      }
      if (connection && typeof connection.disconnect === "function") {
        connection.disconnect();
      }
      state.connections.delete(id);
    }
  }

  async function loadVMs() {
    const response = await fetch("/api/vms");
    if (!response.ok) {
      throw new Error("Failed to load VM inventory");
    }
    state.vms = await response.json();
    state.page = Math.min(state.page, totalPages() - 1);
    render();
  }

  async function loadDesktopPassword(vm) {
    const response = await fetch(`/api/vm-desktop-password?id=${encodeURIComponent(vm.id)}`);
    if (!response.ok) {
      throw new Error("Failed to load desktop credentials");
    }
    const payload = await response.json();
    if (!payload.desktopPassword) {
      throw new Error("Desktop password unavailable");
    }
    return payload.desktopPassword;
  }

  function visibleVMs() {
    const size = pageSizeForGrid(state.grid);
    const start = state.page * size;
    return state.vms.slice(start, start + size);
  }

  function randomPlaceholderName(index) {
    const key = `${state.grid}:${state.page}:${index}`;
    if (state.placeholderNames.has(key)) {
      return state.placeholderNames.get(key);
    }

    const digits = [];
    while (digits.length < 16) {
      const randomValues = new Uint8Array(16);
      globalThis.crypto.getRandomValues(randomValues);
      for (const value of randomValues) {
        if (value < 250) {
          digits.push(String(value % 10));
          if (digits.length === 16) {
            break;
          }
        }
      }
    }
    const name = `vm-${digits.join("")}`;
    state.placeholderNames.set(key, name);
    return name;
  }

  function placeholderVMs(visible) {
    const size = pageSizeForGrid(state.grid);
    if (state.grid === "1x1" || visible.length === 0 || visible.length >= size) {
      return [];
    }

    const start = state.page * size;
    return Array.from({ length: size - visible.length }, (_, offset) => {
      const index = start + visible.length + offset + 1;
      const name = randomPlaceholderName(index);
      return {
        id: name,
        displayName: name,
        status: "ready",
        placeholder: true,
      };
    });
  }

  function updatePager() {
    const pages = totalPages();
    pageIndicator.textContent = `Page ${state.page + 1} / ${pages}`;
    prevPage.disabled = state.page === 0;
    nextPage.disabled = state.page >= pages - 1;
  }

  function createEmptyState(message) {
    const empty = document.createElement("section");
    empty.className = "empty-state";
    empty.textContent = message;
    return empty;
  }

  async function connectViewer(vm, surface, statusNode, renderNonce) {
    if (!vm.desktopHost || !vm.desktopPort) {
      statusNode.textContent = "Desktop endpoint unavailable";
      return;
    }

    if (vm.desktopType !== "vnc") {
      statusNode.textContent = `Desktop type ${vm.desktopType || "unknown"} is not supported yet`;
      return;
    }

    if (typeof globalThis.RFB !== "function") {
      statusNode.textContent = "noVNC bundle failed to load";
      return;
    }

    try {
      const desktopPassword = await loadDesktopPassword(vm);
      if (renderNonce !== state.renderNonce) {
        return;
      }
      const scheme = globalThis.location.protocol === "https:" ? "wss" : "ws";
      const target = `${scheme}://${globalThis.location.host}/ws/vm?id=${encodeURIComponent(vm.id)}`;
      const options = { credentials: { password: desktopPassword } };
      const connection = new globalThis.RFB(surface, target, options);
      connection.viewOnly = true;
      connection.scaleViewport = true;
      connection.resizeSession = true;
      connection.addEventListener("connect", () => {
        statusNode.hidden = true;
        statusNode.textContent = "";
      });
      connection.addEventListener("disconnect", () => {
        statusNode.hidden = false;
        statusNode.textContent = "Disconnected";
        if (state.connections.get(vm.id) === connection) {
          state.connections.delete(vm.id);
        }
      });
      state.connections.set(vm.id, connection);
      statusNode.hidden = false;
      statusNode.textContent = "Connecting...";
    } catch (err) {
      statusNode.hidden = false;
      statusNode.textContent = err instanceof Error ? err.message : String(err);
    }
  }

  function render() {
    state.renderNonce += 1;
    const renderNonce = state.renderNonce;
    disconnectConnections();

    const visible = visibleVMs();
    const tiles = visible.concat(placeholderVMs(visible));

    gridRoot.className = `grid grid-${state.grid}`;
    gridRoot.innerHTML = "";
    updatePager();

    if (visible.length === 0) {
      gridRoot.appendChild(createEmptyState("No VMs registered yet."));
      return;
    }

    for (const vm of tiles) {
      const tile = document.createElement("section");
      tile.className = vm.placeholder ? "tile tile-placeholder" : "tile";

      const header = document.createElement("div");
      header.className = "tile-header";

      const title = document.createElement("div");
      title.className = "tile-title";

      const displayName = document.createElement("strong");
      displayName.textContent = vm.displayName;

      title.appendChild(displayName);

      const meta = document.createElement("div");
      meta.className = "tile-meta";
      meta.textContent = String(vm.status || "").toUpperCase();

      header.appendChild(title);
      header.appendChild(meta);

      const body = document.createElement("div");
      body.className = "tile-body";

      const surface = document.createElement("div");
      surface.className = "tile-screen";

      const statusNode = document.createElement("div");
      statusNode.className = "tile-status";
      statusNode.textContent = "Connecting...";

      body.appendChild(surface);
      body.appendChild(statusNode);
      tile.appendChild(header);
      tile.appendChild(body);
      gridRoot.appendChild(tile);

      if (vm.placeholder) {
        statusNode.hidden = true;
        statusNode.textContent = "";
        continue;
      }

      void connectViewer(vm, surface, statusNode, renderNonce);
    }
  }

  gridSelector.addEventListener("change", () => {
    state.grid = gridSelector.value;
    state.page = 0;
    render();
  });

  prevPage.addEventListener("click", () => {
    state.page = Math.max(0, state.page - 1);
    render();
  });

  nextPage.addEventListener("click", () => {
    state.page = Math.min(totalPages() - 1, state.page + 1);
    render();
  });

  stripBootstrapTokenFromAddressBar();

  loadVMs().catch((err) => {
    gridRoot.className = "grid grid-1x1";
    gridRoot.innerHTML = "";
    const error = document.createElement("section");
    error.className = "tile tile-error";
    error.textContent = err instanceof Error ? err.message : String(err);
    gridRoot.appendChild(error);
    updatePager();
  });
})();
