import { h, clear, api, setCSRF, toast, attempt, modal, confirmBox, fmtTime, fmtSecs, pill, field, form, table } from './ui.js';

const app = document.getElementById('app');
let session = null;
let status = null;

// ---------------- lookups shared by forms ----------------
const L = { extensions: [], trunks: [], media: [], moh: [], ringgroups: [], keyprofiles: [], settingprofiles: [], characters: [], menus: [] };
async function lookups(...names) {
  await Promise.all(names.map(async (n) => { L[n] = (await api('GET', '/' + n)) || []; }));
}
const extOpts = () => L.extensions.map((e) => [e.id, `${e.number} · ${e.name}`]);
const trunkOpts = () => L.trunks.map((t) => [t.id, `${t.name} (${KIND[t.kind] || t.kind})`]);
const mediaOpts = (cat) => () => L.media.filter((m) => !cat || m.category === cat || cat === '*').map((m) => [m.id, m.name]);
const mohOpts = () => L.moh.map((m) => [m.id, m.name]);
const extName = (id) => { const e = L.extensions.find((x) => x.id === id); return e ? `${e.number} · ${e.name}` : '—'; };
const KIND = { telnyx: 'Telnyx', ai: 'AI agent', homeassistant: 'Home Assistant', generic: 'Generic SIP' };
const CODECS = [['g722', 'G.722 (HD)'], ['ulaw', 'G.711 µ-law'], ['alaw', 'G.711 A-law'], ['opus', 'Opus'], ['g729', 'G.729'], ['gsm', 'GSM']];

// ---------------- shell ----------------
const NAV = [
  ['', 'Overview', 'dashboard'],
  ['Phones', null],
  ['Extensions', 'Extensions', 'extensions'],
  ['Phones', 'Phones & discovery', 'phones'],
  ['Keys', 'Key layouts', 'keyprofiles'],
  ['PhoneSettings', 'Phone settings', 'settingprofiles'],
  ['Calls', null],
  ['RingGroups', 'Ring groups', 'ringgroups'],
  ['Trunks', 'Trunks', 'trunks'],
  ['Routes', 'Routes', 'routes'],
  ['Codes', 'Feature codes', 'featurecodes'],
  ['Audio', null],
  ['Media', 'Media & hold music', 'media'],
  ['Voicemail', 'Voicemail', 'voicemail'],
  ['Wakeup', 'Wake-up calls', 'wakeup'],
  ['System', null],
  ['Settings', 'Settings', 'settings'],
];

let applyBtn, astDot, side;

function shell() {
  side = h('nav', { class: 'side' },
    h('div', { class: 'brand' }, h('span', { class: 'brand-mark' }, '☎'), 'SipDeck'),
    h('div', { class: 'nav' }, NAV.map(([sect, label, route]) => label === null
      ? h('div', { class: 'sect' }, sect)
      : h('a', { href: '#/' + route, 'data-route': route }, label))));
  applyBtn = h('button', { class: 'btn', onclick: applyChanges }, 'Apply changes');
  astDot = h('span', { class: 'dot', title: 'Asterisk connection' });
  const content = h('div', { class: 'content', id: 'content' });
  app.replaceChildren(h('div', { class: 'shell' }, side,
    h('div', { class: 'main' },
      h('div', { class: 'top' },
        h('button', { class: 'btn menu-btn', onclick: () => side.classList.toggle('open') }, '☰'),
        h('span', { class: 'row' }, astDot, h('span', { class: 'muted', id: 'astlabel' }, 'Asterisk')),
        h('span', { class: 'spacer' }),
        applyBtn,
        h('span', { class: 'muted' }, session.username),
        h('button', { class: 'btn', onclick: logout }, 'Log out')),
      content)));
}

async function refreshStatus() {
  try {
    status = await api('GET', '/status');
    astDot.className = 'dot' + (status.asterisk ? ' ok' : '');
    document.getElementById('astlabel').textContent = status.asterisk ? 'Asterisk connected' : 'Asterisk offline';
    applyBtn.className = 'btn' + (status.dirty ? ' primary pulse' : '');
    applyBtn.textContent = status.dirty ? 'Apply changes' : 'Up to date';
  } catch { /* handled by api() */ }
}

async function applyChanges() {
  applyBtn.disabled = true;
  try {
    const r = await api('POST', '/apply');
    toast(r.warning ? r.warning : r.changed?.length ? `Applied: ${r.changed.join(', ')}` : 'Nothing changed');
  } catch (e) { toast(e.message, true); }
  applyBtn.disabled = false;
  refreshStatus();
}

async function logout() {
  try { await api('POST', '/logout'); } catch { /* ignore */ }
  session = null; setCSRF(''); boot();
}

// ---------------- auth screens ----------------
function loginScreen(setup) {
  const err = h('div', { class: 'err', hidden: true });
  const specs = setup
    ? [{ key: 'token', label: 'Setup token', hint: 'Printed in the SipDeck log on first start, and saved in the data folder as setup-token.' },
      { key: 'username', label: 'Admin username', placeholder: 'admin' },
      { key: 'password', label: 'Password', type: 'secret', hint: 'At least 12 characters.' }]
    : [{ key: 'username', label: 'Username' }, { key: 'password', label: 'Password', type: 'secret' }];
  const f = form(specs);
  const btn = h('button', { class: 'btn primary', type: 'submit' }, setup ? 'Create admin' : 'Log in');
  app.replaceChildren(h('div', { class: 'login' }, h('form', { class: 'card', onsubmit: async (e) => {
    e.preventDefault(); btn.disabled = true; err.hidden = true;
    try {
      const r = await api('POST', setup ? '/setup' : '/login', f.values(), { allow401: true });
      session = r; setCSRF(r.csrf); start();
    } catch (ex) { err.textContent = ex.message; err.hidden = false; btn.disabled = false; }
  } }, h('div', { class: 'brand' }, h('span', { class: 'brand-mark' }, '☎'), 'SipDeck'),
  h('h1', {}, setup ? 'Welcome — create your admin' : 'Log in'), h('div', { class: 'form' }, err, f.el, btn))));
}

async function boot() {
  const s = await api('GET', '/session', undefined, { allow401: true });
  if (!s.authenticated) return loginScreen(s.setup_required);
  session = s; setCSRF(s.csrf); start();
}

function start() {
  shell();
  route();
  refreshStatus();
}
window.addEventListener('hashchange', route);
window.addEventListener('sipdeck:logout', () => { if (session) { session = null; boot(); } });
let statusTimer;
window.addEventListener('sipdeck:changed', () => { clearTimeout(statusTimer); statusTimer = setTimeout(refreshStatus, 300); });
setInterval(() => { if (session && document.visibilityState === 'visible') refreshStatus(); }, 15000);

