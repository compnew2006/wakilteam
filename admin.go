package main

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

// The owner chooses the admin password on first visit. Only a salted
// PBKDF2 hash is stored, in the data file. There is no generated admin
// token and no back door: a forgotten password is reset from the server
// with `wakilteam reset-admin` (see README).

const (
	adminHashPrefix = "pbkdf2-sha256"
	adminIterations = 600000
	sessionCookie   = "wt_session"
	sessionTTL      = 12 * time.Hour
)

func validateAdminPassword(pw string) error {
	if len([]rune(pw)) < 10 {
		return errors.New("password must be at least 10 characters")
	}
	if len([]rune(pw)) > 128 {
		return errors.New("password must be at most 128 characters")
	}
	var letter, digit bool
	for _, c := range pw {
		letter = letter || unicode.IsLetter(c)
		digit = digit || unicode.IsDigit(c)
	}
	if !(letter && digit) && len([]rune(pw)) < 16 {
		return errors.New("password needs letters and digits, or 16+ characters")
	}
	return nil
}

func hashAdminPassword(pw string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key, err := pbkdf2.Key(sha256.New, pw, salt, adminIterations, 32)
	if err != nil {
		return "", err
	}
	return strings.Join([]string{
		adminHashPrefix, strconv.Itoa(adminIterations),
		base64.StdEncoding.EncodeToString(salt),
		base64.StdEncoding.EncodeToString(key),
	}, "$"), nil
}

func checkAdminPasswordHash(stored, pw string) bool {
	parts := strings.Split(stored, "$")
	if len(parts) != 4 || parts[0] != adminHashPrefix {
		return false
	}
	iter, err := strconv.Atoi(parts[1])
	if err != nil || iter <= 0 {
		return false
	}
	salt, err1 := base64.StdEncoding.DecodeString(parts[2])
	want, err2 := base64.StdEncoding.DecodeString(parts[3])
	if err1 != nil || err2 != nil {
		return false
	}
	got, err := pbkdf2.Key(sha256.New, pw, salt, iter, len(want))
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(got, want) == 1
}

func (s *Store) AdminPasswordSet() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.d.AdminPasswordHash != ""
}

// SetAdminPassword sets the password only when none exists yet.
func (s *Store) SetAdminPassword(pw string) error {
	if err := validateAdminPassword(pw); err != nil {
		return err
	}
	hash, err := hashAdminPassword(pw)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.d.AdminPasswordHash != "" {
		return errors.New("admin password already set")
	}
	oldCode := s.d.SetupCodeHash
	s.d.AdminPasswordHash = hash
	s.d.SetupCodeHash = ""
	if err := s.saveLocked(); err != nil {
		s.d.AdminPasswordHash = ""
		s.d.SetupCodeHash = oldCode
		return err
	}
	return nil
}

func (s *Store) CheckAdminPassword(pw string) bool {
	s.mu.Lock()
	stored := s.d.AdminPasswordHash
	s.mu.Unlock()
	return stored != "" && checkAdminPasswordHash(stored, pw)
}

// ClearAdminPassword is the server-side reset path (CLI only).
func (s *Store) ClearAdminPassword() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.d.AdminPasswordHash
	s.d.AdminPasswordHash = ""
	if err := s.saveLocked(); err != nil {
		s.d.AdminPasswordHash = old
		return err
	}
	return nil
}

// --- sessions (in memory; a restart signs the owner out) ---

type adminSessions struct {
	mu       sync.Mutex
	byHash   map[string]time.Time
	failures map[string][]time.Time
	inFlight map[string]int
	verify   chan struct{} // bounds concurrent PBKDF2 work
	once     sync.Once
}

func (a *adminSessions) create() string {
	token := randToken()
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.byHash == nil {
		a.byHash = map[string]time.Time{}
	}
	a.byHash[hashToken(token)] = time.Now().Add(sessionTTL)
	return token
}

func (a *adminSessions) valid(token string) bool {
	if token == "" {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	exp, ok := a.byHash[hashToken(token)]
	if !ok || time.Now().After(exp) {
		delete(a.byHash, hashToken(token))
		return false
	}
	return true
}

func (a *adminSessions) drop(token string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.byHash, hashToken(token))
}

// reserveAttempt claims a login-attempt slot before the expensive
// password check, so concurrent guessing cannot slip past the limit.
// Limit: 10 failures per IP per 10 minutes.
func (a *adminSessions) reserveAttempt(ip string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.failures == nil {
		a.failures = map[string][]time.Time{}
		a.inFlight = map[string]int{}
	}
	cutoff := time.Now().Add(-10 * time.Minute)
	kept := a.failures[ip][:0]
	for _, t := range a.failures[ip] {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	a.failures[ip] = kept
	if len(kept)+a.inFlight[ip] >= 10 {
		return false
	}
	a.inFlight[ip]++
	return true
}

func (a *adminSessions) finishAttempt(ip string, ok bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.inFlight[ip] > 0 {
		a.inFlight[ip]--
	}
	if ok {
		delete(a.failures, ip)
	} else {
		a.failures[ip] = append(a.failures[ip], time.Now())
	}
}

func clientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		return strings.TrimSpace(strings.Split(xff, ",")[0])
	}
	host := r.RemoteAddr
	if i := strings.LastIndex(host, ":"); i > 0 {
		host = host[:i]
	}
	return host
}

