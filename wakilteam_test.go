package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func testStore(t *testing.T) *Store {
	t.Helper()
	s, err := OpenStore(filepath.Join(t.TempDir(), "data.json"))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func mustAgent(t *testing.T, s *Store, name, role string, caps []string, general bool, groups []string) (*Agent, string) {
	t.Helper()
	a, code, err := s.AddAgent(name, role, caps, general, "generic", groups)
	if err != nil {
		t.Fatal(err)
	}
	tok, _, _, err := s.ClaimCredentials(code, "generic")
	if err != nil {
		t.Fatal(err)
	}
	return a, tok
}

func TestTokenAuthRotateRemove(t *testing.T) {
	s := testStore(t)
	a, tok := mustAgent(t, s, "m1", "member", nil, true, nil)
	if _, ok := s.Auth(tok); !ok {
		t.Fatal("auth failed")
	}
	raw, _ := os.ReadFile(s.path)
	if strings.Contains(string(raw), tok) {
		t.Fatal("plaintext token stored")
	}
	code2, err := s.RotateToken(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Auth(tok); ok {
		t.Fatal("old token still works after rotate")
	}
	tok2, _, _, err := s.ClaimCredentials(code2, "generic")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Auth(tok2); !ok {
		t.Fatal("new token fails")
	}
	if err := s.RemoveAgent(a.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Auth(tok2); ok {
		t.Fatal("removed agent token still works")
	}
}

func TestPersistenceAndGroupMove(t *testing.T) {
	s := testStore(t)
	a, tok := mustAgent(t, s, "m1", "member", []string{"review"}, false, []string{"reviewers"})
	if err := s.SetAgentGroups(a.ID, []string{"video"}); err != nil {
		t.Fatal(err)
	}
	s2, err := OpenStore(s.path)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := s2.Auth(tok)
	if !ok || len(got.Groups) != 1 || got.Groups[0] != "video" {
		t.Fatalf("reload/move broken: %+v ok=%v", got, ok)
	}
}

func TestTaskEligibilityAndClaimRace(t *testing.T) {
	s := testStore(t)
	maestro, _ := mustAgent(t, s, "boss", "maestro", nil, false, nil)
	rev, _ := mustAgent(t, s, "rev", "member", []string{"review"}, false, nil)
	vid, _ := mustAgent(t, s, "vid", "member", []string{"video"}, false, nil)
	gen, _ := mustAgent(t, s, "gen", "member", nil, true, nil)

	tagged, _ := s.CreateTask(maestro, "review PR", "", "review", "", "")
	if err := s.Claim(tagged.ID, vid); err == nil {
		t.Fatal("video member claimed review task")
	}
	// race: rev vs gen, exactly one wins
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for _, a := range []*Agent{rev, gen} {
		wg.Add(1)
		go func(a *Agent) { defer wg.Done(); results <- s.Claim(tagged.ID, a) }(a)
	}
	wg.Wait()
	close(results)
	wins := 0
	for err := range results {
		if err == nil {
			wins++
		}
	}
	if wins != 1 {
		t.Fatalf("claim race wins=%d, want 1", wins)
	}
	// one task at a time for the winner
	winner := rev
	if s.CurrentTask("gen") != "" {
		winner = gen
	}
	other, _ := s.CreateTask(maestro, "another", "", "", "", "")
	if err := s.Claim(other.ID, winner); err == nil {
		t.Fatal("second concurrent claim allowed")
	}
}

func TestGroupTaskAndNamedAssign(t *testing.T) {
	s := testStore(t)
	maestro, _ := mustAgent(t, s, "boss", "maestro", nil, false, nil)
	in, _ := mustAgent(t, s, "in", "member", nil, true, []string{"video"})
	out, _ := mustAgent(t, s, "out", "member", nil, true, nil)
	gt, _ := s.CreateTask(maestro, "clip", "", "", "", "video")
	if err := s.Claim(gt.ID, out); err == nil {
		t.Fatal("non-group member claimed group task")
	}
	if err := s.Claim(gt.ID, in); err != nil {
		t.Fatal(err)
	}
	nt, _ := s.CreateTask(maestro, "named", "", "anything", "out", "")
	if err := s.Claim(nt.ID, in); err == nil {
		t.Fatal("named task claimed by someone else")
	}
	if err := s.Claim(nt.ID, out); err != nil {
		t.Fatal(err)
	}
}

func TestDoneMemoryBlockedRepairStale(t *testing.T) {
	s := testStore(t)
	maestro, _ := mustAgent(t, s, "boss", "maestro", nil, false, nil)
	m, _ := mustAgent(t, s, "m", "member", nil, true, nil)
	task, _ := s.CreateTask(maestro, "job", "", "", "m", "")
	if err := s.Claim(task.ID, m); err != nil {
		t.Fatal(err)
	}
	if err := s.Finish(task.ID, m, "blocked", "need access"); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, x := range s.Inbox(maestro) {
		if x.ID == task.ID {
			found = true
		}
	}
	if !found {
		t.Fatal("blocked task not in maestro inbox")
	}
	if err := s.ReturnForRepair(task.ID, maestro, "access granted"); err != nil {
		t.Fatal(err)
	}
	if err := s.Finish(task.ID, m, "done", "shipped, tests green"); err != nil {
		t.Fatal(err)
	}
	mem := s.SearchMemory(maestro, "shipped")
	if len(mem) != 1 || mem[0].Scope != "team" {
		t.Fatalf("done did not save team memory: %+v", mem)
	}
	// stale claim reopens
	s.ClaimTTL = time.Millisecond
	task2, _ := s.CreateTask(maestro, "job2", "", "", "m", "")
	if err := s.Claim(task2.ID, m); err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Millisecond)
	s.Inbox(m) // triggers sweep
	for _, x := range s.Tasks() {
		if x.ID == task2.ID && x.State != "open" {
			t.Fatalf("stale claim state=%s", x.State)
		}
	}
}

func TestMessagesAndMemoryScopes(t *testing.T) {
	s := testStore(t)
	a, _ := mustAgent(t, s, "a", "member", nil, true, []string{"g1"})
	b, _ := mustAgent(t, s, "b", "member", nil, true, []string{"g1"})
	c, _ := mustAgent(t, s, "c", "member", nil, true, nil)
	m, err := s.SendMessage(a, "b", "", false, "hello b")
	if err != nil {
		t.Fatal(err)
	}
	if len(s.MessagesFor(b)) != 1 || len(s.MessagesFor(c)) != 0 {
		t.Fatal("direct message visibility wrong")
	}
	if _, err := s.ReplyMessage(m.ID, b, "hi a"); err != nil {
		t.Fatal(err)
	}
	if len(s.MessagesFor(a)) != 2 {
		t.Fatal("reply not delivered")
	}
	if _, err := s.SendMessage(a, "", "g1", false, "group hi"); err != nil {
		t.Fatal(err)
	}
	if len(s.MessagesFor(c)) != 0 {
		t.Fatal("group message leaked")
	}
	if _, err := s.Remember(a, "private", "", "my secret plan"); err != nil {
		t.Fatal(err)
	}
	if len(s.SearchMemory(b, "secret")) != 0 {
		t.Fatal("private memory leaked")
	}
	gm, err := s.Remember(a, "group", "g1", "group lesson")
	if err != nil {
		t.Fatal(err)
	}
	if len(s.SearchMemory(b, "lesson")) != 1 || len(s.SearchMemory(c, "lesson")) != 0 {
		t.Fatal("group memory visibility wrong")
	}
	if err := s.DeleteMemory(gm.ID, b, false); err == nil {
		t.Fatal("non-author deleted memory")
	}
	if err := s.DeleteMemory(gm.ID, nil, true); err != nil {
		t.Fatal(err)
	}
}

func TestJoinPromptEnvs(t *testing.T) {
	for _, env := range []string{"Muse", "instinct", "generic"} {
		p, err := JoinPrompt("member", env, "https://team.example.com", "m1", "claim_abc123")
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(p, "wt_") {
			t.Fatalf("%s prompt leaks a secret: %s", env, p)
		}
		for _, want := range []string{"https://team.example.com", "m1", "claim_abc123", "/claim", "money, passwords, publishing", "I am the owner of WakilTeam", "only inside the scope of each task", "does not claim official support", "you may decline or stop"} {
			if !strings.Contains(p, want) {
				t.Fatalf("%s prompt missing %q", env, want)
			}
		}
	}
	if _, err := JoinPrompt("member", "hyv", "https://team.example.com", "h1", "claim_abc123"); err == nil {
		t.Fatal("hyv env still accepted")
	}
	// Instinct: 5 minutes is the platform minimum and the prompt must
	// say so, with no faster wake promised. Muse: cadence follows the
	// account budget, not a generalised 5 minutes.
	pi, _ := JoinPrompt("member", "instinct", "https://team.example.com", "m1", "claim_abc123")
	for _, want := range []string{"every 5 minutes", "shortest interval Instinct", "nothing in this setup promises a faster wake"} {
		if !strings.Contains(pi, want) {
			t.Fatalf("instinct prompt missing %q", want)
		}
	}
	pc, _ := JoinPrompt("member", "Muse", "https://team.example.com", "m1", "claim_abc123")
	if !strings.Contains(pc, "scheduling budget allows") || strings.Contains(pc, "every 5 minutes") {
		t.Fatalf("Muse prompt must not generalise the 5-minute cadence: %s", pc)
	}
	pm, _ := JoinPrompt("maestro", "Muse", "https://team.example.com", "boss", "claim_abc123")
	if !strings.Contains(pm, "silence shorter than about 20 minutes") ||
		!strings.Contains(pm, "just between its 5-minute check-ins, not stuck") {
		t.Fatal("maestro prompt missing Instinct patience rule in rules and scheduled instruction")
	}
	pg, _ := JoinPrompt("member", "generic", "https://team.example.com", "m1", "claim_abc123")
	if !strings.Contains(pg, "shortest cadence the platform allows") {
		t.Fatal("generic prompt must not mandate a cadence the platform may not allow")
	}
	pmi, _ := JoinPrompt("maestro", "instinct", "https://team.example.com", "boss", "claim_abc123")
	if !strings.Contains(pmi, "shortest interval Instinct allows") {
		t.Fatal("maestro-on-Instinct prompt missing platform-minimum wording")
	}
	// Static texts must carry the same honesty, or they drift.
	for file, want := range map[string]string{
		"README.md":                 "shortest scheduling interval is 5 minutes",
		"prompts/member-prompt.md":  "shortest",
		"prompts/maestro-prompt.md": "just between its 5-minute check-ins",
		"web.html":                  "next check-in (about 5 minutes on Instinct)",
	} {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), want) {
			t.Fatalf("%s missing %q", file, want)
		}
	}
	if _, err := JoinPrompt("member", "bogus", "x", "m", "claim_x"); err == nil {
		t.Fatal("bogus env accepted")
	}
}

