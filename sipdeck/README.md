# SipDeck

A small, fast, modern web manager for **Asterisk** — a replacement for FreePBX
that keeps only what a home or small office actually uses.

* One 12 MB Go binary with the web UI built in. No PHP, no database server, no Node at runtime.
* Drives a **stock Asterisk 20+** (PJSIP). SipDeck writes its own `sipdeck_*.conf`
  files and reloads only what changed.
* Every input is validated against strict allow-lists before it can reach an
  Asterisk config, a dialplan argument, a phone config or an AMI command.

See [`docs/DESIGN.md`](docs/DESIGN.md) for the full plan and security design.

## What it does

| Area | Features |
|---|---|
| **Extensions** | Generated 24-char SIP secrets, voicemail on/off + PIN + e-mail, codecs, outbound permission, caller ID, pickup groups, per-extension hold music. |
| **Phones & discovery** | Finds phones three ways: SIP `OPTIONS` sweep of a LAN subnet (MAC from ARP), phones requesting a config from the provisioning server, and unknown devices trying to register. Adopt a phone in one click (optionally creating its extension). |
| **Bulk editing** | Key layouts (BLF, speed dial, park, DTMF, line…) and settings profiles (time zone, NTP, clock, language, backlight, ring tone, phone admin password, web UI on/off). Select many phones and set a layout, a profile, or one key on all of them, then **Re-sync now** (SIP NOTIFY check-sync). Per-phone key overrides. |
| **Provisioning** | Yealink (`<mac>.cfg`), Grandstream (`cfg<mac>.xml`), Poly/Polycom (`<mac>.cfg` + `<mac>-sipdeck.cfg`). HTTP Basic-auth, LAN-only, adopted phones only. |
| **Trunks** | Presets for **Telnyx** (credential connection, registration, E.164 normalisation, Telnyx signalling ranges), **AI agent** (any SIP URI, optional auth, custom `X-` headers such as an agent ID), **Home Assistant** (VoIP / Assist on port 5060), and generic SIP. TLS + SRTP option. |
| **Routes** | Outbound routes with patterns, strip/prepend and ordered trunk failover. Inbound routes from each DID (or “any”) to an extension, ring group, voicemail, AI agent, Home Assistant, recording or hold music. |
| **Feature codes** | Built-ins (`*97` my voicemail, `*98` any voicemail, `*62` wake-up, `*43` echo test, `*8` pickup, `*76` DND toggle) — renumber or disable them — plus your own codes, e.g. `*200` → AI agent, `*300` → Home Assistant. Collisions with extensions are rejected. |
| **Media** | Drag-and-drop upload (MP3, WAV, OGG/Opus, FLAC, M4A, WebM) or record in the browser. Converted to 8 kHz and 16 kHz WAV by ffmpeg. Hold-music **playlists with shuffle** or fixed order. |
| **Voicemail** | Per-extension boxes; listen to and delete messages in the browser; MWI on phones. |
| **Wake-up calls** | Callers dial `*62`, pick a **character** from your **menus**, key in the time (HHMM; optional AM/PM and repeat prompts), and hear the character confirm. At wake time SipDeck calls the extension, plays that character’s wake-up recording, and offers “1 = I’m up, 2 = snooze”. Retries if unanswered, daily/weekday repeats, schedule from the web too, and optional **Home Assistant webhook** events (scheduled / done / missed) for automations. |

## Install (Debian 12 / Ubuntu 22.04+)

```bash
git clone <this repo> && cd sipdeck
sudo ./deploy/install.sh
```

The installer installs Asterisk + ffmpeg, **backs up `/etc/asterisk`**, writes
SipDeck’s minimal base configs, creates a loopback-only AMI user with a random
secret, builds SipDeck and starts it under a hardened systemd unit. It prints
a one-time **setup token**; open `https://<server>:8443/`, enter the token and
create your admin account (12+ character password).

The first visit shows a certificate warning because SipDeck generates a
self-signed certificate. To use your own, set `SIPDECK_TLS_CERT` and
`SIPDECK_TLS_KEY`, or put SipDeck behind a TLS reverse proxy on the same host
(`SIPDECK_LISTEN=127.0.0.1:8080`, `SIPDECK_DISABLE_TLS=1`, `SIPDECK_TRUSTED_PROXY=1`).

### Moving from FreePBX

Run SipDeck on a fresh machine or VM (the installer replaces Asterisk’s base
configs). Re-create extensions with the same numbers, point phones at the new
provisioning URL (Phones page), move your Telnyx connection to the new server’s IP,
and upload your hold music.

## Quick start

1. **Settings** → check the PBX address (the server’s LAN IP).
2. **Trunks** → **+ Telnyx**: enter your Telnyx SIP connection username/password, tick Register.
   Add your **AI agent** and **Home Assistant** if you use them.
3. **Routes** → add an outbound route (the US/Canada patterns are pre-filled) and an inbound route for your number.
4. **Phones & discovery** → scan your subnet (e.g. `192.168.1.0/24`) → **Adopt** each phone with “Create a new extension”.
   Put the provisioning URL into the phones (or DHCP option 66).
