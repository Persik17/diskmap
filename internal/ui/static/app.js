"use strict";

// No framework and no build step. The only non-trivial thing on this page is
// the treemap, and that is an algorithm rather than a dependency.

const $ = (id) => document.getElementById(id);
const out = $("out");
const status = $("status");
const tip = $("tip");

const SVG = "http://www.w3.org/2000/svg";
const CATEGORIES = ["cache", "rebuildable", "data", "system", "unknown"];

let current = null; // the report being shown
let path = []; // drill-down stack of nodes
let poll = null;

// ---------------------------------------------------------------- helpers

function el(tag, attrs = {}, ...kids) {
  const n = document.createElement(tag);
  apply(n, attrs);
  add(n, kids);
  return n;
}

function svg(tag, attrs = {}, ...kids) {
  const n = document.createElementNS(SVG, tag);
  for (const [k, v] of Object.entries(attrs)) n.setAttribute(k, v);
  add(n, kids);
  return n;
}

function apply(n, attrs) {
  for (const [k, v] of Object.entries(attrs)) {
    if (v === null || v === undefined || v === false) continue;
    if (k === "class") n.className = v;
    else if (k === "style") n.style.cssText = v;
    else if (k.startsWith("on")) n.addEventListener(k.slice(2), v);
    else n.setAttribute(k, v === true ? "" : v);
  }
}

function add(n, kids) {
  for (const kid of kids.flat()) {
    if (kid === null || kid === undefined || kid === false) continue;
    n.append(kid instanceof Node ? kid : String(kid));
  }
}

// bytes formats to three significant figures, which is as much precision as
// anyone acts on when deciding what to delete.
function bytes(n) {
  if (!n) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB", "PB"];
  let i = 0;
  let v = n;
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024;
    i++;
  }
  const d = v >= 100 ? 0 : v >= 10 ? 1 : 2;
  return `${v.toFixed(i === 0 ? 0 : d)} ${units[i]}`;
}

function count(n) {
  return (n || 0).toLocaleString("en-US");
}

function shortPath(p, max = 64) {
  if (!p || p.length <= max) return p;
  return p.slice(0, 18) + " … " + p.slice(-(max - 21));
}

function catColor(c) {
  return getComputedStyle(document.documentElement)
    .getPropertyValue(`--c-${CATEGORIES.includes(c) ? c : "unknown"}`)
    .trim();
}

// ------------------------------------------------------------- treemap

// squarify is the Bruls, Huizing and van Wijk layout: fill the rectangle row
// by row along its shorter side, extending a row only while doing so keeps
// the worst aspect ratio in it from getting worse.
//
// The naive alternative, slicing the rectangle in proportion, produces
// slivers one pixel wide that cannot be labelled, clicked or compared, which
// defeats the point of drawing it at all.
function squarify(items, x, y, w, h) {
  const placed = [];
  const total = items.reduce((s, it) => s + it.value, 0);
  if (total <= 0 || w <= 0 || h <= 0) return placed;

  const scale = (w * h) / total;
  const queue = items.map((it) => ({ ...it, area: it.value * scale }));

  let rect = { x, y, w, h };
  let row = [];
  let i = 0;

  while (i < queue.length) {
    const side = Math.min(rect.w, rect.h);
    const next = queue[i];

    if (row.length === 0 || worst([...row, next], side) <= worst(row, side)) {
      row.push(next);
      i++;
      continue;
    }
    rect = flush(row, rect, placed);
    row = [];
  }
  if (row.length) flush(row, rect, placed);

  return placed;
}

function worst(row, side) {
  const sum = row.reduce((s, r) => s + r.area, 0);
  if (sum <= 0 || side <= 0) return Infinity;

  let max = -Infinity;
  let min = Infinity;
  for (const r of row) {
    if (r.area > max) max = r.area;
    if (r.area < min) min = r.area;
  }
  if (min <= 0) return Infinity;

  const s2 = side * side;
  const sum2 = sum * sum;
  return Math.max((s2 * max) / sum2, sum2 / (s2 * min));
}

// flush places a finished row along the shorter side and returns what is
// left of the rectangle.
function flush(row, rect, placed) {
  const sum = row.reduce((s, r) => s + r.area, 0);
  const vertical = rect.w >= rect.h;
  const thickness = vertical ? sum / rect.h : sum / rect.w;

  let offset = 0;
  for (const r of row) {
    const length = (r.area / sum) * (vertical ? rect.h : rect.w);
    placed.push({
      ...r,
      x: vertical ? rect.x : rect.x + offset,
      y: vertical ? rect.y + offset : rect.y,
      w: vertical ? thickness : length,
      h: vertical ? length : thickness,
    });
    offset += length;
  }

  return vertical
    ? { x: rect.x + thickness, y: rect.y, w: rect.w - thickness, h: rect.h }
    : { x: rect.x, y: rect.y + thickness, w: rect.w, h: rect.h - thickness };
}

