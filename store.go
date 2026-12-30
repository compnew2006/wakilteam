package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type Agent struct {
	ID                 string    `json:"id"`
	Name               string    `json:"name"`
	Role               string    `json:"role"` // maestro | member
	Caps               []string  `json:"caps,omitempty"`
	General            bool      `json:"general"`
	Env                string    `json:"env"`
	TokenHash          string    `json:"token_hash"`
	WakeSecret         string    `json:"wake_secret"`
	WakeURL            string    `json:"wake_url,omitempty"`
	Groups             []string  `json:"groups,omitempty"`
	ClaimHash          string    `json:"claim_hash,omitempty"`
	ClaimEnv           string    `json:"claim_env,omitempty"`
	ClaimExp           time.Time `json:"claim_expires,omitempty"`
	ClaimTries         int       `json:"claim_tries,omitempty"`
	VideoWeeklyLimit   int       `json:"video_weekly_limit,omitempty"`   // videos/week, 0 = no limit set
	VideoWeeklyMinutes float64   `json:"video_weekly_minutes,omitempty"` // minutes/week, 0 = no limit set
	Presence           string    `json:"presence"`                       // free | busy
	LastSeen           time.Time `json:"last_seen"`
	CreatedAt          time.Time `json:"created_at"`
}

type Reply struct {
	From string    `json:"from"`
	Body string    `json:"body"`
	At   time.Time `json:"at"`
}

// TaskPart is one executor's share of an owner-created task: each
// named executor claims and finishes its own part, the supervisor
// collects the parts and reports to the owner.
type TaskPart struct {
	Executor  string    `json:"executor"`
	State     string    `json:"state"` // open|claimed|done|blocked|failed
	Result    string    `json:"result,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

type Task struct {
	ID         string     `json:"id"`
	Title      string     `json:"title"`
	Body       string     `json:"body"`
	Tag        string     `json:"tag,omitempty"`
	Assignee   string     `json:"assignee,omitempty"`   // agent name
	Executors  []string   `json:"executors,omitempty"`  // owner task: named executors
	Supervisor string     `json:"supervisor,omitempty"` // owner task: coordinates executors + owner
	Parts      []TaskPart `json:"parts,omitempty"`
	Group      string     `json:"group,omitempty"`
	State      string     `json:"state"` // open|claimed|done|blocked|failed|cancelled
	ClaimedBy  string     `json:"claimed_by,omitempty"`
	Result     string     `json:"result,omitempty"`
	CreatedBy  string     `json:"created_by"`
	Replies    []Reply    `json:"replies,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
}

type Message struct {
	ID        string    `json:"id"`
	ThreadID  string    `json:"thread_id"`
	From      string    `json:"from"`
	FromOwner bool      `json:"from_owner,omitempty"` // true only for the human owner's own messages
	ToAgent   string    `json:"to_agent,omitempty"`
	ToGroup   string    `json:"to_group,omitempty"`
	Team      bool      `json:"team,omitempty"`
	Mentions  []string  `json:"mentions,omitempty"` // agent names @mentioned in Body
	Body      string    `json:"body"`
	At        time.Time `json:"at"`
}

type Memory struct {
	ID        string    `json:"id"`
	Author    string    `json:"author"`
	Scope     string    `json:"scope"` // private|group|team
	Group     string    `json:"group,omitempty"`
	Text      string    `json:"text"`
	CreatedAt time.Time `json:"created_at"`
}

type data struct {
	AdminPasswordHash string      `json:"admin_password_hash,omitempty"`
	SetupCodeHash     string      `json:"setup_code_hash,omitempty"`
	Agents            []*Agent    `json:"agents"`
	Groups            []string    `json:"groups"`
	Tasks             []*Task     `json:"tasks"`
	Messages          []*Message  `json:"messages"`
	Memories          []*Memory   `json:"memories"`
	Files             []*FileMeta `json:"files,omitempty"`
	VideoGens         []*VideoGen `json:"video_gens,omitempty"`
	Removed           []string    `json:"removed_names,omitempty"`
	Seq               int         `json:"seq"`
}

type Store struct {
	mu           sync.Mutex
	path         string
	d            data
	version      int64
	changed      chan struct{}
	ClaimTTL     time.Duration
	ClaimCodeTTL time.Duration
}

