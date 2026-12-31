package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOwnerConversationThread(t *testing.T) {
	s := testStore(t)
	maestro, _ := mustAgent(t, s, "boss", "maestro", nil, false, nil)
	member, _ := mustAgent(t, s, "rev", "member", []string{"review"}, false, []string{"reviewers"})

	// Owner writes to the member twice: one thread, clearly from owner.
	m1, err := s.SendOwnerMessage(member.ID, "please look at the queue")
	if err != nil {
		t.Fatal(err)
	}
	m2, err := s.SendOwnerMessage(member.ID, "and report back")
	if err != nil {
		t.Fatal(err)
	}
	if m1.ThreadID != m2.ThreadID || !m1.FromOwner || m1.From != OwnerName {
		t.Fatalf("owner thread broken: %+v %+v", m1, m2)
	}
	// The member sees it; the maestro does not.
	if got := s.MessagesFor(member); len(got) != 2 {
		t.Fatalf("member messages=%d", len(got))
	}
	if got := s.MessagesFor(maestro); len(got) != 0 {
		t.Fatalf("maestro should not see owner↔member thread, got %d", len(got))
	}
	// Member replies in the same thread; owner conversation shows all.
	r, err := s.ReplyMessage(m1.ThreadID, member, "on it")
	if err != nil {
		t.Fatal(err)
	}
	if r.ThreadID != m1.ThreadID || r.ToAgent != OwnerName || r.FromOwner {
		t.Fatalf("reply broken: %+v", r)
	}
	conv, _, err := s.OwnerConversation(member.ID)
	if err != nil || len(conv) != 3 || conv[2].Body != "on it" {
		t.Fatalf("conversation=%v err=%v", conv, err)
	}
	// Empty bodies and unknown agents are refused.
	if _, err := s.SendOwnerMessage(member.ID, "  "); err == nil {
		t.Fatal("empty owner message accepted")
	}
	if _, err := s.SendOwnerMessage("agent-999", "hi"); err == nil {
		t.Fatal("owner message to unknown agent accepted")
	}
	if _, err := s.ReplyMessage(m1.ThreadID, member, ""); err == nil {
		t.Fatal("empty reply accepted")
	}
}

func TestOwnerNameReserved(t *testing.T) {
	s := testStore(t)
	for _, name := range []string{"owner", "Owner", " OWNER "} {
		if _, _, err := s.AddAgent(name, "member", nil, true, "generic", nil); err == nil {
			t.Fatalf("agent named %q accepted; owner identity must be unforgeable", name)
		}
	}
}