function drawMap(node) {
  const width = Math.max(320, out.clientWidth - 46);
  const height = Math.round(Math.min(620, Math.max(320, width * 0.46)));

  const map = svg("svg", {
    id: "map",
    viewBox: `0 0 ${width} ${height}`,
    width: "100%",
    height,
    role: "img",
  });

  const kids = (node.children || []).filter((c) => c.size > 0);

  // The directory's own files are a tile too, otherwise a folder holding
  // one enormous file and three small subfolders looks almost empty.
  const items = kids.map((c) => ({ node: c, value: c.size, label: c.name, drill: true }));
  if (node.own > 0) {
    items.push({ node, value: node.own, label: "(files here)", drill: false });
  }
  items.sort((a, b) => b.value - a.value);

  if (!items.length) {
    map.append(svg("text", { x: 14, y: 26, fill: "#71767f", "font-size": 12 },
      "This folder holds nothing measurable."));
    return map;
  }

  for (const t of squarify(items, 0, 0, width, height)) {
    const cat = t.node.category || "unknown";
    const g = svg("g");

    const r = svg("rect", {
      x: t.x.toFixed(1),
      y: t.y.toFixed(1),
      width: Math.max(0, t.w - 1).toFixed(1),
      height: Math.max(0, t.h - 1).toFixed(1),
      rx: 4,
      fill: catColor(cat),
    });

    r.addEventListener("mousemove", (ev) => showTip(ev, t));
    r.addEventListener("mouseleave", hideTip);
    if (t.drill && (t.node.children || []).length) {
      r.addEventListener("click", () => {
        hideTip();
        path.push(t.node);
        render();
      });
    }
    g.append(r);

    // Labels only where they fit. A clipped label is worse than none.
    if (t.w > 64 && t.h > 26) {
      g.append(svg("text", { x: (t.x + 8).toFixed(1), y: (t.y + 19).toFixed(1) },
        clip(t.label, t.w - 14)));
      if (t.h > 42) {
        g.append(svg("text", {
          x: (t.x + 8).toFixed(1),
          y: (t.y + 34).toFixed(1),
          class: "sub",
        }, bytes(t.value)));
      }
    }
    map.append(g);
  }
  return map;
}

function clip(s, px) {
  const max = Math.floor(px / 6.6);
  return s.length <= max ? s : s.slice(0, Math.max(1, max - 1)) + "…";
}

function showTip(ev, t) {
  tip.replaceChildren(
    el("div", { class: "n" }, `${t.label} · ${bytes(t.value)}`),
    el("div", { class: "p" }, t.node.path || ""),
    el("div", { class: "muted small" },
      (t.node.category || "unknown") + (t.node.note ? " · " + t.node.note : "")));

  tip.hidden = false;
  const pad = 14;
  const r = tip.getBoundingClientRect();
  let x = ev.clientX + pad;
  let y = ev.clientY + pad;
  if (x + r.width > window.innerWidth - 8) x = ev.clientX - r.width - pad;
  if (y + r.height > window.innerHeight - 8) y = ev.clientY - r.height - pad;
  tip.style.left = `${Math.max(8, x)}px`;
  tip.style.top = `${Math.max(8, y)}px`;
}

function hideTip() { tip.hidden = true; }

// ---------------------------------------------------------------- render

function render() {
  if (!current) return;
  out.replaceChildren();

  renderStats(current);
  renderCategories(current);
  renderTreemap();
  renderBiggest(current);
  renderFiles(current);
  renderSkipped(current);
}

function renderDrives(volumes) {
  const host = $("drivelist");
  host.replaceChildren();
  if (!volumes?.length) {
    $("drives").hidden = true;
    return;
  }

  for (const v of volumes) {
    const pct = v.total ? (v.used / v.total) * 100 : 0;
    // Under a tenth left is the state people come here in, so it is the
    // one place the interface raises its voice.
    const tight = v.total && v.free / v.total < 0.1;

    host.append(el("div", { class: "drive" },
      el("div", { class: "head" },
        el("div", { class: "name" }, v.path,
          v.label ? el("small", {}, v.label) : null),
        el("div", { class: "pc" }, `${pct.toFixed(0)}%`)),
      el("div", { class: "gauge" + (tight ? " tight" : "") },
        el("span", { style: `width:${pct}%` })),
      el("div", { class: "line" },
        el("span", {}, `${bytes(v.used)} used`),
        el("span", {}, `${bytes(v.free)} free of ${bytes(v.total)}`))));
  }
  $("drives").hidden = false;
}

