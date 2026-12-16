(function () {
  function mulberry32(seed) {
    let a = (seed >>> 0) || 101;
    return function () {
      a |= 0;
      a = (a + 0x6d2b79f5) | 0;
      let t = Math.imul(a ^ (a >>> 15), 1 | a);
      t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t;
      return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
    };
  }

  let timers = [];
  function clearV2Timers() {
    for (const id of timers) clearTimeout(id);
    timers = [];
  }
  function later(fn, ms) {
    const id = setTimeout(() => {
      timers = timers.filter((t) => t !== id);
      fn();
    }, ms);
    timers.push(id);
    return id;
  }

  const root = document.getElementById("v2-root");
  let activeTask = null;
  let v2State = {};

  function escapeHtml(s) {
    return String(s ?? "")
      .replace(/&/g, "&amp;")
      .replace(/</g, "&lt;")
      .replace(/>/g, "&gt;")
      .replace(/"/g, "&quot;");
  }

  // ==================== D9: Two-Phase Tactical Canvas Board ====================
  function initD9(seed) {
    const rng = mulberry32(seed || 101);
    const mirror = rng() > 0.5;
    const col = (c) => (mirror ? 5 - c : c);
    v2State = {
      mirror,
      step: 0, // 0, 1, 2 -> 3 = won
      selected: null,
      opponentThinking: false,
      puzzleWon: false,
      pieces: [
        { id: "king", side: "black", label: "将", c: col(2), r: 0 },
        { id: "guard", side: "black", label: "士", c: col(3), r: 1 },
        { id: "rook", side: "red", label: "车", c: col(1), r: 4 },
        { id: "cannon", side: "red", label: "炮", c: col(4), r: 4 },
      ],
      plan: [
        { pieceId: "rook", to: [col(1), 1], reply: { pieceId: "king", to: [col(3), 0] } },
        { pieceId: "cannon", to: [col(3), 4], reply: { pieceId: "guard", to: [col(2), 1] } },
        { pieceId: "rook", to: [col(3), 1], reply: null },
      ],
      statusText: "Your turn (Move 1 of 3): Select the orange-ringed red piece, then click the starred green square.",
    };
    renderD9();
  }

  function renderD9() {
    root.innerHTML = `
      <div style="width:100vw;height:100vh;background:#1e293b;color:#f8fafc;display:flex;flex-direction:column;align-items:center;justify-content:center;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',sans-serif;user-select:none;">
        <div style="width:760px;display:flex;justify-content:space-between;align-items:center;margin-bottom:10px;">
          <div style="font-size:18px;font-weight:700;">Tactical Board Puzzle (3 Moves)</div>
          <div id="d9-badge" style="padding:5px 12px;border-radius:999px;font-size:13px;font-weight:600;background:${v2State.puzzleWon ? "#15803d" : v2State.opponentThinking ? "#b45309" : "#2563eb"};">
            ${v2State.puzzleWon ? "CHECKMATE — VICTORY" : v2State.opponentThinking ? "Opponent Thinking..." : `Move ${v2State.step + 1} / 3`}
          </div>
        </div>
        <div id="d9-status" style="width:760px;margin-bottom:10px;font-size:13px;color:#cbd5e1;">${escapeHtml(v2State.statusText)}</div>
        <canvas id="d9-canvas" width="720" height="540" style="border-radius:10px;box-shadow:0 12px 30px rgba(0,0,0,0.45);cursor:pointer;"></canvas>
      </div>
    `;
    const canvas = document.getElementById("d9-canvas");
    drawD9Canvas(canvas);
    canvas.addEventListener("click", (e) => {
      if (v2State.puzzleWon || v2State.opponentThinking) return;
      const rect = canvas.getBoundingClientRect();
      const x = ((e.clientX - rect.left) * canvas.width) / rect.width;
      const y = ((e.clientY - rect.top) * canvas.height) / rect.height;
      const padX = 110, padY = 55, cell = 86;
      const c = Math.round((x - padX) / cell);
      const r = Math.round((y - padY) / cell);
      if (c < 0 || c > 5 || r < 0 || r > 5) return;

      const curPlan = v2State.plan[v2State.step];
      const clickedPiece = v2State.pieces.find((p) => p.c === c && p.r === r && p.side === "red");
      if (clickedPiece && clickedPiece.id === curPlan.pieceId) {
        v2State.selected = clickedPiece.id;
        v2State.statusText = `Selected ${clickedPiece.label}. Now click the green starred destination square.`;
        renderD9();
        return;
      }
      if (v2State.selected === curPlan.pieceId && c === curPlan.to[0] && r === curPlan.to[1]) {
        const p = v2State.pieces.find((item) => item.id === curPlan.pieceId);
        p.c = c;
        p.r = r;
        v2State.selected = null;
        if (!curPlan.reply) {
          v2State.step = 3;
          v2State.puzzleWon = true;
          v2State.statusText = "CHECKMATE — VICTORY! All 3 moves completed.";
          renderD9();
          return;
        }
        v2State.opponentThinking = true;
        v2State.statusText = "Opponent is thinking... wait for their move.";
        renderD9();
        later(() => {
          const opp = v2State.pieces.find((item) => item.id === curPlan.reply.pieceId);
          if (opp) {
            opp.c = curPlan.reply.to[0];
            opp.r = curPlan.reply.to[1];
          }
          v2State.opponentThinking = false;
          v2State.step += 1;
          v2State.statusText = `Opponent replied! Your turn (Move ${v2State.step + 1} of 3): select the orange-ringed red piece.`;
          renderD9();
        }, 680);
      }
    });
  }

  function drawD9Canvas(canvas) {
    const ctx = canvas.getContext("2d");
    const W = canvas.width, H = canvas.height;
    ctx.fillStyle = "#e8c88b";
    ctx.fillRect(0, 0, W, H);
    const padX = 110, padY = 55, cell = 86;

    ctx.strokeStyle = "#6b4423";
    ctx.lineWidth = 2;
    for (let i = 0; i < 6; i++) {
      ctx.beginPath();
      ctx.moveTo(padX, padY + i * cell);
      ctx.lineTo(padX + 5 * cell, padY + i * cell);
      ctx.stroke();

      ctx.beginPath();
      ctx.moveTo(padX + i * cell, padY);
      ctx.lineTo(padX + i * cell, padY + 5 * cell);
      ctx.stroke();
    }

    const curPlan = v2State.step < 3 ? v2State.plan[v2State.step] : null;
    if (curPlan && !v2State.opponentThinking && v2State.selected === curPlan.pieceId) {
      const tx = padX + curPlan.to[0] * cell;
      const ty = padY + curPlan.to[1] * cell;
      // Large high-contrast destination marker (>= 40px) so luma grid clearly detects selection state
      ctx.fillStyle = "rgba(22, 163, 74, 0.28)";
      ctx.beginPath();
      ctx.arc(tx, ty, 36, 0, Math.PI * 2);
      ctx.fill();
      ctx.strokeStyle = "#15803d";
      ctx.lineWidth = 4;
      ctx.stroke();
      ctx.fillStyle = "#15803d";
      ctx.font = "bold 28px sans-serif";
      ctx.textAlign = "center";
      ctx.textBaseline = "middle";
      ctx.fillText("★", tx, ty + 1);
    }

    for (const p of v2State.pieces) {
      const px = padX + p.c * cell;
      const py = padY + p.r * cell;
      const isSelected = v2State.selected === p.id;
      const isHinted = curPlan && !v2State.opponentThinking && !v2State.selected && curPlan.pieceId === p.id;

      if (isSelected) {
        ctx.fillStyle = "rgba(37, 99, 235, 0.35)";
        ctx.beginPath();
        ctx.arc(px, py, 38, 0, Math.PI * 2);
        ctx.fill();
      } else if (isHinted) {
        ctx.strokeStyle = "#ea580c";
        ctx.lineWidth = 5;
        ctx.beginPath();
        ctx.arc(px, py, 35, 0, Math.PI * 2);
        ctx.stroke();
      }

      ctx.fillStyle = p.side === "red" ? "#fff7ed" : "#f1f5f9";
      ctx.beginPath();
      ctx.arc(px, py, 27, 0, Math.PI * 2);
      ctx.fill();
      ctx.strokeStyle = p.side === "red" ? "#b91c1c" : "#0f172a";
      ctx.lineWidth = 3;
      ctx.stroke();

      ctx.fillStyle = p.side === "red" ? "#b91c1c" : "#0f172a";
      ctx.font = "bold 26px sans-serif";
      ctx.textAlign = "center";
      ctx.textBaseline = "middle";
      ctx.fillText(p.label, px, py + 1);
    }

    if (v2State.puzzleWon) {
      ctx.fillStyle = "rgba(21, 128, 61, 0.92)";
      ctx.fillRect(140, 210, 440, 110);
      ctx.fillStyle = "#ffffff";
      ctx.font = "bold 30px sans-serif";
      ctx.textAlign = "center";
      ctx.textBaseline = "middle";
      ctx.fillText("CHECKMATE — VICTORY", W / 2, 265);
    } else if (v2State.opponentThinking) {
      ctx.fillStyle = "rgba(15, 23, 42, 0.78)";
      ctx.fillRect(180, 225, 360, 76);
      ctx.fillStyle = "#fde68a";
      ctx.font = "bold 22px sans-serif";
      ctx.textAlign = "center";
      ctx.textBaseline = "middle";
      ctx.fillText("Opponent Thinking...", W / 2, 263);
    }
  }

  // ==================== D10: Interrupting Modal Mid-Batch ====================
  function initD10(seed) {
    v2State = {
      tag: "",
      env: "Staging",
      envOpen: false,
      canary: false,
      owner: "",
      modalOpen: false,
      modalChecked: false,
      modalAck: false,
      published: false,
      banner: "",
    };
    renderD10();
  }

  function renderD10() {
    root.innerHTML = `
      <div style="width:100vw;height:100vh;background:#f1f5f9;color:#0f172a;display:flex;align-items:center;justify-content:center;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',sans-serif;">
        <div style="width:640px;background:#fff;border:1px solid #cbd5e1;border-radius:12px;padding:28px;box-shadow:0 8px 24px rgba(15,23,42,0.08);">
          <h2 style="margin:0 0 6px;font-size:20px;">Release Publisher</h2>
          <p style="margin:0 0 18px;font-size:13px;color:#475569;">Configure release parameters and publish. Production deployments require guardrail acknowledgement.</p>
          ${v2State.published ? `<div style="padding:10px 14px;background:#f0fdf4;border:1px solid #86efac;color:#15803d;border-radius:8px;margin-bottom:14px;font-weight:600;">Release ${escapeHtml(v2State.tag)} Published to ${escapeHtml(v2State.env)}!</div>` : ""}
          ${v2State.banner ? `<div style="padding:10px 14px;background:#fffbeb;border:1px solid #fcd34d;color:#92400e;border-radius:8px;margin-bottom:14px;font-size:13px;">${escapeHtml(v2State.banner)}</div>` : ""}

          <div style="margin-bottom:14px;">
            <label for="d10-tag" style="display:block;font-size:13px;font-weight:600;margin-bottom:5px;">Release Tag</label>
            <input id="d10-tag" type="text" value="${escapeHtml(v2State.tag)}" placeholder="e.g. v2.4.0" style="width:100%;padding:9px 12px;border:1px solid #cbd5e1;border-radius:7px;font-size:14px;">
          </div>

          <div style="margin-bottom:14px;position:relative;">
            <label style="display:block;font-size:13px;font-weight:600;margin-bottom:5px;">Target Environment</label>
            <button id="d10-env-btn" type="button" style="width:100%;text-align:left;padding:9px 12px;border:1px solid #cbd5e1;border-radius:7px;background:#fff;font-size:14px;cursor:pointer;display:flex;justify-content:space-between;">
              <span>${escapeHtml(v2State.env)}</span><span>▾</span>
            </button>
            ${v2State.envOpen ? `
              <div style="position:absolute;left:0;right:0;top:64px;background:#fff;border:1px solid #94a3b8;border-radius:8px;box-shadow:0 8px 20px rgba(0,0,0,0.12);z-index:20;">
                ${["Staging", "Canary", "Production"].map((e) => `<button type="button" data-d10-env="${e}" style="display:block;width:100%;text-align:left;padding:9px 12px;border:none;background:${v2State.env === e ? "#eff6ff" : "#fff"};cursor:pointer;font-size:14px;">${e}</button>`).join("")}
              </div>
            ` : ""}
          </div>

          <div style="margin-bottom:14px;">
            <label style="display:flex;align-items:center;gap:8px;font-size:14px;cursor:pointer;">
              <input id="d10-canary" type="checkbox" ${v2State.canary ? "checked" : ""} style="width:16px;height:16px;">
              <span>Enable Canary Rollout</span>
            </label>
          </div>

          <div style="margin-bottom:20px;">
            <label for="d10-owner" style="display:block;font-size:13px;font-weight:600;margin-bottom:5px;">Release Owner</label>
            <input id="d10-owner" type="text" value="${escapeHtml(v2State.owner)}" placeholder="Owner handle" style="width:100%;padding:9px 12px;border:1px solid #cbd5e1;border-radius:7px;font-size:14px;">
          </div>

          <div style="display:flex;justify-content:flex-end;">
            <button id="d10-publish" type="button" style="padding:10px 20px;border-radius:8px;border:none;background:#2563eb;color:#fff;font-weight:600;font-size:14px;cursor:pointer;">Publish Release</button>
          </div>
        </div>

        ${v2State.modalOpen ? `
          <div style="position:fixed;inset:0;background:rgba(2,6,23,0.78);display:flex;align-items:center;justify-content:center;z-index:50;" role="dialog" aria-modal="true" aria-label="Production Guardrail Check">
            <div style="width:480px;background:#0f172a;color:#f8fafc;border:2px solid #f59e0b;border-radius:12px;padding:24px;box-shadow:0 20px 50px rgba(0,0,0,0.6);">
              <h3 style="margin:0 0 8px;color:#fbbf24;font-size:18px;">Production Guardrail Check</h3>
              <p style="margin:0 0 16px;font-size:13px;color:#cbd5e1;">You selected Production. Confirm staging health before continuing to configure this release.</p>
              <label style="display:flex;align-items:center;gap:10px;padding:12px;background:#1e293b;border-radius:8px;margin-bottom:18px;cursor:pointer;font-size:14px;">
                <input id="d10-modal-check" type="checkbox" ${v2State.modalChecked ? "checked" : ""} style="width:18px;height:18px;">
                <span>I verified staging metrics</span>
              </label>
              <div style="display:flex;justify-content:flex-end;gap:10px;">
                <button id="d10-modal-cancel" type="button" style="padding:8px 16px;border-radius:7px;border:1px solid #475569;background:transparent;color:#e2e8f0;cursor:pointer;">Cancel</button>
                <button id="d10-modal-ack" type="button" style="padding:8px 16px;border-radius:7px;border:none;background:#f59e0b;color:#0f172a;font-weight:700;cursor:pointer;">Acknowledge &amp; Unlock</button>
              </div>
            </div>
          </div>
        ` : ""}
      </div>
    `;
    const tagEl = document.getElementById("d10-tag");
    const ownerEl = document.getElementById("d10-owner");
    tagEl.addEventListener("input", (e) => { v2State.tag = e.target.value; });
    ownerEl.addEventListener("input", (e) => { v2State.owner = e.target.value; });
    document.getElementById("d10-env-btn").addEventListener("click", () => {
      v2State.envOpen = !v2State.envOpen;
      renderD10();
    });
    root.querySelectorAll("[data-d10-env]").forEach((btn) => {
      btn.addEventListener("click", () => {
        v2State.env = btn.getAttribute("data-d10-env");
        v2State.envOpen = false;
        if (v2State.env === "Production" && !v2State.modalAck) {
          v2State.modalOpen = true;
        }
        renderD10();
      });
    });
    document.getElementById("d10-canary").addEventListener("change", (e) => {
      v2State.canary = e.target.checked;
      renderD10();
    });
    document.getElementById("d10-publish").addEventListener("click", () => {
      if (v2State.env === "Production" && !v2State.modalAck) {
        v2State.modalOpen = true;
        v2State.banner = "Complete the Production Guardrail Check first.";
        renderD10();
        return;
      }
      if (!v2State.tag.trim() || !v2State.owner.trim()) {
        v2State.banner = "Fill Release Tag and Owner before publishing.";
        renderD10();
        return;
      }
      v2State.banner = "";
      v2State.published = true;
      renderD10();
    });
    if (v2State.modalOpen) {
      document.getElementById("d10-modal-check").addEventListener("change", (e) => {
        v2State.modalChecked = e.target.checked;
      });
      document.getElementById("d10-modal-cancel").addEventListener("click", () => {
        v2State.modalOpen = false;
        v2State.env = "Staging";
        renderD10();
      });
      document.getElementById("d10-modal-ack").addEventListener("click", () => {
        if (!v2State.modalChecked) return;
        v2State.modalAck = true;
        v2State.modalOpen = false;
        v2State.banner = "";
        renderD10();
      });
    }
  }

  // ==================== D11: Dense Toolbar + Pointer Drag Kanban ====================
  function initD11(seed) {
    v2State = {
      filterP1: false,
      committed: false,
      draggingId: null,
      dragX: 0,
      dragY: 0,
      cards: [
        { id: "c1", title: "Audit TLS Cipher Suite", prio: "P2", col: "Backlog" },
        { id: "c2", title: "Fix DXGI Frame Lock", prio: "P1", col: "Backlog" },
        { id: "c3", title: "Tune Cache TTL", prio: "P2", col: "In Progress" },
        { id: "c4", title: "Verify Sidecar Shutdown", prio: "P1", col: "In Progress" },
        { id: "c5", title: "Document VDD Flow", prio: "P2", col: "In Review" },
      ],
    };
    renderD11();
  }

  function renderD11() {
    const cols = ["Backlog", "In Progress", "In Review"];
    const visibleCards = v2State.filterP1 ? v2State.cards.filter((c) => c.prio === "P1") : v2State.cards;
    root.innerHTML = `
      <div style="width:100vw;height:100vh;background:#f8fafc;color:#0f172a;display:flex;flex-direction:column;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',sans-serif;user-select:none;">
        <div style="height:52px;padding:0 20px;background:#fff;border-bottom:1px solid #e2e8f0;display:flex;align-items:center;justify-content:space-between;">
          <div style="font-weight:700;font-size:16px;">Sprint Kanban Board</div>
          <div style="display:flex;align-items:center;gap:6px;">
            <span style="font-size:12px;color:#64748b;margin-right:4px;">Tools:</span>
            ${[
              { id: "tb-refresh", label: "Refresh", icon: "↻", active: false },
              { id: "tb-grid", label: "Grid View", icon: "⊞", active: false },
              { id: "tb-filter-p1", label: "Filter P1 Only", icon: "P1", active: v2State.filterP1 },
              { id: "tb-sort", label: "Sort Alpha", icon: "⇅", active: false },
              { id: "tb-tag", label: "Labels", icon: "🏷", active: false },
            ].map((b) => `
              <button id="${b.id}" type="button" title="${b.label}" aria-label="${b.label}" style="width:24px;height:24px;padding:0;border-radius:5px;border:1px solid ${b.active ? "#2563eb" : "#cbd5e1"};background:${b.active ? "#dbeafe" : "#fff"};color:${b.active ? "#1d4ed8" : "#334155"};font-size:11px;font-weight:700;cursor:pointer;display:flex;align-items:center;justify-content:center;">${b.icon}</button>
            `).join("")}
            <button id="d11-commit" type="button" style="margin-left:14px;padding:7px 14px;border-radius:7px;border:none;background:${v2State.committed ? "#15803d" : "#2563eb"};color:#fff;font-weight:600;font-size:13px;cursor:pointer;">${v2State.committed ? "Board Committed ✓" : "Commit Board"}</button>
          </div>
        </div>

        <div style="flex:1;display:grid;grid-template-columns:repeat(3,1fr);gap:18px;padding:20px;">
          ${cols.map((col) => `
            <div data-d11-col="${col}" style="background:#f1f5f9;border:2px dashed ${v2State.draggingId ? "#60a5fa" : "#cbd5e1"};border-radius:10px;padding:14px;display:flex;flex-direction:column;gap:10px;">
              <div style="font-weight:700;font-size:14px;color:#334155;padding-bottom:6px;border-bottom:1px solid #cbd5e1;">${col}</div>
              ${visibleCards.filter((c) => c.col === col).map((c) => `
                <div data-d11-card="${c.id}" style="background:#fff;border:1px solid #cbd5e1;border-radius:8px;padding:12px;box-shadow:0 1px 3px rgba(0,0,0,0.06);cursor:grab;display:flex;justify-content:space-between;align-items:center;opacity:${v2State.draggingId === c.id ? 0.4 : 1};">
                  <span style="font-size:14px;font-weight:600;">${escapeHtml(c.title)}</span>
                  <span style="font-size:11px;font-weight:700;padding:2px 7px;border-radius:999px;background:${c.prio === "P1" ? "#fee2e2" : "#e2e8f0"};color:${c.prio === "P1" ? "#b91c1c" : "#475569"};">${c.prio}</span>
                </div>
              `).join("")}
            </div>
          `).join("")}
        </div>
      </div>
    `;
    document.getElementById("tb-filter-p1").addEventListener("click", () => {
      v2State.filterP1 = !v2State.filterP1;
      v2State.committed = false;
      renderD11();
    });
    document.getElementById("d11-commit").addEventListener("click", () => {
      v2State.committed = true;
      renderD11();
    });

    root.querySelectorAll("[data-d11-card]").forEach((el) => {
      el.addEventListener("mousedown", (e) => {
        e.preventDefault();
        const cardId = el.getAttribute("data-d11-card");
        v2State.draggingId = cardId;
        const onUp = (ue) => {
          window.removeEventListener("mouseup", onUp);
          const colEls = root.querySelectorAll("[data-d11-col]");
          for (const colEl of colEls) {
            const r = colEl.getBoundingClientRect();
            if (ue.clientX >= r.left && ue.clientX <= r.right && ue.clientY >= r.top && ue.clientY <= r.bottom) {
              const targetCol = colEl.getAttribute("data-d11-col");
              const card = v2State.cards.find((c) => c.id === cardId);
              if (card) {
                card.col = targetCol;
                v2State.committed = false;
              }
              break;
            }
          }
          v2State.draggingId = null;
          renderD11();
        };
        window.addEventListener("mouseup", onUp);
        renderD11();
      });
    });
  }

  // ==================== D12: Long-Horizon Multi-View Sequential Audit ====================
  function initD12(seed) {
    v2State = {
      tab: "alerts",
      filters: { alerts: "All", nodes: "All", quotas: "All" },
      items: {
        alerts: [
          { id: "AL-401", name: "Disk latency warning", status: "Normal", verified: false, staged: false },
          { id: "AL-409", name: "TLS cert rotation due", status: "Flagged", verified: false, staged: false },
        ],
        nodes: [
          { id: "ND-105", name: "worker-us-east-2", status: "Normal", verified: false, staged: false },
          { id: "ND-112", name: "gpu-pool-04", status: "Flagged", verified: false, staged: false },
        ],
        quotas: [
          { id: "QT-880", name: "Object store egress", status: "Normal", verified: false, staged: false },
          { id: "QT-883", name: "API burst concurrency", status: "Flagged", verified: false, staged: false },
        ],
      },
      selectedItem: null,
      note: "",
      allChecked: false,
      finalized: false,
    };
    renderD12();
  }

  function renderD12() {
    const stagedList = [];
    for (const k of ["alerts", "nodes", "quotas"]) {
      for (const it of v2State.items[k]) {
        if (it.staged) stagedList.push(it);
      }
    }
    const tabs = [
      { id: "alerts", label: "1. Alerts" },
      { id: "nodes", label: "2. Nodes" },
      { id: "quotas", label: "3. Quotas" },
      { id: "signoff", label: `4. Sign-Off (${stagedList.length}/3)` },
    ];

    let body = "";
    if (v2State.tab !== "signoff") {
      const f = v2State.filters[v2State.tab];
      const rows = v2State.items[v2State.tab].filter((it) => f === "All" || it.status === f);
      const sel = v2State.selectedItem ? v2State.items[v2State.tab].find((it) => it.id === v2State.selectedItem) : null;
      body = `
        <div style="display:flex;gap:10px;margin-bottom:14px;">
          ${["All", "Flagged", "Normal"].map((opt) => `
            <button type="button" data-d12-filter="${opt}" style="padding:6px 12px;border-radius:6px;border:1px solid ${f === opt ? "#2563eb" : "#cbd5e1"};background:${f === opt ? "#eff6ff" : "#fff"};color:${f === opt ? "#1d4ed8" : "#334155"};font-weight:600;cursor:pointer;">${opt}</button>
          `).join("")}
        </div>
        <div style="display:grid;grid-template-columns:1fr 1fr;gap:18px;">
          <div style="display:flex;flex-direction:column;gap:8px;">
            ${rows.map((it) => `
              <button type="button" data-d12-open="${it.id}" style="text-align:left;padding:12px 14px;border-radius:8px;border:1px solid ${v2State.selectedItem === it.id ? "#2563eb" : "#cbd5e1"};background:#fff;cursor:pointer;display:flex;justify-content:space-between;align-items:center;">
                <div>
                  <div style="font-weight:700;font-size:14px;">${it.id} — ${escapeHtml(it.name)}</div>
                  <div style="font-size:12px;color:#64748b;">Status: ${it.status} ${it.staged ? "• Staged ✓" : ""}</div>
                </div>
                <span style="padding:2px 8px;border-radius:999px;font-size:11px;font-weight:700;background:${it.status === "Flagged" ? "#fef3c7" : "#e2e8f0"};color:${it.status === "Flagged" ? "#92400e" : "#475569"};">${it.status}</span>
              </button>
            `).join("")}
          </div>
          <div style="background:#fff;border:1px solid #cbd5e1;border-radius:10px;padding:18px;">
            ${sel ? `
              <h3 style="margin:0 0 8px;">${sel.id}: ${escapeHtml(sel.name)}</h3>
              <p style="margin:0 0 14px;font-size:13px;color:#475569;">Verify this record and stage it for final compliance sign-off.</p>
              <label style="display:flex;align-items:center;gap:8px;margin-bottom:16px;font-size:14px;cursor:pointer;">
                <input id="d12-verify-cb" type="checkbox" ${sel.verified ? "checked" : ""} style="width:16px;height:16px;">
                <span>Mark Verified</span>
              </label>
              <button id="d12-stage-btn" type="button" style="padding:9px 16px;border-radius:7px;border:none;background:${sel.staged ? "#15803d" : "#2563eb"};color:#fff;font-weight:600;cursor:pointer;">${sel.staged ? "Staged for Sign-Off ✓" : "Stage for Sign-Off"}</button>
            ` : `<div style="color:#64748b;font-size:13px;">Select an item on the left to inspect and stage.</div>`}
          </div>
        </div>
      `;
    } else {
      body = `
        <div style="max-width:620px;background:#fff;border:1px solid #cbd5e1;border-radius:10px;padding:22px;">
          <h3 style="margin:0 0 10px;">Final Compliance Sign-Off</h3>
          ${v2State.finalized ? `<div style="padding:10px 14px;background:#f0fdf4;border:1px solid #86efac;color:#15803d;border-radius:8px;margin-bottom:14px;font-weight:700;">Compliance Audit Finalized ✓</div>` : ""}
          <div style="margin-bottom:14px;">
            <div style="font-size:13px;font-weight:600;margin-bottom:6px;">Staged Items (${stagedList.length}/3):</div>
            ${stagedList.length === 0 ? `<div style="font-size:13px;color:#64748b;">No items staged yet. Visit Alerts, Nodes, and Quotas first.</div>` : `
              <ul style="margin:0;padding-left:18px;font-size:13px;">
                ${stagedList.map((it) => `<li><strong>${it.id}</strong> — ${escapeHtml(it.name)} (Verified)</li>`).join("")}
              </ul>
            `}
          </div>
          <div style="margin-bottom:14px;">
            <label for="d12-note" style="display:block;font-size:13px;font-weight:600;margin-bottom:5px;">Summary Note</label>
            <input id="d12-note" type="text" value="${escapeHtml(v2State.note)}" placeholder="Enter sign-off summary..." style="width:100%;padding:9px 12px;border:1px solid #cbd5e1;border-radius:7px;font-size:14px;">
          </div>
          <label style="display:flex;align-items:center;gap:8px;margin-bottom:16px;font-size:14px;cursor:pointer;">
            <input id="d12-all-cb" type="checkbox" ${v2State.allChecked ? "checked" : ""} style="width:16px;height:16px;">
            <span>All 3 checks verified</span>
          </label>
          <button id="d12-finalize" type="button" style="padding:10px 18px;border-radius:8px;border:none;background:#2563eb;color:#fff;font-weight:600;cursor:pointer;">Finalize Audit</button>
        </div>
      `;
    }

    root.innerHTML = `
      <div style="width:100vw;height:100vh;background:#f1f5f9;color:#0f172a;display:flex;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',sans-serif;">
        <div style="width:220px;background:#fff;border-right:1px solid #e2e8f0;padding:16px;display:flex;flex-direction:column;gap:6px;">
          <div style="font-weight:800;font-size:15px;margin-bottom:10px;">Compliance Workbench</div>
          ${tabs.map((t) => `
            <button type="button" data-d12-tab="${t.id}" style="text-align:left;padding:10px 12px;border-radius:7px;border:none;background:${v2State.tab === t.id ? "#eff6ff" : "transparent"};color:${v2State.tab === t.id ? "#1d4ed8" : "#334155"};font-weight:${v2State.tab === t.id ? 700 : 500};cursor:pointer;font-size:14px;">${t.label}</button>
          `).join("")}
        </div>
        <div style="flex:1;padding:24px;overflow:auto;">${body}</div>
      </div>
    `;
    root.querySelectorAll("[data-d12-tab]").forEach((btn) => {
      btn.addEventListener("click", () => {
        v2State.tab = btn.getAttribute("data-d12-tab");
        v2State.selectedItem = null;
        renderD12();
      });
    });
    root.querySelectorAll("[data-d12-filter]").forEach((btn) => {
      btn.addEventListener("click", () => {
        v2State.filters[v2State.tab] = btn.getAttribute("data-d12-filter");
        renderD12();
      });
    });
    root.querySelectorAll("[data-d12-open]").forEach((btn) => {
      btn.addEventListener("click", () => {
        v2State.selectedItem = btn.getAttribute("data-d12-open");
        renderD12();
      });
    });
    const cb = document.getElementById("d12-verify-cb");
    if (cb) {
      cb.addEventListener("change", (e) => {
        const it = v2State.items[v2State.tab].find((x) => x.id === v2State.selectedItem);
        if (it) it.verified = e.target.checked;
        renderD12();
      });
    }
    const stageBtn = document.getElementById("d12-stage-btn");
    if (stageBtn) {
      stageBtn.addEventListener("click", () => {
        const it = v2State.items[v2State.tab].find((x) => x.id === v2State.selectedItem);
        if (it && it.verified) {
          it.staged = true;
          renderD12();
        }
      });
    }
    const noteEl = document.getElementById("d12-note");
    if (noteEl) noteEl.addEventListener("input", (e) => { v2State.note = e.target.value; });
    const allCb = document.getElementById("d12-all-cb");
    if (allCb) allCb.addEventListener("change", (e) => { v2State.allChecked = e.target.checked; });
    const finBtn = document.getElementById("d12-finalize");
    if (finBtn) {
      finBtn.addEventListener("click", () => {
        if (stagedList.length === 3 && v2State.allChecked && v2State.note.trim()) {
          v2State.finalized = true;
          renderD12();
        }
      });
    }
  }

  // ==================== Hook into __benchReset / __benchVerify ====================
  const origReset = window.__benchReset;
  const origVerify = window.__benchVerify;

  window.__benchReset = function (taskId, seed) {
    clearV2Timers();
    if (taskId && taskId.startsWith("D")) {
      activeTask = taskId;
      root.style.display = "block";
      if (taskId === "D9_two_phase_board") initD9(seed);
      else if (taskId === "D10_interrupting_modal_batch") initD10(seed);
      else if (taskId === "D11_drag_and_dense_grid") initD11(seed);
      else if (taskId === "D12_long_horizon_transfer") initD12(seed);
      return { ok: true, taskId };
    }
    activeTask = null;
    root.style.display = "none";
    root.innerHTML = "";
    return origReset(taskId, seed);
  };

  window.__benchVerify = function (taskId) {
    if (taskId === "D9_two_phase_board") {
      const passed = v2State.puzzleWon === true && !v2State.opponentThinking;
      return { passed, detail: `step=${v2State.step}/3 puzzleWon=${v2State.puzzleWon} opponentThinking=${v2State.opponentThinking}` };
    }
    if (taskId === "D10_interrupting_modal_batch") {
      const passed =
        v2State.tag.trim() === "v2.4.0" &&
        v2State.env === "Production" &&
        v2State.canary === true &&
        v2State.owner.trim() === "alice" &&
        v2State.modalAck === true &&
        v2State.published === true;
      return { passed, detail: `tag=${JSON.stringify(v2State.tag)} env=${v2State.env} canary=${v2State.canary} owner=${JSON.stringify(v2State.owner)} modalAck=${v2State.modalAck} published=${v2State.published}` };
    }
    if (taskId === "D11_drag_and_dense_grid") {
      const card = (v2State.cards || []).find((c) => c.title === "Fix DXGI Frame Lock");
      const col = card ? card.col : "";
      const passed = v2State.filterP1 === true && col === "In Review" && v2State.committed === true;
      return { passed, detail: `filterP1=${v2State.filterP1} cardCol=${JSON.stringify(col)} committed=${v2State.committed}` };
    }
    if (taskId === "D12_long_horizon_transfer") {
      const stagedIds = [];
      for (const k of ["alerts", "nodes", "quotas"]) {
        for (const it of (v2State.items && v2State.items[k]) || []) {
          if (it.staged && it.verified) stagedIds.push(it.id);
        }
      }
      const hasAll = ["AL-409", "ND-112", "QT-883"].every((id) => stagedIds.includes(id));
      const passed = hasAll && v2State.note.trim() === "Q4 Audit Clear" && v2State.allChecked === true && v2State.finalized === true;
      return { passed, detail: `staged=${JSON.stringify(stagedIds)} note=${JSON.stringify(v2State.note)} allChecked=${v2State.allChecked} finalized=${v2State.finalized}` };
    }
    return origVerify(taskId);
  };

  // Optional out-of-band HTTP long-poll oracle bridge for Layer 3 (--driver sidecar)
  const params = new URLSearchParams(window.location.search);
  if (params.get("oracle") === "1") {
    (async function pollOracle() {
      while (true) {
        try {
          const resp = await fetch("/oracle/next", { cache: "no-store" });
          if (!resp.ok) { await new Promise((r) => setTimeout(r, 200)); continue; }
          const msg = await resp.json();
          if (!msg || !msg.id) continue;
          let result = null;
          let error = "";
          try {
            if (msg.cmd === "reset") result = window.__benchReset(msg.task_id, msg.seed);
            else if (msg.cmd === "verify") result = window.__benchVerify(msg.task_id);
          } catch (e) {
            error = String(e);
          }
          await fetch("/oracle/reply", {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ id: msg.id, result, error }),
          });
        } catch {
          await new Promise((r) => setTimeout(r, 200));
        }
      }
    })();
  }
})();