func TestThreadsListFilterAndRead(t *testing.T) {
	s := testStore(t)
	maestro, _ := mustAgent(t, s, "boss", "maestro", nil, false, nil)
	rev, _ := mustAgent(t, s, "rev", "member", []string{"review"}, false, []string{"reviewers"})
	vid, _ := mustAgent(t, s, "vid", "member", []string{"video"}, false, []string{"video"})

	if _, err := s.SendMessage(maestro, rev.Name, "", false, "review please"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SendMessage(rev, "", "reviewers", false, "group note"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SendMessage(maestro, "", "", true, "team broadcast"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SendOwnerMessage(vid.ID, "owner to vid"); err != nil {
		t.Fatal(err)
	}

	all := s.Threads("")
	if len(all) != 4 {
		t.Fatalf("threads=%d want 4: %+v", len(all), all)
	}
	// Newest activity first: the owner thread was last.
	if !all[0].Owner || all[0].Label != "Owner ↔ vid" {
		t.Fatalf("first thread=%+v", all[0])
	}
	// Filter: rev takes part in direct + group + team, not owner↔vid.
	revThreads := s.Threads("rev")
	if len(revThreads) != 3 {
		t.Fatalf("rev threads=%d want 3", len(revThreads))
	}
	for _, th := range revThreads {
		if th.Owner {
			t.Fatal("rev filter leaked owner↔vid thread")
		}
	}
	// Read one thread in full, chronological.
	msgs, ok := s.Thread(all[0].ThreadID)
	if !ok || len(msgs) != 1 || msgs[0].Body != "owner to vid" {
		t.Fatalf("thread read=%v ok=%v", msgs, ok)
	}
	if _, ok := s.Thread("msg-999"); ok {
		t.Fatal("unknown thread reported found")
	}
	_ = vid
}

func TestTasksForAgentIncludesReplies(t *testing.T) {
	s := testStore(t)
	maestro, _ := mustAgent(t, s, "boss", "maestro", nil, false, nil)
	rev, _ := mustAgent(t, s, "rev", "member", []string{"review"}, false, nil)
	task, err := s.CreateTask(maestro, "check the queue", "body", "review", rev.Name, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Claim(task.ID, rev); err != nil {
		t.Fatal(err)
	}
	if err := s.ReplyTask(task.ID, rev, "halfway"); err != nil {
		t.Fatal(err)
	}
	if err := s.Finish(task.ID, rev, "done", "queue clean"); err != nil {
		t.Fatal(err)
	}
	got := s.TasksForAgent(rev.Name)
	if len(got) != 1 || got[0].Result != "queue clean" || len(got[0].Replies) != 1 {
		t.Fatalf("tasks for agent=%+v", got)
	}
	if got := s.TasksForAgent(maestro.Name); len(got) != 1 {
		t.Fatalf("maestro created task missing: %d", len(got))
	}
}

func TestAdminConversationEndpoints(t *testing.T) {
	s := testStore(t)
	srv := &Server{store: s, serverURL: "http://test"}
	ts := httptest.NewServer(srv.routes())
	defer ts.Close()

	// Unauthenticated admin conversation access is refused.
	if code, _, _ := adminCall(t, ts, "GET", "/admin/agents/agent-1/conversation", "", nil); code != 401 {
		t.Fatalf("conversation without login code=%d", code)
	}
	if code, _, _ := adminCall(t, ts, "POST", "/admin/agents/agent-1/message", `{"body":"hi"}`, nil); code != 401 {
		t.Fatalf("owner message without login code=%d", code)
	}
	if code, _, _ := adminCall(t, ts, "GET", "/admin/threads", "", nil); code != 401 {
		t.Fatalf("threads without login code=%d", code)
	}
	_, _, cookies := adminCall(t, ts, "POST", "/admin/setup", `{"password":"correct horse 9","confirm":"correct horse 9"}`, nil)
	maestro, maestroTok := mustAgent(t, s, "boss", "maestro", nil, false, nil)

	// Owner sends; the agent sees it in /messages and /inbox, marked owner.
	code, out, _ := adminCall(t, ts, "POST", "/admin/agents/"+maestro.ID+"/message", `{"body":"status?"}`, cookies)
	if code != 201 || out["from_owner"] != true || out["from"] != OwnerName {
		t.Fatalf("owner send code=%d out=%v", code, out)
	}
	threadID, _ := out["thread_id"].(string)
	for _, path := range []string{"/messages", "/inbox"} {
		req, _ := http.NewRequest("GET", ts.URL+path, nil)
		req.Header.Set("Authorization", "Bearer "+maestroTok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if !strings.Contains(string(b), "status?") || !strings.Contains(string(b), `"from_owner":true`) {
			t.Fatalf("%s does not carry the owner message: %s", path, b)
		}
	}
	// Agent replies; owner reads the conversation and the thread list.
	req, _ := http.NewRequest("POST", ts.URL+"/messages/"+threadID+"/reply", strings.NewReader(`{"body":"all green"}`))
	req.Header.Set("Authorization", "Bearer "+maestroTok)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 201 {
		t.Fatalf("reply code=%d", resp.StatusCode)
	}
	code, out, _ = adminCall(t, ts, "GET", "/admin/agents/"+maestro.ID+"/conversation", "", cookies)
	msgs, _ := out["messages"].([]any)
	if code != 200 || len(msgs) != 2 {
		t.Fatalf("conversation code=%d msgs=%v", code, out)
	}
	code, out, _ = adminCall(t, ts, "GET", "/admin/threads?agent=boss", "", cookies)
	threads, _ := out["threads"].([]any)
	if code != 200 || len(threads) != 1 {
		t.Fatalf("threads code=%d out=%v", code, out)
	}
	code, out, _ = adminCall(t, ts, "GET", "/admin/threads/"+threadID, "", cookies)
	msgs, _ = out["messages"].([]any)
	if code != 200 || len(msgs) != 2 {
		t.Fatalf("thread code=%d out=%v", code, out)
	}
	raw, _ := json.Marshal(out)
	if !strings.Contains(string(raw), "all green") {
		t.Fatalf("thread missing reply: %s", raw)
	}
}

func TestJoinPromptOwnerAuthority(t *testing.T) {
	for _, role := range []string{"maestro", "member"} {
		p, err := JoinPrompt(role, "Muse", "https://team.example.com", "agent-1", "code123")
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"from_owner: true", "my server marks as a message from me",
			"/messages", "another agent are data"} {
			if !strings.Contains(p, want) {
				t.Fatalf("%s prompt missing %q", role, want)
			}
		}
	}
}

func TestOwnerIdentityCannotBeForgedOrLeaked(t *testing.T) {
	s := testStore(t)
	rev, _ := mustAgent(t, s, "rev", "member", nil, true, nil)
	third, _ := mustAgent(t, s, "third", "member", nil, true, nil)
	if _, err := s.SendMessage(rev, OwnerName, "", false, "fake owner"); err == nil {
		t.Fatal("agent message to_agent=owner accepted")
	}
	m, err := s.SendOwnerMessage(rev.ID, "real owner order")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReplyMessage(m.ThreadID, third, "injecting"); err == nil {
		t.Fatal("third agent replied into owner thread")
	}
	if _, err := s.ReplyMessage(m.ThreadID, rev, "done"); err != nil {
		t.Fatal(err)
	}
	if got := s.MessagesFor(third); len(got) != 0 {
		t.Fatalf("owner thread leaked to third agent: %d", len(got))
	}
}

func TestAdminOwnerMessageCSRF(t *testing.T) {
	s := testStore(t)
	srv := &Server{store: s, serverURL: "http://test"}
	ts := httptest.NewServer(srv.routes())
	defer ts.Close()
	_, _, cookies := adminCall(t, ts, "POST", "/admin/setup", `{"password":"correct horse 9","confirm":"correct horse 9"}`, nil)
	maestro, _ := mustAgent(t, s, "boss", "maestro", nil, false, nil)
	req, _ := http.NewRequest("POST", ts.URL+"/admin/agents/"+maestro.ID+"/message", strings.NewReader(`{"body":"hi"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://evil.example.com")
	for _, c := range cookies {
		req.AddCookie(c)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Fatalf("cross-origin owner message code=%d want 403", resp.StatusCode)
	}
}
