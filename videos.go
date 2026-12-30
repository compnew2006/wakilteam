package main

import (
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	_ "time/tzdata"
)

// VideoGen is one recorded video generation by an agent. Counted says
// whether it consumed the agent's weekly generation limit: a failed
// generation is recorded either way and only counts when the agent
// reports it consumed quota.
type VideoGen struct {
	ID          string    `json:"id"`
	AgentID     string    `json:"agent_id"`
	AgentName   string    `json:"agent_name"`
	At          time.Time `json:"at"`
	DurationSec float64   `json:"duration_sec"`
	Status      string    `json:"status"` // success | failed
	Project     string    `json:"project,omitempty"`
	Counted     bool      `json:"counted"`
	Source      string    `json:"source"` // agent | owner
}

var cairoLoc = func() *time.Location {
	loc, err := time.LoadLocation("Africa/Cairo")
	if err != nil {
		return time.UTC
	}
	return loc
}()

// weekStartCairo returns Monday 00:00 Africa/Cairo of t's week. The
// weekly video limit resets then; the next reset is +7 days.
func weekStartCairo(t time.Time) time.Time {
	lt := t.In(cairoLoc)
	// Go: Sunday=0 … Saturday=6. Days since Monday:
	back := (int(lt.Weekday()) + 6) % 7
	y, m, d := lt.Date()
	return time.Date(y, m, d-back, 0, 0, 0, 0, cairoLoc)
}

type VideoUsage struct {
	WeekStart       time.Time  `json:"week_start"`
	ResetAt         time.Time  `json:"reset_at"`
	UsedCount       int        `json:"used_count"`
	UsedMinutes     float64    `json:"used_minutes"`
	LimitCount      int        `json:"limit_count"`   // 0 = no limit set
	LimitMinutes    float64    `json:"limit_minutes"` // 0 = no limit set
	RemainingCount  *int       `json:"remaining_count,omitempty"`
	RemainingMinute *float64   `json:"remaining_minutes,omitempty"`
	Percent         float64    `json:"percent"` // max of the set limits, 0..100+
	Warning         bool       `json:"warning"` // >=80% of a set limit
	Reached         bool       `json:"reached"` // >=100% of a set limit
	ReachedAt       *time.Time `json:"reached_at,omitempty"`
}

// videoUsage computes this week's counted usage for one agent.
func (s *Store) videoUsage(a *Agent, now time.Time) VideoUsage {
	start := weekStartCairo(now)
	u := VideoUsage{WeekStart: start, ResetAt: start.AddDate(0, 0, 7),
		LimitCount: a.VideoWeeklyLimit, LimitMinutes: a.VideoWeeklyMinutes}
	s.mu.Lock()
	var entries []*VideoGen
	for _, v := range s.d.VideoGens {
		if v.AgentID == a.ID && v.Counted && !v.At.Before(start) && v.At.Before(u.ResetAt) {
			entries = append(entries, v)
		}
	}
	s.mu.Unlock()
	sort.Slice(entries, func(i, j int) bool { return entries[i].At.Before(entries[j].At) })
	var secs float64
	for _, v := range entries {
		u.UsedCount++
		secs += v.DurationSec
		if u.ReachedAt == nil && ((u.LimitCount > 0 && u.UsedCount >= u.LimitCount) ||
			(u.LimitMinutes > 0 && secs/60 >= u.LimitMinutes)) {
			at := v.At
			u.ReachedAt = &at
		}
	}
	u.UsedMinutes = secs / 60
	if u.LimitCount > 0 {
		r := u.LimitCount - u.UsedCount
		u.RemainingCount = &r
		u.Percent = max(u.Percent, float64(u.UsedCount)/float64(u.LimitCount)*100)
	}
	if u.LimitMinutes > 0 {
		r := u.LimitMinutes - u.UsedMinutes
		u.RemainingMinute = &r
		u.Percent = max(u.Percent, u.UsedMinutes/u.LimitMinutes*100)
	}
	u.Warning = u.Percent >= 80
	u.Reached = u.Percent >= 100
	return u
}

func (s *Store) AddVideoGen(a *Agent, at time.Time, durationSec float64, status, project string, counted bool, source string) (*VideoGen, error) {
	if durationSec <= 0 || durationSec > 24*3600 {
		return nil, errors.New("duration_sec must be positive")
	}
	if status != "success" && status != "failed" {
		return nil, errors.New("status must be success or failed")
	}
	if at.IsZero() {
		at = time.Now().UTC()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.d.Seq++
	v := &VideoGen{ID: fmt.Sprintf("video-%d", s.d.Seq), AgentID: a.ID, AgentName: a.Name,
		At: at.UTC(), DurationSec: durationSec, Status: status,
		Project: strings.TrimSpace(project), Counted: counted, Source: source}
	s.d.VideoGens = append(s.d.VideoGens, v)
	return v, s.saveLocked()
}

func (s *Store) VideoGensFor(agentID string) []*VideoGen {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*VideoGen
	for _, v := range s.d.VideoGens {
		if v.AgentID == agentID {
			out = append(out, v)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].At.After(out[j].At) })
	return out
}