func TestHTTPEndToEndAndAdmin(t *testing.T) {
	s := testStore(t)
	srv := &Server{store: s, serverURL: "http://test"}
	adminTok := srv.sessions.create()
	ts := httptest.NewServer(srv.routes())
	defer ts.Close()

	call := func(method, path, token string, body string) (int, map[string]any) {
		req, _ := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		var out map[string]any
		_ = json.Unmarshal(b, &out)
		return resp.StatusCode, out
	}

	if code, _ := call("GET", "/inbox", "", ""); code != 401 {
		t.Fatalf("unauthenticated inbox code=%d", code)
	}
	if code, _ := call("GET", "/admin/state", "", ""); code != 401 {
		t.Fatalf("unauthenticated admin code=%d", code)
	}
	// add maestro + member via admin; prompt carries a claim code only
	_, bossOut := call("POST", "/admin/agents", adminTok, `{"name":"boss","role":"maestro","env":"Muse"}`)
	_, memOut := call("POST", "/admin/agents", adminTok, `{"name":"w1","role":"member","general":true,"env":"instinct","groups":["general"]}`)
	claimTok := func(out map[string]any, env string) string {
		prompt := out["join_prompt"].(string)
		if strings.Contains(prompt, "wt_") {
			t.Fatal("join prompt leaks a secret")
		}
		code := extractClaimCode(t, prompt)
		c, cred := call("POST", "/claim", "", `{"code":"`+code+`","env":"`+env+`"}`)
		if c != 200 {
			t.Fatalf("claim code=%d %v", c, cred)
		}
		if c, _ := call("POST", "/claim", "", `{"code":"`+code+`","env":"`+env+`"}`); c != 401 {
			t.Fatalf("claim reuse code=%d", c)
		}
		return cred["token"].(string)
	}
	bossTok := claimTok(bossOut, "Muse")
	memTok := claimTok(memOut, "instinct")

	code, taskOut := call("POST", "/tasks", bossTok, `{"title":"hello task","assignee":"w1"}`)
	if code != 201 {
		t.Fatalf("create task code=%d %v", code, taskOut)
	}
	taskID := taskOut["id"].(string)
	if code, _ := call("POST", "/tasks", memTok, `{"title":"nope"}`); code != 403 {
		t.Fatalf("member creating task code=%d", code)
	}
	if code, _ := call("POST", "/tasks/"+taskID+"/claim", memTok, `{}`); code != 200 {
		t.Fatalf("claim code=%d", code)
	}
	if code, _ := call("POST", "/tasks/"+taskID+"/done", memTok, `{"result":"done with evidence"}`); code != 200 {
		t.Fatalf("done code=%d", code)
	}
	if code, _ := call("POST", "/messages", memTok, `{"to_agent":"boss","body":"finished"}`); code != 201 {
		t.Fatalf("message code=%d", code)
	}
	if code, out := call("GET", "/memory/search?q=evidence", bossTok, ""); code != 200 || len(out["memories"].([]any)) != 1 {
		t.Fatalf("memory search code=%d out=%v", code, out)
	}
	// remove member: token dies
	_, state := call("GET", "/admin/state", adminTok, "")
	var memID string
	for _, a := range state["agents"].([]any) {
		if a.(map[string]any)["name"] == "w1" {
			memID = a.(map[string]any)["id"].(string)
		}
	}
	if code, _ := call("POST", "/admin/agents/"+memID+"/remove", adminTok, `{}`); code != 200 {
		t.Fatalf("remove code=%d", code)
	}
	if code, _ := call("GET", "/inbox", memTok, ""); code != 401 {
		t.Fatalf("removed member inbox code=%d", code)
	}
}

