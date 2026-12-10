'use strict';

// Every API call goes through nginx, same origin as this page (see nginx.conf).
const API = {
  order: '/api/order',
  analytics: '/api/analytics',
  worker: '/api/worker',
  prom: '/api/prometheus',
};

// Mirrors database/oltp/seed/seed.sql: which items belong to which restaurant.
const MENU = [
  { itemId: 1, restaurantId: 1 },
  { itemId: 2, restaurantId: 1 },
  { itemId: 3, restaurantId: 2 },
];

const POLL_MS = 3000;
const HISTORY_POINTS = 40; // 40 x 3s = the last 2 minutes

const $ = (sel) => document.querySelector(sel);
const esc = (s) => String(s).replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
const rupees = (paise) => (paise / 100).toLocaleString('en-IN', { style: 'currency', currency: 'INR' });
const count = (n) => Math.round(n).toLocaleString('en-IN');
const ms = (n) => (n < 10 ? n.toFixed(1) : Math.round(n).toString());
const clamp = (n, lo, hi) => Math.min(hi, Math.max(lo, Math.floor(Number(n) || lo)));
// crypto.randomUUID only works on https or localhost, and the deployed demo may be plain http.
const newKey = () => `ui-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`;

const STATUS_TEXT = {
  0: 'No response', 200: 'OK', 201: 'Created', 400: 'Bad Request', 404: 'Not Found',
  422: 'Unprocessable Entity', 500: 'Internal Server Error', 502: 'Bad Gateway', 504: 'Gateway Timeout',
};

// ---------- HTTP helpers ----------

// timedFetch never throws: network failures come back as status 0, so callers
// can render every outcome the same way.
async function timedFetch(url, { timeoutMs = 10000, ...options } = {}) {
  const start = performance.now();
  try {
    const res = await fetch(url, { ...options, signal: AbortSignal.timeout(timeoutMs) });
    const text = await res.text();
    let body = text;
    try { body = JSON.parse(text); } catch { /* the APIs answer errors in plain text */ }
    return { status: res.status, ok: res.ok, ms: performance.now() - start, headers: res.headers, body };
  } catch (err) {
    return { status: 0, ok: false, ms: performance.now() - start, headers: new Headers(), body: err.message || String(err) };
  }
}

function postOrder(req, key) {
  const headers = { 'Content-Type': 'application/json' };
  if (key) headers['Idempotency-Key'] = key;
  return timedFetch(`${API.order}/orders`, { method: 'POST', headers, body: JSON.stringify(req) });
}

// ---------- small render helpers ----------

// Status always shows an icon and words, never color alone.
function pill(kind, text) {
  return `<span class="pill ${kind}">${esc(text)}</span>`;
}
function httpPill(status) {
  const label = `${status || ''} ${STATUS_TEXT[status] || ''}`.trim();
  if (status >= 200 && status < 300) return pill('good', `✓ ${label}`);
  if (status >= 400 && status < 500) return pill('warning', `⚠ ${label}`);
  return pill('critical', `✕ ${label}`);
}
function bodyBlock(body) {
  const text = typeof body === 'string' ? body.trim().slice(0, 600) : JSON.stringify(body, null, 2);
  return `<pre>${esc(text || '(empty body)')}</pre>`;
}
function kv(pairs) {
  return `<div class="kv">${pairs.map(([k, v]) => `<div><span class="k">${esc(k)}</span><span class="v">${esc(v)}</span></div>`).join('')}</div>`;
}
function percentile(values, p) {
  if (!values.length) return NaN;
  const sorted = [...values].sort((a, b) => a - b);
  return sorted[Math.min(sorted.length - 1, Math.ceil((p / 100) * sorted.length) - 1)];
}

// ---------- request log ----------

function logRow(request, status, latencyMs, result) {
  const tbody = $('#log-body');
  const tr = document.createElement('tr');
  tr.innerHTML = `<td>${new Date().toLocaleTimeString()}</td><td>${esc(request)}</td><td>${httpPill(status)}</td>`
    + `<td class="num">${latencyMs == null ? '–' : `${ms(latencyMs)} ms`}</td><td>${esc(result)}</td>`;
  tbody.prepend(tr);
  while (tbody.rows.length > 200) tbody.deleteRow(-1);
}
function resultSummary(res) {
  if (res.ok && res.body && res.body.order_id) return `order #${res.body.order_id} · ${rupees(res.body.total_amount_paise)}`;
  return typeof res.body === 'string' ? res.body.trim().slice(0, 90) : JSON.stringify(res.body).slice(0, 90);
}

