package main

import (
	"errors"
	"strings"
	"time"
)

// sweepLocked returns silent claims to open.
func (s *Store) sweepLocked() {
	now := time.Now().UTC()
	for _, t := range s.d.Tasks {
		if len(t.Parts) > 0 {
			changed := false
			for i := range t.Parts {
				if t.Parts[i].State == "claimed" && now.Sub(t.Parts[i].UpdatedAt) > s.ClaimTTL {
					// Silent executor: its part returns to open so
					// the supervisor can reassign or it can re-claim.
					t.Parts[i].State, t.Parts[i].UpdatedAt = "open", now
					if me := s.agentByNameLocked(t.Parts[i].Executor); me != nil {
						me.Presence = "free"
					}
					changed = true
				}
			}
			if changed {
				t.deriveState()
				t.UpdatedAt = now
			}
			continue
		}
		if t.State == "claimed" && now.Sub(t.UpdatedAt) > s.ClaimTTL {
			t.State, t.ClaimedBy, t.UpdatedAt = "open", "", now
		}
	}
}

func (s *Store) CreateTask(by *Agent, title, body, tag, assignee, group string) (*Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.TrimSpace(title) == "" {
		return nil, errors.New("title required")
	}
	if assignee != "" {
		a := s.agentByNameLocked(assignee)
		if a == nil {
			return nil, errors.New("assignee not found")
		}
		if a.Role != "member" {
			return nil, errors.New("assignee must be a member")
		}
	}
	if group != "" {
		found := false
		for _, g := range s.d.Groups {
			if g == group {
				found = true
			}
		}
		if !found {
			return nil, errors.New("group not found")
		}
	}
	now := time.Now().UTC()
	t := &Task{
		ID: s.nextID("task"), Title: title, Body: body, Tag: tag,
		Assignee: assignee, Group: group, State: "open",
		CreatedBy: by.Name, CreatedAt: now, UpdatedAt: now,
	}
	s.d.Tasks = append(s.d.Tasks, t)
	if err := s.saveLocked(); err != nil {
		return nil, err
	}
	return t, nil
}

// CreateOwnerTask: the owner creates a task from the control page,
// naming the executors (one or more) and the supervisor who
// coordinates with the owner and the executors and collects results.
func (s *Store) CreateOwnerTask(title, body string, executors []string, supervisor string) (*Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.TrimSpace(title) == "" {
		return nil, errors.New("title required")
	}
	seen := map[string]bool{}
	var execs []string
	for _, e := range executors {
		e = strings.TrimSpace(e)
		if e == "" || seen[e] {
			continue
		}
		if s.agentByNameLocked(e) == nil {
			return nil, errors.New("executor not found: " + e)
		}
		seen[e] = true
		execs = append(execs, e)
	}
	if len(execs) == 0 {
		return nil, errors.New("pick at least one executor")
	}
	supervisor = strings.TrimSpace(supervisor)
	if supervisor == "" {
		return nil, errors.New("pick a supervisor")
	}
	if s.agentByNameLocked(supervisor) == nil {
		return nil, errors.New("supervisor not found")
	}
	now := time.Now().UTC()
	t := &Task{
		ID: s.nextID("task"), Title: title, Body: body, State: "open",
		Executors: execs, Supervisor: supervisor,
		CreatedBy: OwnerName, CreatedAt: now, UpdatedAt: now,
	}
	for _, e := range execs {
		t.Parts = append(t.Parts, TaskPart{Executor: e, State: "open", UpdatedAt: now})
	}
	s.d.Tasks = append(s.d.Tasks, t)
	// Open (or reuse) the owner↔supervisor thread so the supervisor
	// always has a channel to coordinate and report back, even if
	// the owner never wrote to them before.
	threadID := ""
	for _, m := range s.d.Messages {
		if m.FromOwner && m.ToAgent == supervisor {
			threadID = m.ThreadID
			break
		}
	}
	note := &Message{
		ID: s.nextID("msg"), From: OwnerName, FromOwner: true, ToAgent: supervisor,
		Body: "New task \"" + title + "\" — you are the supervisor. Executors: " +
			strings.Join(execs, ", ") + ". Coordinate with them, collect their results, and report to me here.",
		At: now, Mentions: append([]string(nil), execs...),
	}
	if threadID == "" {
		threadID = note.ID
	}
	note.ThreadID = threadID
	s.d.Messages = append(s.d.Messages, note)
	if err := s.saveLocked(); err != nil {
		return nil, err
	}
	return copyTask(t), nil
}

