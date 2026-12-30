package main

import (
	"errors"
	"strings"
	"time"
)

func (s *Store) SendMessage(from *Agent, toAgent, toGroup string, team bool, body string) (*Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.TrimSpace(body) == "" {
		return nil, errors.New("body required")
	}
	if toAgent == "" && toGroup == "" && !team {
		return nil, errors.New("recipient required: to_agent, to_group, or team")
	}
	if toAgent != "" && s.agentByNameLocked(toAgent) == nil {
		return nil, errors.New("recipient not found")
	}
	if team && from.Role != "maestro" {
		return nil, errors.New("only the maestro broadcasts to the team")
	}
	if toGroup != "" {
		found := false
		for _, g := range s.d.Groups {
			if g == toGroup {
				found = true
			}
		}
		if !found {
			return nil, errors.New("group not found")
		}
		if from.Role != "maestro" && !inGroup(from, toGroup) {
			return nil, errors.New("not a member of that group")
		}
	}
	m := &Message{
		ID: s.nextID("msg"), From: from.Name, ToAgent: toAgent,
		ToGroup: toGroup, Team: team, Body: body, At: time.Now().UTC(),
	}
	m.ThreadID = m.ID
	s.d.Messages = append(s.d.Messages, m)
	if err := s.saveLocked(); err != nil {
		return nil, err
	}
	return m, nil
}

func (s *Store) ReplyMessage(threadID string, from *Agent, body string) (*Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var root *Message
	for _, m := range s.d.Messages {
		if m.ID == threadID {
			root = m
		}
	}
	if root == nil {
		return nil, ErrNotFound
	}
	if !visibleTo(root, from) {
		return nil, errors.New("not a participant in this thread")
	}
	// Reply goes to the other side of the thread.
	to := root.From
	if to == from.Name {
		to = root.ToAgent
	}
	m := &Message{
		ID: s.nextID("msg"), ThreadID: root.ThreadID, From: from.Name,
		ToAgent: to, Body: body, At: time.Now().UTC(),
	}
	s.d.Messages = append(s.d.Messages, m)
	if err := s.saveLocked(); err != nil {
		return nil, err
	}
	return m, nil
}

func visibleTo(m *Message, a *Agent) bool {
	return m.From == a.Name || m.ToAgent == a.Name || m.Team ||
		(m.ToGroup != "" && inGroup(a, m.ToGroup))
}

func (s *Store) MessagesFor(a *Agent) []*Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*Message
	for _, m := range s.d.Messages {
		if visibleTo(m, a) {
			cp := *m
			out = append(out, &cp)
		}
	}
	return out
}

func (s *Store) RecentMessages(limit int) []*Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	msgs := s.d.Messages
	if len(msgs) > limit {
		msgs = msgs[len(msgs)-limit:]
	}
	out := make([]*Message, 0, len(msgs))
	for _, m := range msgs {
		cp := *m
		out = append(out, &cp)
	}
	return out
}

// --- Memory ---

func (s *Store) Remember(a *Agent, scope, group, text string) (*Memory, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.TrimSpace(text) == "" {
		return nil, errors.New("text required")
	}
	switch scope {
	case "private", "team":
	case "group":
		if group == "" || !inGroup(a, group) {
			return nil, errors.New("group scope needs a group you belong to")
		}
	default:
		return nil, errors.New("scope must be private, group, or team")
	}
	m := &Memory{
		ID: s.nextID("mem"), Author: a.Name, Scope: scope, Group: group,
		Text: text, CreatedAt: time.Now().UTC(),
	}
	s.d.Memories = append(s.d.Memories, m)
	if err := s.saveLocked(); err != nil {
		return nil, err
	}
	return m, nil
}

func memoryVisible(m *Memory, a *Agent) bool {
	switch m.Scope {
	case "team":
		return true
	case "group":
		return inGroup(a, m.Group)
	default:
		return m.Author == a.Name
	}
}

// SearchMemory: plain token search over visible memories, newest first.
func (s *Store) SearchMemory(a *Agent, q string) []*Memory {
	s.mu.Lock()
	defer s.mu.Unlock()
	terms := strings.Fields(strings.ToLower(q))
	var out []*Memory
	for i := len(s.d.Memories) - 1; i >= 0; i-- {
		m := s.d.Memories[i]
		if !memoryVisible(m, a) {
			continue
		}
		text := strings.ToLower(m.Text)
		ok := true
		for _, t := range terms {
			if !strings.Contains(text, t) {
				ok = false
				break
			}
		}
		if ok {
			cp := *m
			out = append(out, &cp)
		}
	}
	return out
}

func (s *Store) DeleteMemory(id string, by *Agent, owner bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, m := range s.d.Memories {
		if m.ID == id {
			if !owner && (by == nil || m.Author != by.Name) {
				return errors.New("only the author or the owner can delete")
			}
			s.d.Memories = append(s.d.Memories[:i], s.d.Memories[i+1:]...)
			return s.saveLocked()
		}
	}
	return ErrNotFound
}

func (s *Store) AllMemories() []*Memory {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*Memory, 0, len(s.d.Memories))
	for _, m := range s.d.Memories {
		cp := *m
		out = append(out, &cp)
	}
	return out
}