// ---------- service health ----------

async function pollHealth() {
  await Promise.all(['order', 'analytics', 'worker'].map(async (name) => {
    const res = await timedFetch(`${API[name]}/health`, { timeoutMs: 2000 });
    const el = document.querySelector(`[data-health="${name}"] .pill`);
    el.className = `pill ${res.ok ? 'good' : 'critical'}`;
    el.textContent = res.ok ? '✓ Up' : '✕ Down';
  }));
}

// ---------- 1. single order ----------

function readOrderForm() {
  const f = $('#order-form');
  return {
    customer_id: Number(f.customer_id.value),
    restaurant_id: Number(f.restaurant_id.value),
    item_id: Number(f.item_id.value),
    quantity: Number(f.quantity.value),
  };
}

async function sendOrder(reuseKey) {
  if (!reuseKey) $('#idem-key').value = newKey(); // a brand-new order gets a brand-new key
  const key = $('#idem-key').value.trim();
  const req = readOrderForm();
  const res = await postOrder(req, key);

  const replayed = res.headers.get('Idempotent-Replayed') === 'true';
  $('#order-result').innerHTML =
    `<div class="status-line">${httpPill(res.status)}<span class="muted">${ms(res.ms)} ms</span>`
    + `${replayed ? pill('', '↻ Idempotent replay: no new order created') : ''}</div>${bodyBlock(res.body)}`;

  const what = `POST /orders · cust ${req.customer_id}, rest ${req.restaurant_id}, item ${req.item_id} × ${req.quantity}${reuseKey ? ' (retry)' : ''}`;
  logRow(what, res.status, res.ms, (replayed ? 'replay of ' : '') + resultSummary(res));
}

// ---------- 2. idempotency race ----------

async function runRace() {
  const btn = $('#race-run');
  btn.disabled = true;
  const key = newKey();
  const req = { customer_id: 1, restaurant_id: 1, item_id: 1, quantity: 1 };

  // All 10 promises start before any is awaited, so the requests overlap.
  const results = await Promise.all(Array.from({ length: 10 }, () => postOrder(req, key)));

  const created = results.filter((r) => r.status === 201).length;
  const replayed = results.filter((r) => r.status === 200).length;
  const failed = results.length - created - replayed;
  const orderIds = new Set(results.filter((r) => r.ok).map((r) => r.body.order_id));
  const pass = created === 1 && failed === 0 && orderIds.size === 1;

  $('#race-result').innerHTML =
    `<div class="status-line">${pass ? pill('good', '✓ Exactly one order created') : pill('critical', '✕ Duplicate or failed orders')}`
    + `<span class="muted small">key ${esc(key)}</span></div>`
    + kv([['201 Created', created], ['200 Replayed', replayed], ['Failed', failed], ['Distinct order IDs', orderIds.size]])
    + '<p class="muted small">The browser sends about 6 of these at once. The integration test in CI fires all 10 truly in parallel.</p>';

  logRow(`10 × POST /orders, same key`, pass ? 201 : 500, null, `${created} created, ${replayed} replayed, ${failed} failed → order #${[...orderIds].join(', #')}`);
  btn.disabled = false;
}

// ---------- 3. load burst ----------

let stopLoad = false;