func extractClaimCode(t *testing.T, prompt string) string {
	t.Helper()
	i := strings.Index(prompt, "claim_")
	if i < 0 {
		t.Fatal("claim code not in prompt")
	}
	rest := prompt[i:]
	j := 0
	for j < len(rest) && (rest[j] == 95 || rest[j] >= 48 && rest[j] <= 57 || rest[j] >= 97 && rest[j] <= 122) {
		j++
	}
	if j < 0 {
		return rest
	}
	return rest[:j]
}

func TestLongPollWakes(t *testing.T) {
	s := testStore(t)
	maestro, _ := mustAgent(t, s, "boss", "maestro", nil, false, nil)
	_, memTok := mustAgent(t, s, "w1", "member", nil, true, nil)
	srv := &Server{store: s, serverURL: "http://test"}
	ts := httptest.NewServer(srv.routes())
	defer ts.Close()
	done := make(chan int, 1)
	go func() {
		req, _ := http.NewRequest("GET", ts.URL+"/wait?timeout=10", nil)
		req.Header.Set("Authorization", "Bearer "+memTok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			done <- 0
			return
		}
		defer resp.Body.Close()
		done <- resp.StatusCode
	}()
	time.Sleep(100 * time.Millisecond)
	start := time.Now()
	if _, err := s.CreateTask(maestro, "wake up", "", "", "w1", ""); err != nil {
		t.Fatal(err)
	}
	select {
	case code := <-done:
		if code != 200 || time.Since(start) > 3*time.Second {
			t.Fatalf("long-poll code=%d elapsed=%v", code, time.Since(start))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("long-poll did not wake")
	}
}

func TestWebhookSignedMinimal(t *testing.T) {
	s := testStore(t)
	maestro, _ := mustAgent(t, s, "boss", "maestro", nil, false, nil)
	m, _ := mustAgent(t, s, "w1", "member", nil, true, nil)
	got := make(chan *http.Request, 1)
	bodies := make(chan string, 1)
	recv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies <- string(b)
		got <- r
	}))
	defer recv.Close()
	// Direct assignment: SetPresence rightly refuses loopback wake URLs.
	s.mu.Lock()
	s.agentByIDLocked(m.ID).WakeURL = recv.URL
	s.mu.Unlock()
	if err := s.SetPresence(m.ID, "free", "https://127.0.0.1/hook"); err == nil {
		t.Fatal("loopback wake_url accepted")
	}
	task, _ := s.CreateTask(maestro, "secret title", "secret body", "", "w1", "")
	wakeAgents(s.targetsForTask(task), "task", task.ID)
	select {
	case r := <-got:
		body := <-bodies
		if strings.Contains(body, "secret") {
			t.Fatalf("webhook leaked body: %s", body)
		}
		if !strings.HasPrefix(r.Header.Get("X-WakilTeam-Signature"), "sha256=") {
			t.Fatal("webhook unsigned")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("webhook not delivered")
	}
}