func (t *Task) partFor(name string) *TaskPart {
	for i := range t.Parts {
		if t.Parts[i].Executor == name {
			return &t.Parts[i]
		}
	}
	return nil
}

func (t *Task) isExecutor(name string) bool { return t.partFor(name) != nil }

// deriveStateLocked recomputes a multi-executor task's overall state
// from its parts.
func (t *Task) deriveState() {
	if len(t.Parts) == 0 || t.State == "cancelled" {
		return
	}
	done, blocked, failed, active := 0, 0, 0, 0
	for _, p := range t.Parts {
		switch p.State {
		case "done":
			done++
		case "blocked":
			blocked++
		case "failed":
			failed++
		case "claimed":
			active++
		}
	}
	switch {
	case done == len(t.Parts):
		t.State = "done"
	case blocked > 0:
		t.State = "blocked"
	case failed > 0 && done+failed == len(t.Parts):
		t.State = "failed"
	case active > 0 || done > 0 || failed > 0:
		t.State = "claimed"
	default:
		t.State = "open"
	}
}

func eligible(a *Agent, t *Task) bool {
	if len(t.Parts) > 0 {
		p := t.partFor(a.Name)
		return p != nil && p.State == "open"
	}
	if a.Role != "member" {
		return false
	}
	if t.Assignee != "" {
		return t.Assignee == a.Name
	}
	if t.Group != "" && !inGroup(a, t.Group) {
		return false
	}
	if t.Tag == "" || a.General {
		return true
	}
	for _, c := range a.Caps {
		if c == t.Tag {
			return true
		}
	}
	return false
}

func (s *Store) taskLocked(id string) *Task {
	for _, t := range s.d.Tasks {
		if t.ID == id {
			return t
		}
	}
	return nil
}

func (s *Store) Claim(taskID string, a *Agent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweepLocked()
	t := s.taskLocked(taskID)
	if t == nil {
		return ErrNotFound
	}
	if t.State == "cancelled" {
		return errors.New("task cancelled")
	}
	if len(t.Parts) > 0 {
		p := t.partFor(a.Name)
		if p == nil {
			return errors.New("not an executor of this task")
		}
		if p.State != "open" {
			return errors.New("your part is not open")
		}
		for _, x := range s.d.Tasks {
			if x.State == "cancelled" {
				continue
			}
			if x.ClaimedBy == a.Name && (x.State == "claimed" || x.State == "blocked") && len(x.Parts) == 0 {
				return errors.New("already working on a task")
			}
			if q := x.partFor(a.Name); q != nil && (q.State == "claimed" || q.State == "blocked") {
				return errors.New("already working on a task")
			}
		}
		p.State, p.UpdatedAt = "claimed", time.Now().UTC()
		t.deriveState()
		t.UpdatedAt = time.Now().UTC()
		if me := s.agentByIDLocked(a.ID); me != nil {
			me.Presence = "busy"
		}
		return s.saveLocked()
	}
	if t.State != "open" {
		return errors.New("task not open")
	}
	if !eligible(a, t) {
		return errors.New("not eligible for this task")
	}
	for _, x := range s.d.Tasks {
		if x.State == "cancelled" {
			continue
		}
		if x.ClaimedBy == a.Name && (x.State == "claimed" || x.State == "blocked") {
			return errors.New("already working on a task")
		}
		if q := x.partFor(a.Name); q != nil && (q.State == "claimed" || q.State == "blocked") {
			return errors.New("already working on a task")
		}
	}
	t.State, t.ClaimedBy, t.UpdatedAt = "claimed", a.Name, time.Now().UTC()
	if me := s.agentByIDLocked(a.ID); me != nil {
		me.Presence = "busy"
	}
	return s.saveLocked()
}