async function runLoad() {
  const total = clamp($('#load-total').value, 1, 5000);
  const parallel = clamp($('#load-conc').value, 1, 50);
  const startBtn = $('#load-run');
  const stopBtn = $('#load-stop');
  startBtn.disabled = true;
  stopBtn.disabled = false;
  stopLoad = false;

  let started = 0;
  const latencies = [];
  const statuses = {};
  const t0 = performance.now();

  const render = (finished) => {
    const done = latencies.length;
    const elapsed = (performance.now() - t0) / 1000;
    const ok = statuses[201] || 0;
    const head = finished
      ? `<div class="status-line">${done && ok === done ? pill('good', `✓ ${count(ok)} orders created`) : pill('warning', `⚠ ${count(done - ok)} of ${count(done)} requests failed`)}</div>`
      : `<div class="muted small">Running… ${count(done)} / ${count(total)}</div>`;
    $('#load-result').innerHTML = head
      + `<div class="progress"><span style="width:${(100 * done) / total}%"></span></div>`
      + kv([
        ['Completed', count(done)],
        ['Throughput', `${(done / Math.max(elapsed, 0.001)).toFixed(1)} /s`],
        ['p50 latency', done ? `${ms(percentile(latencies, 50))} ms` : '–'],
        ['p95 latency', done ? `${ms(percentile(latencies, 95))} ms` : '–'],
        ['p99 latency', done ? `${ms(percentile(latencies, 99))} ms` : '–'],
        ['Errors', count(done - ok)],
      ])
      + '<p class="muted small">Latency here is measured in the browser, so it includes the trip through nginx. The tiles above show the server-side view from Prometheus.</p>';
  };

  // A fixed number of "workers", each sending one request at a time: this is
  // how the burst keeps exactly `parallel` requests in flight.
  async function worker() {
    while (!stopLoad && started < total) {
      started++;
      const m = MENU[Math.floor(Math.random() * MENU.length)];
      const req = { customer_id: 1 + Math.floor(Math.random() * 2), restaurant_id: m.restaurantId, item_id: m.itemId, quantity: 1 + Math.floor(Math.random() * 5) };
      const res = await postOrder(req, newKey());
      latencies.push(res.ms);
      statuses[res.status] = (statuses[res.status] || 0) + 1;
    }
  }
  const timer = setInterval(() => render(false), 250);
  await Promise.all(Array.from({ length: parallel }, worker));
  clearInterval(timer);
  render(true);

  const elapsed = (performance.now() - t0) / 1000;
  logRow(`Load burst · ${count(latencies.length)} orders, ${parallel} parallel`, (statuses[201] || 0) === latencies.length ? 201 : 500,
    percentile(latencies, 95), `${(latencies.length / elapsed).toFixed(1)} orders/s · latency column is the p95`);
  startBtn.disabled = false;
  stopBtn.disabled = true;
}

// ---------- 4. analytics ----------

async function runAnalytics(fromUser) {
  const id = $('#analytics-restaurant').value;
  const res = await timedFetch(`${API.analytics}/analytics/dashboard?restaurant_id=${encodeURIComponent(id)}`);
  if (res.ok) {
    const d = res.body;
    $('#analytics-result').innerHTML =
      `<div class="status-line">${httpPill(res.status)}<span class="muted">${ms(res.ms)} ms · ${esc(d.restaurant_name)}</span></div>`
      + kv([['Total orders', count(d.total_orders)], ['Revenue', rupees(d.total_revenue_paise)], ['Avg order value', rupees(d.avg_order_value_paise)]]);
  } else {
    $('#analytics-result').innerHTML = `<div class="status-line">${httpPill(res.status)}<span class="muted">${ms(res.ms)} ms</span></div>${bodyBlock(res.body)}`;
  }
  if (fromUser) logRow(`GET /analytics/dashboard?restaurant_id=${id}`, res.status, res.ms, res.ok ? `${count(res.body.total_orders)} orders, ${rupees(res.body.total_revenue_paise)}` : resultSummary(res));
}

// ---------- 5. reconciliation ----------

const RECON_STATUS = {
  ok: ['good', '✓ In sync: OLTP and OLAP match exactly'],
  lagging: ['warning', '◔ Catching up: events still pending'],
  mismatch: ['critical', '✕ Mismatch with nothing pending: investigate'],
};

async function runRecon() {
  const res = await timedFetch(`${API.worker}/reconciliation`);
  if (!res.ok || typeof res.body !== 'object') {
    $('#recon-result').innerHTML = `<div class="status-line">${httpPill(res.status)}<span class="muted">CDC worker unreachable</span></div>`;
    return;
  }
  const r = res.body;
  const [kind, text] = RECON_STATUS[r.status] || ['critical', r.status];
  $('#recon-result').innerHTML =
    `<div class="status-line">${pill(kind, text)}<span class="muted small">checked ${new Date(r.checked_at).toLocaleTimeString()}</span></div>`
    + `<table><thead><tr><th></th><th class="num">Orders</th><th class="num">Revenue</th></tr></thead><tbody>`
    + `<tr><td>OLTP (orders DB)</td><td class="num">${count(r.oltp_orders)}</td><td class="num">${rupees(r.oltp_revenue_paise)}</td></tr>`
    + `<tr><td>OLAP (analytics DB)</td><td class="num">${count(r.olap_orders)}</td><td class="num">${rupees(r.olap_revenue_paise)}</td></tr>`
    + `</tbody></table><div style="height:8px"></div>`
    + kv([['Pending outbox events', count(r.pending_outbox_events)], ['Dead-lettered', count(r.dead_letter_events)], ['Buckets checked', count(r.buckets_checked)], ['Mismatched buckets', count(r.mismatches.length)]]);
}

