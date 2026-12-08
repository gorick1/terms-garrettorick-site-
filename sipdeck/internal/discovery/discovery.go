// Package discovery finds SIP phones on the LAN.
package discovery

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/gorick1/sipdeck/internal/store"
)

type Result struct {
	IP        string `json:"ip"`
	MAC       string `json:"mac"`
	UserAgent string `json:"user_agent"`
}

var scanMu sync.Mutex

// ErrBusy is returned if a scan is already running.
var ErrBusy = &store.ValidationError{Msg: "a scan is already running"}

// CheckTarget accepts only private ranges no larger than /22 (1024 hosts).
func CheckTarget(cidr string) (netip.Prefix, error) {
	p, err := netip.ParsePrefix(strings.TrimSpace(cidr))
	if err != nil {
		return p, &store.ValidationError{Msg: "enter a network like 192.168.1.0/24"}
	}
	p = p.Masked()
	if !p.Addr().Is4() || !p.Addr().IsPrivate() {
		return p, &store.ValidationError{Msg: "only private IPv4 networks (10/8, 172.16/12, 192.168/16) can be scanned"}
	}
	if p.Bits() < 22 {
		return p, &store.ValidationError{Msg: "network too large: use /22 or smaller"}
	}
	return p, nil
}

// Scan sends a SIP OPTIONS request to every host in the prefix on port 5060
// and collects the User-Agent/Server of each responder.
func Scan(ctx context.Context, cidr string, port int) ([]Result, error) {
	p, err := CheckTarget(cidr)
	if err != nil {
		return nil, err
	}
	if !scanMu.TryLock() {
		return nil, ErrBusy
	}
	defer scanMu.Unlock()

	conn, err := net.ListenUDP("udp4", &net.UDPAddr{})
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	local := conn.LocalAddr().(*net.UDPAddr)

	results := map[string]Result{}
	var mu sync.Mutex
	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 4096)
		for {
			conn.SetReadDeadline(time.Now().Add(4 * time.Second))
			n, from, err := conn.ReadFromUDP(buf)
			if err != nil {
				return
			}
			ip, ok := netip.AddrFromSlice(from.IP)
			if !ok || !p.Contains(ip.Unmap()) {
				continue // ignore anything we did not ask
			}
			ua := parseUA(buf[:n])
			if ua == "" {
				continue
			}
			mu.Lock()
			if len(results) < 1024 {
				results[ip.Unmap().String()] = Result{IP: ip.Unmap().String(), UserAgent: ua}
			}
			mu.Unlock()
		}
	}()

	tick := time.NewTicker(5 * time.Millisecond) // ~200 packets/s
	defer tick.Stop()
	for a := p.Addr(); p.Contains(a); a = a.Next() {
		if ctx.Err() != nil {
			break
		}
		<-tick.C
		dst := &net.UDPAddr{IP: a.AsSlice(), Port: port}
		conn.WriteToUDP(optionsPacket(a.String(), port, local.Port), dst)
	}
	select {
	case <-done:
	case <-ctx.Done():
	}
	arp := readARP()
	out := make([]Result, 0, len(results))
	for _, r := range results {
		r.MAC = arp[r.IP]
		out = append(out, r)
	}
	return out, nil
}

func randHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func optionsPacket(host string, port, localPort int) []byte {
	branch := "z9hG4bK" + randHex(8)
	return []byte(fmt.Sprintf("OPTIONS sip:%s:%d SIP/2.0\r\n"+
		"Via: SIP/2.0/UDP 0.0.0.0:%d;branch=%s;rport\r\n"+
		"Max-Forwards: 70\r\n"+
		"From: <sip:sipdeck@sipdeck.invalid>;tag=%s\r\n"+
		"To: <sip:%s:%d>\r\n"+
		"Call-ID: %s@sipdeck\r\n"+
		"CSeq: 1 OPTIONS\r\n"+
		"User-Agent: SipDeck discovery\r\n"+
		"Accept: application/sdp\r\n"+
		"Content-Length: 0\r\n\r\n",
		host, port, localPort, branch, randHex(4), host, port, randHex(8)))
}

var printable = regexp.MustCompile(`[^\x20-\x7e]`)

