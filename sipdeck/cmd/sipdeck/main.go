// Command sipdeck is a lightweight web manager for Asterisk.
package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/gorick1/sipdeck/internal/agi"
	"github.com/gorick1/sipdeck/internal/ami"
	"github.com/gorick1/sipdeck/internal/config"
	"github.com/gorick1/sipdeck/internal/discovery"
	"github.com/gorick1/sipdeck/internal/gen"
	"github.com/gorick1/sipdeck/internal/media"
	"github.com/gorick1/sipdeck/internal/pbx"
	"github.com/gorick1/sipdeck/internal/provision"
	"github.com/gorick1/sipdeck/internal/store"
	"github.com/gorick1/sipdeck/internal/wakeup"
	"github.com/gorick1/sipdeck/internal/web"
	webui "github.com/gorick1/sipdeck/web"
)

var version = "dev"

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	if len(os.Args) > 1 && os.Args[1] == "version" {
		fmt.Println("sipdeck", version)
		return
	}
	if err := run(log); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	syscall.Umask(0o027)
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	st, err := store.Open(cfg.DataDir)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	amiClient := ami.New(cfg.AMIAddr, cfg.AMIUser, cfg.AMISecret, log)
	go amiClient.Run(ctx)

	conv := &media.Converter{FFmpeg: cfg.FFmpegPath, SoundsDir: cfg.SoundsDir, TmpDir: filepath.Join(cfg.DataDir, "tmp")}
	os.RemoveAll(conv.TmpDir) // stale partial uploads
	p := &pbx.PBX{Store: st, AMI: amiClient, Media: conv, AsteriskDir: cfg.AsteriskDir,
		Paths: gen.Paths{SoundsDir: cfg.SoundsDir, AGIAddr: cfg.AGIListenAddr}}
	wk := wakeup.New(st, p, cfg.SoundsDir, cfg.TimeZone, log)
	go wk.Run(ctx)

	// Devices that try to register with an unknown account are probably
	// new phones: record them (LAN addresses only).
	amiClient.Subscribe(func(m ami.Message) {
		if m["Event"] != "InvalidAccountID" {
			return
		}
		parts := strings.Split(m["RemoteAddress"], "/") // IPV4/UDP/192.168.1.5/5060
		if len(parts) < 3 {
			return
		}
		ip, err := netip.ParseAddr(parts[2])
		if err != nil || !ip.IsPrivate() {
			return
		}
		go discovery.Record(st, "security", ip.String(), discovery.LookupMAC(ip.String()), "")
	})

	go func() {
		if err := agi.Serve(ctx, cfg.AGIListenAddr, log, wk.Handle); err != nil {
			log.Error("AGI server stopped", "err", err)
		}
	}()

	// First run: create a one-time setup token.
	var setupToken string
	needsSetup := false
	st.Read(func(s *store.State) { needsSetup = len(s.Users) == 0 })
	if needsSetup {
		setupToken = store.RandomString(20)
		tokFile := filepath.Join(cfg.DataDir, "setup-token")
		if err := os.WriteFile(tokFile, []byte(setupToken+"\n"), 0o600); err != nil {
			return err
		}
		log.Warn("FIRST RUN: open the web UI and enter this setup token", "token", setupToken, "file", tokFile)
	} else {
		os.Remove(filepath.Join(cfg.DataDir, "setup-token"))
	}

	webSrv := &web.Server{Cfg: cfg, Store: st, PBX: p, Media: conv, Wakeup: wk, Log: log, Static: webui.FS(), SetupToken: setupToken}
	adminHTTP := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           webSrv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       10 * time.Minute, // large uploads
		WriteTimeout:      10 * time.Minute,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    64 << 10,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelDebug),
	}
	provSrv := &provision.Server{Store: st, Allow: cfg.ProvAllowCIDRs, Log: log, Server: func() string {
		h := cfg.PBXHost
		st.Read(func(s *store.State) {
			if s.Settings.PBXHost != "" {
				h = s.Settings.PBXHost
			}
		})
		return h
	}}
	provHTTP := &http.Server{Addr: cfg.ProvListenAddr, Handler: provSrv, ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 10 * time.Second, WriteTimeout: 20 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10,
		ErrorLog: slog.NewLogLogger(log.Handler(), slog.LevelDebug)}

	errc := make(chan error, 2)
	go func() {
		if cfg.DisableTLS {
			log.Info("admin UI listening (plain HTTP on loopback, behind a TLS proxy)", "addr", cfg.ListenAddr)
			errc <- adminHTTP.ListenAndServe()
			return
		}
		cert, key, err := ensureCert(cfg)
		if err != nil {
			errc <- err
			return
		}
		adminHTTP.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12}
		log.Info("admin UI listening", "addr", "https://"+cfg.ListenAddr)
		errc <- adminHTTP.ListenAndServeTLS(cert, key)
	}()
	go func() {
		log.Info("provisioning server listening", "addr", cfg.ProvListenAddr)
		errc <- provHTTP.ListenAndServe()
	}()

	select {
	case <-ctx.Done():
	case err := <-errc:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	}
	shCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	adminHTTP.Shutdown(shCtx)
	provHTTP.Shutdown(shCtx)
	log.Info("stopped")
	return nil
}

// ensureCert returns the configured certificate or creates a self-signed one.
func ensureCert(cfg *config.Config) (string, string, error) {
	if cfg.TLSCert != "" && cfg.TLSKey != "" {
		return cfg.TLSCert, cfg.TLSKey, nil
	}
	dir := filepath.Join(cfg.DataDir, "tls")
	cert, key := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	if _, err := os.Stat(cert); err == nil {
		return cert, key, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", err
	}
	pk, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", "", err
	}
	serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 126))
	host, _ := os.Hostname()
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "SipDeck " + host},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().AddDate(5, 0, 0),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"localhost", host},
	}
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok {
				tmpl.IPAddresses = append(tmpl.IPAddresses, ipn.IP)
			}
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &pk.PublicKey, pk)
	if err != nil {
		return "", "", err
	}
	kb, err := x509.MarshalECPrivateKey(pk)
	if err != nil {
		return "", "", err
	}
	if err := os.WriteFile(key, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb}), 0o600); err != nil {
		return "", "", err
	}
	if err := os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644); err != nil {
		return "", "", err
	}
	return cert, key, nil
}