// ---------- live metrics from Prometheus ----------

// Each tile is one PromQL query. `or vector(0)` turns "no data yet" into 0 for counters.
const orderP = (q) => `1000 * histogram_quantile(${q}, sum by (le) (rate(http_request_duration_seconds_bucket{job="order-service",handler="/orders"}[1m])))`;
const METRICS = [
  { label: 'Order API throughput', unit: 'req/s', q: 'sum(rate(http_requests_total{job="order-service",handler="/orders"}[1m])) or vector(0)', fmt: (v) => v.toFixed(1) },
  { label: 'Order API p95 latency', unit: 'ms', q: orderP(0.95), fmt: ms, empty: 'no orders in the last minute' },
  { label: 'Order API p99 latency', unit: 'ms', q: orderP(0.99), fmt: ms, empty: 'no orders in the last minute' },
  { label: 'DB insert p95 (orders table)', unit: 'ms', q: '1000 * histogram_quantile(0.95, sum by (le) (rate(db_query_duration_seconds_bucket{operation="insert_order"}[1m])))', fmt: ms, empty: 'no inserts in the last minute' },
  { label: 'Orders created', unit: '', q: 'sum(orders_created_total) or vector(0)', fmt: count, note: 'since order-service started' },
  { label: 'Idempotent replays', unit: '', q: 'sum(orders_idempotent_replays_total) or vector(0)', fmt: count, note: 'retries answered without a new order' },
  { label: 'CDC sync throughput', unit: 'events/s', q: 'sum(rate(cdc_events_processed_total[1m])) or vector(0)', fmt: (v) => v.toFixed(1) },
  { label: 'Outbox backlog', unit: 'events', q: 'sum(cdc_outbox_pending_events)', fmt: count, note: 'orders not yet in analytics' },
  { label: 'Replication lag', unit: 's', q: 'max(cdc_replication_lag_seconds)', fmt: (v) => v.toFixed(2), note: 'order written → in analytics' },
  { label: 'CDC sync failures', unit: '', q: 'sum(cdc_sync_failures_total) or vector(0)', fmt: count, note: 'each is retried automatically' },
  { label: 'Dead-lettered events', unit: '', q: 'sum(cdc_outbox_dead_letter_events)', fmt: count, note: 'gave up after 5 attempts' },
  { label: 'Analytics API p95 latency', unit: 'ms', q: '1000 * histogram_quantile(0.95, sum by (le) (rate(http_request_duration_seconds_bucket{job="analytics-service",handler="/analytics/dashboard"}[1m])))', fmt: ms, empty: 'no queries in the last minute' },
];

function buildTiles() {
  $('#tiles').innerHTML = METRICS.map((m, i) => `
    <div class="tile" data-i="${i}">
      <div class="label">${esc(m.label)}</div>
      <div class="value"><span class="num">–</span><span class="unit">${esc(m.unit)}</span></div>
      <div class="note">${esc(m.note || '')}</div>
      <svg role="img" aria-label="${esc(m.label)}, last 2 minutes"></svg>
    </div>`).join('');
  METRICS.forEach((m, i) => {
    m.history = [];
    const svg = document.querySelector(`.tile[data-i="${i}"] svg`);
    svg.addEventListener('mousemove', (e) => hoverSparkline(m, svg, e));
    svg.addEventListener('mouseleave', () => { $('#tooltip').hidden = true; drawSparkline(m, svg); });
  });
}

async function promQuery(query) {
  const res = await timedFetch(`${API.prom}/api/v1/query?query=${encodeURIComponent(query)}`, { timeoutMs: 3000 });
  if (!res.ok || res.body.status !== 'success') throw new Error('Prometheus unavailable');
  const result = res.body.data.result;
  return result.length ? parseFloat(result[0].value[1]) : NaN; // NaN = no data
}