function renderStats(rep) {
  const stat = (n, k, sub) => el("div", { class: "stat" },
    el("div", { class: "n" }, n),
    el("div", { class: "k" }, k),
    sub ? el("div", { class: "sub" }, sub) : null);

  const pct = rep.total ? ((rep.reclaimable / rep.total) * 100).toFixed(0) : "0";
  const title = rep.root || (current?.volumes?.length > 1 ? "This machine" : "Scan");

  const card = el("section", { class: "block" },
    el("h2", {}, shortPath(title, 80)),
    el("div", { class: "stats" },
      stat(bytes(rep.total), "measured", `${count(rep.files)} files in ${count(rep.dirs)} folders`),
      stat(bytes(rep.reclaimable), "recoverable", `${pct}% of what was measured`),
      stat(Math.round(rep.duration / 1e9) + "s", "scan time",
        rep.partial ? "stopped early, totals are partial" : "complete")));

  // The gap between what the drives report as used and what the walk could
  // read is permission, not absence, and saying so beats quietly showing
  // the smaller number.
  if (current?.volume_used) {
    const cov = (rep.total / current.volume_used) * 100;
    card.append(el("p", { class: "muted small coverage" },
      `This accounts for ${cov.toFixed(0)}% of the ${bytes(current.volume_used)} `
      + `the drives report as used. The rest is folders this account cannot read.`));
  }

  out.append(card);
}

function renderCategories(rep) {
  const bar = el("div", { class: "catbar" });
  const legend = el("div", { class: "legend" });

  for (const c of rep.categories || []) {
    if (c.size <= 0) continue;

    bar.append(el("span", {
      class: "cat-" + c.category,
      style: `width:${c.share}%`,
      title: `${c.category}: ${bytes(c.size)}`,
    }));

    legend.append(el("div", { class: "leg" },
      el("i", { class: "cat-" + c.category }),
      el("b", {}, c.category),
      el("span", {}, bytes(c.size)),
      el("span", { class: "pc" }, `${c.share.toFixed(1)}%`),
      c.reclaimable ? el("span", { class: "pc" }, "· recoverable") : null));
  }

  out.append(el("section", { class: "block" },
    el("h2", {}, "what it is"), bar, legend,
    el("p", { class: "muted small", style: "margin:12px 0 0" },
      "Recoverable means cache and rebuildable: lost without consequence, or "
      + "one command away from existing again. Data and system are never "
      + "counted in it.")));
}

function renderTreemap() {
  const node = path[path.length - 1];

  const crumbs = el("div", { class: "crumbs" });
  path.forEach((n, i) => {
    if (i) crumbs.append(el("span", { class: "sep" }, "/"));
    crumbs.append(el("button", {
      class: "crumb",
      type: "button",
      "aria-current": i === path.length - 1 ? "true" : "false",
      onclick: () => { path = path.slice(0, i + 1); render(); },
    }, i === 0 ? shortPath(n.path, 42) : n.name));
  });

  out.append(el("section", { class: "block" },
    el("h2", {}, `map · ${bytes(node.size)}`),
    crumbs,
    drawMap(node),
    el("p", { class: "muted small", style: "margin:12px 0 0" },
      "Area is size. Click a folder to go into it, the trail above goes back.")));
}

function renderBiggest(rep) {
  if (!rep.biggest?.length) return;

  out.append(el("section", { class: "block" },
    el("h2", {}, "biggest folders"),
    el("div", { class: "scroll" }, table(
      [{ label: "folder" }, { label: "what" }, { label: "size", num: true }, { label: "files", num: true }],
      rep.biggest.map((d) => [
        { node: el("span", { class: "path", title: d.path }, shortPath(d.path, 72)), cls: "path" },
        { node: chip(d.category) },
        bytes(d.size),
        count(d.files),
      ])))));
}

function renderFiles(rep) {
  if (!rep.largest_files?.length) return;

  out.append(el("section", { class: "block" },
    el("h2", {}, "biggest files"),
    el("div", { class: "scroll" }, table(
      [{ label: "file" }, { label: "what" }, { label: "size", num: true }, { label: "changed" }],
      rep.largest_files.slice(0, 20).map((f) => [
        { node: el("span", { class: "path", title: f.path }, shortPath(f.path, 72)), cls: "path" },
        { node: chip(f.category) },
        bytes(f.size),
        (f.mod_time || "").slice(0, 10),
      ])))));
}