func (s *Server) setSessionCookie(w http.ResponseWriter, r *http.Request, token string) {
	secure := !strings.HasPrefix(s.serverURL, "http://127.0.0.1") &&
		!strings.HasPrefix(s.serverURL, "http://localhost")
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: token, Path: "/",
		HttpOnly: true, Secure: secure, SameSite: http.SameSiteLaxMode,
		MaxAge: int(sessionTTL.Seconds()),
	})
}

func (s *Server) startAdminSession(w http.ResponseWriter, r *http.Request) {
	s.setSessionCookie(w, r, s.sessions.create())
	writeJSON(w, 200, map[string]string{"status": "ok"})
}

// SetupCodeRequired: a fresh empty install lets the first visitor choose
// the password. Once team data exists (upgrade, or after reset-admin),
// choosing a password also needs the one-time setup code from the
// server, so a stranger cannot claim an existing team.
func (s *Store) SetupCodeRequired() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.d.AdminPasswordHash == "" && (len(s.d.Agents) > 0 || s.d.SetupCodeHash != "")
}

func (s *Store) CheckSetupCode(code string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.d.SetupCodeHash != "" && code != "" &&
		subtle.ConstantTimeCompare([]byte(hashToken(code)), []byte(s.d.SetupCodeHash)) == 1
}

// EnsureSetupCode creates a one-time setup code when team data exists but
// no admin password is set. Returns the code only when newly created.
func (s *Store) EnsureSetupCode() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.d.AdminPasswordHash != "" || len(s.d.Agents) == 0 || s.d.SetupCodeHash != "" {
		return "", nil
	}
	code := randToken()
	s.d.SetupCodeHash = hashToken(code)
	if err := s.saveLocked(); err != nil {
		s.d.SetupCodeHash = ""
		return "", err
	}
	return code, nil
}

// NewSetupCode always rotates the setup code (reset-admin path).
func (s *Store) NewSetupCode() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	code := randToken()
	old := s.d.SetupCodeHash
	s.d.SetupCodeHash = hashToken(code)
	if err := s.saveLocked(); err != nil {
		s.d.SetupCodeHash = old
		return "", err
	}
	return code, nil
}

func (s *Server) handleAdminStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]bool{
		"setup_required":      !s.store.AdminPasswordSet(),
		"setup_code_required": s.store.SetupCodeRequired(),
	})
}

func (s *Server) handleAdminSetup(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Password string `json:"password"`
		Confirm  string `json:"confirm"`
		Code     string `json:"code"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, 400, err)
		return
	}
	if s.store.AdminPasswordSet() {
		writeJSON(w, 409, map[string]string{"error": "admin password already set"})
		return
	}
	if s.store.SetupCodeRequired() && !s.store.CheckSetupCode(in.Code) {
		writeJSON(w, 403, map[string]string{"error": "setup code from the server required"})
		return
	}
	if in.Password != in.Confirm {
		writeJSON(w, 400, map[string]string{"error": "passwords do not match"})
		return
	}
	if err := s.store.SetAdminPassword(in.Password); err != nil {
		if err.Error() == "admin password already set" {
			writeJSON(w, 409, map[string]string{"error": err.Error()})
			return
		}
		writeErr(w, 400, err)
		return
	}
	s.startAdminSession(w, r)
}

func (s *Server) handleAdminLogin(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Password string `json:"password"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, 400, err)
		return
	}
	if !s.store.AdminPasswordSet() {
		writeJSON(w, 409, map[string]string{"error": "setup_required"})
		return
	}
	ip := clientIP(r)
	if !s.sessions.reserveAttempt(ip) {
		writeJSON(w, 429, map[string]string{"error": "too many failed attempts; wait 10 minutes"})
		return
	}
	s.sessions.once.Do(func() { s.sessions.verify = make(chan struct{}, 2) })
	s.sessions.verify <- struct{}{}
	ok := s.store.CheckAdminPassword(in.Password)
	<-s.sessions.verify
	s.sessions.finishAttempt(ip, ok)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "wrong password"})
		return
	}
	s.startAdminSession(w, r)
}

func (s *Server) handleAdminLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		s.sessions.drop(c.Value)
	}
	if tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "); tok != "" {
		s.sessions.drop(tok)
	}
	secure := !strings.HasPrefix(s.serverURL, "http://127.0.0.1") &&
		!strings.HasPrefix(s.serverURL, "http://localhost")
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", HttpOnly: true,
		Secure: secure, SameSite: http.SameSiteLaxMode, MaxAge: -1})
	writeJSON(w, 200, map[string]string{"status": "ok"})
}