// Finish sets done|blocked|failed. Done saves a team memory automatically.
func (s *Store) Finish(taskID string, a *Agent, state, result string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.taskLocked(taskID)
	if t == nil {
		return ErrNotFound
	}
	if t.State == "cancelled" {
		return errors.New("task cancelled")
	}
	if len(t.Parts) > 0 {
		p := t.partFor(a.Name)
		if p == nil {
			return errors.New("not an executor of this task")
		}
		if p.State != "claimed" && p.State != "blocked" {
			return errors.New("your part is not in progress")
		}
		if state != "done" && state != "blocked" && state != "failed" {
			return errors.New("bad state")
		}
		p.State, p.Result, p.UpdatedAt = state, result, time.Now().UTC()
		t.deriveState()
		t.UpdatedAt = time.Now().UTC()
		if t.State == "done" {
			var parts []string
			for _, q := range t.Parts {
				parts = append(parts, q.Executor+": "+q.Result)
			}
			t.Result = strings.Join(parts, "\n")
			s.d.Memories = append(s.d.Memories, &Memory{
				ID: s.nextID("mem"), Author: a.Name, Scope: "team",
				Text: "Task done: " + t.Title + " — " + t.Result, CreatedAt: time.Now().UTC(),
			})
		}
		if state == "done" || state == "failed" {
			if me := s.agentByIDLocked(a.ID); me != nil {
				me.Presence = "free"
			}
		}
		return s.saveLocked()
	}
	if t.ClaimedBy != a.Name {
		return errors.New("not your task")
	}
	if t.State != "claimed" && t.State != "blocked" {
		return errors.New("task is not in progress")
	}
	if state != "done" && state != "blocked" && state != "failed" {
		return errors.New("bad state")
	}
	t.State, t.Result, t.UpdatedAt = state, result, time.Now().UTC()
	if state == "done" {
		s.d.Memories = append(s.d.Memories, &Memory{
			ID: s.nextID("mem"), Author: a.Name, Scope: "team",
			Text: "Task done: " + t.Title + " — " + result, CreatedAt: time.Now().UTC(),
		})
	}
	if state == "done" || state == "failed" {
		if me := s.agentByIDLocked(a.ID); me != nil {
			me.Presence = "free"
		}
	}
	return s.saveLocked()
}

// ReturnForRepair: maestro sends done/blocked work back to the member.
func (s *Store) ReturnForRepair(taskID string, by *Agent, note string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.taskLocked(taskID)
	if t == nil {
		return ErrNotFound
	}
	if t.State != "done" && t.State != "blocked" && t.State != "failed" {
		return errors.New("task not in a returnable state")
	}
	if len(t.Parts) > 0 {
		allDone := t.State == "done"
		for i := range t.Parts {
			st := t.Parts[i].State
			if st == "blocked" || st == "failed" || (allDone && st == "done") {
				// An executor busy elsewhere gets its part back as
				// open to claim later, never double-booked.
				busy := false
				for _, x := range s.d.Tasks {
					if x == t || x.State == "cancelled" {
						continue
					}
					if x.ClaimedBy == t.Parts[i].Executor && (x.State == "claimed" || x.State == "blocked") {
						busy = true
					}
					if q := x.partFor(t.Parts[i].Executor); q != nil && (q.State == "claimed" || q.State == "blocked") {
						busy = true
					}
				}
				if busy {
					t.Parts[i].State = "open"
				} else {
					t.Parts[i].State = "claimed"
					if me := s.agentByNameLocked(t.Parts[i].Executor); me != nil {
						me.Presence = "busy"
					}
				}
				t.Parts[i].UpdatedAt = time.Now().UTC()
			}
		}
		t.deriveState()
	} else {
		t.State = "claimed"
	}
	t.Result = ""
	t.UpdatedAt = time.Now().UTC()
	t.Replies = append(t.Replies, Reply{From: by.Name, Body: note, At: time.Now().UTC()})
	return s.saveLocked()
}

