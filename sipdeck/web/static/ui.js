// Small DOM toolkit. Text is always set with textContent / attributes —
// never innerHTML — so data from the server can't become markup.

export function h(tag, attrs, ...kids) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v === undefined || v === null || v === false) continue;
    if (k === 'class') el.className = v;
    else if (k.startsWith('on') && typeof v === 'function') el.addEventListener(k.slice(2), v);
    else if (k === 'value') el.value = v;
    else if (k === 'checked') el.checked = !!v;
    else if (k === 'href' && !/^(\/|#|https?:)/.test(String(v))) continue; // no javascript: URLs
    else el.setAttribute(k, v === true ? '' : String(v));
  }
  add(el, kids);
  return el;
}

function add(el, kids) {
  for (const k of kids.flat(Infinity)) {
    if (k === null || k === undefined || k === false) continue;
    el.append(k instanceof Node ? k : document.createTextNode(String(k)));
  }
}

export function clear(el) { while (el.firstChild) el.firstChild.remove(); return el; }

// ---- API ----
let csrf = '';
export function setCSRF(t) { csrf = t || ''; }

export class ApiError extends Error {}

export async function api(method, path, body, opts = {}) {
  const init = { method, headers: {}, credentials: 'same-origin' };
  if (method !== 'GET') init.headers['X-CSRF-Token'] = csrf;
  if (body instanceof FormData) init.body = body;
  else if (body !== undefined) { init.headers['Content-Type'] = 'application/json'; init.body = JSON.stringify(body); }
  const res = await fetch('/api' + path, init);
  if (res.status === 401 && !opts.allow401) { window.dispatchEvent(new Event('sipdeck:logout')); throw new ApiError('Please log in again'); }
  const data = res.headers.get('Content-Type')?.includes('json') ? await res.json() : null;
  if (!res.ok) throw new ApiError((data && data.error) || `Request failed (${res.status})`);
  if (method !== 'GET') window.dispatchEvent(new Event('sipdeck:changed'));
  return data;
}

// ---- feedback ----
export function toast(msg, bad = false) {
  const t = h('div', { class: 'toast' + (bad ? ' bad' : ''), role: 'status' }, msg);
  document.getElementById('toasts').append(t);
  setTimeout(() => t.remove(), bad ? 7000 : 3500);
}

export async function attempt(fn, okMsg) {
  try { const r = await fn(); if (okMsg) toast(okMsg); return r; }
  catch (e) { toast(e.message, true); throw e; }
}

export function modal(title, body, { onSave, saveLabel = 'Save', wide = false } = {}) {
  return new Promise((resolve) => {
    const err = h('div', { class: 'err', hidden: true });
    const close = (v) => { bg.remove(); document.removeEventListener('keydown', esc); resolve(v); };
    const esc = (e) => { if (e.key === 'Escape') close(null); };
    const save = h('button', { class: 'btn primary', type: 'submit' }, saveLabel);
    const form = h('form', { class: 'modal' + (wide ? ' wide' : ''), onsubmit: async (e) => {
      e.preventDefault();
      if (!onSave) return close(true);
      save.disabled = true; err.hidden = true;
      try { close(await onSave() ?? true); }
      catch (ex) { err.textContent = ex.message; err.hidden = false; save.disabled = false; }
    } },
      h('header', {}, title, h('span', { class: 'spacer' }), h('button', { class: 'btn small', type: 'button', 'aria-label': 'Close', onclick: () => close(null) }, '✕')),
      h('div', { class: 'body' }, h('div', { class: 'form' }, err, body)),
      h('footer', {}, h('button', { class: 'btn', type: 'button', onclick: () => close(null) }, 'Cancel'), onSave ? save : null));
    const bg = h('div', { class: 'modal-bg', onmousedown: (e) => { if (e.target === bg) close(null); } }, form);
    document.body.append(bg);
    document.addEventListener('keydown', esc);
    setTimeout(() => form.querySelector('input,select,textarea')?.focus(), 30);
  });
}

export function confirmBox(msg, label = 'Delete') {
  return modal('Are you sure?', h('p', {}, msg), { saveLabel: label });
}

