package main

import (
	"strings"
	"testing"
)

func TestOwnerTaskExecutorsAndSupervisor(t *testing.T) {
	s, maestro, sa, eg, vid := mentionTeam(t)
	task, err := s.CreateOwnerTask("Review the launch", "check everything",
		[]string{"instinct-sa", "instinct-eg"}, "زقزوق")
	if err != nil {
		t.Fatal(err)
	}
	if task.CreatedBy != OwnerName || task.Supervisor != "زقزوق" || len(task.Parts) != 2 || task.State != "open" {
		t.Fatalf("task = %+v", task)
	}
	// Reaches executors and supervisor inboxes, not bystanders.
	for _, a := range []*Agent{maestro, sa, eg} {
		found := false
		for _, x := range s.Inbox(a) {
			if x.ID == task.ID {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s inbox missing owner task", a.Name)
		}
	}
	for _, x := range s.Inbox(vid) {
		if x.ID == task.ID {
			t.Fatal("bystander inbox has owner task")
		}
	}
	// Wake targets: executors + supervisor.
	woke := map[string]bool{}
	for _, a := range s.targetsForTask(task) {
		woke[a.Name] = true
	}
	for _, n := range []string{"زقزوق", "instinct-sa", "instinct-eg"} {
		if !woke[n] {
			t.Fatalf("wake targets missing %s: %v", n, woke)
		}
	}
	// Non-executor cannot claim; each executor claims its own part.
	if err := s.Claim(task.ID, vid); err == nil {
		t.Fatal("non-executor claimed a part")
	}
	if err := s.Claim(task.ID, sa); err != nil {
		t.Fatal(err)
	}
	if err := s.Claim(task.ID, eg); err != nil {
		t.Fatal(err)
	}
	if err := s.Finish(task.ID, sa, "done", "sa evidence"); err != nil {
		t.Fatal(err)
	}
	got := s.Tasks()[0]
	if got.State != "claimed" {
		t.Fatalf("state after one part done = %s", got.State)
	}
	if err := s.Finish(task.ID, eg, "blocked", "waiting on assets"); err != nil {
		t.Fatal(err)
	}
	if got = s.Tasks()[0]; got.State != "blocked" {
		t.Fatalf("state with blocked part = %s", got.State)
	}
	// Supervisor can return work for repair; parts reopen as claimed.
	if !s.IsSupervisor(task.ID, "زقزوق") {
		t.Fatal("IsSupervisor false for maestro supervisor")
	}
	if err := s.ReturnForRepair(task.ID, maestro, "assets are ready, redo"); err != nil {
		t.Fatal(err)
	}
	// Only the blocked part reopened; the finished part stays done.
	if got = s.Tasks()[0]; got.Parts[0].State != "done" || got.Parts[1].State != "claimed" {
		t.Fatalf("parts after return = %+v", got.Parts)
	}
	if err := s.Finish(task.ID, eg, "done", "eg evidence"); err != nil {
		t.Fatal(err)
	}
	got = s.Tasks()[0]
	if got.State != "done" || !strings.Contains(got.Result, "instinct-sa: sa evidence") ||
		!strings.Contains(got.Result, "instinct-eg: eg evidence") {
		t.Fatalf("finished task = %+v", got)
	}
	// Supervisor still sees the finished task to collect and report.
	found := false
	for _, x := range s.Inbox(maestro) {
		if x.ID == task.ID {
			found = true
		}
	}
	if !found {
		t.Fatal("supervisor inbox missing finished task")
	}
	// The supervisor got an owner-thread note naming the task.
	note := false
	for _, m := range s.MessagesFor(maestro) {
		if m.FromOwner && strings.Contains(m.Body, "you are the supervisor") {
			note = true
		}
	}
	if !note {
		t.Fatal("supervisor owner-thread note missing")
	}
	// Participants can reply on the task thread; bystanders cannot.
	if err := s.ReplyTask(task.ID, sa, "note"); err != nil {
		t.Fatal(err)
	}
	if err := s.ReplyTask(task.ID, vid, "me too"); err == nil {
		t.Fatal("bystander replied on owner task")
	}
}

func TestOwnerTaskValidation(t *testing.T) {
	s, _, _, _, _ := mentionTeam(t)
	for _, c := range []struct {
		title string
		execs []string
		sup   string
	}{
		{"", []string{"instinct-sa"}, "زقزوق"},
		{"x", nil, "زقزوق"},
		{"x", []string{"nobody"}, "زقزوق"},
		{"x", []string{"instinct-sa"}, ""},
		{"x", []string{"instinct-sa"}, "nobody"},
	} {
		if _, err := s.CreateOwnerTask(c.title, "", c.execs, c.sup); err == nil {
			t.Fatalf("CreateOwnerTask(%q,%v,%q) succeeded, want error", c.title, c.execs, c.sup)
		}
	}
	// Duplicate executors collapse to one part.
	task, err := s.CreateOwnerTask("x", "", []string{"instinct-sa", "instinct-sa"}, "instinct-eg")
	if err != nil {
		t.Fatal(err)
	}
	if len(task.Parts) != 1 {
		t.Fatalf("parts = %d", len(task.Parts))
	}
}

func TestPromptExplainsSupervisorRole(t *testing.T) {
	for _, role := range []string{"maestro", "member"} {
		p, err := JoinPrompt(role, "Muse", "https://team.example.com", "agent", "code")
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"executors and a supervisor", "claim your own part",
			"collect the results and report them to the owner"} {
			if !strings.Contains(p, want) {
				t.Fatalf("%s prompt missing %q", role, want)
			}
		}
	}
}