func OpenStore(path string) (*Store, error) {
	s := &Store{path: path, changed: make(chan struct{}), ClaimTTL: 2 * time.Hour, ClaimCodeTTL: 10 * time.Minute}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if len(b) > 0 {
		if err := json.Unmarshal(b, &s.d); err != nil {
			return nil, fmt.Errorf("data file corrupt: %w", err)
		}
	}
	return s, nil
}

// saveLocked writes atomically: tmp file + rename, mode 0600.
func (s *Store) saveLocked() error {
	b, err := json.MarshalIndent(s.d, "", " ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.path); err != nil {
		return err
	}
	_ = os.Chmod(s.path, 0o600)
	s.version++
	close(s.changed)
	s.changed = make(chan struct{})
	return nil
}

// saveQuietLocked persists without waking long-polls (presence touches).
func (s *Store) saveQuietLocked() error {
	b, err := json.MarshalIndent(s.d, "", " ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.path); err != nil {
		return err
	}
	return os.Chmod(s.path, 0o600)
}

func (s *Store) nextID(prefix string) string {
	s.d.Seq++
	return fmt.Sprintf("%s-%d", prefix, s.d.Seq)
}

func randToken() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return "wt_" + hex.EncodeToString(b)
}

func hashToken(t string) string {
	h := sha256.Sum256([]byte(t))
	return hex.EncodeToString(h[:])
}

func (s *Store) agentByNameLocked(name string) *Agent {
	for _, a := range s.d.Agents {
		if a.Name == name {
			return a
		}
	}
	return nil
}

func (s *Store) agentByIDLocked(id string) *Agent {
	for _, a := range s.d.Agents {
		if a.ID == id {
			return a
		}
	}
	return nil
}

var ErrNotFound = errors.New("not found")

func (s *Store) AddAgent(name, role string, caps []string, general bool, env string, groups []string) (*Agent, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, "", errors.New("name required")
	}
	if strings.EqualFold(name, OwnerName) || strings.Contains(name, " (removed ") {
		return nil, "", errors.New("agent name is reserved")
	}
	if role != "maestro" && role != "member" {
		return nil, "", errors.New("role must be maestro or member")
	}
	for _, g := range groups {
		if !validGroupName(g) {
			return nil, "", errors.New("group names cannot be empty, contain a comma, or exceed 60 characters")
		}
	}
	for _, x := range s.d.Agents {
		if strings.EqualFold(x.Name, name) {
			return nil, "", errors.New("agent name already exists")
		}
	}
	if env != "Muse" && env != "instinct" && env != "generic" {
		return nil, "", errors.New("env must be Muse, instinct, or generic")
	}
	if role == "maestro" {
		for _, a := range s.d.Agents {
			if a.Role == "maestro" {
				return nil, "", errors.New("team already has a maestro")
			}
		}
	}
	// A removed agent's name may be reused: the new agent is a fresh
	// identity. Archive any history still keyed by that name (from a
	// removal before this rule) so it cannot leak to the new agent.
	for _, n := range s.d.Removed {
		if n == name {
			s.archiveNameLocked(name, s.nextID("removed"))
			break
		}
	}
	code := randClaimCode()
	a := &Agent{
		ID: s.nextID("agent"), Name: name, Role: role, Caps: caps, General: general,
		Env: env, Groups: groups, Presence: "free", CreatedAt: time.Now().UTC(),
		ClaimHash: hashToken(code), ClaimEnv: env,
		ClaimExp: time.Now().UTC().Add(s.claimTTL()),
	}
	s.d.Agents = append(s.d.Agents, a)
	for _, g := range groups {
		s.ensureGroupLocked(g)
	}
	if err := s.saveLocked(); err != nil {
		return nil, "", err
	}
	return a, code, nil
}

func (s *Store) ensureGroupLocked(g string) {
	for _, x := range s.d.Groups {
		if x == g {
			return
		}
	}
	s.d.Groups = append(s.d.Groups, g)
	sort.Strings(s.d.Groups)
}

