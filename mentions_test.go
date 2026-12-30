package main

import (
	"strings"
	"testing"
)

func mentionTeam(t *testing.T) (*Store, *Agent, *Agent, *Agent, *Agent) {
	t.Helper()
	s := testStore(t)
	maestro, _, err := s.AddAgent("زقزوق", "maestro", nil, true, "Muse", []string{"mian"})
	if err != nil {
		t.Fatal(err)
	}
	sa, _, err := s.AddAgent("instinct-sa", "member", []string{"review"}, false, "instinct", []string{"mian"})
	if err != nil {
		t.Fatal(err)
	}
	eg, _, err := s.AddAgent("instinct-eg", "member", []string{"review"}, false, "instinct", []string{"mian"})
	if err != nil {
		t.Fatal(err)
	}
	vid, _, err := s.AddAgent("video-1", "member", []string{"video"}, false, "Muse", nil)
	if err != nil {
		t.Fatal(err)
	}
	return s, maestro, sa, eg, vid
}

func TestParseMentions(t *testing.T) {
	s, _, _, _, _ := mentionTeam(t)
	cases := []struct {
		body string
		want []string
	}{
		{"assign this to @instinct-sa please", []string{"instinct-sa"}},
		{"@INSTINCT-SA and @instinct-eg", []string{"instinct-sa", "instinct-eg"}},
		{"ask @زقزوق first", []string{"زقزوق"}},
		{"@instinct-sa2 is not an agent", nil},
		{"mail me at a@instinct-sa.example", nil},
		{"@nobody here", nil},
		{"@video-1 @video-1 again", []string{"video-1"}},
		{"(@instinct-eg) check", []string{"instinct-eg"}},
		{"no mention at all", nil},
	}
	for _, c := range cases {
		got := s.parseMentionsLocked(c.body)
		if strings.Join(got, ",") != strings.Join(c.want, ",") {
			t.Errorf("parseMentions(%q) = %v, want %v", c.body, got, c.want)
		}
	}
}

func TestOwnerMentionDirectsMaestroOnly(t *testing.T) {
	s, maestro, sa, _, _ := mentionTeam(t)
	m, err := s.SendOwnerMessage(maestro.ID, "اسند مهمة المراجعة لـ @instinct-sa")
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Mentions) != 1 || m.Mentions[0] != "instinct-sa" {
		t.Fatalf("mentions = %v", m.Mentions)
	}
	// Maestro sees it; the mentioned member is not pulled into the
	// owner thread (it gets a task from the maestro instead).
	if got := s.MessagesFor(maestro); len(got) != 1 {
		t.Fatalf("maestro messages = %d", len(got))
	}
	if got := s.MessagesFor(sa); len(got) != 0 {
		t.Fatalf("mentioned member must not see owner thread, got %d", len(got))
	}
	threads := s.Threads("")
	if len(threads) != 1 || threads[0].Label != "Owner ↔ زقزوق" {
		t.Fatalf("thread label = %+v", threads)
	}
	// Maestro replying to the owner mentioning the member also
	// summons nobody into the owner conversation.
	if _, err := s.ReplyMessage(m.ThreadID, maestro, "assigned to @instinct-sa"); err != nil {
		t.Fatal(err)
	}
	if got := s.MessagesFor(sa); len(got) != 0 {
		t.Fatalf("owner-thread reply leaked to mentioned member: %d", len(got))
	}
}

func TestAgentMentionSummons(t *testing.T) {
	s, _, sa, eg, vid := mentionTeam(t)
	m, err := s.SendMessage(sa, "instinct-eg", "", false, "can you check this with @video-1?")
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Mentions) != 1 || m.Mentions[0] != "video-1" {
		t.Fatalf("mentions = %v", m.Mentions)
	}
	// Mentioned non-party sees it in its inbox and is a wake target.
	found := false
	for _, x := range s.MessagesFor(vid) {
		if x.ID == m.ID {
			found = true
		}
	}
	if !found {
		t.Fatal("mentioned agent does not see the message")
	}
	woke := false
	for _, a := range s.targetsForMessage(m) {
		if a.Name == "video-1" {
			woke = true
		}
		if a.Name == "instinct-sa" {
			t.Fatal("sender must not be a wake target")
		}
	}
	if !woke {
		t.Fatal("mentioned agent is not a wake target")
	}
	// And it can reply in the thread.
	if _, err := s.ReplyMessage(m.ThreadID, vid, "on it"); err != nil {
		t.Fatalf("mentioned agent reply: %v", err)
	}
	_ = eg
}

