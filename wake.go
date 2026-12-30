package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"time"
)

// wakeAgents pokes each target's webhook with a minimal signed payload:
// only the event type and id, never task or message bodies.
func wakeAgents(targets []*Agent, eventType, id string) {
	for _, a := range targets {
		if a.WakeURL == "" || a.WakeSecret == "" {
			continue
		}
		go func(a *Agent) {
			body, _ := json.Marshal(map[string]any{"type": eventType, "id": id, "ts": time.Now().Unix()})
			mac := hmac.New(sha256.New, []byte(a.WakeSecret))
			mac.Write(body)
			req, err := http.NewRequest(http.MethodPost, a.WakeURL, bytes.NewReader(body))
			if err != nil {
				return
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-WakilTeam-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
			client := &http.Client{Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			}}
			resp, err := client.Do(req)
			if err == nil {
				resp.Body.Close()
			}
		}(a)
	}
}

// targetsForTask: named assignee, else eligible members (group/tag aware).
func (s *Store) targetsForTask(t *Task) []*Agent {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*Agent
	for _, a := range s.d.Agents {
		if eligible(a, t) {
			out = append(out, a)
		}
	}
	return out
}

func (s *Store) targetsForMessage(m *Message) []*Agent {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*Agent
	for _, a := range s.d.Agents {
		if a.Name != m.From && visibleTo(m, a) {
			out = append(out, a)
		}
	}
	return out
}

func (s *Store) maestroAgents() []*Agent {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*Agent
	for _, a := range s.d.Agents {
		if a.Role == "maestro" {
			out = append(out, a)
		}
	}
	return out
}
