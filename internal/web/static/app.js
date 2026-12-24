"use strict";
(() => {
  const COLS = ["game", "system", "kind", "oses", "url", "extra"];
  const REFRESH_MS = 60_000;
  // Rendering thousands of rows is slow, so wait for a pause in typing before filtering.
  const TYPING_MS = 1000;

  const $ = (sel) => document.querySelector(sel);
  const table = $("#t");
  const countEl = $("#count");
  const emptyEl = $("#empty");
  const clearBtn = $("#clear");
  const globalInput = $("#q");
  const filterEls = Object.fromEntries(
    [...document.querySelectorAll("[data-filter]")].map((el) => [el.dataset.filter, el]),
  );
  const sortBtns = [...document.querySelectorAll("[data-sort]")];

  let rows = [];
  let sort = { col: "game", dir: 1 };
  let lastJSON = "";
  // The signed-in user's Matrix ID when they may edit entries, else "".
  let editor = "";

  // Case- and accent-insensitive: "pokemon" matches "Pokémon".
  const norm = (s) => s.normalize("NFD").replace(/\p{M}/gu, "").toLowerCase();
  const cellText = (r, col) => (col === "oses" ? r.oses.join(", ") : r[col]);

  function prepare(data) {
    return data.map((r, i) => {
      r.oses = r.oses || [];
      r.extra = r.extra || "";
      r._n = Object.fromEntries(COLS.map((c) => [c, norm(cellText(r, c))]));
      r._all = COLS.map((c) => r._n[c]).join(" \u0000 ");
      // Entries for the same game share a group: same IGDB page, else same title and system.
      // Toolkits without a game each stand alone.
      r._group = r.kind === "toolkit" && !r.game ? "t\u0000" + i
        : r.game_url ? "u\u0000" + r.game_url
        : "g\u0000" + r._n.game + "\u0000" + r._n.system;
      return r;
    });
  }

  function readState() {
    const p = new URLSearchParams(location.search);
    globalInput.value = p.get("q") || "";
    for (const c of COLS) if (filterEls[c]) filterEls[c].value = p.get(c) || "";
    const s = p.get("sort");
    if (s) {
      const col = s.replace(/^-/, "");
      if (COLS.includes(col)) sort = { col, dir: s.startsWith("-") ? -1 : 1 };
    }
  }

  function writeState() {
    const p = new URLSearchParams();
    if (globalInput.value) p.set("q", globalInput.value);
    for (const c of COLS) if (filterEls[c]?.value) p.set(c, filterEls[c].value);
    if (sort.col !== "game" || sort.dir !== 1) p.set("sort", (sort.dir < 0 ? "-" : "") + sort.col);
    const qs = p.toString();
    history.replaceState(null, "", qs ? "?" + qs : location.pathname);
  }

  function render() {
    // Global search: every word must appear somewhere in the row.
    const words = norm(globalInput.value).split(/\s+/).filter(Boolean);
    const filters = COLS.map((c) => [c, norm(filterEls[c]?.value || "").trim()]).filter(([, v]) => v);

    const out = rows.filter((r) => {
      for (const [c, v] of filters) {
        if (c === "kind" ? r.kind !== v : !r._n[c].includes(v)) return false;
      }
      return words.every((w) => r._all.includes(w));
    });

    out.sort((a, b) => {
      // Toolkits have no game, so they go after the games instead of first.
      const d = sort.col === "game" && (a.kind === "toolkit") !== (b.kind === "toolkit")
        ? (a.kind === "toolkit" ? 1 : -1)
        : a._n[sort.col].localeCompare(b._n[sort.col]);
      return d * sort.dir || a._n.game.localeCompare(b._n.game);
    });

    // One group per game, placed where its best-sorted entry falls, with its entries underneath.
    const groups = new Map();
    for (const r of out) {
      const g = groups.get(r._group);
      if (g) g.push(r); else groups.set(r._group, [r]);
    }
    for (const el of table.querySelectorAll("tbody")) el.remove();
    const frag = document.createDocumentFragment();
    for (const g of groups.values()) frag.append(renderGroup(g, words));
    table.append(frag);

    const active = words.length > 0 || filters.length > 0;
    const total = new Set(rows.map((r) => r._group)).size;
    // A repository with several games has a row per game; count it once.
    const repos = (list) => new Set(list.map((r) => r.url)).size;
    const plural = (n, one, many) => `${n} ${n === 1 ? one : many}`;
    countEl.textContent = active
      ? `Showing ${plural(groups.size, "game", "games")} (${plural(repos(out), "entry", "entries")}) of ${total}`
      : `${plural(total, "game", "games")}, ${plural(repos(rows), "entry", "entries")}`;
    emptyEl.hidden = out.length > 0;
    if (!rows.length) emptyEl.textContent = "The list is empty so far.";
    else emptyEl.textContent = "Nothing matches these filters.";
    clearBtn.hidden = !active;

    for (const b of sortBtns) {
      if (b.dataset.sort === sort.col) b.setAttribute("aria-sort", sort.dir > 0 ? "ascending" : "descending");
      else b.removeAttribute("aria-sort");
    }
  }

  // Appends text to el, wrapping global-search matches in <mark>. Never uses innerHTML.
  function highlight(el, text, words) {
    if (!words.length) { el.append(text); return; }
    const n = norm(text);
    // norm() keeps string length for most text, but bail out safely if it doesn't.
    if (n.length !== text.length) { el.append(text); return; }
    const marks = new Array(text.length).fill(false);
    for (const w of words) {
      for (let i = n.indexOf(w); i !== -1; i = n.indexOf(w, i + 1)) marks.fill(true, i, i + w.length);
    }
    let i = 0;
    while (i < text.length) {
      let j = i;
      while (j < text.length && marks[j] === marks[i]) j++;
      const part = text.slice(i, j);
      if (marks[i]) { const m = document.createElement("mark"); m.textContent = part; el.append(m); }
      else el.append(part);
      i = j;
    }
  }

  // Returns an IGDB link appended to parent, or parent itself when there's no https URL.
  function linkTo(parent, href) {
    if (!href || !/^https:\/\//i.test(href)) return parent;
    const a = document.createElement("a");
    a.href = href; a.rel = "noopener noreferrer"; a.target = "_blank"; a.className = "igdb"; a.title = "Open on IGDB";
    parent.append(a);
    return a;
  }

  function td(cls) { const el = document.createElement("td"); el.className = cls; return el; }

  // A tbody per game: the game cell spans all of its entries' rows.
  function renderGroup(g, words) {
    const body = document.createElement("tbody");
    g.forEach((r, i) => {
      const tr = renderRow(r, words);
      if (i === 0) {
        const game = td("game");
        game.rowSpan = g.length;
        if (r.kind === "toolkit" && !r.game) game.append(Object.assign(document.createElement("span"), { className: "none", textContent: "—" }));
        else {
          // Any entry of the game may carry the cover; they all share the same IGDB game.
          const cover = g.find((e) => e.cover)?.cover;
          if (cover) {
            const img = document.createElement("img");
            img.className = "cover"; img.src = cover; img.alt = ""; img.loading = "lazy"; img.decoding = "async";
            img.width = 264; img.height = 374;
            img.addEventListener("error", () => img.remove());
            linkTo(game, r.game_url).append(img);
          }
          const name = document.createElement("div");
          name.className = "name";
          highlight(linkTo(name, r.game_url), r.game, words);
          game.append(name);
        }
        tr.prepend(game);
      }
      body.append(tr);
    });
    if (g.length > 1) body.className = "multi";
    return body;
  }

  function renderRow(r, words) {
    const tr = document.createElement("tr");

    const system = td("system"); highlight(linkTo(system, r.system_url), r.system, words);

    const kind = td("kind");
    const tag = document.createElement("span");
    tag.className = "tag " + (["decomp", "reimpl", "toolkit"].includes(r.kind) ? r.kind : "recomp");
    highlight(tag, r.kind, words);
    kind.append(tag);

    const os = td("oses");
    for (const name of r.oses) {
      const chip = document.createElement("span");
      chip.className = "os";
      highlight(chip, name, words);
      os.append(chip);
    }

    const url = td("url");
    if (/^https?:\/\//i.test(r.url)) {
      const a = document.createElement("a");
      a.href = r.url; a.rel = "noopener noreferrer"; a.target = "_blank";
      highlight(a, r.url.replace(/^https?:\/\//i, ""), words);
      url.append(a);
    } else url.append(r.url);
    // A repository that ports several games is listed under each; name the others.
    const others = (r.games || []).filter((t) => t !== r.game);
    if (others.length) {
      const also = document.createElement("div");
      also.className = "also";
      highlight(also, "Also: " + others.join(", "), words);
      url.append(also);
    }
    if (editor) {
      const btn = document.createElement("button");
      btn.type = "button"; btn.className = "edit"; btn.textContent = "Edit";
      btn.addEventListener("click", () => openEditor(r.url));
      const wrap = document.createElement("div");
      wrap.append(btn);
      url.append(wrap);
    }

    const extra = td("extra");
    renderExtra(extra, r.extra, words);

    tr.append(system, kind, os, url, extra);
    return tr;
  }

  // Free text, line breaks kept; http(s) links become clickable. Never uses innerHTML.
  const LINK_RE = /https?:\/\/[^\s<>"']+[^\s<>"'.,;:!?)\]]/gi;
  function renderExtra(el, text, words) {
    let last = 0;
    for (const m of text.matchAll(LINK_RE)) {
      highlight(el, text.slice(last, m.index), words);
      const a = document.createElement("a");
      a.href = m[0]; a.rel = "noopener noreferrer"; a.target = "_blank";
      highlight(a, m[0], words);
      el.append(a);
      last = m.index + m[0].length;
    }
    highlight(el, text.slice(last), words);
  }

  function fillDatalist(id, values) {
    const dl = document.getElementById(id);
    const opts = [...new Set(values)].sort((a, b) => a.localeCompare(b)).map((v) => {
      const o = document.createElement("option"); o.value = v; return o;
    });
    dl.replaceChildren(...opts);
  }

  async function load() {
    try {
      const res = await fetch("api/recomps", { cache: "no-store" });
      if (!res.ok) throw new Error(res.status + " " + res.statusText);
      const text = await res.text();
      if (text === lastJSON) return; // nothing changed since last poll
      lastJSON = text;
      rows = prepare(JSON.parse(text));
      fillDatalist("dl-game", rows.map((r) => r.game));
      fillDatalist("dl-system", rows.map((r) => r.system));
      fillDatalist("dl-oses", rows.flatMap((r) => r.oses));
      render();
    } catch (err) {
      if (!rows.length) countEl.textContent = "Couldn't load the list (" + err.message + ").";
    }
  }

  // ---- Signing in and editing (moderators, with a link from the bot) ----

  const notice = $("#notice");
  function showNotice(text, bad) {
    notice.textContent = text;
    notice.classList.toggle("bad", !!bad);
    notice.hidden = !text;
  }

  async function api(method, path, body) {
    const opts = { method, cache: "no-store", credentials: "same-origin", headers: {} };
    if (body !== undefined) {
      opts.headers["Content-Type"] = "application/json";
      opts.body = JSON.stringify(body);
    }
    const res = await fetch(path, opts);
    let data = {};
    try { data = await res.json(); } catch { /* not JSON */ }
    if (!res.ok) throw new Error(data.error || res.status + " " + res.statusText);
    return data;
  }

  function setEditor(user) {
    const changed = editor !== (user || "");
    editor = user || "";
    $("#account").hidden = !editor;
    $("#account-name").textContent = editor ? "Signed in as " + editor : "";
    if (changed && rows.length) render();
  }

  async function checkSignIn() {
    // A sign-in link from the bot carries its one-time token in the fragment.
    const m = location.hash.match(/^#login=([A-Za-z0-9_-]+)$/);
    if (m) {
      history.replaceState(null, "", location.pathname + location.search);
      try {
        const data = await api("POST", "api/login", { token: m[1] });
        showNotice("Signed in as " + data.user + ". Use the Edit buttons to change entries.");
      } catch (err) {
        showNotice(err.message, true);
      }
    }
    try {
      const me = await api("GET", "api/me");
      setEditor(me.editing ? me.user : "");
    } catch { /* stay read-only */ }
  }

  $("#logout").addEventListener("click", async () => {
    try { await api("POST", "api/logout", {}); } catch { /* signed out anyway */ }
    setEditor("");
    showNotice("Signed out.");
  });

  const dlg = $("#edit");
  const form = $("#edit-form");
  const kindSel = $("#edit-kind");
  const gamesEl = $("#edit-games");
  const platformsEl = $("#edit-platforms");
  const extraEl = $("#edit-extra");
  const errorEl = $("#edit-error");
  const saveBtn = $("#edit-save");
  let editing = null; // the entry being edited, as stored

  function showError(text) { errorEl.textContent = text; errorEl.hidden = !text; }

  function gameRow(g) {
    const row = document.createElement("div");
    row.className = "game-row";
    const title = Object.assign(document.createElement("input"), {
      type: "text", value: g.game || "", placeholder: "Game title", className: "title", maxLength: 200,
    });
    title.setAttribute("aria-label", "Game title");
    title.setAttribute("list", "dl-game");
    const system = Object.assign(document.createElement("input"), {
      type: "text", value: g.original_system || "", placeholder: "Original system", className: "system", maxLength: 100,
    });
    system.setAttribute("aria-label", "Original system");
    system.setAttribute("list", "dl-system");
    const remove = Object.assign(document.createElement("button"), { type: "button", textContent: "Remove", className: "small" });
    remove.addEventListener("click", () => { row.remove(); syncGames(); });
    row.append(title, system, remove);
    return row;
  }

  // Toolkits have no game title, only the system they're for.
  function syncGames() {
    const toolkit = kindSel.value === "toolkit";
    $("#edit-games-legend").textContent = toolkit ? "Original systems" : "Games";
    $("#edit-add-game").textContent = toolkit ? "Add a system" : "Add a game";
    const list = [...gamesEl.children];
    for (const row of list) {
      row.classList.toggle("toolkit", toolkit);
      row.querySelector(".title").hidden = toolkit;
      row.querySelector("button").disabled = list.length === 1;
    }
  }

  async function openEditor(url) {
    showNotice("");
    let data;
    try {
      data = await api("GET", "api/entry?url=" + encodeURIComponent(url));
    } catch (err) {
      showNotice("Couldn't open " + url + " for editing: " + err.message, true);
      if (/sign|401/i.test(err.message)) setEditor("");
      return;
    }
    editing = data.entry;
    $("#edit-repo").textContent = editing.repo_url;
    kindSel.replaceChildren(...data.kinds.map((k) => Object.assign(document.createElement("option"), { value: k, textContent: k })));
    kindSel.value = editing.kind;
    gamesEl.replaceChildren(...editing.games.map(gameRow));
    platformsEl.replaceChildren(...data.platforms.map((p) => {
      const label = document.createElement("label");
      const box = Object.assign(document.createElement("input"), { type: "checkbox", value: p.id, checked: editing.oses.includes(p.id) });
      label.append(box, p.name);
      return label;
    }));
    extraEl.value = editing.extra || "";
    showError("");
    saveBtn.disabled = false;
    syncGames();
    dlg.showModal();
  }

  kindSel.addEventListener("change", syncGames);
  $("#edit-add-game").addEventListener("click", () => {
    const last = gamesEl.lastElementChild;
    const row = gameRow({ original_system: last ? last.querySelector(".system").value : "" });
    gamesEl.append(row);
    syncGames();
    row.querySelector(kindSel.value === "toolkit" ? ".system" : ".title").focus();
  });
  $("#edit-cancel").addEventListener("click", () => dlg.close());

  form.addEventListener("submit", async (e) => {
    e.preventDefault();
    if (!editing) return;
    const toolkit = kindSel.value === "toolkit";
    const games = [...gamesEl.children].map((row) => ({
      game: toolkit ? "" : row.querySelector(".title").value.trim(),
      original_system: row.querySelector(".system").value.trim(),
    }));
    const entry = {
      repo_url: editing.repo_url,
      kind: kindSel.value,
      games,
      oses: [...platformsEl.querySelectorAll("input:checked")].map((b) => b.value),
      extra: extraEl.value,
    };
    if (games.some((g) => !g.original_system || (!toolkit && !g.game))) {
      showError(toolkit ? "Every row needs an original system." : "Every game needs a title and an original system.");
      return;
    }
    if (!entry.oses.length) { showError("Pick at least one platform."); return; }
    saveBtn.disabled = true;
    showError("");
    try {
      await api("POST", "api/entry", entry);
      dlg.close();
      showNotice("Saved " + entry.repo_url + ".");
      lastJSON = "";
      load();
    } catch (err) {
      showError(err.message);
      saveBtn.disabled = false;
    }
  });

  let debounce;
  const applyNow = () => {
    clearTimeout(debounce);
    render(); writeState();
  };
  const onInput = () => {
    clearTimeout(debounce);
    debounce = setTimeout(applyNow, TYPING_MS);
  };
  for (const el of [globalInput, ...Object.values(filterEls)]) {
    if (el.tagName === "SELECT") { el.addEventListener("change", applyNow); continue; }
    el.addEventListener("input", onInput);
    // Enter skips the wait.
    el.addEventListener("keydown", (e) => { if (e.key === "Enter" && !e.isComposing) applyNow(); });
  }

  for (const b of sortBtns) {
    b.addEventListener("click", () => {
      const col = b.dataset.sort;
      sort = sort.col === col ? { col, dir: -sort.dir } : { col, dir: 1 };
      applyNow();
    });
  }

  clearBtn.addEventListener("click", () => {
    globalInput.value = "";
    for (const el of Object.values(filterEls)) el.value = "";
    applyNow();
    globalInput.focus();
  });

  // "/" focuses the global search, like many sites.
  document.addEventListener("keydown", (e) => {
    if (e.key === "/" && !/^(INPUT|SELECT|TEXTAREA)$/.test(document.activeElement?.tagName)) {
      e.preventDefault(); globalInput.focus();
    }
  });

  // Keep the page in sync with the database.
  setInterval(() => { if (!document.hidden) load(); }, REFRESH_MS);
  document.addEventListener("visibilitychange", () => { if (!document.hidden) load(); });

  readState();
  load();
  checkSignIn();
})();
