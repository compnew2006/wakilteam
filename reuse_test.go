package main

import "testing"

// A removed agent's name can be reused, and the new identity inherits
// nothing: no private memory, no tasks, no conversations, old token dead.
func TestNameReuseAfterRemoveIsFreshIdentity(t *testing.T) {
	s := testStore(t)
	maestro, _ := mustAgent(t, s, "boss", "maestro", nil, false, nil)
	old, oldTok := mustAgent(t, s, "hyv-sa", "member", nil, true, nil)
	if _, err := s.Remember(old, "private", "", "old private secret note"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SendOwnerMessage(old.ID, "old owner order"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SendMessage(maestro, "hyv-sa", "", false, "old maestro note"); err != nil {
		t.Fatal(err)
	}
	task, err := s.CreateTask(maestro, "old task", "body", "", "hyv-sa", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveAgent(old.ID); err != nil {
		t.Fatal(err)
	}
	fresh, freshTok := mustAgent(t, s, "hyv-sa", "member", nil, true, nil)
	if fresh.ID == old.ID {
		t.Fatal("reused name kept old identity id")
	}
	if _, ok := s.Auth(oldTok); ok {
		t.Fatal("old token works for reused name")
	}
	if _, ok := s.Auth(freshTok); !ok {
		t.Fatal("fresh token fails")
	}
	if got := s.SearchMemory(fresh, "secret"); len(got) != 0 {
		t.Fatalf("fresh agent inherited private memory: %+v", got)
	}
	if got := s.MessagesFor(fresh); len(got) != 0 {
		t.Fatalf("fresh agent inherited conversations: %+v", got)
	}
	if got := s.TasksForAgent("hyv-sa"); len(got) != 0 {
		t.Fatalf("fresh agent inherited tasks: %+v", got)
	}
	msgs, _, err := s.OwnerConversation(fresh.ID)
	if err != nil || len(msgs) != 0 {
		t.Fatalf("fresh owner conversation not empty: %v %v", msgs, err)
	}
	// History still exists for the owner, archived under the removed label.
	found := false
	for _, th := range s.Threads("") {
		for _, p := range th.Participants {
			if p == "hyv-sa (removed "+old.ID+")" {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("archived history missing from owner threads")
	}
	_ = task
}