func (s *Store) AllVideoGens() []*VideoGen {
	s.mu.Lock()
	defer s.mu.Unlock()
	live := map[string]bool{}
	for _, a := range s.d.Agents {
		live[a.ID] = true
	}
	var out []*VideoGen
	for _, v := range s.d.VideoGens {
		if live[v.AgentID] { // legacy orphans of removed agents stay hidden
			out = append(out, v)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].At.After(out[j].At) })
	return out
}

// UpdateVideoGen is the owner's manual correction of one record.
func (s *Store) UpdateVideoGen(id string, at time.Time, durationSec float64, status, project string, counted bool) error {
	if durationSec <= 0 || durationSec > 24*3600 {
		return errors.New("duration_sec must be positive")
	}
	if status != "success" && status != "failed" {
		return errors.New("status must be success or failed")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, v := range s.d.VideoGens {
		if v.ID == id {
			if !at.IsZero() {
				v.At = at.UTC()
			}
			v.DurationSec, v.Status, v.Project, v.Counted = durationSec, status, strings.TrimSpace(project), counted
			v.Source = "owner"
			return s.saveLocked()
		}
	}
	return ErrNotFound
}

func (s *Store) DeleteVideoGen(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, v := range s.d.VideoGens {
		if v.ID == id {
			s.d.VideoGens = append(s.d.VideoGens[:i], s.d.VideoGens[i+1:]...)
			return s.saveLocked()
		}
	}
	return ErrNotFound
}

// SetVideoLimits sets the owner's weekly limits; 0 means no limit
// (record only, never block).
func (s *Store) SetVideoLimits(id string, limitCount int, limitMinutes float64) error {
	if limitCount < 0 || limitMinutes < 0 {
		return errors.New("video limits cannot be negative")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range s.d.Agents {
		if a.ID == id {
			a.VideoWeeklyLimit, a.VideoWeeklyMinutes = limitCount, limitMinutes
			return s.saveLocked()
		}
	}
	return ErrNotFound
}

type videoGenIn struct {
	At          time.Time `json:"at"`
	DurationSec float64   `json:"duration_sec"`
	Status      string    `json:"status"`
	Project     string    `json:"project"`
	Counted     *bool     `json:"counted"`
}

func (in videoGenIn) counted() bool {
	if in.Counted != nil {
		return *in.Counted
	}
	return in.Status == "success" // success consumes quota unless told otherwise
}

// Agent reports one generation it just made.
func (s *Server) handleReportVideo(w http.ResponseWriter, r *http.Request) {
	a := s.authAgent(w, r)
	if a == nil {
		return
	}
	var in videoGenIn
	if err := decode(r, &in); err != nil {
		writeErr(w, 400, err)
		return
	}
	if in.Status == "" {
		in.Status = "success"
	}
	// Server time only: agents cannot backdate a report out of the week.
	v, err := s.store.AddVideoGen(a, time.Time{}, in.DurationSec, in.Status, in.Project, in.counted(), "agent")
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	writeJSON(w, 201, map[string]any{"video": v, "usage": s.store.videoUsage(a, time.Now())})
}

func (s *Server) handleMyVideos(w http.ResponseWriter, r *http.Request) {
	a := s.authAgent(w, r)
	if a == nil {
		return
	}
	writeJSON(w, 200, map[string]any{"videos": s.store.VideoGensFor(a.ID),
		"usage": s.store.videoUsage(a, time.Now())})
}

// Owner adds a record manually for one agent.
func (s *Server) handleAdminAddVideo(w http.ResponseWriter, r *http.Request) {
	if !s.authAdmin(w, r) {
		return
	}
	var target *Agent
	for _, a := range s.store.Agents() {
		if a.ID == r.PathValue("id") {
			target = a
		}
	}
	if target == nil {
		writeErr(w, 404, ErrNotFound)
		return
	}
	var in videoGenIn
	if err := decode(r, &in); err != nil {
		writeErr(w, 400, err)
		return
	}
	if in.Status == "" {
		in.Status = "success"
	}
	v, err := s.store.AddVideoGen(target, in.At, in.DurationSec, in.Status, in.Project, in.counted(), "owner")
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	writeJSON(w, 201, map[string]any{"video": v, "usage": s.store.videoUsage(target, time.Now())})
}

func (s *Server) handleAdminVideo(w http.ResponseWriter, r *http.Request) {
	if !s.authAdmin(w, r) {
		return
	}
	id := r.PathValue("id")
	if r.Method == http.MethodDelete {
		if err := s.store.DeleteVideoGen(id); err != nil {
			writeErr(w, 404, err)
			return
		}
		writeJSON(w, 200, map[string]string{"status": "ok"})
		return
	}
	var in videoGenIn
	if err := decode(r, &in); err != nil {
		writeErr(w, 400, err)
		return
	}
	if in.Status == "" {
		in.Status = "success"
	}
	if err := s.store.UpdateVideoGen(id, in.At, in.DurationSec, in.Status, in.Project, in.counted()); err != nil {
		writeErr(w, 400, err)
		return
	}
	writeJSON(w, 200, map[string]string{"status": "ok"})
}
