package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	cookieName = "session"
	stayFor    = 14 * 24 * time.Hour
)

// sign makes a value that only someone who knows the password could make.
func (s *Server) sign(expires string) string {
	m := hmac.New(sha256.New, []byte(s.Password))
	m.Write([]byte("session until " + expires))
	return hex.EncodeToString(m.Sum(nil))
}

func (s *Server) signedIn(r *http.Request) bool {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return false
	}
	expires, signature, _ := strings.Cut(c.Value, ".")
	var until int64
	if _, err := fmt.Sscan(expires, &until); err != nil || time.Now().Unix() > until {
		return false
	}
	return hmac.Equal([]byte(signature), []byte(s.sign(expires)))
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if !s.logins.allow() {
		problem(w, http.StatusTooManyRequests, "Too many tries. Wait a minute")
		return
	}
	var in struct{ Password string }
	if err := read(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	// Comparing hashes takes the same time however wrong the guess is.
	got, want := sha256.Sum256([]byte(in.Password)), sha256.Sum256([]byte(s.Password))
	if subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
		problem(w, http.StatusUnauthorized, "That password isn't right")
		return
	}
	expires := fmt.Sprint(time.Now().Add(stayFor).Unix())
	s.setCookie(w, expires+"."+s.sign(expires), int(stayFor.Seconds()))
}

func (s *Server) logout(w http.ResponseWriter, _ *http.Request) { s.setCookie(w, "", -1) }

func (s *Server) setCookie(w http.ResponseWriter, value string, age int) {
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: value, Path: "/", MaxAge: age,
		HttpOnly: true, Secure: s.Secure, SameSite: http.SameSiteStrictMode})
	w.WriteHeader(http.StatusNoContent)
}

// limiter allows ten sign-in tries a minute, for everyone together.
type limiter struct {
	mu    sync.Mutex
	start time.Time
	used  int
}

func (l *limiter) allow() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if time.Since(l.start) > time.Minute {
		l.start, l.used = time.Now(), 0
	}
	l.used++
	return l.used <= 10
}