5. **Key layouts** → make one (try “+ BLF for every extension”), then select your phones → **Key layout…** → **Re-sync now**.
6. **Media** → upload hold music → create a playlist with Shuffle → choose it as the default in Settings.
7. **Wake-up calls** → record character lines on the Media page, create characters, a menu, and enable the service.
8. Press **Apply changes** (top bar) whenever it is highlighted.

## Configuration (`/etc/sipdeck/sipdeck.env`)

| Variable | Default | Meaning |
|---|---|---|
| `SIPDECK_LISTEN` | `:8443` | Admin UI (HTTPS). |
| `SIPDECK_TLS_CERT` / `SIPDECK_TLS_KEY` | self-signed | Certificate files. |
| `SIPDECK_DISABLE_TLS` | — | `1` only behind a TLS proxy; requires a loopback `SIPDECK_LISTEN`. |
| `SIPDECK_TRUSTED_PROXY` | — | `1` to read the client IP from `X-Forwarded-For` (loopback proxy only). |
| `SIPDECK_PROV_LISTEN` | `:8088` | Phone provisioning server (HTTP). |
| `SIPDECK_PROV_ALLOW` | private ranges | CIDRs allowed to fetch configs. |
| `SIPDECK_PBX_HOST` | — | Address phones register to (can be changed in Settings). |
| `SIPDECK_AMI_ADDR` | `127.0.0.1:5038` | Asterisk Manager Interface. |
| `SIPDECK_AMI_USER` | `sipdeck` | AMI user. |
| `SIPDECK_AMI_SECRET_FILE` | — | File holding the AMI secret (or `SIPDECK_AMI_SECRET`). |
| `SIPDECK_AGI_LISTEN` | `127.0.0.1:4573` | FastAGI for wake-up calls (must be loopback). |
| `SIPDECK_TZ` | system | Time zone for wake-up calls. |
| `SIPDECK_MAX_UPLOAD_MB` | `50` | Upload size limit. |
| `SIPDECK_DATA_DIR` | `/var/lib/sipdeck` | State, certificate, temporary uploads. |
| `SIPDECK_ASTERISK_DIR` | `/etc/asterisk` | Where generated configs go. |
| `SIPDECK_SOUNDS_DIR` | `/var/lib/asterisk/sounds/sipdeck` | Converted audio. |
| `SIPDECK_VOICEMAIL_DIR` | `/var/spool/asterisk/voicemail/sipdeck` | Voicemail spool. |

## Security notes

* **Login**: Argon2id hashes, per-IP and per-user lockout with exponential
  back-off, no default password (one-time setup token), sessions stored as
  hashes server side, `__Host-` cookies with `HttpOnly; Secure; SameSite=Strict`,
  30-minute idle and 12-hour absolute expiry, all sessions revoked on password change.
* **Requests**: CSRF token + same-origin checks on every change, strict CSP with
  no inline script or style, `X-Frame-Options: DENY`, HSTS, bounded JSON bodies
  with unknown fields rejected.
* **Asterisk**: values are validated twice (store and renderer) so nothing can
  inject config sections, options or dialplan; dialled numbers pass through
  `FILTER()`; `app_system`, `func_shell`, ARI and legacy channel drivers are
  not loaded; there is no anonymous SIP endpoint; AMI and AGI are loopback-only
  and AMI uses a least-privilege account.
* **Phones**: the provisioning server answers only LAN ranges, needs Basic auth,
  and only serves adopted phones. Phone configs carry SIP secrets over plain HTTP
  on your LAN — keep port 8088 off the Internet and rotate the provisioning
  password from the Phones page if it leaks. Set a phone admin password and
  disable the phone web UI in a settings profile.
* **Uploads**: size-capped, magic-byte checked, stored under random IDs, decoded
  by ffmpeg with a forced demuxer, `file`-only protocol whitelist and a timeout,
  never through a shell.
* **Secrets at rest**: `state.json` is mode 0600; Asterisk files 0640. SIP and
  trunk secrets are masked in the UI (trunk secrets are write-only; extension
  secrets can be revealed, which is logged).
* **Firewall**: expose only SIP (5060/udp) and RTP (10000–20000/udp) to the
  networks that need them. Keep 8443, 8088 and 5038 on the LAN.

## Development

```bash
go test ./...                      # unit tests incl. injection tests
go build ./cmd/sipdeck
SIPDECK_DATA_DIR=./data SIPDECK_LISTEN=127.0.0.1:8443 SIPDECK_PROV_LISTEN=127.0.0.1:8088 ./sipdeck
```

Layout: `cmd/sipdeck` (main), `internal/store` (model + validation), `internal/gen`
(Asterisk config renderer), `internal/ami`, `internal/agi`, `internal/pbx` (apply,
status), `internal/wakeup`, `internal/provision`, `internal/discovery`,
`internal/media`, `internal/auth`, `internal/web` (API), `web/static` (UI).