const PAGES = {};
async function route() {
  if (!session) return;
  const name = (location.hash.replace(/^#\/?/, '') || 'dashboard').split('/')[0];
  const page = PAGES[name] || PAGES.dashboard;
  side.classList.remove('open');
  for (const a of side.querySelectorAll('a')) a.classList.toggle('active', a.dataset.route === name);
  const c = document.getElementById('content');
  clear(c);
  try { await page(c); } catch (e) { c.append(h('div', { class: 'err' }, e.message)); }
}

function header(c, title, lede, ...actions) {
  c.append(h('div', { class: 'toolbar' }, h('div', {}, h('h1', {}, title), lede ? h('p', { class: 'lede' }, lede) : null), h('span', { class: 'spacer' }), actions));
}

// Generic list + modal editor for a collection.
function crudPage({ title, lede, path, cols, fields, defaults = {}, empty, needs = [], rowActions, editTitle, below }) {
  return async function render(c) {
    await lookups(...needs);
    const items = (await api('GET', '/' + path)) || [];
    const edit = async (item) => {
      const obj = item ? structuredClone(item) : structuredClone(typeof defaults === 'function' ? defaults() : defaults);
      const specs = typeof fields === 'function' ? fields(obj) : fields;
      const f = form(specs, obj);
      const saved = await modal(item ? `Edit ${editTitle || title.replace(/s$/, '').toLowerCase()}` : `New ${editTitle || title.replace(/s$/, '').toLowerCase()}`, f.el, {
        wide: specs.some((s) => s.wide),
        onSave: async () => {
          const body = { ...obj, ...f.values() };
          delete body.id;
          return item ? api('PUT', `/${path}/${item.id}`, body) : api('POST', '/' + path, body);
        },
      });
      if (saved) { toast('Saved'); route(); }
    };
    header(c, title, lede, h('button', { class: 'btn primary', onclick: () => edit(null) }, '+ Add'));
    c.append(table([...cols, { label: '', class: 'actions', get: (r) => [
      ...(rowActions ? rowActions(r) : []),
      h('button', { class: 'btn small', onclick: () => edit(r) }, 'Edit'), ' ',
      r.builtin ? null : h('button', { class: 'btn small danger', onclick: async () => {
        if (await confirmBox(`Delete “${r.name || r.number || r.code}”?`)) { await attempt(() => api('DELETE', `/${path}/${r.id}`), 'Deleted'); route(); }
      } }, 'Delete')] }], items, empty));
    if (below) await below(c, items);
  };
}

// ---------------- custom field renderers ----------------
function destField(label, key, opts = {}) {
  return { key, label, type: 'custom', render: (v) => {
    v = v || { type: opts.allowNone ? '' : 'extension', target: '', number: '' };
    const types = [['extension', 'Ring an extension'], ['ringgroup', 'Ring group'], ['voicemail', 'Voicemail box'], ['trunk', 'Trunk / AI agent / Home Assistant'],
      ['playback', 'Play a recording'], ['moh', 'Hold music'], ['hangup', 'Hang up']];
    if (opts.wakeup) types.splice(6, 0, ['wakeup', 'Wake-up call menu']);
    const typeSel = h('select', {}, opts.allowNone ? h('option', { value: '' }, 'None') : null, types.map(([a, b]) => h('option', { value: a }, b)));
    typeSel.value = v.type || '';
    const tgt = h('select');
    const num = h('input', { type: 'text', placeholder: 'Number or extension to dial on the trunk', value: v.number || '' });
    const draw = () => {
      const t = typeSel.value;
      const o = { extension: extOpts(), voicemail: L.extensions.filter((e) => e.voicemail).map((e) => [e.id, `${e.number} · ${e.name}`]),
        ringgroup: L.ringgroups.map((g) => [g.id, `${g.number} · ${g.name}`]), trunk: trunkOpts(), playback: mediaOpts('*')(), moh: mohOpts() }[t];
      clear(tgt);
      tgt.hidden = !o;
      if (o) o.forEach(([a, b]) => tgt.append(h('option', { value: a }, b)));
      if (o && v.target && o.some((x) => x[0] === v.target)) tgt.value = v.target;
      num.hidden = t !== 'trunk';
    };
    typeSel.onchange = draw; draw();
    return { el: h('div', { class: 'field' }, h('label', {}, label), h('div', { class: 'form' }, typeSel, tgt, num)),
      get: () => {
        if (!typeSel.value) return null;
        const needsTarget = !['wakeup', 'hangup'].includes(typeSel.value);
        return { type: typeSel.value, target: needsTarget ? tgt.value : '', number: typeSel.value === 'trunk' ? num.value.trim() : '' };
      } };
  } };
}

const KEYTYPES = [['blf', 'BLF (busy lamp)'], ['speeddial', 'Speed dial'], ['line', 'Line'], ['park', 'Call park'], ['dtmf', 'DTMF'], ['voicemail', 'Voicemail'], ['dnd', 'Do not disturb'], ['none', 'Empty']];
function keysField(label, key, hint) {
  return { key, label, type: 'custom', wide: true, render: (v) => {
    const rows = (v || []).map((k) => ({ ...k }));
    const box = h('div');
    const draw = () => {
      clear(box);
      box.append(h('div', { class: 'keygrid' }, h('span', { class: 'h' }, '#'), h('span', { class: 'h' }, 'Type'), h('span', { class: 'h' }, 'Value (ext / number)'), h('span', { class: 'h' }, 'Label'), h('span'),
        rows.map((k, i) => {
          const t = h('select', { onchange: () => { k.type = t.value; } }, KEYTYPES.map(([a, b]) => h('option', { value: a }, b))); t.value = k.type || 'blf';
          k.type = t.value;
          return [h('span', { class: 'muted' }, String(i + 1)), t,
            h('input', { type: 'text', value: k.value || '', list: 'extlist', oninput: (e) => { k.value = e.target.value.trim(); } }),
            h('input', { type: 'text', value: k.label || '', maxlength: 24, oninput: (e) => { k.label = e.target.value; } }),
            h('button', { class: 'btn small danger', type: 'button', title: 'Remove', onclick: () => { rows.splice(i, 1); draw(); } }, '✕')];
        })),
      h('datalist', { id: 'extlist' }, L.extensions.map((e) => h('option', { value: e.number }, e.name))),
      h('div', { class: 'row mt' }, h('button', { class: 'btn small', type: 'button', onclick: () => { rows.push({ type: 'blf', value: '', label: '' }); draw(); } }, '+ Add key'),
        h('button', { class: 'btn small', type: 'button', onclick: () => {
          for (const e of L.extensions) if (!rows.some((r) => r.type === 'blf' && r.value === e.number)) rows.push({ type: 'blf', value: e.number, label: e.name.slice(0, 24) });
          draw();
        } }, '+ BLF for every extension')));
    };
    draw();
    return { el: h('div', { class: 'field' }, h('label', {}, label), box, hint ? h('div', { class: 'hint' }, hint) : null),
      get: () => rows.map((k) => ({ type: k.type, value: ['blf', 'speeddial', 'park', 'dtmf'].includes(k.type) ? (k.value || '') : '', label: k.label || '' })) };
  } };
}

const PHONE_SETTINGS = [
  ['timezone', 'Time zone', 'e.g. America/New_York'], ['ntp_server', 'NTP server', 'e.g. pool.ntp.org'],
  ['time_format', 'Clock', '12 or 24'], ['language', 'Language', 'English, French, German, Spanish, Italian, Portuguese'],
  ['ringtone', 'Ring tone', '1–8'], ['backlight_time', 'Backlight timeout (s)', '0 = always on'],
  ['screensaver_wait', 'Screensaver after (s)', ''], ['auto_answer', 'Auto-answer', '1 = on, 0 = off'],
  ['web_ui', 'Phone web UI', '1 = enabled, 0 = disabled (recommended)'], ['admin_password', 'Phone admin password', '8–32 chars; set this — factory defaults are a risk'],
];
function settingsMapField() {
  return { key: 'settings', label: 'Settings', type: 'custom', render: (v) => {
    v = v || {};
    const inputs = PHONE_SETTINGS.map(([k, l, hint]) => [k, field({ key: k, label: l, hint, type: k === 'admin_password' ? 'secret' : 'text', placeholder: 'leave blank = phone default' }, v[k])]);
    return { el: h('div', { class: 'form' }, h('div', { class: 'two' }, inputs.map((x) => x[1].el))),
      get: () => Object.fromEntries(inputs.map(([k, f]) => [k, f.get()]).filter(([, x]) => x !== '')) };
  } };
}

function mediaSelect(label, key, cat, hint) {
  return { key, label, type: 'select', blank: 'Built-in default', options: () => L.media.filter((m) => cat === '*' || m.category === cat || m.category === 'prompt').map((m) => [m.id, m.name]), hint };
}

// ---------------- pages ----------------
PAGES.dashboard = async (c) => {
  await lookups('extensions', 'trunks');
  const s = await api('GET', '/status');
  const reg = new Set((s.contacts || []).filter((x) => /avail|reachable|unknown|created/i.test(x.status)).map((x) => x.endpoint));
  header(c, 'Overview', 'Your phone system at a glance.');
  c.append(h('div', { class: 'grid' },
    [['Extensions', s.counts.extensions, 'extensions'], ['Phones online', reg.size, 'phones'], ['Trunks', s.counts.trunks, 'trunks'],
      ['New devices found', s.counts.discovered, 'phones'], ['Audio files', s.counts.media, 'media']].map(([l, n, r]) =>
      h('a', { class: 'card stat', href: '#/' + r }, h('div', { class: 'n' }, String(n)), h('div', { class: 'l' }, l)))));
  if (!s.asterisk) c.append(h('div', { class: 'card mt' }, pill('Asterisk offline', 'bad'), ' SipDeck cannot reach the Asterisk Manager Interface. Check that Asterisk is running and that the AMI secret matches.'));
  if (s.dirty) c.append(h('div', { class: 'card mt' }, pill('Pending', 'warn'), ' You have changes that are not live yet. Press “Apply changes” at the top.'));

  c.append(h('h2', {}, 'Extensions'));
  c.append(table([
    { label: 'Ext', get: (e) => h('b', {}, e.number) }, { label: 'Name', get: (e) => e.name },
    { label: 'Status', get: (e) => {
      const cs = (s.contacts || []).filter((x) => x.endpoint === e.number);
      return cs.length ? cs.map((x) => h('div', {}, pill(x.status, /avail|reachable/i.test(x.status) ? 'ok' : 'warn'), ' ', h('span', { class: 'muted' }, `${x.user_agent || ''} ${x.ip || ''}`))) : pill('Not registered');
    } }], L.extensions, 'No extensions yet — add one or adopt a discovered phone.'));

  c.append(h('h2', {}, 'Trunks'));
  c.append(table([{ label: 'Name', get: (t) => t.name }, { label: 'Type', get: (t) => KIND[t.kind] },
    { label: 'Registration', get: (t) => { const r = s.registrations?.['trunk-' + t.id]; return t.register ? pill(r || 'Unknown', r === 'Registered' ? 'ok' : 'warn') : h('span', { class: 'muted' }, 'not used'); } }],
  L.trunks, 'No trunks yet — add Telnyx or your AI agent under Trunks.'));

  c.append(h('h2', {}, 'Next wake-up calls'));
  c.append(table([{ label: 'When', get: (w) => fmtTime(w.at) }, { label: 'Extension', get: (w) => extName(w.extension_id) }, { label: 'Status', get: (w) => pill(w.status) }],
    s.upcoming_wakeups || [], 'None scheduled.'));
};

PAGES.extensions = crudPage({
  title: 'Extensions', path: 'extensions', needs: ['moh'], editTitle: 'extension',
  lede: 'Each extension is a SIP account a phone registers with. Secrets are generated for you.',
  defaults: () => ({ codecs: ['g722', 'ulaw'], max_contacts: 1, voicemail: true, outbound: true, pickup_group: 1 }),
  cols: [{ label: 'Ext', get: (e) => h('b', {}, e.number) }, { label: 'Name', get: (e) => e.name },
    { label: 'Voicemail', get: (e) => e.voicemail ? pill('On', 'ok') : pill('Off') }, { label: 'Outbound', get: (e) => e.outbound ? pill('Allowed', 'ok') : pill('Internal only') },
    { label: 'Codecs', get: (e) => h('span', { class: 'muted' }, e.codecs.join(', ')) }],
  fields: (o) => [
    { key: 'number', label: 'Extension number', placeholder: '101', half: true },
    { key: 'name', label: 'Name', placeholder: 'Kitchen', half: true },
    { key: 'secret', label: 'SIP password', type: 'secret', placeholder: 'leave blank to generate', hint: 'Generated automatically (24 characters). Phones adopted in SipDeck get it via provisioning.',
      reveal: async () => (await api('POST', `/extensions/${o.id}/reveal`)).secret },
    { key: 'outbound', label: 'Allow outside calls (outbound routes)', type: 'checkbox' },
    { key: 'caller_id_num', label: 'Outbound caller ID number', placeholder: 'optional, e.g. +15551234567', half: true },
    { key: 'max_contacts', label: 'Devices on this extension', type: 'number', min: 1, max: 10, half: true },
    { key: 'voicemail', label: 'Voicemail', type: 'checkbox' },
    { key: 'vm_pin', label: 'Voicemail PIN', placeholder: 'blank = random', half: true },
    { key: 'email', label: 'E-mail voicemail to', placeholder: 'optional', half: true },
    { key: 'codecs', label: 'Codecs', type: 'multi', options: CODECS },
    { key: 'moh_class', label: 'Hold music', type: 'select', blank: 'System default', options: mohOpts, half: true },
    { key: 'pickup_group', label: 'Pickup group (0 = none)', type: 'number', min: 0, max: 63, half: true },
  ],
});

PAGES.ringgroups = crudPage({
  title: 'Ring groups', path: 'ringgroups', needs: ['extensions', 'trunks', 'media', 'moh', 'ringgroups'], editTitle: 'ring group',
  lede: 'Ring several phones at once from one number — e.g. “600 rings the whole house”.',
  defaults: () => ({ ring_seconds: 25, members: [] }),
  cols: [{ label: 'Number', get: (g) => h('b', {}, g.number) }, { label: 'Name', get: (g) => g.name },
    { label: 'Members', get: (g) => g.members.map(extName).join(', ') }],
  fields: [
    { key: 'number', label: 'Number', placeholder: '600', half: true }, { key: 'name', label: 'Name', half: true },
    { key: 'members', label: 'Phones to ring', type: 'multi', options: extOpts },
    { key: 'ring_seconds', label: 'Ring for (seconds)', type: 'number', min: 5, max: 300 },
    destField('If nobody answers', 'failover', { allowNone: true }),
  ],
});

const TRUNK_PRESETS = {
  telnyx: { host: 'sip.telnyx.com', port: 5060, transport: 'udp', register: true, e164: true, codecs: ['ulaw', 'g722'] },
  ai: { port: 5060, transport: 'udp', codecs: ['ulaw'] },
  homeassistant: { port: 5060, transport: 'udp', codecs: ['ulaw'] },
  generic: { port: 5060, transport: 'udp', codecs: ['ulaw', 'alaw'] },
};
PAGES.trunks = async (c) => {
  await lookups('trunks');
  const items = L.trunks;
  const edit = async (item, kind) => {
    const obj = item ? structuredClone(item) : { kind, name: KIND[kind], enabled: true, match: [], headers: [], ...TRUNK_PRESETS[kind] };
    const k = obj.kind;
    const specs = [
      { key: 'name', label: 'Name', half: true }, { key: 'enabled', label: 'Enabled', type: 'checkbox', half: true },
      { key: 'host', label: k === 'homeassistant' ? 'Home Assistant IP address' : 'SIP server', placeholder: k === 'ai' ? 'agent.example.com' : '', half: true,
        hint: k === 'homeassistant' ? 'The Home Assistant VoIP integration answers SIP on port 5060.' : k === 'telnyx' ? 'Use sip.telnyx.com with a Telnyx “Credentials” SIP connection.' : '' },
      { key: 'port', label: 'Port', type: 'number', half: true },
      { key: 'transport', label: 'Transport', type: 'select', options: [['udp', 'UDP'], ['tcp', 'TCP'], ['tls', 'TLS (encrypted signalling + SRTP)']] },
      ...(k === 'homeassistant' ? [] : [
        { key: 'username', label: 'Username', half: true, placeholder: k === 'ai' ? 'optional' : '' },
        { key: 'secret', label: 'Password', type: 'secret', half: true, placeholder: k === 'ai' ? 'optional' : '', hint: 'Write-only: it is never shown again.' },
        { key: 'register', label: 'Register (needed to receive calls on a Telnyx credential connection)', type: 'checkbox' },
        { key: 'caller_id_num', label: 'Default outbound caller ID', placeholder: '+15551234567', half: true },
        { key: 'from_domain', label: 'From domain', placeholder: 'optional', half: true },
        { key: 'e164', label: 'Convert 10/11-digit US numbers to +1 E.164', type: 'checkbox' }]),
      { key: 'match', label: 'Accept inbound calls from', type: 'list', placeholder: 'IPs, CIDRs or host names', hint: 'Calls from these addresses arrive on this trunk. Blank = the server host.' },
      ...(k === 'ai' || k === 'generic' ? [{ key: 'headers', label: 'Extra SIP headers', type: 'custom', render: (v) => {
        const rows = (v || []).map((x) => ({ ...x })); const box = h('div');
        const draw = () => { clear(box); rows.forEach((r, i) => box.append(h('div', { class: 'row ordrow' },
          h('input', { type: 'text', placeholder: 'X-Agent-Id', value: r.name, oninput: (e) => { r.name = e.target.value.trim(); } }),
          h('input', { type: 'text', placeholder: 'value', value: r.value, oninput: (e) => { r.value = e.target.value; } }),
          h('button', { class: 'btn small danger', type: 'button', onclick: () => { rows.splice(i, 1); draw(); } }, '✕'))));
        box.append(h('button', { class: 'btn small', type: 'button', onclick: () => { rows.push({ name: 'X-', value: '' }); draw(); } }, '+ Header')); };
        draw();
        return { el: h('div', { class: 'field' }, h('label', {}, 'Extra SIP headers (sent on every call — e.g. which AI agent or prompt to use)'), box), get: () => rows };
      } }] : []),
      { key: 'codecs', label: 'Codecs', type: 'multi', options: CODECS },
    ];
    const f = form(specs, obj);
    const ok = await modal(item ? `Edit ${KIND[k]} trunk` : `New ${KIND[k]} trunk`, f.el, { onSave: () => {
      const body = { ...obj, ...f.values() }; delete body.id;
      return item ? api('PUT', `/trunks/${item.id}`, body) : api('POST', '/trunks', body);
    } });
    if (ok) { toast('Saved'); route(); }
  };
  header(c, 'Trunks', 'Connections to the outside world: Telnyx for phone numbers, your AI voice agent, and Home Assistant Assist.',
    Object.entries(KIND).map(([k, l]) => h('button', { class: 'btn' + (k === 'telnyx' ? ' primary' : ''), onclick: () => edit(null, k) }, '+ ' + l)));
  c.append(table([{ label: 'Name', get: (t) => h('b', {}, t.name) }, { label: 'Type', get: (t) => KIND[t.kind] }, { label: 'Server', get: (t) => h('span', { class: 'mono' }, `${t.host}:${t.port}/${t.transport}`) },
    { label: '', get: (t) => t.enabled ? pill('Enabled', 'ok') : pill('Disabled') },
    { label: '', class: 'actions', get: (t) => [h('button', { class: 'btn small', onclick: () => edit(t) }, 'Edit'), ' ',
      h('button', { class: 'btn small danger', onclick: async () => { if (await confirmBox(`Delete trunk “${t.name}”?`)) { await attempt(() => api('DELETE', '/trunks/' + t.id), 'Deleted'); route(); } } }, 'Delete')] }],
  items, 'No trunks yet.'));
  c.append(h('div', { class: 'card mt' }, h('b', {}, 'Tips. '),
    'Telnyx: create a SIP Connection with “Credentials” authentication, then enter its username and password here and tick Register. ',
    'AI agent: point at your agent’s SIP address; use a feature code (e.g. *200) or an inbound route to send calls to it. ',
    'Home Assistant: enable the VoIP integration and add its IP; then add a feature code that dials it.'));
};

PAGES.routes = async (c) => {
  await lookups('extensions', 'trunks', 'ringgroups', 'media', 'moh');
  const tab = sessionStorage.getItem('routesTab') || 'outbound';
  c.append(h('div', { class: 'tabs' }, [['outbound', 'Outbound'], ['inbound', 'Inbound']].map(([k, l]) =>
    h('button', { class: k === tab ? 'active' : '', onclick: () => { sessionStorage.setItem('routesTab', k); route(); } }, l))));
  const inner = h('div'); c.append(inner);
  if (tab === 'outbound') {
    await crudPage({ title: 'Outbound routes', path: 'outbound', needs: [], editTitle: 'outbound route',
      lede: 'Which numbers go to which trunk. Patterns: X = any digit, N = 2-9, Z = 1-9, . = one or more. Trunks are tried in order (failover).',
      defaults: { patterns: ['NXXNXXXXXX', '1NXXNXXXXXX', '+1NXXNXXXXXX'], strip: 0, prepend: '', trunks: [] },
      cols: [{ label: 'Name', get: (r) => h('b', {}, r.name) }, { label: 'Patterns', get: (r) => h('span', { class: 'mono' }, r.patterns.join('  ')) },
        { label: 'Trunks', get: (r) => r.trunks.map((t) => L.trunks.find((x) => x.id === t)?.name || '?').join(' → ') }],
      fields: [{ key: 'name', label: 'Name', placeholder: 'US & Canada' }, { key: 'patterns', label: 'Dial patterns', type: 'list', hint: 'Separate with commas. 911 should be its own route.' },
        { key: 'strip', label: 'Strip leading digits', type: 'number', min: 0, max: 10, half: true }, { key: 'prepend', label: 'Prepend', placeholder: 'e.g. +1', half: true },
        { key: 'trunks', label: 'Trunks (in order)', type: 'order', options: trunkOpts }],
    })(inner);
  } else {
    await crudPage({ title: 'Inbound routes', path: 'inbound', needs: [], editTitle: 'inbound route',
      lede: 'Where calls to your phone numbers go. Use “any” as a catch-all.',
      defaults: { did: '', dest: { type: 'ringgroup' } },
      cols: [{ label: 'Name', get: (r) => h('b', {}, r.name) }, { label: 'Number', get: (r) => h('span', { class: 'mono' }, r.did) }, { label: 'Goes to', get: (r) => destLabel(r.dest) }],
      fields: [{ key: 'name', label: 'Name', half: true }, { key: 'did', label: 'Phone number (DID)', placeholder: '+15551234567 or any', half: true }, destField('Send calls to', 'dest')],
    })(inner);
  }
};

function destLabel(d) {
  if (!d) return '—';
  const n = { extension: () => extName(d.target), voicemail: () => 'Voicemail ' + extName(d.target), ringgroup: () => 'Ring group ' + (L.ringgroups.find((g) => g.id === d.target)?.name || ''),
    trunk: () => `${L.trunks.find((t) => t.id === d.target)?.name || 'Trunk'} → ${d.number}`, playback: () => 'Play ' + (L.media.find((m) => m.id === d.target)?.name || ''),
    moh: () => 'Hold music ' + (L.moh.find((m) => m.id === d.target)?.name || ''), wakeup: () => 'Wake-up menu', hangup: () => 'Hang up' }[d.type];
  return n ? n() : d.type;
}

PAGES.featurecodes = async (c) => {
  await lookups('extensions', 'trunks', 'ringgroups', 'media', 'moh');
  return crudPage({ title: 'Feature codes', path: 'featurecodes', needs: [], editTitle: 'feature code',
    lede: 'Star codes anyone can dial. Change the built-ins, or add your own — e.g. *200 to talk to your AI agent or *300 for Home Assistant.',
    defaults: { code: '*', enabled: true, dest: { type: 'trunk' } },
    cols: [{ label: 'Code', get: (f) => h('b', { class: 'mono' }, f.code) }, { label: 'Name', get: (f) => f.name },
      { label: 'Does', get: (f) => f.builtin ? h('span', { class: 'muted' }, 'Built-in') : destLabel(f.dest) }, { label: '', get: (f) => f.enabled ? pill('On', 'ok') : pill('Off') }],
    fields: (o) => [{ key: 'code', label: 'Code', placeholder: '*200', half: true }, { key: 'name', label: 'Name', half: true }, { key: 'enabled', label: 'Enabled', type: 'checkbox' },
      ...(o.builtin ? [] : [destField('When dialled', 'dest', { wakeup: true })])],
  })(c);
};

PAGES.keyprofiles = crudPage({
  title: 'Key layouts', path: 'keyprofiles', needs: ['extensions'], editTitle: 'key layout',
  lede: 'Programmable line keys (BLF, speed dial…). Assign one layout to many phones from the Phones page, then press Re-sync.',
  defaults: { keys: [] },
  cols: [{ label: 'Name', get: (k) => h('b', {}, k.name) }, { label: 'Keys', get: (k) => h('div', { class: 'chips' }, k.keys.slice(0, 10).map((x) => pill(`${x.label || x.value || x.type}`)), k.keys.length > 10 ? pill(`+${k.keys.length - 10}`) : null) }],
  fields: [{ key: 'name', label: 'Name', placeholder: 'Family layout' }, keysField('Keys', 'keys', 'BLF lights up when that extension is busy; press it to call (or to pick up when it rings).')],
});

PAGES.settingprofiles = crudPage({
  title: 'Phone settings', path: 'settingprofiles', editTitle: 'settings profile',
  lede: 'Groups of phone settings applied to many phones at once. Blank fields keep the phone’s own default.',
  defaults: { settings: { web_ui: '0', time_format: '12' } },
  cols: [{ label: 'Name', get: (p) => h('b', {}, p.name) }, { label: 'Settings', get: (p) => h('span', { class: 'muted' }, Object.keys(p.settings || {}).join(', ') || '—') }],
  fields: [{ key: 'name', label: 'Name' }, settingsMapField()],
});

PAGES.phones = async (c) => {
  await lookups('extensions', 'keyprofiles', 'settingprofiles');
  const [phones, found, prov] = await Promise.all([api('GET', '/phones'), api('GET', '/discovery'), api('GET', '/provisioning')]);
  header(c, 'Phones & discovery', 'Find phones on your network, adopt them, and push key layouts and settings to many at once.');

  // Discovery
  const cidr = h('input', { type: 'text', placeholder: '192.168.1.0/24', value: localStorage.getItem('scanCidr') || '' });
  const scanBtn = h('button', { class: 'btn primary', type: 'submit' }, 'Scan network');
  c.append(h('div', { class: 'card' }, h('h2', { class: 'mb' }, 'Discover phones'),
    h('form', { class: 'row', onsubmit: async (e) => {
      e.preventDefault(); localStorage.setItem('scanCidr', cidr.value); scanBtn.disabled = true; scanBtn.textContent = 'Scanning…';
      try { const r = await api('POST', '/discovery/scan', { cidr: cidr.value }); toast(`Scan finished: ${r.found} SIP device(s) answered`); route(); }
      catch (ex) { toast(ex.message, true); scanBtn.disabled = false; scanBtn.textContent = 'Scan network'; }
    } }, cidr, scanBtn),
    h('p', { class: 'muted' }, 'Phones are also found automatically when they ask the provisioning server for a config, or try to register with an unknown account.')));

  c.append(h('h2', {}, `Found on the network (${found?.length || 0})`));
  c.append(table([
    { label: 'Device', get: (d) => [h('b', {}, `${d.vendor} ${d.model || ''}`), h('div', { class: 'muted' }, d.user_agent || '')] },
    { label: 'IP', get: (d) => h('span', { class: 'mono' }, d.ip) }, { label: 'MAC', get: (d) => h('span', { class: 'mono' }, d.mac || '?') },
    { label: 'Seen', get: (d) => [pill(d.source), ' ', h('span', { class: 'muted' }, fmtTime(d.last_seen))] },
    { label: '', class: 'actions', get: (d) => [h('button', { class: 'btn small primary', onclick: () => adopt(d) }, 'Adopt'), ' ',
      h('button', { class: 'btn small', onclick: async () => { await attempt(() => api('POST', `/discovery/${d.id}/ignore`)); route(); } }, 'Ignore')] }],
  found || [], 'Nothing new. Run a scan, or point phones at the provisioning URL below.'));

  // Adopted phones + bulk editing
  const selected = new Set();
  const bulkBar = h('div', { class: 'toolbar card mt', hidden: true });
  const updateBar = () => { bulkBar.hidden = selected.size === 0; bulkCount.textContent = `${selected.size} selected`; };
  const bulkCount = h('b');
  const bulk = async (body, msg) => { const r = await attempt(() => api('POST', '/phones/bulk', { ids: [...selected], ...body })); toast(msg(r)); route(); };
  bulkBar.append(bulkCount,
    h('button', { class: 'btn', onclick: async () => {
      const f = form([{ key: 'key_profile_id', label: 'Key layout', type: 'select', blank: '(none)', options: () => L.keyprofiles.map((k) => [k.id, k.name]) },
        { key: 'clear', label: 'Remove per-phone key overrides', type: 'checkbox' }]);
      if (await modal('Set key layout', f.el, { saveLabel: 'Apply to selected' })) { const v = f.values(); await bulk({ key_profile_id: v.key_profile_id, clear_overrides: v.clear }, (r) => `Updated ${r.updated} phone(s)`); }
    } }, 'Key layout…'),
    h('button', { class: 'btn', onclick: async () => {
      const f = form([{ key: 'setting_profile_id', label: 'Settings profile', type: 'select', blank: '(none)', options: () => L.settingprofiles.map((k) => [k.id, k.name]) }]);
      if (await modal('Set phone settings', f.el, { saveLabel: 'Apply to selected' })) await bulk(f.values(), (r) => `Updated ${r.updated} phone(s)`);
    } }, 'Settings…'),
    h('button', { class: 'btn', onclick: async () => {
      const f = form([{ key: 'pos', label: 'Key position', type: 'number', min: 1, max: 64, default: 1 },
        { key: 'type', label: 'Type', type: 'select', options: KEYTYPES }, { key: 'value', label: 'Value', placeholder: 'extension or number' }, { key: 'label', label: 'Label' }]);
      if (await modal('Set one key on all selected phones', f.el, { saveLabel: 'Apply to selected' })) {
        const v = f.values();
        await bulk({ set_keys: { [String(v.pos)]: { type: v.type, value: ['blf', 'speeddial', 'park', 'dtmf'].includes(v.type) ? v.value : '', label: v.label } } }, (r) => `Updated ${r.updated} phone(s)`);
      }
    } }, 'Set a key…'),
    h('button', { class: 'btn primary', onclick: () => bulk({ resync: true }, (r) => `Re-sync sent to ${r.resynced} phone(s)` + (r.resync_failed ? `, ${r.resync_failed} not reachable` : '')) }, 'Re-sync now'));

  const editPhone = async (p) => {
    const obj = p ? structuredClone(p) : { vendor: 'yealink', key_overrides: [] };
    const f = form([{ key: 'name', label: 'Name', half: true }, { key: 'mac', label: 'MAC address', half: true },
      { key: 'vendor', label: 'Brand', type: 'select', options: [['yealink', 'Yealink'], ['grandstream', 'Grandstream'], ['poly', 'Poly / Polycom'], ['generic', 'Other (manual setup)']], half: true },
      { key: 'model', label: 'Model', half: true },
      { key: 'extension_id', label: 'Extension', type: 'select', blank: '(none)', options: extOpts },
      { key: 'key_profile_id', label: 'Key layout', type: 'select', blank: '(none)', options: () => L.keyprofiles.map((k) => [k.id, k.name]), half: true },
      { key: 'setting_profile_id', label: 'Settings profile', type: 'select', blank: '(none)', options: () => L.settingprofiles.map((k) => [k.id, k.name]), half: true },
      keysField('Keys just for this phone (override the layout)', 'key_overrides')], obj);
    const ok = await modal(p ? 'Edit phone' : 'Add phone manually', f.el, { wide: true, onSave: () => {
      const body = { ...obj, ...f.values() }; delete body.id;
      return p ? api('PUT', '/phones/' + p.id, body) : api('POST', '/phones', body);
    } });
    if (ok) { toast('Saved — press Re-sync to push it to the phone'); route(); }
  };

  c.append(h('div', { class: 'toolbar mt' }, h('h2', {}, `Your phones (${phones?.length || 0})`), h('span', { class: 'spacer' }),
    h('button', { class: 'btn', onclick: () => editPhone(null) }, '+ Add manually')));
  const all = h('input', { type: 'checkbox', title: 'Select all', onchange: (e) => {
    for (const cb of c.querySelectorAll('input[data-phone]')) { cb.checked = e.target.checked; cb.dispatchEvent(new Event('change')); }
  } });
  c.append(bulkBar);
  c.append(table([
    { label: all, get: (p) => h('input', { type: 'checkbox', 'data-phone': p.id, onchange: (e) => { e.target.checked ? selected.add(p.id) : selected.delete(p.id); updateBar(); } }) },
    { label: 'Phone', get: (p) => [h('b', {}, p.name || `${p.vendor} ${p.model}`), h('div', { class: 'muted mono' }, p.mac)] },
    { label: 'Extension', get: (p) => extName(p.extension_id) },
    { label: 'Layout', get: (p) => [L.keyprofiles.find((k) => k.id === p.key_profile_id)?.name || '—', p.key_overrides?.length ? pill('custom keys', 'warn') : null] },
    { label: 'Settings', get: (p) => L.settingprofiles.find((k) => k.id === p.setting_profile_id)?.name || '—' },
    { label: 'Last provisioned', get: (p) => p.last_provisioned ? fmtTime(p.last_provisioned) : pill('never', 'warn') },
    { label: '', class: 'actions', get: (p) => [
      h('button', { class: 'btn small', onclick: async () => { await attempt(() => api('POST', `/phones/${p.id}/resync`), 'Re-sync sent'); } }, 'Re-sync'), ' ',
      h('button', { class: 'btn small', onclick: async () => { const r = await api('GET', `/phones/${p.id}/config`); modal('Generated config (secrets hidden)', h('pre', { class: 'config' }, r.config), { wide: true }); } }, 'Config'), ' ',
      h('button', { class: 'btn small', onclick: () => editPhone(p) }, 'Edit'), ' ',
      h('button', { class: 'btn small danger', onclick: async () => { if (await confirmBox('Remove this phone? Its extension is kept.')) { await attempt(() => api('DELETE', '/phones/' + p.id), 'Removed'); route(); } } }, 'Remove')] }],
  phones || [], 'No phones adopted yet.'));

  const url = h('code', { class: 'mono' }, prov.url);
  c.append(h('div', { class: 'card mt' }, h('h2', { class: 'mb' }, 'Provisioning server'),
    h('p', {}, 'Set this as the phones’ provisioning / auto-provision server URL, or hand it out with DHCP option 66:'),
    h('div', { class: 'row' }, url, h('button', { class: 'btn small', onclick: () => navigator.clipboard.writeText(prov.url).then(() => toast('Copied')) }, 'Copy'),
      h('button', { class: 'btn small', onclick: async () => { if (await confirmBox('Phones using the old password will stop updating until you change their URL.', 'Rotate password')) { await attempt(() => api('POST', '/provisioning/rotate'), 'Password rotated'); route(); } } }, 'Rotate password')),
    h('p', { class: 'muted' }, 'It only answers devices on your local networks, and only gives configs to phones you have adopted.')));

  async function adopt(d) {
    const f = form([
      { key: 'name', label: 'Name', placeholder: 'Kitchen phone' },
      ...(d.mac ? [] : [{ key: 'mac', label: 'MAC address', hint: 'Not detected automatically — check the label on the phone.' }]),
      { key: 'vendor', label: 'Brand', type: 'select', options: [['yealink', 'Yealink'], ['grandstream', 'Grandstream'], ['poly', 'Poly / Polycom'], ['generic', 'Other (manual setup)']] },
      { key: 'extension_id', label: 'Extension', type: 'select', options: () => [['new', '➕ Create a new extension'], ...extOpts(), ['', '(none for now)']] },
      { key: 'key_profile_id', label: 'Key layout', type: 'select', blank: '(none)', options: () => L.keyprofiles.map((k) => [k.id, k.name]) },
      { key: 'setting_profile_id', label: 'Settings profile', type: 'select', blank: '(none)', options: () => L.settingprofiles.map((k) => [k.id, k.name]) },
    ], { vendor: d.vendor, extension_id: 'new' });
    const ok = await modal(`Adopt ${d.vendor} ${d.model || ''} (${d.ip})`, f.el, { saveLabel: 'Adopt', onSave: () => api('POST', `/discovery/${d.id}/adopt`, { mac: '', ...f.values() }) });
    if (ok) { toast('Adopted. Press “Apply changes”, then reboot or re-sync the phone.'); route(); }
  }
};

PAGES.media = async (c) => {
  await lookups('media', 'moh');
  header(c, 'Media & hold music', 'Upload or record audio for hold music, menus, greetings and wake-up characters. Files are converted to telephone quality automatically.');
  const cat = h('select', {}, [['moh', 'Hold music'], ['wakeup', 'Wake-up recording'], ['prompt', 'Menu prompt'], ['greeting', 'Greeting']].map(([a, b]) => h('option', { value: a }, b)));
  cat.value = sessionStorage.getItem('mediaCat') || 'moh';
  cat.onchange = () => sessionStorage.setItem('mediaCat', cat.value);
  const input = h('input', { type: 'file', accept: 'audio/*,.mp3,.wav,.ogg,.opus,.flac,.m4a,.aac,.webm', multiple: true, hidden: true });
  const drop = h('div', { class: 'drop', tabindex: 0, role: 'button' }, 'Drop audio files here or click to choose (MP3, WAV, OGG, FLAC, M4A — up to 50 MB each)');
  const upload = async (files) => {
    for (const file of files) {
      const fd = new FormData(); fd.append('file', file, file.name);
      drop.textContent = `Uploading ${file.name}…`;
      try { await api('POST', '/media?category=' + encodeURIComponent(cat.value), fd); toast(`Added ${file.name}`); } catch (e) { toast(`${file.name}: ${e.message}`, true); }
    }
    route();
  };
  drop.onclick = () => input.click();
  drop.onkeydown = (e) => { if (e.key === 'Enter' || e.key === ' ') input.click(); };
  input.onchange = () => upload([...input.files]);
  drop.ondragover = (e) => { e.preventDefault(); drop.classList.add('over'); };
  drop.ondragleave = () => drop.classList.remove('over');
  drop.ondrop = (e) => { e.preventDefault(); drop.classList.remove('over'); upload([...e.dataTransfer.files]); };

  // In-browser recording (great for character voices).
  let rec = null; let chunks = [];
  const recBtn = h('button', { class: 'btn', onclick: async () => {
    if (rec) { rec.stop(); return; }
    try {
      const stream = await navigator.mediaDevices.getUserMedia({ audio: true });
      rec = new MediaRecorder(stream); chunks = [];
      rec.ondataavailable = (e) => chunks.push(e.data);
      rec.onstop = async () => {
        stream.getTracks().forEach((t) => t.stop());
        const blob = new Blob(chunks, { type: rec.mimeType }); rec = null; recBtn.textContent = '● Record';
        const name = prompt('Name for this recording', 'recording');
        if (name) upload([new File([blob], name.replace(/[^\w .-]/g, '') + (blob.type.includes('ogg') ? '.ogg' : '.webm'), { type: blob.type })]);
      };
      rec.start(); recBtn.textContent = '■ Stop recording';
    } catch (e) { toast('Microphone not available: ' + e.message, true); }
  } }, '● Record');
  c.append(h('div', { class: 'card' }, h('div', { class: 'row mb' }, h('label', {}, 'Use for: '), cat, recBtn), drop, input));

  const catName = { moh: 'Hold music', wakeup: 'Wake-up', prompt: 'Prompt', greeting: 'Greeting' };
  c.append(h('h2', {}, 'Files'));
  c.append(table([
    { label: 'Name', get: (m) => h('b', {}, m.name) }, { label: 'Use', get: (m) => pill(catName[m.category]) },
    { label: 'Length', get: (m) => fmtSecs(m.seconds) },
    { label: 'Listen', get: (m) => h('audio', { controls: true, preload: 'none', src: `/api/media/${m.id}/audio` }) },
    { label: '', class: 'actions', get: (m) => [h('button', { class: 'btn small', onclick: async () => {
      const f = form([{ key: 'name', label: 'Name' }, { key: 'category', label: 'Use for', type: 'select', options: Object.entries(catName) }], m);
      if (await modal('Edit file', f.el, { onSave: () => api('PUT', '/media/' + m.id, f.values()) })) route();
    } }, 'Edit'), ' ', h('button', { class: 'btn small danger', onclick: async () => {
      if (await confirmBox(`Delete “${m.name}”?`)) { await attempt(() => api('DELETE', '/media/' + m.id), 'Deleted'); route(); }
    } }, 'Delete')] }],
  L.media, 'No audio yet.'));

  const inner = h('div', { class: 'mt' }); c.append(inner);
  await crudPage({ title: 'Hold-music playlists', path: 'moh', needs: [], editTitle: 'playlist',
    lede: 'A playlist plays its tracks to callers on hold. Shuffle plays them in random order.',
    defaults: { shuffle: true, media: [] },
    cols: [{ label: 'Name', get: (m) => h('b', {}, m.name) }, { label: 'Tracks', get: (m) => String(m.media.length) }, { label: 'Order', get: (m) => m.shuffle ? pill('Shuffle', 'ok') : pill('In order') }],
    fields: [{ key: 'name', label: 'Name', placeholder: 'Jazz' }, { key: 'shuffle', label: 'Shuffle', type: 'checkbox' },
      { key: 'media', label: 'Tracks', type: 'order', options: mediaOpts('moh'), hint: 'Upload files as “Hold music” above to see them here.' }],
  })(inner);
};

PAGES.voicemail = async (c) => {
  await lookups('extensions');
  const boxes = L.extensions.filter((e) => e.voicemail);
  header(c, 'Voicemail', 'Listen to and clean up messages. Callers reach voicemail when an extension is busy or doesn’t answer; dial *97 from a phone to check yours.');
  if (!boxes.length) { c.append(h('div', { class: 'card empty' }, 'No extension has voicemail turned on.')); return; }
  const sel = h('select', {}, boxes.map((e) => h('option', { value: e.number }, `${e.number} · ${e.name}`)));
  sel.value = sessionStorage.getItem('vmBox') || boxes[0].number;
  if (!boxes.some((b) => b.number === sel.value)) sel.value = boxes[0].number;
  sel.onchange = () => { sessionStorage.setItem('vmBox', sel.value); route(); };
  c.append(h('div', { class: 'row mb' }, h('label', {}, 'Mailbox '), sel));
  const msgs = await api('GET', '/voicemail/' + sel.value);
  c.append(table([
    { label: 'From', get: (m) => h('b', {}, m.callerid || 'Unknown') }, { label: 'When', get: (m) => fmtTime(m.time) },
    { label: 'Length', get: (m) => fmtSecs(m.duration) }, { label: 'Folder', get: (m) => pill(m.folder === 'INBOX' ? 'New' : m.folder, m.folder === 'INBOX' ? 'ok' : '') },
    { label: 'Listen', get: (m) => h('audio', { controls: true, preload: 'none', src: `/api/voicemail/${sel.value}/${m.folder}/${m.id}` }) },
    { label: '', class: 'actions', get: (m) => h('button', { class: 'btn small danger', onclick: async () => {
      if (await confirmBox('Delete this message?')) { await attempt(() => api('DELETE', `/voicemail/${sel.value}/${m.folder}/${m.id}`), 'Deleted'); route(); }
    } }, 'Delete') }], msgs || [], 'No messages.'));
};

PAGES.wakeup = async (c) => {
  await lookups('extensions', 'media', 'characters', 'menus');
  const tab = sessionStorage.getItem('wakeTab') || 'calls';
  header(c, 'Wake-up calls', 'Guests dial the wake-up code (default *62), pick a character, and key in a time. SipDeck calls back at that time with the character’s recording.');
  c.append(h('div', { class: 'tabs' }, [['calls', 'Scheduled calls'], ['characters', 'Characters'], ['menus', 'Menus'], ['settings', 'Settings & prompts']].map(([k, l]) =>
    h('button', { class: k === tab ? 'active' : '', onclick: () => { sessionStorage.setItem('wakeTab', k); route(); } }, l))));
  const inner = h('div'); c.append(inner);
  const charOpts = () => L.characters.map((x) => [x.id, x.name]);

  if (tab === 'calls') {
    const calls = (await api('GET', '/wakeupcalls')) || [];
    const add = async () => {
      const f = form([{ key: 'extension_id', label: 'Call extension', type: 'select', options: extOpts },
        { key: 'time', label: 'Time', type: 'time', half: true }, { key: 'repeat', label: 'Repeat', type: 'select', options: [['once', 'Once'], ['daily', 'Every day'], ['weekdays', 'Weekdays']], half: true },
        { key: 'character_id', label: 'Character', type: 'select', blank: 'Default (time announcement)', options: charOpts }]);
      if (await modal('Schedule a wake-up call', f.el, { onSave: () => api('POST', '/wakeupcalls', f.values()) })) { toast('Scheduled'); route(); }
    };
    inner.append(h('div', { class: 'toolbar' }, h('span', { class: 'spacer' }), h('button', { class: 'btn primary', onclick: add }, '+ Schedule')));
    const kind = { scheduled: 'ok', calling: 'warn', missed: 'bad', done: '', cancelled: '' };
    inner.append(table([
      { label: 'When', get: (w) => [h('b', {}, fmtTime(w.at)), w.repeat !== 'once' ? [' ', pill(w.repeat)] : null] },
      { label: 'Extension', get: (w) => extName(w.extension_id) },
      { label: 'Character', get: (w) => L.characters.find((x) => x.id === w.character_id)?.name || 'Default' },
      { label: 'Status', get: (w) => [pill(w.status, kind[w.status]), h('div', { class: 'muted' }, w.last_result || '')] },
      { label: 'Set from', get: (w) => w.source },
      { label: '', class: 'actions', get: (w) => [
        h('button', { class: 'btn small', onclick: async () => { await attempt(() => api('POST', `/wakeupcalls/${w.id}/now`), 'Calling within 10 seconds'); route(); } }, 'Call now'), ' ',
        h('button', { class: 'btn small danger', onclick: async () => { await attempt(() => api('DELETE', '/wakeupcalls/' + w.id), 'Removed'); route(); } }, 'Remove')] }],
    calls, 'No wake-up calls yet.'));
  } else if (tab === 'characters') {
    await crudPage({ title: 'Characters', path: 'characters', needs: [], editTitle: 'character',
      lede: 'Each character has its own voice. Upload recordings as “Wake-up recording” on the Media page (or record them there), then pick them here. Anything left blank falls back to the general prompts.',
      defaults: {},
      cols: [{ label: 'Name', get: (x) => h('b', {}, x.name) }, { label: 'Wake-up message', get: (x) => L.media.find((m) => m.id === x.wake)?.name || h('span', { class: 'muted' }, 'time announcement') }],
      fields: [{ key: 'name', label: 'Name', placeholder: 'Pirate Pete' },
        mediaSelect('Intro (played when chosen)', 'intro', 'wakeup'), mediaSelect('Ask for the time', 'ask_time', 'wakeup', 'e.g. “Arr, what hour shall I wake ye? Enter it as four digits.”'),
        mediaSelect('Confirmation', 'confirm', 'wakeup', 'Played before the scheduled time is read back.'),
        mediaSelect('Wake-up message', 'wake', 'wakeup', 'Played when the call is answered.'), mediaSelect('Snooze reply', 'snooze', 'wakeup'), mediaSelect('Goodbye', 'goodbye', 'wakeup')],
    })(inner);
  } else if (tab === 'menus') {
    await crudPage({ title: 'Menus', path: 'menus', needs: [], editTitle: 'menu',
      lede: 'Menus let callers choose a character, hear their scheduled calls, or cancel them. Pick the starting menu under Settings & prompts.',
      defaults: { options: [{ digit: '1', action: 'character', target: '' }] },
      cols: [{ label: 'Name', get: (m) => h('b', {}, m.name) }, { label: 'Options', get: (m) => m.options.map((o) => `${o.digit}: ${o.action === 'character' ? (L.characters.find((x) => x.id === o.target)?.name || '?') : o.action === 'menu' ? '→ ' + (L.menus.find((x) => x.id === o.target)?.name || '?') : o.action.replace('_', ' ')}`).join(' · ') }],
      fields: [{ key: 'name', label: 'Name', placeholder: 'Main menu' },
        mediaSelect('Greeting (lists the options)', 'greeting', 'prompt', 'e.g. “Press 1 for Pirate Pete, 2 for Grandma, 8 to hear your calls, 9 to cancel them.”'),
        { key: 'options', label: 'Options', type: 'custom', render: (v) => {
          const rows = (v || []).map((o) => ({ ...o })); const box = h('div');
          const actions = [['character', 'Choose character'], ['menu', 'Go to menu'], ['review', 'Hear my calls'], ['cancel_all', 'Cancel my calls'], ['hangup', 'Hang up']];
          const draw = () => {
            clear(box);
            rows.forEach((o, i) => {
              const d = h('select', { onchange: () => { o.digit = d.value; } }, '1234567890*#'.split('').map((x) => h('option', { value: x }, x))); d.value = o.digit;
              const tgt = h('select', { onchange: () => { o.target = tgt.value; } });
              const act = h('select', { onchange: () => { o.action = act.value; o.target = ''; fill(); } }, actions.map(([a, b]) => h('option', { value: a }, b))); act.value = o.action;
              const fill = () => {
                clear(tgt);
                const opts = o.action === 'character' ? charOpts() : o.action === 'menu' ? L.menus.map((m) => [m.id, m.name]) : null;
                tgt.hidden = !opts;
                (opts || []).forEach(([a, b]) => tgt.append(h('option', { value: a }, b)));
                if (opts) { if (!opts.some((x) => x[0] === o.target)) o.target = opts[0]?.[0] || ''; tgt.value = o.target; } else o.target = '';
              };
              fill();
              box.append(h('div', { class: 'row ordrow' }, 'Press', d, act, tgt, h('button', { class: 'btn small danger', type: 'button', onclick: () => { rows.splice(i, 1); draw(); } }, '✕')));
            });
            box.append(h('button', { class: 'btn small', type: 'button', onclick: () => { rows.push({ digit: String(rows.length + 1 > 9 ? 0 : rows.length + 1), action: 'character', target: '' }); draw(); } }, '+ Option'));
          };
          draw();
          return { el: h('div', { class: 'field' }, h('label', {}, 'Options'), box), get: () => rows };
        } }],
    })(inner);
  } else {
    const w = await api('GET', '/wakeup/settings');
    const pr = w.prompts;
    const f = form([
      { key: 'enabled', label: 'Wake-up service enabled', type: 'checkbox' },
      { key: 'root_menu', label: 'Starting menu', type: 'select', blank: 'None — go straight to entering a time', options: () => L.menus.map((m) => [m.id, m.name]) },
      { key: 'snooze_minutes', label: 'Snooze (minutes)', type: 'number', min: 1, max: 60, half: true }, { key: 'ring_seconds', label: 'Ring for (seconds)', type: 'number', min: 10, max: 120, half: true },
      { key: 'max_attempts', label: 'Attempts if unanswered', type: 'number', min: 1, max: 10, half: true }, { key: 'retry_minutes', label: 'Minutes between attempts', type: 'number', min: 1, max: 60, half: true },
      { key: 'caller_id_name', label: 'Caller ID name shown on the phone' },
    ], w);
    const pf = form([
      mediaSelect('Enter the time (HHMM)', 'enter_time', 'prompt', 'Used when the character has no own prompt.'),
      mediaSelect('AM or PM? (1 = AM, 2 = PM)', 'am_pm', 'prompt', 'If blank, times are 24-hour.'),
      mediaSelect('Repeat? (1 once, 2 daily, 3 weekdays)', 'repeat', 'prompt', 'If blank, calls are one-off.'),
      mediaSelect('Confirmed', 'confirmed', 'prompt'), mediaSelect('Wake menu (1 = I’m up, 2 = snooze)', 'wake_menu', 'prompt'),
      mediaSelect('Invalid entry', 'invalid', 'prompt'), mediaSelect('All calls cancelled', 'cancelled', 'prompt'),
      mediaSelect('No calls scheduled', 'none_set', 'prompt'), mediaSelect('Goodbye', 'goodbye', 'prompt'),
    ], pr);
    inner.append(h('div', { class: 'card' }, f.el), h('h2', {}, 'General prompts'), h('div', { class: 'card' }, pf.el),
      h('div', { class: 'row mt' }, h('button', { class: 'btn primary', onclick: () => attempt(() => api('PUT', '/wakeup/settings', { ...f.values(), prompts: pf.values() }), 'Saved') }, 'Save')));
  }
};

PAGES.settings = async (c) => {
  const s = await api('GET', '/settings');
  await lookups('moh');
  header(c, 'Settings');
  const f = form([
    { key: 'pbx_host', label: 'PBX address phones register to', placeholder: '192.168.1.10', half: true, hint: 'This server’s LAN IP or DNS name.' },
    { key: 'sip_port', label: 'SIP port', type: 'number', half: true },
    { key: 'enable_tcp', label: 'Also listen on TCP', type: 'checkbox' },
    { key: 'external_address', label: 'Public address (for calls through NAT)', placeholder: 'optional', half: true },
    { key: 'local_nets', label: 'Local networks', type: 'list', half: true },
    { key: 'ring_seconds', label: 'Ring time before voicemail (s)', type: 'number', half: true },
    { key: 'default_moh', label: 'Default hold music', type: 'select', blank: 'Asterisk default', options: mohOpts, half: true },
    { key: 'language', label: 'Prompt language', placeholder: 'en', half: true },
    { key: 'vm_from_email', label: 'Voicemail e-mail sender', placeholder: 'pbx@example.com', half: true },
    { key: 'vm_max_messages', label: 'Max messages per mailbox', type: 'number', half: true },
    { key: 'vm_max_seconds', label: 'Max message length (s)', type: 'number', half: true },
    { key: 'ha_webhook_url', label: 'Home Assistant webhook (wake-up events)', placeholder: 'http://homeassistant.local:8123/api/webhook/sipdeck', hint: 'Optional. Wake-up scheduled / answered / missed events are POSTed here so automations can turn on lights, etc.' },
  ], s);
  c.append(h('div', { class: 'card' }, f.el, h('div', { class: 'row mt' }, h('button', { class: 'btn primary', onclick: () => attempt(() => api('PUT', '/settings', f.values()), 'Saved — press Apply changes') }, 'Save'))));

  c.append(h('h2', {}, 'Change your password'));
  const pf = form([{ key: 'current', label: 'Current password', type: 'secret' }, { key: 'new', label: 'New password (12+ characters)', type: 'secret' }]);
  c.append(h('div', { class: 'card' }, pf.el, h('div', { class: 'row mt' }, h('button', { class: 'btn', onclick: async () => {
    const r = await attempt(() => api('POST', '/password', pf.values()), 'Password changed; other sessions were signed out');
    setCSRF(r.csrf);
  } }, 'Change password'))));
};

boot().catch((e) => { app.replaceChildren(h('div', { class: 'boot' }, 'Could not load SipDeck: ' + e.message)); });