async function pollMetrics() {
  let reachable = true;
  await Promise.all(METRICS.map(async (m, i) => {
    let v = NaN;
    try { v = await promQuery(m.q); } catch { reachable = false; }
    m.history.push(v);
    if (m.history.length > HISTORY_POINTS) m.history.shift();

    const tile = document.querySelector(`.tile[data-i="${i}"]`);
    tile.querySelector('.num').textContent = Number.isFinite(v) ? m.fmt(v) : '–';
    tile.querySelector('.note').textContent = Number.isFinite(v) ? (m.note || '') : (m.empty || 'no data yet');
    drawSparkline(m, tile.querySelector('svg'));
  }));
  $('#metrics-updated').textContent = reachable
    ? `Updated ${new Date().toLocaleTimeString()} · Prometheus scrapes every 5 s`
    : 'Prometheus unreachable';
}

// Sparkline: history in a muted line, the latest point in the accent color.
// The y-axis starts at zero so heights compare honestly.
function sparkGeometry(m, svg) {
  const w = svg.clientWidth || 200;
  const h = 34;
  const pad = 4;
  const finite = m.history.filter(Number.isFinite);
  const max = Math.max(...finite, 0) || 1;
  const x = (i) => pad + (i * (w - 2 * pad)) / (HISTORY_POINTS - 1);
  const y = (v) => h - pad - ((h - 2 * pad) * v) / max;
  const offset = HISTORY_POINTS - m.history.length; // new points enter from the right
  return { w, h, x: (i) => x(i + offset), y };
}

function drawSparkline(m, svg, hoverIndex) {
  const { w, h, x, y } = sparkGeometry(m, svg);
  let d = '';
  let penDown = false;
  m.history.forEach((v, i) => {
    if (!Number.isFinite(v)) { penDown = false; return; } // gaps stay gaps
    d += `${penDown ? 'L' : 'M'}${x(i).toFixed(1)},${y(v).toFixed(1)}`;
    penDown = true;
  });
  const last = m.history.length - 1;
  const lastV = m.history[last];
  let extra = '';
  if (hoverIndex != null && Number.isFinite(m.history[hoverIndex])) {
    extra = `<line class="cross" x1="${x(hoverIndex)}" x2="${x(hoverIndex)}" y1="0" y2="${h}"/>`
      + `<circle class="dot" cx="${x(hoverIndex)}" cy="${y(m.history[hoverIndex])}" r="4"/>`;
  } else if (Number.isFinite(lastV)) {
    extra = `<circle class="dot" cx="${x(last)}" cy="${y(lastV)}" r="4"/>`;
  }
  svg.setAttribute('viewBox', `0 0 ${w} ${h}`);
  svg.innerHTML = `<path class="line" d="${d}"/>${extra}`;
}

function hoverSparkline(m, svg, e) {
  if (!m.history.length) return;
  const { x } = sparkGeometry(m, svg);
  const px = e.clientX - svg.getBoundingClientRect().left;
  let best = 0;
  m.history.forEach((_, i) => { if (Math.abs(x(i) - px) < Math.abs(x(best) - px)) best = i; });
  drawSparkline(m, svg, best);

  const v = m.history[best];
  const ago = ((m.history.length - 1 - best) * POLL_MS) / 1000;
  const tip = $('#tooltip');
  tip.textContent = `${Number.isFinite(v) ? `${m.fmt(v)} ${m.unit}` : 'no data'} · ${ago ? `${ago}s ago` : 'now'}`;
  tip.style.left = `${e.clientX + 12}px`;
  tip.style.top = `${e.clientY - 28}px`;
  tip.hidden = false;
}

// ---------- wiring ----------

function every(ms, fn) {
  fn();
  return setInterval(fn, ms);
}

document.addEventListener('DOMContentLoaded', () => {
  $('#idem-key').value = newKey();
  $('#send-order').addEventListener('click', () => sendOrder(false));
  $('#retry-order').addEventListener('click', () => sendOrder(true));
  $('#race-run').addEventListener('click', runRace);
  $('#load-run').addEventListener('click', runLoad);
  $('#load-stop').addEventListener('click', () => { stopLoad = true; });
  $('#analytics-run').addEventListener('click', () => runAnalytics(true));
  $('#log-clear').addEventListener('click', () => { $('#log-body').innerHTML = ''; });

  buildTiles();
  every(POLL_MS, pollHealth);
  every(POLL_MS, pollMetrics);
  every(POLL_MS, () => { if ($('#recon-auto').checked) runRecon(); });
  setInterval(() => { if ($('#analytics-auto').checked) runAnalytics(false); }, POLL_MS);
});