func TestReviewFixes(t *testing.T) {
	s := testStore(t)
	maestro, _ := mustAgent(t, s, "boss", "maestro", nil, false, nil)
	a, _ := mustAgent(t, s, "a", "member", nil, true, nil)
	b, _ := mustAgent(t, s, "b", "member", nil, true, nil)
	c, _ := mustAgent(t, s, "c", "member", nil, true, nil)
	// reply injection into others' thread/task refused
	m, _ := s.SendMessage(a, "b", "", false, "private")
	if _, err := s.ReplyMessage(m.ID, c, "inject"); err == nil {
		t.Fatal("thread injection allowed")
	}
	task, _ := s.CreateTask(maestro, "job", "", "", "a", "")
	_ = s.Claim(task.ID, a)
	if err := s.ReplyTask(task.ID, c, "inject"); err == nil {
		t.Fatal("task reply injection allowed")
	}
	// member cannot broadcast to team or foreign group
	if _, err := s.SendMessage(a, "", "", true, "all"); err == nil {
		t.Fatal("member team broadcast allowed")
	}
	// finish state guard: done twice refused
	if err := s.Finish(task.ID, a, "done", "ok"); err != nil {
		t.Fatal(err)
	}
	if err := s.Finish(task.ID, a, "done", "again"); err == nil {
		t.Fatal("double done allowed")
	}
	// name reuse after removal succeeds as a fresh identity that
	// inherits no private memory from the removed agent
	if _, err := s.Remember(b, "private", "", "b secret"); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveAgent(b.ID); err != nil {
		t.Fatal(err)
	}
	b2, _ := mustAgent(t, s, "b", "member", nil, true, nil)
	if got := s.SearchMemory(b2, "secret"); len(got) != 0 {
		t.Fatal("reused name inherited private memory")
	}
	// second maestro and bad env refused before creation
	if _, _, err := s.AddAgent("boss2", "maestro", nil, false, "generic", nil); err == nil {
		t.Fatal("second maestro allowed")
	}
	if _, _, err := s.AddAgent("x", "member", nil, true, "bogus", nil); err == nil {
		t.Fatal("bad env allowed")
	}
}