func TestOwnerTaskCancelFreesExecutor(t *testing.T) {
	s, _, sa, eg, _ := mentionTeam(t)
	task, err := s.CreateOwnerTask("x", "", []string{"instinct-sa"}, "زقزوق")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Claim(task.ID, sa); err != nil {
		t.Fatal(err)
	}
	if err := s.CancelTask(task.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Finish(task.ID, sa, "done", "late"); err == nil {
		t.Fatal("finish on cancelled task succeeded")
	}
	// The executor is free for the next task, part or plain.
	next, err := s.CreateOwnerTask("y", "", []string{"instinct-sa"}, "زقزوق")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Claim(next.ID, sa); err != nil {
		t.Fatalf("claim after cancel: %v", err)
	}
	_ = eg
}

func TestOwnerTaskRemoveExecutorAndSupervisor(t *testing.T) {
	s, maestro, sa, eg, _ := mentionTeam(t)
	task, err := s.CreateOwnerTask("x", "", []string{"instinct-sa", "instinct-eg"}, "instinct-eg")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Claim(task.ID, sa); err != nil {
		t.Fatal(err)
	}
	if err := s.Finish(task.ID, sa, "done", "sa done"); err != nil {
		t.Fatal(err)
	}
	if err := s.Claim(task.ID, eg); err != nil {
		t.Fatal(err)
	}
	if err := s.Finish(task.ID, eg, "blocked", "stuck"); err != nil {
		t.Fatal(err)
	}
	// Removing the blocked executor (also supervisor) drops its part
	// and hands supervision to the maestro; the task completes.
	if err := s.RemoveAgent(eg.ID); err != nil {
		t.Fatal(err)
	}
	got := s.Tasks()[0]
	if got.State != "done" || got.Supervisor != maestro.Name || len(got.Parts) != 1 {
		t.Fatalf("after removal = %+v", got)
	}
}

func TestOwnerTaskSweepSilentPart(t *testing.T) {
	s, _, sa, _, _ := mentionTeam(t)
	task, err := s.CreateOwnerTask("x", "", []string{"instinct-sa"}, "زقزوق")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Claim(task.ID, sa); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.d.Tasks[0].Parts[0].UpdatedAt = s.d.Tasks[0].Parts[0].UpdatedAt.Add(-3 * s.ClaimTTL)
	s.mu.Unlock()
	_ = s.Tasks() // sweeps
	got := s.Tasks()[0]
	if got.State != "open" || got.Parts[0].State != "open" {
		t.Fatalf("after sweep = %+v", got)
	}
	if err := s.Finish(task.ID, sa, "done", "late"); err == nil {
		t.Fatal("silent executor finished after sweep")
	}
	if err := s.Claim(task.ID, sa); err != nil {
		t.Fatalf("re-claim after sweep: %v", err)
	}
}

func TestRemoveMaestroSupervisorHandsToExecutor(t *testing.T) {
	s, maestro, sa, _, _ := mentionTeam(t)
	task, err := s.CreateOwnerTask("x", "", []string{"instinct-sa", "instinct-eg"}, "زقزوق")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveAgent(maestro.ID); err != nil {
		t.Fatal(err)
	}
	got := s.Tasks()[0]
	if got.Supervisor != "instinct-sa" {
		t.Fatalf("supervisor after maestro removal = %q", got.Supervisor)
	}
	note := false
	for _, m := range s.MessagesFor(sa) {
		if m.FromOwner && strings.Contains(m.Body, "now the supervisor") {
			note = true
		}
	}
	if !note {
		t.Fatal("new supervisor got no owner note")
	}
	_ = task
}

func TestCancelClearsCurrentTaskAndPresence(t *testing.T) {
	s, _, sa, _, _ := mentionTeam(t)
	task, err := s.CreateOwnerTask("x", "", []string{"instinct-sa"}, "زقزوق")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Claim(task.ID, sa); err != nil {
		t.Fatal(err)
	}
	if err := s.CancelTask(task.ID); err != nil {
		t.Fatal(err)
	}
	if ct := s.CurrentTask("instinct-sa"); ct != "" {
		t.Fatalf("current task after cancel = %q", ct)
	}
	for _, a := range s.Agents() {
		if a.Name == "instinct-sa" && a.Presence != "free" {
			t.Fatalf("presence after cancel = %s", a.Presence)
		}
	}
}

func TestRemoveMaestroSupervisorExecutorDonePart(t *testing.T) {
	s, maestro, _, _, _ := mentionTeam(t)
	task, err := s.CreateOwnerTask("x", "", []string{"زقزوق", "instinct-sa"}, "زقزوق")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Claim(task.ID, maestro); err != nil {
		t.Fatal(err)
	}
	if err := s.Finish(task.ID, maestro, "done", "maestro part"); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveAgent(maestro.ID); err != nil {
		t.Fatal(err)
	}
	got := s.Tasks()[0]
	if got.Supervisor != "instinct-sa" {
		t.Fatalf("supervisor = %q, want instinct-sa", got.Supervisor)
	}
}
