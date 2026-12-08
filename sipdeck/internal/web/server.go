// Package web serves the admin UI and JSON API.
package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/gorick1/sipdeck/internal/auth"
	"github.com/gorick1/sipdeck/internal/config"
	"github.com/gorick1/sipdeck/internal/media"
	"github.com/gorick1/sipdeck/internal/pbx"
	"github.com/gorick1/sipdeck/internal/store"
	"github.com/gorick1/sipdeck/internal/wakeup"
)

type Server struct {
	Cfg        *config.Config
	Store      *store.Store
	PBX        *pbx.PBX
	Media      *media.Converter
	Wakeup     *wakeup.Service
	Log        *slog.Logger
	Static     fs.FS
	SetupToken string

	sessions  *auth.Sessions
	limiter   *auth.Limiter
	uploadSem chan struct{}
	mux       *http.ServeMux
}

type ctxKey int

const sessKey ctxKey = 1

func (s *Server) Handler() http.Handler {
	s.sessions = auth.NewSessions()
	s.limiter = auth.NewLimiter()
	s.uploadSem = make(chan struct{}, 2)
	s.mux = http.NewServeMux()

	// Public endpoints (no session).
	s.mux.HandleFunc("GET /api/session", s.handleSession)
	s.mux.HandleFunc("POST /api/login", s.handleLogin)
	s.mux.HandleFunc("POST /api/setup", s.handleSetup)

	s.routes()

	static := http.FileServerFS(s.Static)
	s.mux.Handle("GET /", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			jsonErr(w, http.StatusNotFound, "not found")
			return
		}
		if r.URL.Path != "/" && !strings.Contains(r.URL.Path, ".") {
			r.URL.Path = "/" // SPA routes
		}
		w.Header().Set("Cache-Control", "no-cache")
		static.ServeHTTP(w, r)
	}))
	return s.secure(s.mux)
}

// secure applies headers, body limits and panic recovery to every request.
func (s *Server) secure(next http.Handler) http.Handler {
	csp := strings.Join([]string{
		"default-src 'self'", "script-src 'self'", "style-src 'self'", "img-src 'self' data:",
		"media-src 'self' blob:", "connect-src 'self'", "font-src 'self'", "object-src 'none'",
		"base-uri 'none'", "form-action 'self'", "frame-ancestors 'none'",
	}, "; ")
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", csp)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Permissions-Policy", "camera=(), geolocation=(), microphone=(self), payment=(), usb=()")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		if !s.Cfg.DisableTLS {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			h.Set("Cache-Control", "no-store")
		}
		defer func() {
			if rec := recover(); rec != nil {
				s.Log.Error("panic", "path", r.URL.Path, "err", rec)
				jsonErr(w, http.StatusInternalServerError, "internal error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// ---- auth middleware ----

type handlerFunc func(w http.ResponseWriter, r *http.Request, sess *auth.Session)

// authed wraps an API handler: requires a valid session and, for any
// state-changing method, a matching CSRF token and same-origin request.
func (s *Server) authed(h handlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(auth.CookieName)
		if err != nil {
			jsonErr(w, http.StatusUnauthorized, "login required")
			return
		}
		sess := s.sessions.Get(c.Value)
		if sess == nil {
			jsonErr(w, http.StatusUnauthorized, "session expired")
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if !s.sameOrigin(r) || !auth.ConstantEqual(r.Header.Get("X-CSRF-Token"), sess.CSRF) {
				jsonErr(w, http.StatusForbidden, "request blocked (CSRF check failed); reload the page")
				return
			}
		}
		h(w, r, sess)
	}
}

func (s *Server) sameOrigin(r *http.Request) bool {
	if sfs := r.Header.Get("Sec-Fetch-Site"); sfs != "" && sfs != "same-origin" {
		return false
	}
	if o := r.Header.Get("Origin"); o != "" {
		return o == "https://"+r.Host || (s.Cfg.DisableTLS && o == "http://"+r.Host)
	}
	return true
}

func (s *Server) clientIP(r *http.Request) string {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	if s.Cfg.TrustedProxy {
		if ip, err := netip.ParseAddr(host); err == nil && ip.IsLoopback() {
			if xf := r.Header.Get("X-Forwarded-For"); xf != "" {
				parts := strings.Split(xf, ",")
				if a, err := netip.ParseAddr(strings.TrimSpace(parts[len(parts)-1])); err == nil {
					return a.String()
				}
			}
		}
	}
	return host
}

func (s *Server) setCookie(w http.ResponseWriter, tok string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: auth.CookieName, Value: tok, Path: "/", HttpOnly: true, Secure: true,
		SameSite: http.SameSiteStrictMode, MaxAge: maxAge})
}

