// Package config loads SipDeck's runtime settings from environment variables.
// Everything has a safe default; secrets are never given defaults.
package config

import (
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	DataDir        string // state.json, media, certs
	AsteriskDir    string // where sipdeck_*.conf are written
	SoundsDir      string // where converted audio is placed for Asterisk
	VoicemailDir   string // Asterisk voicemail spool (…/voicemail/sipdeck)
	ListenAddr     string // admin UI
	TLSCert        string
	TLSKey         string
	DisableTLS     bool // only for running behind a TLS reverse proxy on localhost
	ProvListenAddr string
	ProvAllowCIDRs []netip.Prefix
	AMIAddr        string
	AMIUser        string
	AMISecret      string
	AGIListenAddr  string
	FFmpegPath     string
	MaxUploadBytes int64
	TimeZone       *time.Location
	PBXHost        string // address phones should register to
	TrustedProxy   bool   // honour X-Forwarded-For from 127.0.0.1 only
}

func env(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return def
}

func Load() (*Config, error) {
	c := &Config{
		DataDir:        env("SIPDECK_DATA_DIR", "/var/lib/sipdeck"),
		AsteriskDir:    env("SIPDECK_ASTERISK_DIR", "/etc/asterisk"),
		SoundsDir:      env("SIPDECK_SOUNDS_DIR", "/var/lib/asterisk/sounds/sipdeck"),
		VoicemailDir:   env("SIPDECK_VOICEMAIL_DIR", "/var/spool/asterisk/voicemail/sipdeck"),
		ListenAddr:     env("SIPDECK_LISTEN", ":8443"),
		TLSCert:        env("SIPDECK_TLS_CERT", ""),
		TLSKey:         env("SIPDECK_TLS_KEY", ""),
		DisableTLS:     env("SIPDECK_DISABLE_TLS", "") == "1",
		ProvListenAddr: env("SIPDECK_PROV_LISTEN", ":8088"),
		AMIAddr:        env("SIPDECK_AMI_ADDR", "127.0.0.1:5038"),
		AMIUser:        env("SIPDECK_AMI_USER", "sipdeck"),
		AMISecret:      env("SIPDECK_AMI_SECRET", ""),
		AGIListenAddr:  env("SIPDECK_AGI_LISTEN", "127.0.0.1:4573"),
		FFmpegPath:     env("SIPDECK_FFMPEG", "ffmpeg"),
		PBXHost:        env("SIPDECK_PBX_HOST", ""),
		TrustedProxy:   env("SIPDECK_TRUSTED_PROXY", "") == "1",
	}
	if sf := env("SIPDECK_AMI_SECRET_FILE", ""); sf != "" {
		b, err := os.ReadFile(filepath.Clean(sf))
		if err != nil {
			return nil, fmt.Errorf("read AMI secret file: %w", err)
		}
		c.AMISecret = strings.TrimSpace(string(b))
	}
	mb, err := strconv.Atoi(env("SIPDECK_MAX_UPLOAD_MB", "50"))
	if err != nil || mb < 1 || mb > 500 {
		return nil, fmt.Errorf("SIPDECK_MAX_UPLOAD_MB must be 1..500")
	}
	c.MaxUploadBytes = int64(mb) << 20

	tz, err := time.LoadLocation(env("SIPDECK_TZ", "Local"))
	if err != nil {
		return nil, fmt.Errorf("SIPDECK_TZ: %w", err)
	}
	c.TimeZone = tz

	cidrs := env("SIPDECK_PROV_ALLOW", "10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,fc00::/7,127.0.0.0/8,::1/128")
	for _, s := range strings.Split(cidrs, ",") {
		p, err := netip.ParsePrefix(strings.TrimSpace(s))
		if err != nil {
			return nil, fmt.Errorf("SIPDECK_PROV_ALLOW: %w", err)
		}
		c.ProvAllowCIDRs = append(c.ProvAllowCIDRs, p.Masked())
	}

	// AGI must never be exposed beyond loopback: it has no authentication.
	host, _, err := splitHost(c.AGIListenAddr)
	if err != nil {
		return nil, fmt.Errorf("SIPDECK_AGI_LISTEN: %w", err)
	}
	if ip, err := netip.ParseAddr(host); err != nil || !ip.IsLoopback() {
		return nil, fmt.Errorf("SIPDECK_AGI_LISTEN must be a loopback address")
	}
	if c.DisableTLS {
		h, _, err := splitHost(c.ListenAddr)
		if err != nil {
			return nil, err
		}
		if ip, err := netip.ParseAddr(h); err != nil || !ip.IsLoopback() {
			return nil, fmt.Errorf("SIPDECK_DISABLE_TLS=1 requires SIPDECK_LISTEN on a loopback address (use a TLS reverse proxy)")
		}
	}
	return c, nil
}

func splitHost(addr string) (string, string, error) {
	i := strings.LastIndex(addr, ":")
	if i < 0 {
		return "", "", fmt.Errorf("address %q needs host:port", addr)
	}
	return strings.Trim(addr[:i], "[]"), addr[i+1:], nil
}
