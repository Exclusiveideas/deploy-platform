package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// origin scrambles the visitor's IP address. We only need to know whether two
// requests come from the same place, not which place.
func (s *Server) origin(r *http.Request) string {
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		ip = r.RemoteAddr
	}
	// Only Caddy can reach us, and it puts the real address last.
	if f := r.Header.Get("X-Forwarded-For"); f != "" {
		ip = strings.TrimSpace(f[strings.LastIndex(f, ",")+1:])
	}
	// One home or office with IPv6 has billions of addresses that share a start.
	if a := net.ParseIP(ip); a != nil && a.To4() == nil {
		ip = a.Mask(net.CIDRMask(64, 128)).String()
	}
	m := hmac.New(sha256.New, []byte(s.WebhookSecret))
	m.Write([]byte("visitor from " + ip))
	return hex.EncodeToString(m.Sum(nil))[:24]
}

// limits counts what each place on the internet did in the last minute or hour.
type limits struct {
	mu    sync.Mutex
	every time.Duration
	start time.Time
	used  map[string]int
}

func (l *limits) allow(what string, most int) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.used == nil || time.Since(l.start) > l.every {
		l.start, l.used = time.Now(), map[string]int{}
	}
	l.used[what]++
	return l.used[what] <= most
}