function renderSkipped(rep) {
  if (!rep.skipped?.length) return;

  out.append(el("div", { class: "notice" },
    el("h2", {}, "not measured"),
    el("p", {}, `${count(rep.skipped.length)} folders could not be read, so the `
      + `totals above are a floor rather than the whole disk.`),
    el("p", { class: "muted small mono" },
      rep.skipped.slice(0, 4).map((s) => s.path).join("  ·  "))));
}

function chip(cat) {
  return el("span", { class: "chip cat-" + (cat || "unknown") }, cat || "unknown");
}

function table(headers, rows) {
  const thead = el("thead", {}, el("tr", {},
    headers.map((h) => el("th", { class: h.num ? "num" : null }, h.label))));

  const tbody = el("tbody", {}, rows.map((cells) => el("tr", {},
    cells.map((c, i) => el("td", {
      class: [headers[i].num ? "num" : "", c?.cls || ""].join(" ").trim() || null,
    }, c?.node ?? c)))));

  return el("table", {}, thead, tbody);
}

// ---------------------------------------------------------------- driving

async function start(ev, pathOverride) {
  ev?.preventDefault();

  // No path means the whole machine, which is what opening the window does.
  const p = pathOverride !== undefined ? pathOverride : $("path").value.trim();

  out.replaceChildren();
  current = null;
  setRunning(true);
  status.textContent = "scanning…";

  const q = new URLSearchParams({ depth: $("depth").value });
  if (p) q.set("path", p);
  try {
    const r = await fetch("api/scan?" + q, { method: "POST" });
    const body = await r.json();
    if (!r.ok) throw new Error(body.error || `request failed (${r.status})`);
  } catch (err) {
    fail(err);
    return;
  }

  // A scan takes tens of seconds, so it is a job that is polled rather than
  // a request held open while the disk is read.
  poll = setInterval(tick, 400);
  tick();
}

async function tick() {
  let s;
  try {
    s = await (await fetch("api/status")).json();
  } catch (err) {
    fail(err);
    return;
  }

  if (s.state === "running") {
    $("pline").textContent =
      `${bytes(s.bytes)} · ${count(s.files)} files · ${count(s.dirs)} folders`;
    $("pcur").textContent = s.current || "";
    return;
  }

  clearInterval(poll);
  poll = null;
  setRunning(false);

  if (s.state === "error") {
    out.replaceChildren(el("div", { class: "notice" },
      el("h2", {}, "could not scan"), el("p", {}, s.error)));
    status.textContent = "failed";
    return;
  }
  if (s.state !== "done") return;

  current = s.report;
  path = [current.tree];
  renderDrives(current.volumes);
  status.textContent = `${bytes(current.total)} in ${(current.duration / 1e9).toFixed(1)}s`;
  render();
}

function fail(err) {
  clearInterval(poll);
  poll = null;
  setRunning(false);
  out.replaceChildren(el("div", { class: "notice" },
    el("h2", {}, err instanceof TypeError ? "not running" : "error"),
    el("p", {}, err instanceof TypeError
      ? "diskmap is no longer running. Close this window and start it again."
      : err.message)));
  status.textContent = "failed";
}

function setRunning(on) {
  $("progress").hidden = !on;
  $("go").disabled = on;
  $("stop").hidden = !on;
  $("rescan").hidden = on;
  if (on) {
    $("pline").textContent = "starting…";
    $("pcur").textContent = "";
  }
}

async function stop() {
  try {
    await fetch("api/cancel", { method: "POST" });
  } catch {
    /* the status poll will notice */
  }
}

function heartbeat() {
  setInterval(() => {
    fetch("api/ping", { method: "POST", keepalive: true }).catch(() => {});
  }, 2000);
}

let resizeTimer = null;
window.addEventListener("resize", () => {
  if (!current) return;
  clearTimeout(resizeTimer);
  // The treemap is laid out in pixels, so it has to be recomputed rather
  // than stretched, and recomputing it on every resize event is wasteful.
  resizeTimer = setTimeout(render, 160);
});

async function boot() {
  $("form").addEventListener("submit", start);
  $("stop").addEventListener("click", stop);
  $("rescan").addEventListener("click", () => start(null, ""));
  heartbeat();

  try {
    const meta = await (await fetch("api/meta")).json();
    $("version").textContent = meta.version;
    $("places").replaceChildren(
      ...(meta.suggestions || []).map((p) => el("option", { value: p })));
    // Drawn before anything is scanned: the operating system already knows
    // how full the drives are, and making the user wait to be told that is
    // a wasted minute.
    renderDrives(meta.volumes);
  } catch {
    /* the page still works without the overview */
  }

  // Nobody opened this to answer a question about which folder to look at.
  start(null, "");
}

boot();