func parseUA(pkt []byte) string {
	sc := bufio.NewScanner(strings.NewReader(string(pkt)))
	first := true
	for sc.Scan() {
		line := sc.Text()
		if first {
			if !strings.HasPrefix(line, "SIP/2.0 ") {
				return ""
			}
			first = false
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		k = strings.ToLower(strings.TrimSpace(k))
		if k == "user-agent" || k == "server" {
			return Clean(v)
		}
	}
	return ""
}

// Clean makes untrusted device text safe to store and display.
func Clean(s string) string {
	s = strings.TrimSpace(printable.ReplaceAllString(s, ""))
	if len(s) > 160 {
		s = s[:160]
	}
	return s
}

// readARP maps IPv4 -> MAC from the kernel neighbour table.
func readARP() map[string]string {
	out := map[string]string{}
	f, err := os.Open("/proc/net/arp")
	if err != nil {
		return out
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Scan() // header
	for sc.Scan() {
		fs := strings.Fields(sc.Text())
		if len(fs) >= 4 {
			if mac := store.NormalizeMAC(fs[3]); mac != "" && mac != "000000000000" {
				out[fs[0]] = mac
			}
		}
	}
	return out
}

// LookupMAC returns the MAC for an IP from the ARP table, if known.
func LookupMAC(ip string) string { return readARP()[ip] }

var ouis = map[string]string{
	"001565": "yealink", "805ec0": "yealink", "805e0c": "yealink", "249ad8": "yealink", "44dbd2": "yealink", "c4fc22": "yealink",
	"000b82": "grandstream", "c074ad": "grandstream", "ec74d7": "grandstream",
	"0004f2": "poly", "64167f": "poly", "482567": "poly", "00e0db": "poly",
}

var reModel = regexp.MustCompile(`(?i)(?:yealink\s+(?:sip-)?|grandstream\s+|polycom[a-z]*-|poly\s*)([A-Za-z0-9_-]{2,20})`)

// Identify guesses vendor and model from a User-Agent and/or MAC.
func Identify(ua, mac string) (vendor, model string) {
	l := strings.ToLower(ua)
	switch {
	case strings.Contains(l, "yealink"):
		vendor = "yealink"
	case strings.Contains(l, "grandstream") || strings.HasPrefix(l, "gxp") || strings.HasPrefix(l, "ht8"):
		vendor = "grandstream"
	case strings.Contains(l, "polycom") || strings.HasPrefix(l, "poly"):
		vendor = "poly"
	}
	if vendor == "" && len(mac) == 12 {
		vendor = ouis[mac[:6]]
	}
	if vendor == "" {
		vendor = "generic"
	}
	if m := reModel.FindStringSubmatch(ua); m != nil {
		model = strings.ReplaceAll(strings.TrimSuffix(m[1], "-UA"), "_", " ")
	}
	return vendor, model
}

// Record merges a sighting into the store's discovered list. Phones that
// are already adopted only get their IP refreshed.
func Record(st *store.Store, source, ip, mac, ua string) error {
	mac = store.NormalizeMAC(mac)
	ua = Clean(ua)
	if _, err := netip.ParseAddr(ip); err != nil {
		return errors.New("bad ip")
	}
	vendor, model := Identify(ua, mac)
	now := time.Now()
	// Avoid a disk write per request for chatty devices.
	fresh := false
	st.Read(func(s *store.State) {
		for _, p := range s.Phones {
			if mac != "" && p.MAC == mac && p.IP == ip {
				fresh = true
			}
		}
		for _, d := range s.Discovered {
			if d.IP == ip && (mac == "" || d.MAC == mac) && (ua == "" || d.UserAgent == ua) && now.Sub(d.LastSeen) < time.Minute {
				fresh = true
			}
		}
	})
	if fresh {
		return nil
	}
	return st.Update(false, func(s *store.State) error {
		if mac != "" {
			for i := range s.Phones {
				if s.Phones[i].MAC == mac {
					s.Phones[i].IP = ip
					return nil
				}
			}
		}
		for i := range s.Discovered {
			d := &s.Discovered[i]
			if (mac != "" && d.MAC == mac) || (d.MAC == "" && d.IP == ip) || (mac == "" && d.IP == ip) {
				d.LastSeen = now
				d.IP = ip
				if mac != "" {
					d.MAC = mac
				}
				if ua != "" {
					d.UserAgent = ua
					d.Vendor, d.Model = vendor, model
				}
				return nil
			}
		}
		if len(s.Discovered) >= 500 {
			return nil // bounded
		}
		s.Discovered = append(s.Discovered, store.Discovered{ID: store.NewID(), MAC: mac, IP: ip, UserAgent: ua,
			Vendor: vendor, Model: model, Source: source, FirstSeen: now, LastSeen: now})
		return nil
	})
}
