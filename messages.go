package main

import (
	"errors"
	"sort"
	"strings"
	"time"
)

// OwnerName is the sender identity of the human owner. No agent may take
// it, so a message with FromOwner set is unambiguously the owner's word.
const OwnerName = "owner"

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

// SendOwnerMessage posts a message from the human owner to one agent,
// reusing that agent's existing owner thread so the conversation stays
// in one place. FromOwner marks it as a direct owner order.
func (s *Store) SendOwnerMessage(agentID, body string) (*Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.TrimSpace(body) == "" {
		return nil, errors.New("body required")
	}
	a := s.agentByIDLocked(agentID)
	if a == nil {
		return nil, ErrNotFound
	}
	threadID := ""
	for _, m := range s.d.Messages {
		if m.FromOwner && m.ToAgent == a.Name {
			threadID = m.ThreadID
			break
		}
	}
	m := &Message{
		ID: s.nextID("msg"), From: OwnerName, FromOwner: true,
		ToAgent: a.Name, Body: body, At: time.Now().UTC(),
	}
	if threadID == "" {
		threadID = m.ID
	}
	m.ThreadID = threadID
	s.d.Messages = append(s.d.Messages, m)
	if err := s.saveLocked(); err != nil {
		return nil, err
	}
	return m, nil
}

func (s *Store) ReplyMessage(threadID string, from *Agent, body string) (*Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.TrimSpace(body) == "" {
		return nil, errors.New("body required")
	}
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
	if m.From == a.Name || m.ToAgent == a.Name {
		return true
	}
	// Team/group history from before this identity existed is not
	// inherited (matters when a removed agent's name is reused).
	if !a.CreatedAt.IsZero() && m.At.Before(a.CreatedAt) {
		return false
	}
	return m.Team || (m.ToGroup != "" && inGroup(a, m.ToGroup))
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

// ThreadSummary is one discussion as the owner sees it in the list.
type ThreadSummary struct {
	ThreadID     string    `json:"thread_id"`
	Label        string    `json:"label"` // who is talking to whom
	Participants []string  `json:"participants"`
	Group        string    `json:"group,omitempty"`
	Team         bool      `json:"team,omitempty"`
	Owner        bool      `json:"owner,omitempty"`
	Count        int       `json:"count"`
	LastBody     string    `json:"last_body"`
	LastFrom     string    `json:"last_from"`
	LastAt       time.Time `json:"last_at"`
}

func threadKey(m *Message) string {
	if m.ThreadID != "" {
		return m.ThreadID
	}
	return m.ID
}

// threadsLocked groups all messages by thread, messages chronological.
func (s *Store) threadsLocked() map[string][]*Message {
	out := map[string][]*Message{}
	for _, m := range s.d.Messages {
		k := threadKey(m)
		out[k] = append(out[k], m)
	}
	for _, ms := range out {
		sort.SliceStable(ms, func(i, j int) bool { return ms[i].At.Before(ms[j].At) })
	}
	return out
}

func summarizeThread(id string, ms []*Message) ThreadSummary {
	seen := map[string]bool{}
	var parts []string
	sum := ThreadSummary{ThreadID: id, Count: len(ms)}
	for _, m := range ms {
		for _, n := range []string{m.From, m.ToAgent} {
			if n != "" && !seen[n] {
				seen[n] = true
				parts = append(parts, n)
			}
		}
		if m.ToGroup != "" {
			sum.Group = m.ToGroup
		}
		if m.Team {
			sum.Team = true
		}
		if m.FromOwner || m.ToAgent == OwnerName {
			sum.Owner = true
		}
	}
	sum.Participants = parts
	last := ms[len(ms)-1]
	sum.LastBody, sum.LastFrom, sum.LastAt = last.Body, last.From, last.At
	if r := []rune(sum.LastBody); len(r) > 160 {
		sum.LastBody = string(r[:160]) + "…"
	}
	switch {
	case sum.Owner:
		other := ""
		for _, p := range parts {
			if p != OwnerName {
				other = p
			}
		}
		sum.Label = "Owner ↔ " + other
	case sum.Team:
		sum.Label = ms[0].From + " → team"
	case sum.Group != "":
		sum.Label = ms[0].From + " → group " + sum.Group
	default:
		sum.Label = strings.Join(parts, " ↔ ")
	}
	return sum
}

// Threads lists every discussion, newest activity first. agentName
// filters to threads that agent takes part in (directly, via its
// groups, or team broadcasts).
func (s *Store) Threads(agentName string) []ThreadSummary {
	s.mu.Lock()
	defer s.mu.Unlock()
	var agent *Agent
	if agentName != "" {
		agent = s.agentByNameLocked(agentName)
	}
	var out []ThreadSummary
	for id, ms := range s.threadsLocked() {
		if agentName != "" {
			hit := false
			for _, m := range ms {
				if m.From == agentName || m.ToAgent == agentName || m.Team ||
					(agent != nil && m.ToGroup != "" && inGroup(agent, m.ToGroup)) {
					hit = true
					break
				}
			}
			if !hit {
				continue
			}
		}
		out = append(out, summarizeThread(id, ms))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].LastAt.Equal(out[j].LastAt) {
			return out[i].ThreadID < out[j].ThreadID
		}
		return out[i].LastAt.After(out[j].LastAt)
	})
	return out
}

// Thread returns one discussion in full, chronological.
func (s *Store) Thread(threadID string) ([]*Message, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ms := s.threadsLocked()[threadID]
	if len(ms) == 0 {
		return nil, false
	}
	out := make([]*Message, 0, len(ms))
	for _, m := range ms {
		cp := *m
		out = append(out, &cp)
	}
	return out, true
}

// OwnerConversation returns the owner↔agent thread messages (possibly
// empty) for one agent.
func (s *Store) OwnerConversation(agentID string) ([]*Message, *Agent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.agentByIDLocked(agentID)
	if a == nil {
		return nil, nil, ErrNotFound
	}
	acp := *a
	// Same choice SendOwnerMessage makes: the oldest owner thread.
	threadID := ""
	for _, m := range s.d.Messages {
		if m.FromOwner && m.ToAgent == a.Name {
			threadID = m.ThreadID
			break
		}
	}
	if threadID == "" {
		return []*Message{}, &acp, nil
	}
	ms := s.threadsLocked()[threadID]
	out := make([]*Message, 0, len(ms))
	for _, x := range ms {
		cp := *x
		out = append(out, &cp)
	}
	return out, &acp, nil
}

// TasksForAgent: tasks the agent created, is assigned, or claimed,
// newest first — with replies and results, for its card/conversation.
func (s *Store) TasksForAgent(agentName string) []*Task {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweepLocked()
	var out []*Task
	for _, t := range s.d.Tasks {
		if t.CreatedBy == agentName || t.Assignee == agentName || t.ClaimedBy == agentName {
			out = append(out, copyTask(t))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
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