// ---- JSON helpers ----

func jsonOut(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func jsonErr(w http.ResponseWriter, status int, msg string) {
	jsonOut(w, status, map[string]string{"error": msg})
}

// readJSON decodes a bounded JSON body, rejecting unknown fields.
func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		jsonErr(w, http.StatusUnsupportedMediaType, "expected application/json")
		return false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		jsonErr(w, http.StatusBadRequest, "invalid request: "+cleanJSONErr(err))
		return false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		jsonErr(w, http.StatusBadRequest, "invalid request: trailing data")
		return false
	}
	return true
}

func cleanJSONErr(err error) string {
	msg := err.Error()
	if len(msg) > 120 {
		msg = msg[:120]
	}
	return msg
}

// fail maps an error to a response. Validation messages are shown; other
// errors are logged and hidden.
func (s *Server) fail(w http.ResponseWriter, err error) {
	if store.IsValidation(err) {
		jsonErr(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	if errors.Is(err, errNotFound) {
		jsonErr(w, http.StatusNotFound, "not found")
		return
	}
	s.Log.Error("request failed", "err", err)
	jsonErr(w, http.StatusInternalServerError, "operation failed; see server log")
}

var errNotFound = errors.New("not found")

// ---- session endpoints ----

func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	needsSetup := false
	s.Store.Read(func(st *store.State) { needsSetup = len(st.Users) == 0 })
	resp := map[string]any{"setup_required": needsSetup, "authenticated": false}
	if c, err := r.Cookie(auth.CookieName); err == nil {
		if sess := s.sessions.Get(c.Value); sess != nil {
			resp["authenticated"] = true
			resp["username"] = sess.Username
			resp["csrf"] = sess.CSRF
		}
	}
	jsonOut(w, http.StatusOK, resp)
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if !s.sameOrigin(r) {
		jsonErr(w, http.StatusForbidden, "cross-site request blocked")
		return
	}
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	req.Username = strings.ToLower(strings.TrimSpace(req.Username))
	if len(req.Username) > 64 || len(req.Password) > 256 {
		jsonErr(w, http.StatusBadRequest, "invalid credentials")
		return
	}
	keys := []string{"ip:" + s.clientIP(r), "user:" + req.Username}
	if ok, wait := s.limiter.Allowed(keys...); !ok {
		jsonErr(w, http.StatusTooManyRequests, "too many failed attempts; try again in "+wait.String())
		return
	}
	var user store.User
	s.Store.Read(func(st *store.State) {
		for _, u := range st.Users {
			if u.Username == req.Username {
				user = u
			}
		}
	})
	// Always run a hash so timing doesn't reveal valid usernames.
	ok := auth.VerifyPassword(user.PasswordHash, req.Password) && user.ID != ""
	if !ok {
		s.limiter.Fail(keys...)
		s.Log.Warn("login failed", "ip", s.clientIP(r))
		jsonErr(w, http.StatusUnauthorized, "invalid username or password")
		return
	}
	s.limiter.Success(keys...)
	tok, sess := s.sessions.Create(user.ID, user.Username)
	s.setCookie(w, tok, int(auth.AbsoluteTimeout.Seconds()))
	s.Log.Info("login", "user", user.Username, "ip", s.clientIP(r))
	jsonOut(w, http.StatusOK, map[string]any{"authenticated": true, "username": user.Username, "csrf": sess.CSRF})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	if c, err := r.Cookie(auth.CookieName); err == nil {
		s.sessions.Delete(c.Value)
	}
	s.setCookie(w, "", -1)
	jsonOut(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleSetup(w http.ResponseWriter, r *http.Request) {
	if !s.sameOrigin(r) {
		jsonErr(w, http.StatusForbidden, "cross-site request blocked")
		return
	}
	var req struct {
		Token    string `json:"token"`
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	keys := []string{"ip:" + s.clientIP(r)}
	if ok, wait := s.limiter.Allowed(keys...); !ok {
		jsonErr(w, http.StatusTooManyRequests, "too many attempts; try again in "+wait.String())
		return
	}
	if s.SetupToken == "" || !auth.ConstantEqual(strings.TrimSpace(req.Token), s.SetupToken) {
		s.limiter.Fail(keys...)
		jsonErr(w, http.StatusForbidden, "setup token is wrong (see the SipDeck log or setup-token file)")
		return
	}
	req.Username = strings.ToLower(strings.TrimSpace(req.Username))
	if err := auth.CheckPasswordPolicy(req.Password, req.Username); err != nil {
		jsonErr(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		s.fail(w, err)
		return
	}
	u := store.User{ID: store.NewID(), Username: req.Username, PasswordHash: hash, CreatedAt: time.Now(), PasswordAt: time.Now()}
	err = s.Store.Update(false, func(st *store.State) error {
		if len(st.Users) > 0 {
			return &store.ValidationError{Msg: "setup already completed"}
		}
		st.Users = append(st.Users, u)
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.SetupToken = ""
	tok, sess := s.sessions.Create(u.ID, u.Username)
	s.setCookie(w, tok, int(auth.AbsoluteTimeout.Seconds()))
	s.Log.Info("initial admin created", "user", u.Username)
	jsonOut(w, http.StatusOK, map[string]any{"authenticated": true, "username": u.Username, "csrf": sess.CSRF})
}

func (s *Server) handlePassword(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	var req struct {
		Current string `json:"current"`
		New     string `json:"new"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	keys := []string{"ip:" + s.clientIP(r), "user:" + sess.Username}
	if ok, wait := s.limiter.Allowed(keys...); !ok {
		jsonErr(w, http.StatusTooManyRequests, "too many attempts; try again in "+wait.String())
		return
	}
	var hash string
	s.Store.Read(func(st *store.State) {
		for _, u := range st.Users {
			if u.ID == sess.UserID {
				hash = u.PasswordHash
			}
		}
	})
	if !auth.VerifyPassword(hash, req.Current) || hash == "" {
		s.limiter.Fail(keys...)
		jsonErr(w, http.StatusForbidden, "current password is wrong")
		return
	}
	if err := auth.CheckPasswordPolicy(req.New, sess.Username); err != nil {
		jsonErr(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	nh, err := auth.HashPassword(req.New)
	if err != nil {
		s.fail(w, err)
		return
	}
	err = s.Store.Update(false, func(st *store.State) error {
		for i := range st.Users {
			if st.Users[i].ID == sess.UserID {
				st.Users[i].PasswordHash = nh
				st.Users[i].PasswordAt = time.Now()
			}
		}
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	// Revoke all sessions (including this one) and issue a fresh one.
	s.sessions.DeleteUser(sess.UserID)
	tok, ns := s.sessions.Create(sess.UserID, sess.Username)
	s.setCookie(w, tok, int(auth.AbsoluteTimeout.Seconds()))
	jsonOut(w, http.StatusOK, map[string]any{"ok": true, "csrf": ns.CSRF})
}

func withTimeout(r *http.Request, d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(r.Context(), d)
}
