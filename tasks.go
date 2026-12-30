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

func eligible(a *Agent, t *Task) bool {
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
	if t.State != "open" {
		return errors.New("task not open")
	}
	if !eligible(a, t) {
		return errors.New("not eligible for this task")
	}
	for _, x := range s.d.Tasks {
		if x.ClaimedBy == a.Name && (x.State == "claimed" || x.State == "blocked") {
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
	t.State, t.UpdatedAt = "claimed", time.Now().UTC()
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
	if by.Role != "maestro" && t.ClaimedBy != by.Name && t.Assignee != by.Name {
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
		case a.Role == "maestro" && (t.State == "blocked" || t.State == "done" || t.State == "failed"):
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
	for _, t := range s.d.Tasks {
		if t.ClaimedBy == agentName && (t.State == "claimed" || t.State == "blocked") {
			return t.Title
		}
	}
	return ""
}