func (s *Store) ReplyTask(taskID string, by *Agent, body string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.taskLocked(taskID)
	if t == nil {
		return ErrNotFound
	}
	if by.Role != "maestro" && t.ClaimedBy != by.Name && t.Assignee != by.Name &&
		t.Supervisor != by.Name && !t.isExecutor(by.Name) {
		return errors.New("not a participant in this task")
	}
	t.Replies = append(t.Replies, Reply{From: by.Name, Body: body, At: time.Now().UTC()})
	t.UpdatedAt = time.Now().UTC()
	return s.saveLocked()
}

func (s *Store) CancelTask(taskID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.taskLocked(taskID)
	if t == nil {
		return ErrNotFound
	}
	t.State, t.UpdatedAt = "cancelled", time.Now().UTC()
	for i := range t.Parts {
		if t.Parts[i].State == "claimed" || t.Parts[i].State == "blocked" {
			t.Parts[i].State, t.Parts[i].UpdatedAt = "open", time.Now().UTC()
			if me := s.agentByNameLocked(t.Parts[i].Executor); me != nil {
				me.Presence = "free"
			}
		}
	}
	if t.ClaimedBy != "" && len(t.Parts) == 0 {
		if me := s.agentByNameLocked(t.ClaimedBy); me != nil && s.currentTaskLocked(t.ClaimedBy) == "" {
			me.Presence = "free"
		}
	}
	return s.saveLocked()
}

// Inbox: tasks assigned to me, open tasks I may claim, my claimed task,
// and (for the maestro) blocked/done tasks awaiting a decision.
func (s *Store) Inbox(a *Agent) []*Task {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweepLocked()
	var out []*Task
	for _, t := range s.d.Tasks {
		switch {
		case t.Supervisor == a.Name && t.State != "cancelled" &&
			((t.State != "done" && t.State != "failed") || time.Since(t.UpdatedAt) < 7*24*time.Hour):
			// The supervisor follows the whole task: progress,
			// blocked parts, and finished results to collect and
			// report to the owner.
			out = append(out, t)
		case t.isExecutor(a.Name) && t.State != "cancelled" && t.State != "done" &&
			t.partFor(a.Name).State != "done" && t.partFor(a.Name).State != "failed" &&
			(t.State != "failed" || time.Since(t.UpdatedAt) < 7*24*time.Hour):
			out = append(out, t)
		case a.Role == "maestro" && (t.State == "blocked" ||
			((t.State == "done" || t.State == "failed") && time.Since(t.UpdatedAt) < 7*24*time.Hour)):
			out = append(out, t)
		case t.ClaimedBy == a.Name && (t.State == "claimed" || t.State == "blocked"):
			out = append(out, t)
		case t.State == "open" && eligible(a, t):
			out = append(out, t)
		}
	}
	copies := make([]*Task, 0, len(out))
	for _, t := range out {
		copies = append(copies, copyTask(t))
	}
	return copies
}

func copyTask(t *Task) *Task {
	cp := *t
	cp.Replies = append([]Reply(nil), t.Replies...)
	cp.Executors = append([]string(nil), t.Executors...)
	cp.Parts = append([]TaskPart(nil), t.Parts...)
	return &cp
}

func (s *Store) Tasks() []*Task {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweepLocked()
	out := make([]*Task, 0, len(s.d.Tasks))
	for _, t := range s.d.Tasks {
		out = append(out, copyTask(t))
	}
	return out
}

func (s *Store) CurrentTask(agentName string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.currentTaskLocked(agentName)
}

func (s *Store) currentTaskLocked(agentName string) string {
	for _, t := range s.d.Tasks {
		if t.State == "cancelled" {
			continue
		}
		if t.ClaimedBy == agentName && (t.State == "claimed" || t.State == "blocked") {
			return t.Title
		}
		if p := t.partFor(agentName); p != nil && (p.State == "claimed" || p.State == "blocked") {
			return t.Title
		}
	}
	return ""
}

// IsSupervisor reports whether name supervises the task.
func (s *Store) IsSupervisor(taskID, name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.taskLocked(taskID)
	return t != nil && t.Supervisor == name
}
