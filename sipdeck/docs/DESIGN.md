# SipDeck — design plan

A small, fast replacement for FreePBX that does only what this house needs,
on top of a stock Asterisk (20+, PJSIP only).

## 1. Goals

| Need | How SipDeck does it |
|---|---|
| Modern, quick UI | Single-page app, plain ES modules, no framework, no build step, embedded in the binary. Loads in one request burst (~40 KB). |
| Runs on Asterisk | SipDeck never patches Asterisk. It writes its own `sipdeck_*.conf` files into `/etc/asterisk/`, which the stock configs `#include`, then reloads modules over AMI. |
| Link SIP phones and Home Assistant phones | Extensions are PJSIP endpoints. A **Home Assistant** peer type creates a SIP peer to HA's VoIP integration (port 5060 on the HA host) so any extension or feature code can ring HA Assist; HA can also be called *from* the PBX. Optional HA webhook fires on wake-up events. |
| Auto-discover phones | Three passive/active sources merged into one "Discovered" list: (1) the provisioning server logs every phone that asks for its config file (MAC + vendor from the User-Agent); (2) AMI security events log devices that try to register with an unknown account; (3) an on-demand SIP `OPTIONS` sweep of a private subnet reads each responder's `User-Agent`. |
| Bulk-edit settings and hot keys | Phones are adopted from the Discovered list and given an extension. **Key profiles** (BLF, speed dial, line, park, DTMF, feature code) and **setting profiles** (time zone, ring tone, backlight, etc.) are applied to many phones at once. Provisioning files are rendered for Yealink, Grandstream and Poly/Polycom, and phones are told to re-sync with a SIP `NOTIFY check-sync`. |
| Outbound to Telnyx and an AI service | Trunk presets: **Telnyx** (credential auth to `sip.telnyx.com`, E.164 normalisation) and **AI agent** (plain SIP URI, optional auth, custom headers). Outbound routes are ordered dial patterns with prefix strip/add and trunk failover. Feature codes or inbound DIDs can send callers straight to the AI agent. |
| Fast and lightweight | One static Go binary (~10 MB, ~15 MB RSS). JSON state file, no database server, no PHP, no Node at runtime. |
| Easy file uploads, shuffled hold music | Drag-and-drop upload; files are converted by `ffmpeg` (argument list, never a shell) to 8 kHz/16 kHz mono WAV. Hold-music playlists become MOH classes with `sort=random` (shuffle) or `sort=alpha`. |
| Easy feature codes | One table of codes (`*97` voicemail, `*70` wake-up, `*8` pickup, …), each editable, plus custom codes that dial an extension, trunk number, AI agent, HA or playback a sound. Collisions are rejected. |
| Voicemail | Mailboxes per extension with PIN, optional e-mail, greeting upload; messages listed, played and deleted in the UI. |
| Wake-up call service with characters | Menus and characters live in SipDeck, not dialplan: callers reach a FastAGI service in SipDeck that plays the selected character's recordings, collects the time, and confirms. The scheduler originates the call at that time via AMI, plays the character's wake-up recording, offers snooze/confirm, and retries if unanswered. |

Non-goals: multi-tenant, call centres/queues reporting, billing, chan_sip,
FreePBX module compatibility.

## 2. Architecture

```
          browser (admin UI)                     SIP phones / HA
                │ HTTPS :8443                        │  SIP/RTP
                ▼                                     ▼
┌──────────────────────── sipdeck (Go) ───────┐  ┌──────────── Asterisk ────────────┐
│ web: auth, CSRF, API, static UI             │  │ res_pjsip  app_voicemail  MOH    │
│ store: JSON state (atomic writes, 0600)     │  │ includes sipdeck_*.conf          │
│ gen: renders sipdeck_*.conf ───────────────────►│ /etc/asterisk                    │
│ ami client ◄──── 127.0.0.1:5038 ──────────────►│ manager (reload, originate, ...) │
│ fastagi server 127.0.0.1:4573 ◄────────────────│ AGI(agi://127.0.0.1:4573/...)    │
│ wakeup scheduler                            │  └──────────────────────────────────┘
│ provisioning HTTP :8088 (LAN CIDRs only) ◄──── phones fetch config
│ discovery (OPTIONS sweep, prov log, AMI)    │
│ media: ffmpeg convert → sounds dir          │
└─────────────────────────────────────────────┘
```

* **Single source of truth** is `state.json`. Every change goes through the
  store, which validates it, writes it atomically, and marks Asterisk as
  "dirty". **Apply** re-renders all `sipdeck_*.conf` files into a temporary
  directory, swaps them in, and issues `module reload` for only the modules
  whose file content changed.
* Asterisk files SipDeck owns:
  `sipdeck_pjsip.conf`, `sipdeck_extensions.conf`, `sipdeck_voicemail.conf`,
  `sipdeck_musiconhold.conf`, `sipdeck_features.conf`.
  The stock files get one `#include` line each (installer does it).