func TestMentionInLaterReplySummons(t *testing.T) {
	s, maestro, sa, eg, _ := mentionTeam(t)
	m, err := s.SendMessage(sa, "instinct-eg", "", false, "starting")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReplyMessage(m.ThreadID, eg, "looping in @زقزوق"); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, x := range s.MessagesFor(maestro) {
		if strings.Contains(x.Body, "looping in") {
			found = true
		}
	}
	if !found {
		t.Fatal("maestro summoned by later reply does not see it")
	}
	if _, err := s.ReplyMessage(m.ThreadID, maestro, "seen"); err != nil {
		t.Fatalf("summoned maestro reply: %v", err)
	}
}

func TestMentionNameReuseIsolation(t *testing.T) {
	s, _, sa, eg, _ := mentionTeam(t)
	if _, err := s.SendMessage(sa, "instinct-eg", "", false, "hi @video-1"); err != nil {
		t.Fatal(err)
	}
	var vid *Agent
	for _, a := range s.Agents() {
		if a.Name == "video-1" {
			vid = a
		}
	}
	if err := s.RemoveAgent(vid.ID); err != nil {
		t.Fatal(err)
	}
	fresh, _, err := s.AddAgent("video-1", "member", nil, false, "Muse", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.MessagesFor(fresh); len(got) != 0 {
		t.Fatalf("reused name inherited mention history: %d messages", len(got))
	}
	_ = eg
}

func TestMaestroPromptExplainsOwnerMention(t *testing.T) {
	p, err := JoinPrompt("maestro", "Muse", "https://team.example.com", "boss", "code")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"@mentions a member", "assign the work in that message to the mentioned member", "confirming who got it"} {
		if !strings.Contains(p, want) {
			t.Fatalf("maestro prompt missing %q", want)
		}
	}
	p, err = JoinPrompt("member", "Muse", "https://team.example.com", "worker", "code")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(p, "Writing @name in a message summons that agent") {
		t.Fatal("member prompt missing mention rule")
	}
}

func TestSummonedAgentSeesWholeThread(t *testing.T) {
	s, _, sa, eg, vid := mentionTeam(t)
	m, err := s.SendMessage(sa, "instinct-eg", "", false, "first note")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReplyMessage(m.ThreadID, eg, "review with @video-1 please"); err != nil {
		t.Fatal(err)
	}
	// Summoned agent sees the whole thread, earlier messages included.
	seen := map[string]bool{}
	for _, x := range s.MessagesFor(vid) {
		seen[x.Body] = true
	}
	if !seen["first note"] || !seen["review with @video-1 please"] {
		t.Fatalf("summoned thread view = %v", seen)
	}
	// Its reply is visible to both original parties, and later
	// follow-ups reach it without a fresh mention.
	if _, err := s.ReplyMessage(m.ThreadID, vid, "video checked"); err != nil {
		t.Fatal(err)
	}
	for _, a := range []*Agent{sa, eg} {
		found := false
		for _, x := range s.MessagesFor(a) {
			if x.Body == "video checked" {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s does not see summoned reply", a.Name)
		}
	}
	if _, err := s.ReplyMessage(m.ThreadID, sa, "follow-up"); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, x := range s.MessagesFor(vid) {
		if x.Body == "follow-up" {
			found = true
		}
	}
	if !found {
		t.Fatal("summoned agent missed follow-up")
	}
}

func TestGroupThreadSummonReplyVisibleToGroup(t *testing.T) {
	s, maestro, sa, eg, vid := mentionTeam(t)
	// Maestro posts to group mian mentioning an outsider.
	m, err := s.SendMessage(maestro, "", "mian", false, "group note, loop in @video-1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReplyMessage(m.ThreadID, vid, "outsider reply"); err != nil {
		t.Fatal(err)
	}
	for _, a := range []*Agent{sa, eg} {
		found := false
		for _, x := range s.MessagesFor(a) {
			if x.Body == "outsider reply" {
				found = true
			}
		}
		if !found {
			t.Fatalf("group member %s does not see summoned reply", a.Name)
		}
	}
}