// ---- formatting ----
export const fmtTime = (t) => t ? new Date(t).toLocaleString([], { dateStyle: 'medium', timeStyle: 'short' }) : '—';
export const fmtSecs = (s) => { s = Math.round(s || 0); return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, '0')}`; };
export function pill(text, kind = '') { return h('span', { class: 'pill ' + kind }, text); }

// ---- form fields ----
// A field spec: {key, label, type, hint, options, required, ...}. Each
// renderer returns {el, get()} so forms can be built from data.
export function field(spec, value) {
  const id = 'f-' + spec.key + '-' + Math.random().toString(36).slice(2, 7);
  const wrap = (input, inline) => h('div', { class: 'field' },
    inline ? null : h('label', { for: id }, spec.label), input, spec.hint ? h('div', { class: 'hint' }, spec.hint) : null);
  const t = spec.type || 'text';
  if (t === 'checkbox') {
    const i = h('input', { type: 'checkbox', id, checked: !!value });
    return { el: wrap(h('label', { class: 'check', for: id }, i, spec.label), true), get: () => i.checked };
  }
  if (t === 'select') {
    const opts = typeof spec.options === 'function' ? spec.options() : spec.options;
    const s = h('select', { id }, spec.blank !== undefined ? h('option', { value: '' }, spec.blank) : null,
      opts.map(([v, l]) => h('option', { value: v }, l)));
    s.value = value ?? (spec.blank !== undefined ? '' : opts[0]?.[0] ?? '');
    return { el: wrap(s), get: () => s.value };
  }
  if (t === 'multi') {
    const opts = typeof spec.options === 'function' ? spec.options() : spec.options;
    const set = new Set(value || []);
    const boxes = opts.map(([v, l]) => { const c = h('input', { type: 'checkbox', value: v, checked: set.has(v) }); return [v, c, h('label', { class: 'check' }, c, l)]; });
    const el = h('div', { class: 'field' }, h('label', {}, spec.label),
      boxes.length ? h('div', { class: 'checks' }, boxes.map((b) => b[2])) : h('div', { class: 'muted' }, spec.emptyText || 'Nothing to choose yet'),
      spec.hint ? h('div', { class: 'hint' }, spec.hint) : null);
    return { el, get: () => boxes.filter((b) => b[1].checked).map((b) => b[0]) };
  }
  if (t === 'order') { // ordered multi-select (e.g. trunk failover order)
    const opts = typeof spec.options === 'function' ? spec.options() : spec.options;
    let list = [...(value || [])];
    const box = h('div');
    const label = (v) => (opts.find((o) => o[0] === v) || [v, v])[1];
    const draw = () => {
      clear(box);
      list.forEach((v, i) => box.append(h('div', { class: 'row ordrow' }, h('span', { class: 'pill' }, String(i + 1)), label(v),
        h('button', { class: 'btn small', type: 'button', disabled: i === 0, onclick: () => { [list[i - 1], list[i]] = [list[i], list[i - 1]]; draw(); } }, '↑'),
        h('button', { class: 'btn small danger', type: 'button', onclick: () => { list.splice(i, 1); draw(); } }, 'Remove'))));
      const rest = opts.filter((o) => !list.includes(o[0]));
      if (rest.length) {
        const s = h('select', {}, h('option', { value: '' }, '+ Add…'), rest.map(([v, l]) => h('option', { value: v }, l)));
        s.onchange = () => { if (s.value) { list.push(s.value); draw(); } };
        box.append(s);
      }
    };
    draw();
    return { el: h('div', { class: 'field' }, h('label', {}, spec.label), box, spec.hint ? h('div', { class: 'hint' }, spec.hint) : null), get: () => list };
  }
  if (t === 'list') {
    const i = h('input', { type: 'text', id, value: (value || []).join(', '), placeholder: spec.placeholder });
    return { el: wrap(i), get: () => i.value.split(/[,\s]+/).map((x) => x.trim()).filter(Boolean) };
  }
  if (t === 'number') {
    const i = h('input', { type: 'number', id, value: value ?? spec.default ?? '', min: spec.min, max: spec.max });
    return { el: wrap(i), get: () => (i.value === '' ? 0 : Number(i.value)) };
  }
  if (t === 'secret') {
    const i = h('input', { type: 'password', id, value: value ?? '', autocomplete: 'new-password', placeholder: spec.placeholder });
    const show = h('button', { class: 'btn small', type: 'button', onclick: async () => {
      if (i.value === '••••••••' && spec.reveal) i.value = await spec.reveal();
      i.type = i.type === 'password' ? 'text' : 'password';
    } }, 'Show');
    return { el: wrap(h('div', { class: 'secret' }, i, show)), get: () => i.value };
  }
  if (t === 'custom') return spec.render(value);
  const i = h('input', { type: t === 'email' ? 'email' : t === 'time' ? 'time' : 'text', id, value: value ?? '', placeholder: spec.placeholder, autocomplete: 'off' });
  return { el: wrap(i), get: () => i.value.trim() };
}

// Build a form from specs; returns {el, values()}.
export function form(specs, obj = {}) {
  const fs = specs.filter((s) => !s.when || s.when(obj)).map((s) => [s, field(s, obj[s.key])]);
  const layout = [];
  for (let i = 0; i < fs.length; i++) {
    const [s, f] = fs[i];
    if (s.half && fs[i + 1]?.[0].half) { layout.push(h('div', { class: 'two' }, f.el, fs[i + 1][1].el)); i++; }
    else layout.push(f.el);
  }
  return { el: h('div', { class: 'form' }, layout), values: () => Object.fromEntries(fs.map(([s, f]) => [s.key, f.get()])) };
}

export function table(cols, rows, empty = 'Nothing here yet.') {
  if (!rows.length) return h('div', { class: 'table-wrap' }, h('div', { class: 'empty' }, empty));
  return h('div', { class: 'table-wrap' }, h('table', {},
    h('thead', {}, h('tr', {}, cols.map((c) => h('th', {}, c.label)))),
    h('tbody', {}, rows.map((r) => h('tr', {}, cols.map((c) => h('td', { class: c.class }, c.get(r))))))));
}
