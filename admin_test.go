package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func adminCall(t *testing.T, ts *httptest.Server, method, path, body string, cookies []*http.Cookie) (int, map[string]any, []*http.Cookie) {
	t.Helper()
	req, _ := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for _, c := range cookies {
		req.AddCookie(c)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return resp.StatusCode, out, resp.Cookies()
}

func TestFirstVisitSetupAndLogin(t *testing.T) {
	s := testStore(t)
	srv := &Server{store: s, serverURL: "http://test"}
	ts := httptest.NewServer(srv.routes())
	defer ts.Close()

	// Fresh install: setup required, login refused, admin state locked.
	if code, out, _ := adminCall(t, ts, "GET", "/admin/status", "", nil); code != 200 || out["setup_required"] != true {
		t.Fatalf("status code=%d out=%v", code, out)
	}
	if code, _, _ := adminCall(t, ts, "POST", "/admin/login", `{"password":"whatever123"}`, nil); code != 409 {
		t.Fatalf("login before setup code=%d", code)
	}
	if code, _, _ := adminCall(t, ts, "GET", "/admin/state", "", nil); code != 401 {
		t.Fatalf("state before setup code=%d", code)
	}
	// Weak and mismatched passwords refused.
	if code, _, _ := adminCall(t, ts, "POST", "/admin/setup", `{"password":"short1","confirm":"short1"}`, nil); code != 400 {
		t.Fatalf("weak password code=%d", code)
	}
	if code, _, _ := adminCall(t, ts, "POST", "/admin/setup", `{"password":"correct horse 9","confirm":"different 9"}`, nil); code != 400 {
		t.Fatalf("mismatch code=%d", code)
	}
	// Owner chooses the password; session cookie opens the control page API.
	code, _, cookies := adminCall(t, ts, "POST", "/admin/setup", `{"password":"correct horse 9","confirm":"correct horse 9"}`, nil)
	if code != 200 || len(cookies) == 0 {
		t.Fatalf("setup code=%d cookies=%v", code, cookies)
	}
	if code, _, _ := adminCall(t, ts, "GET", "/admin/state", "", cookies); code != 200 {
		t.Fatalf("state with session code=%d", code)
	}
	// Setup is one-time only.
	if code, _, _ := adminCall(t, ts, "POST", "/admin/setup", `{"password":"another pass 1","confirm":"another pass 1"}`, nil); code != 409 {
		t.Fatalf("second setup code=%d", code)
	}
	if code, out, _ := adminCall(t, ts, "GET", "/admin/status", "", nil); code != 200 || out["setup_required"] != false {
		t.Fatalf("status after setup code=%d out=%v", code, out)
	}
	// Wrong password refused, right password in.
	if code, _, _ := adminCall(t, ts, "POST", "/admin/login", `{"password":"wrong horse 9"}`, nil); code != 401 {
		t.Fatalf("wrong login code=%d", code)
	}
	code, _, cookies = adminCall(t, ts, "POST", "/admin/login", `{"password":"correct horse 9"}`, nil)
	if code != 200 || len(cookies) == 0 {
		t.Fatalf("login code=%d", code)
	}
	// Logout kills the session.
	if code, _, _ := adminCall(t, ts, "POST", "/admin/logout", `{}`, cookies); code != 200 {
		t.Fatalf("logout code=%d", code)
	}
	if code, _, _ := adminCall(t, ts, "GET", "/admin/state", "", cookies); code != 401 {
		t.Fatalf("state after logout code=%d", code)
	}
	// Only a hash is stored, never the password.
	b, err := os.ReadFile(s.path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "correct horse") || !strings.Contains(string(b), "pbkdf2-sha256$") {
		t.Fatal("password not stored as salted hash only")
	}
}

func TestAdminResetFromServer(t *testing.T) {
	s := testStore(t)
	if err := s.SetAdminPassword("correct horse 9"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetAdminPassword("another pass 1"); err == nil {
		t.Fatal("second SetAdminPassword accepted")
	}
	if !s.CheckAdminPassword("correct horse 9") || s.CheckAdminPassword("nope nope 1") {
		t.Fatal("password check wrong")
	}
	// Server-side reset: next visit chooses a new password.
	if err := s.ClearAdminPassword(); err != nil {
		t.Fatal(err)
	}
	if s.AdminPasswordSet() {
		t.Fatal("password still set after reset")
	}
	if err := s.SetAdminPassword("brand new pass 2"); err != nil {
		t.Fatal(err)
	}
	if !s.CheckAdminPassword("brand new pass 2") {
		t.Fatal("new password after reset does not work")
	}
}

func TestSetupCodeRequiredForExistingTeam(t *testing.T) {
	s := testStore(t)
	if _, _, err := s.AddAgent("boss", "maestro", nil, true, "Muse", nil); err != nil {
		t.Fatal(err)
	}
	srv := &Server{store: s, serverURL: "http://test"}
	ts := httptest.NewServer(srv.routes())
	defer ts.Close()
	// Existing team, no password: a stranger cannot claim it.
	if code, out, _ := adminCall(t, ts, "GET", "/admin/status", "", nil); code != 200 || out["setup_code_required"] != true {
		t.Fatalf("status code=%d out=%v", code, out)
	}
	if code, _, _ := adminCall(t, ts, "POST", "/admin/setup", `{"password":"attacker pass 1","confirm":"attacker pass 1"}`, nil); code != 403 {
		t.Fatalf("setup without code code=%d", code)
	}
	code, err := s.EnsureSetupCode()
	if err != nil || code == "" {
		t.Fatalf("EnsureSetupCode code=%q err=%v", code, err)
	}
	if again, _ := s.EnsureSetupCode(); again != "" {
		t.Fatal("setup code regenerated while one is pending")
	}
	body := `{"password":"owner pass 123","confirm":"owner pass 123","code":"` + code + `"}`
	if c, _, cookies := adminCall(t, ts, "POST", "/admin/setup", body, nil); c != 200 || len(cookies) == 0 {
		t.Fatalf("setup with code code=%d", c)
	}
	if s.SetupCodeRequired() {
		t.Fatal("setup code still required after password set")
	}
}

func TestLoginRateLimitConcurrent(t *testing.T) {
	s := testStore(t)
	if err := s.SetAdminPassword("correct horse 9"); err != nil {
		t.Fatal(err)
	}
	srv := &Server{store: s, serverURL: "http://test"}
	ts := httptest.NewServer(srv.routes())
	defer ts.Close()
	codes := make(chan int, 30)
	for i := 0; i < 30; i++ {
		go func() {
			code, _, _ := adminCall(t, ts, "POST", "/admin/login", `{"password":"wrong horse 9"}`, nil)
			codes <- code
		}()
	}
	unauthorized, limited := 0, 0
	for i := 0; i < 30; i++ {
		switch <-codes {
		case 401:
			unauthorized++
		case 429:
			limited++
		}
	}
	if unauthorized > 10 || limited == 0 {
		t.Fatalf("concurrent guessing not bounded: 401=%d 429=%d", unauthorized, limited)
	}
}