## 3. Data model (state.json)

* `extensions` — number, name, SIP secret (generated), voicemail on/off + PIN,
  codecs, max contacts, caller ID, optional HA ring-group membership.
* `phones` — MAC, vendor, model, IP, extension, key profile, setting profile,
  per-phone overrides, last seen, provisioning status.
* `discovered` — MAC/IP/UA/source/first & last seen; becomes a phone on adopt.
* `key_profiles` — ordered list of keys `{type, value, label}`.
* `setting_profiles` — map of whitelisted setting keys to values.
* `trunks` — `telnyx | ai | generic | homeassistant`, host, port, transport,
  username/secret, caller ID, custom headers, codecs.
* `outbound_routes` — name, patterns, prepend/strip, ordered trunk list.
* `inbound_routes` — DID → destination.
* `feature_codes` — code → action.
* `media` — uploaded file metadata (id, original name, duration, category).
* `moh_classes` — name, mode (shuffle/alpha), file ids.
* `wakeup` — menu (prompts per step), characters (digit, name, recordings:
  intro, ask-time, confirm, wake, snooze), settings (snooze minutes, retries,
  retry interval), scheduled calls.
* `users` — admin accounts (Argon2id hashes).

## 4. Security design

Threats considered: LAN attackers, a phone or browser on the LAN being
compromised, the admin UI being reachable from the Internet by mistake,
malicious uploads, and config injection into Asterisk.

1. **Authentication** — Argon2id (64 MiB, t=3) password hashes, constant-time
   comparison, per-IP and per-user login throttling with exponential back-off,
   a first-run setup token printed to the log (no default password).
2. **Sessions** — 256-bit random tokens, stored server side as SHA-256 hashes,
   `HttpOnly; Secure; SameSite=Strict; Path=/` cookies, idle (30 min) and
   absolute (12 h) expiry, rotated on login, revoked on logout/password change.
3. **CSRF** — every state-changing request needs the per-session CSRF token
   in `X-CSRF-Token` *and* a same-origin `Origin`/`Sec-Fetch-Site`.
4. **Transport** — HTTPS by default (self-signed cert generated on first run
   if none is supplied); HSTS when TLS is on.
5. **Headers** — strict CSP (`default-src 'self'`, no inline script/style,
   `frame-ancestors 'none'`), `X-Content-Type-Options`, `Referrer-Policy`,
   `Permissions-Policy`, `Cross-Origin-Opener-Policy`.
6. **Config injection** — every value written to an Asterisk file is validated
   against a strict allow-list pattern at the model layer *and* re-checked by
   the renderer (no CR/LF, `;`, `[`, `]`, `#`, `,` etc. where they matter).
   Free text (names, labels) is reduced to a safe character set before use.
7. **AMI/AGI** — AMI bound to 127.0.0.1 with its own least-privilege user;
   header values containing CR/LF are rejected. FastAGI listens on 127.0.0.1
   only, and AGI arguments are validated before use.
8. **Provisioning** — separate listener, restricted to configured LAN CIDRs,
   HTTP Basic auth with a random per-install credential, serves configs only
   for *adopted* phones, MAC validated by regex.
9. **Discovery** — sweep targets must be RFC 1918/ULA, max /22, rate-limited,
   one sweep at a time; parsed responses are length-capped.
10. **Uploads** — size cap (50 MB), extension *and* magic-byte check, files
    stored under random IDs (original name kept only as metadata),
    `ffmpeg` called with an argument vector, a timeout, and `-protocol_whitelist file`,
    path traversal impossible by construction.
11. **Secrets at rest** — `state.json` and the rendered Asterisk files are
    mode 0600/0640; SIP secrets are generated (24 chars) and never logged;
    API responses mask secrets unless explicitly revealed.
12. **Resource limits** — request body caps, server timeouts, bounded queues.
13. **Supply chain** — only one dependency outside the Go standard library
    (`golang.org/x/crypto`), pinned in `go.sum`.
14. **Least privilege** — runs as the `asterisk` user (or a dedicated user in
    the `asterisk` group) under systemd with `NoNewPrivileges`,
    `ProtectSystem=strict`, `PrivateTmp`, explicit `ReadWritePaths`.

## 5. Delivery plan

1. Core: config, store, validation, auth, web server, static UI shell.
2. Asterisk generator + AMI client + Apply.
3. Extensions, trunks (Telnyx/AI/HA/generic), routes, feature codes.
4. Media uploads + MOH shuffle playlists.
5. Voicemail browser.
6. Discovery + provisioning + key/setting profiles + bulk edit + check-sync.
7. Wake-up: FastAGI IVR, characters, scheduler.
8. Packaging: systemd unit, installer, Docker compose, docs.
9. Tests: validation/injection tests, renderer golden checks, auth/CSRF
   tests, `asterisk -T` config check where Asterisk is available.