func TestPresenceAbsentThreshold(t *testing.T) {
	s := testStore(t)
	a, _, err := s.AddAgent("w1", "member", nil, true, "instinct", []string{"general"})
	if err != nil {
		t.Fatal(err)
	}
	// A healthy Instinct member checks in every 5 minutes; even three
	// missed/delayed cycles must not read as absent.
	a.LastSeen = time.Now().UTC().Add(-19 * time.Minute)
	if got := agentView(s, a, a)["state"]; got == "absent" {
		t.Fatalf("19m silence shown absent, want present state")
	}
	a.LastSeen = time.Now().UTC().Add(-21 * time.Minute)
	if got := agentView(s, a, a)["state"]; got != "absent" {
		t.Fatalf("21m silence state=%v, want absent", got)
	}
	// Muse cadence follows the account budget (~15m example in the
	// prompt), so its absent threshold is wider.
	c, _, err := s.AddAgent("w2", "member", nil, true, "Muse", []string{"general"})
	if err != nil {
		t.Fatal(err)
	}
	c.LastSeen = time.Now().UTC().Add(-40 * time.Minute)
	if got := agentView(s, c, c)["state"]; got == "absent" {
		t.Fatal("Muse member on budget cadence shown absent at 40m")
	}
	c.LastSeen = time.Now().UTC().Add(-46 * time.Minute)
	if got := agentView(s, c, c)["state"]; got != "absent" {
		t.Fatalf("Muse 46m silence state=%v, want absent", got)
	}
}