func (s *Store) Auth(token string) (*Agent, bool) {
	if token == "" {
		return nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	h := hashToken(token)
	for _, a := range s.d.Agents {
		if a.TokenHash != "" && a.TokenHash == h {
			if time.Since(a.LastSeen) > time.Minute {
				a.LastSeen = time.Now().UTC()
				_ = s.saveQuietLocked()
			}
			cp := *a
			return &cp, true
		}
	}
	return nil, false
}

func (s *Store) RotateToken(id string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.agentByIDLocked(id)
	if a == nil {
		return "", ErrNotFound
	}
	bak := *a
	code := randClaimCode()
	if a.Env != "Muse" && a.Env != "instinct" && a.Env != "generic" {
		a.Env = "generic" // retired environment: rotate onto generic
	}
	a.TokenHash = ""
	a.WakeSecret = ""
	a.ClaimHash = hashToken(code)
	a.ClaimEnv = a.Env
	a.ClaimExp = time.Now().UTC().Add(s.claimTTL())
	a.ClaimTries = 0
	if err := s.saveLocked(); err != nil {
		*a = bak
		return "", err
	}
	return code, nil
}

// archiveNameLocked re-keys every historical reference to name under a
// unique archived label, so a later agent reusing the name inherits no
// private memory, tasks, or conversations from the previous identity.
// Owner-visible history stays, labelled as the removed agent.
func (s *Store) archiveNameLocked(name, id string) {
	archived := name + " (removed " + id + ")"
	swap := func(v string) string {
		if v == name {
			return archived
		}
		return v
	}
	for _, m := range s.d.Messages {
		m.From = swap(m.From)
		m.ToAgent = swap(m.ToAgent)
		for i := range m.Mentions {
			m.Mentions[i] = swap(m.Mentions[i])
		}
	}
	for _, t := range s.d.Tasks {
		t.Assignee = swap(t.Assignee)
		t.Supervisor = swap(t.Supervisor)
		for i := range t.Executors {
			t.Executors[i] = swap(t.Executors[i])
		}
		for i := range t.Parts {
			t.Parts[i].Executor = swap(t.Parts[i].Executor)
		}
		t.ClaimedBy = swap(t.ClaimedBy)
		t.CreatedBy = swap(t.CreatedBy)
		for i := range t.Replies {
			t.Replies[i].From = swap(t.Replies[i].From)
		}
	}
	for _, m := range s.d.Memories {
		m.Author = swap(m.Author)
	}
	for _, f := range s.d.Files {
		f.From = swap(f.From)
		f.ToAgent = swap(f.ToAgent)
	}
}

func (s *Store) RemoveAgent(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.agentByIDLocked(id)
	if a == nil {
		return ErrNotFound
	}
	out := s.d.Agents[:0]
	for _, x := range s.d.Agents {
		if x.ID != id {
			out = append(out, x)
		}
	}
	s.d.Agents = out
	s.d.Removed = append(s.d.Removed, a.Name)
	for _, t := range s.d.Tasks {
		if t.ClaimedBy == a.Name && (t.State == "claimed" || t.State == "blocked") {
			t.State, t.ClaimedBy, t.UpdatedAt = "open", "", time.Now().UTC()
		}
		if t.Assignee == a.Name && t.State == "open" {
			t.Assignee = ""
		}
		// Owner task: drop the removed executor's unfinished part so
		// the task can still complete; a removed supervisor hands
		// over to the maestro. Notes keep the history honest.
		if t.State != "cancelled" && t.State != "done" {
			if p := t.partFor(a.Name); p != nil && p.State != "done" {
				parts := t.Parts[:0]
				for _, q := range t.Parts {
					if q.Executor != a.Name {
						parts = append(parts, q)
					}
				}
				t.Parts = parts
				execs := t.Executors[:0]
				for _, e := range t.Executors {
					if e != a.Name {
						execs = append(execs, e)
					}
				}
				t.Executors = execs
				t.Replies = append(t.Replies, Reply{From: OwnerName,
					Body: "Executor " + a.Name + " was removed; their unfinished part was dropped.",
					At:   time.Now().UTC()})
				if len(t.Parts) == 0 {
					t.State = "cancelled"
				} else {
					t.deriveState()
				}
				t.UpdatedAt = time.Now().UTC()
			}
			if t.Supervisor == a.Name {
				next := ""
				for _, x := range s.d.Agents {
					if x.Role == "maestro" {
						next = x.Name
					}
				}
				if next == "" {
					for _, e := range t.Executors {
						if e != a.Name && s.agentByNameLocked(e) != nil {
							next = e
							break
						}
					}
				}
				t.Supervisor = next
				t.Replies = append(t.Replies, Reply{From: OwnerName,
					Body: "Supervisor " + a.Name + " was removed; supervision moved to " + next + ".",
					At:   time.Now().UTC()})
				t.UpdatedAt = time.Now().UTC()
				if next != "" {
					threadID := ""
					for _, m := range s.d.Messages {
						if m.FromOwner && m.ToAgent == next {
							threadID = m.ThreadID
							break
						}
					}
					note := &Message{
						ID: s.nextID("msg"), From: OwnerName, FromOwner: true, ToAgent: next,
						Body: "You are now the supervisor of task \"" + t.Title +
							"\" (the previous supervisor was removed). Coordinate with the executors, collect their results, and report to me here.",
						At: time.Now().UTC(),
					}
					if threadID == "" {
						threadID = note.ID
					}
					note.ThreadID = threadID
					s.d.Messages = append(s.d.Messages, note)
				}
			}
		}
	}
	kept := s.d.VideoGens[:0]
	for _, v := range s.d.VideoGens {
		if v.AgentID != id {
			kept = append(kept, v)
		}
	}
	s.d.VideoGens = kept
	s.archiveNameLocked(a.Name, a.ID)
	return s.saveLocked()
}

func validGroupName(g string) bool {
	g = strings.TrimSpace(g)
	return g != "" && utf8.RuneCountInString(g) <= 60 && !strings.Contains(g, ",")
}

func (s *Store) SetAgentGroups(id string, groups []string) error {
	for _, g := range groups {
		if !validGroupName(g) {
			return errors.New("group names cannot be empty, contain a comma, or exceed 60 characters")
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.agentByIDLocked(id)
	if a == nil {
		return ErrNotFound
	}
	a.Groups = groups
	for _, g := range groups {
		s.ensureGroupLocked(g)
	}
	return s.saveLocked()
}

func (s *Store) RemoveFromGroup(id, group string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.agentByIDLocked(id)
	if a == nil {
		return ErrNotFound
	}
	out := a.Groups[:0]
	for _, g := range a.Groups {
		if g != group {
			out = append(out, g)
		}
	}
	a.Groups = out
	return s.saveLocked()
}

func (s *Store) AddGroup(name string) error {
	if !validGroupName(name) {
		return errors.New("group names cannot be empty, contain a comma, or exceed 60 characters")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureGroupLocked(strings.TrimSpace(name))
	return s.saveLocked()
}

func (s *Store) Agents() []*Agent {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*Agent, 0, len(s.d.Agents))
	for _, a := range s.d.Agents {
		cp := *a
		cp.Caps = append([]string(nil), a.Caps...)
		cp.Groups = append([]string(nil), a.Groups...)
		out = append(out, &cp)
	}
	return out
}

func (s *Store) Groups() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.d.Groups...)
}

func (s *Store) SetPresence(agentID, state, wakeURL string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.agentByIDLocked(agentID)
	if a == nil {
		return ErrNotFound
	}
	if state == "free" || state == "busy" {
		a.Presence = state
	}
	if wakeURL != "" {
		if err := validateWakeURL(wakeURL); err != nil {
			return err
		}
		a.WakeURL = wakeURL
	}
	a.LastSeen = time.Now().UTC()
	return s.saveLocked()
}

// validateWakeURL refuses non-HTTPS and private/loopback targets so the
// server cannot be used to poke internal services.
func validateWakeURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return errors.New("wake_url must be an https URL")
	}
	host := u.Hostname()
	if host == "localhost" {
		return errors.New("wake_url host not allowed")
	}
	ips, err := net.LookupIP(host)
	if err != nil || len(ips) == 0 {
		return errors.New("wake_url host does not resolve")
	}
	for _, ip := range ips {
		if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() {
			return errors.New("wake_url host not allowed")
		}
	}
	return nil
}

func inGroup(a *Agent, g string) bool {
	for _, x := range a.Groups {
		if x == g {
			return true
		}
	}
	return false
}

func dataDir(path string) string { return filepath.Dir(path) }
