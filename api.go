package main

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type Server struct {
	store        *Store
	sessions     adminSessions
	serverURL    string // public base URL, for join prompts
	claimLimiter *ipLimiter
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, err error) {
	writeJSON(w, code, map[string]string{"error": err.Error()})
}

func decode(r *http.Request, v any) error {
	defer r.Body.Close()
	return json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20)).Decode(v)
}

func (s *Server) authAgent(w http.ResponseWriter, r *http.Request) *Agent {
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	a, ok := s.store.Auth(token)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "bad token"})
		return nil
	}
	return a
}

func (s *Server) authAdmin(w http.ResponseWriter, r *http.Request) bool {
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if token == "" {
		if c, err := r.Cookie(sessionCookie); err == nil {
			token = c.Value
		}
	}
	if !s.sessions.valid(token) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "admin login required"})
		return false
	}
	// CSRF: cookie-authenticated changes must be same-origin JSON.
	if r.Method != http.MethodGet {
		if origin := r.Header.Get("Origin"); origin != "" {
			host := origin
			if i := strings.Index(origin, "://"); i >= 0 {
				host = origin[i+3:]
			}
			if host != r.Host {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "cross-origin admin request refused"})
				return false
			}
		}
		if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") &&
			!(strings.HasPrefix(ct, "application/octet-stream") && strings.HasSuffix(r.URL.Path, "/file")) {
			writeJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": "admin requests need JSON"})
			return false
		}
	}
	return true
}

func agentView(s *Store, a, viewer *Agent) map[string]any {
	usage := viewer != nil && (viewer.Role == "maestro" || viewer.ID == a.ID)
	return agentViewAdmin(s, a, false, usage)
}

// absentAfter is how long an agent may stay silent before it reads
// absent, sized to its platform's check-in cadence so a healthy member
// never flickers absent between check-ins: Instinct checks in every
// 5 minutes (its platform minimum), so 20 minutes is four full cycles;
// Muse and generic accounts check in at whatever cadence their
// scheduling budget allows (often ~15 minutes), so they get 45.
func absentAfter(env string) time.Duration {
	if env == "instinct" {
		return 20 * time.Minute
	}
	return 45 * time.Minute
}

func agentViewAdmin(s *Store, a *Agent, admin, usageVisible bool) map[string]any {
	state := a.Presence
	if time.Since(a.LastSeen) > absentAfter(a.Env) {
		state = "absent"
	}
	v := map[string]any{
		"id": a.ID, "name": a.Name, "role": a.Role, "caps": a.Caps,
		"general": a.General, "env": a.Env, "groups": a.Groups,
		"state": state, "last_seen": a.LastSeen,
		"current_task": s.CurrentTask(a.Name),
	}
	if admin || usageVisible { // usage is owner/maestro/self, not team-wide
		v["video_usage"] = s.videoUsage(a, time.Now())
	}
	if admin { // claim timing is owner-only information
		v["claim_pending"] = a.ClaimHash != ""
		v["claim_expires_at"] = a.ClaimExp
	}
	return v
}

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("POST /claim", s.handleClaim)
	mux.HandleFunc("GET /inbox", s.handleInbox)
	mux.HandleFunc("POST /tasks", s.handleCreateTask)
	mux.HandleFunc("POST /tasks/{id}/{action}", s.handleTaskAction)
	mux.HandleFunc("POST /presence", s.handlePresence)
	mux.HandleFunc("GET /team", s.handleTeam)
	mux.HandleFunc("POST /messages", s.handleSendMessage)
	mux.HandleFunc("GET /messages", s.handleMessages)
	mux.HandleFunc("POST /messages/{id}/reply", s.handleReplyMessage)
	mux.HandleFunc("POST /memory", s.handleRemember)
	mux.HandleFunc("GET /memory", s.handleMemoryRecent)
	mux.HandleFunc("GET /memory/search", s.handleMemorySearch)
	mux.HandleFunc("DELETE /memory/{id}", s.handleDeleteMemory)
	mux.HandleFunc("GET /wait", s.handleWait)
	mux.HandleFunc("POST /files", s.handleUploadFile)
	mux.HandleFunc("GET /files", s.handleListFiles)
	mux.HandleFunc("GET /files/{id}", s.handleDownloadFile)
	mux.HandleFunc("DELETE /files/{id}", s.handleDeleteFile)
	mux.HandleFunc("POST /videos", s.handleReportVideo)
	mux.HandleFunc("GET /videos", s.handleMyVideos)
	// Owner control page + admin API
	mux.HandleFunc("GET /", s.handleControlPage)
	mux.HandleFunc("GET /admin/status", s.handleAdminStatus)
	mux.HandleFunc("POST /admin/setup", s.handleAdminSetup)
	mux.HandleFunc("POST /admin/login", s.handleAdminLogin)
	mux.HandleFunc("POST /admin/logout", s.handleAdminLogout)
	mux.HandleFunc("GET /admin/state", s.handleAdminState)
	mux.HandleFunc("POST /admin/agents", s.handleAdminAddAgent)
	mux.HandleFunc("POST /admin/agents/{id}/{action}", s.handleAdminAgentAction)
	mux.HandleFunc("GET /admin/agents/{id}/claim-status", s.handleAdminClaimStatus)
	mux.HandleFunc("GET /admin/agents/{id}/conversation", s.handleAdminConversation)
	mux.HandleFunc("POST /admin/agents/{id}/message", s.handleAdminOwnerMessage)
	mux.HandleFunc("GET /admin/threads", s.handleAdminThreads)
	mux.HandleFunc("GET /admin/threads/{id}", s.handleAdminThread)
	mux.HandleFunc("POST /admin/groups", s.handleAdminAddGroup)
	mux.HandleFunc("POST /admin/tasks", s.handleAdminCreateTask)
	mux.HandleFunc("POST /admin/tasks/{id}/cancel", s.handleAdminCancelTask)
	mux.HandleFunc("DELETE /admin/memory/{id}", s.handleAdminDeleteMemory)
	mux.HandleFunc("POST /admin/agents/{id}/file", s.handleAdminUploadFile)
	mux.HandleFunc("GET /admin/files/{id}", s.handleAdminDownloadFile)
	mux.HandleFunc("DELETE /admin/files/{id}", s.handleAdminDeleteFile)
	mux.HandleFunc("POST /admin/agents/{id}/videos", s.handleAdminAddVideo)
	mux.HandleFunc("PUT /admin/videos/{id}", s.handleAdminVideo)
	mux.HandleFunc("DELETE /admin/videos/{id}", s.handleAdminVideo)
	return mux
}

func (s *Server) handleInbox(w http.ResponseWriter, r *http.Request) {
	a := s.authAgent(w, r)
	if a == nil {
		return
	}
	msgs := s.store.MessagesFor(a)
	if len(msgs) > 100 {
		msgs = msgs[len(msgs)-100:]
	}
	writeJSON(w, 200, map[string]any{"tasks": s.store.Inbox(a), "messages": msgs})
}

func (s *Server) handleCreateTask(w http.ResponseWriter, r *http.Request) {
	a := s.authAgent(w, r)
	if a == nil {
		return
	}
	if a.Role != "maestro" {
		writeJSON(w, 403, map[string]string{"error": "only the maestro creates tasks"})
		return
	}
	var in struct {
		Title, Body, Tag, Assignee, Group string
	}
	// accept snake_case too
	var raw map[string]string
	if err := decode(r, &raw); err != nil {
		writeErr(w, 400, err)
		return
	}
	in.Title, in.Body, in.Tag, in.Assignee, in.Group = raw["title"], raw["body"], raw["tag"], raw["assignee"], raw["group"]
	t, err := s.store.CreateTask(a, in.Title, in.Body, in.Tag, in.Assignee, in.Group)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	wakeAgents(s.store.targetsForTask(t), "task", t.ID)
	writeJSON(w, 201, t)
}

func (s *Server) handleTaskAction(w http.ResponseWriter, r *http.Request) {
	a := s.authAgent(w, r)
	if a == nil {
		return
	}
	id, action := r.PathValue("id"), r.PathValue("action")
	var in map[string]string
	_ = decode(r, &in)
	var err error
	switch action {
	case "claim":
		err = s.store.Claim(id, a)
		if err == nil {
			wakeAgents(s.store.taskWatchers(id), "task_claimed", id)
		}
	case "done", "blocked", "failed":
		err = s.store.Finish(id, a, action, in["result"])
		if err == nil {
			wakeAgents(s.store.taskWatchers(id), "task_"+action, id)
		}
	case "reply":
		err = s.store.ReplyTask(id, a, in["body"])
		if err == nil {
			wakeAgents(s.store.taskParticipants(id, a.Name), "task_reply", id)
		}
	case "return":
		if a.Role != "maestro" && !s.store.IsSupervisor(id, a.Name) {
			writeJSON(w, 403, map[string]string{"error": "only the maestro or the task supervisor returns work"})
			return
		}
		err = s.store.ReturnForRepair(id, a, in["note"])
		if err == nil {
			wakeAgents(s.store.taskParticipants(id, a.Name), "task_returned", id)
		}
	default:
		writeJSON(w, 404, map[string]string{"error": "unknown action"})
		return
	}
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	writeJSON(w, 200, map[string]string{"status": "ok"})
}

func (s *Server) handlePresence(w http.ResponseWriter, r *http.Request) {
	a := s.authAgent(w, r)
	if a == nil {
		return
	}
	var in map[string]string
	_ = decode(r, &in)
	if err := s.store.SetPresence(a.ID, in["state"], in["wake_url"]); err != nil {
		writeErr(w, 400, err)
		return
	}
	writeJSON(w, 200, map[string]string{"status": "ok"})
}

func (s *Server) handleTeam(w http.ResponseWriter, r *http.Request) {
	viewer := s.authAgent(w, r)
	if viewer == nil {
		return
	}
	var out []map[string]any
	for _, a := range s.store.Agents() {
		out = append(out, agentView(s.store, a, viewer))
	}
	writeJSON(w, 200, map[string]any{"agents": out, "groups": s.store.Groups()})
}

func (s *Server) handleSendMessage(w http.ResponseWriter, r *http.Request) {
	a := s.authAgent(w, r)
	if a == nil {
		return
	}
	var in struct {
		ToAgent string `json:"to_agent"`
		ToGroup string `json:"to_group"`
		Team    bool   `json:"team"`
		Body    string `json:"body"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, 400, err)
		return
	}
	m, err := s.store.SendMessage(a, in.ToAgent, in.ToGroup, in.Team, in.Body)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	wakeAgents(s.store.targetsForMessage(m), "message", m.ID)
	writeJSON(w, 201, m)
}

func (s *Server) handleMessages(w http.ResponseWriter, r *http.Request) {
	a := s.authAgent(w, r)
	if a == nil {
		return
	}
	writeJSON(w, 200, map[string]any{"messages": s.store.MessagesFor(a)})
}

func (s *Server) handleReplyMessage(w http.ResponseWriter, r *http.Request) {
	a := s.authAgent(w, r)
	if a == nil {
		return
	}
	var in map[string]string
	_ = decode(r, &in)
	m, err := s.store.ReplyMessage(r.PathValue("id"), a, in["body"])
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	wakeAgents(s.store.targetsForMessage(m), "message", m.ID)
	writeJSON(w, 201, m)
}

func (s *Server) handleRemember(w http.ResponseWriter, r *http.Request) {
	a := s.authAgent(w, r)
	if a == nil {
		return
	}
	var in map[string]string
	if err := decode(r, &in); err != nil {
		writeErr(w, 400, err)
		return
	}
	m, err := s.store.Remember(a, in["scope"], in["group"], in["text"])
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	writeJSON(w, 201, m)
}

func (s *Server) handleMemoryRecent(w http.ResponseWriter, r *http.Request) {
	a := s.authAgent(w, r)
	if a == nil {
		return
	}
	writeJSON(w, 200, map[string]any{"memories": s.store.SearchMemory(a, "")})
}

func (s *Server) handleMemorySearch(w http.ResponseWriter, r *http.Request) {
	a := s.authAgent(w, r)
	if a == nil {
		return
	}
	writeJSON(w, 200, map[string]any{"memories": s.store.SearchMemory(a, r.URL.Query().Get("q"))})
}

func (s *Server) handleDeleteMemory(w http.ResponseWriter, r *http.Request) {
	a := s.authAgent(w, r)
	if a == nil {
		return
	}
	if err := s.store.DeleteMemory(r.PathValue("id"), a, false); err != nil {
		writeErr(w, 400, err)
		return
	}
	writeJSON(w, 200, map[string]string{"status": "ok"})
}

// handleWait long-polls until something changes or the timeout passes.
func (s *Server) handleWait(w http.ResponseWriter, r *http.Request) {
	a := s.authAgent(w, r)
	if a == nil {
		return
	}
	timeout := 25 * time.Second
	if v, err := strconv.Atoi(r.URL.Query().Get("timeout")); err == nil && v > 0 && v <= 55 {
		timeout = time.Duration(v) * time.Second
	}
	s.store.mu.Lock()
	ch := s.store.changed
	s.store.mu.Unlock()
	select {
	case <-ch:
	case <-time.After(timeout):
	case <-r.Context().Done():
		return
	}
	// Re-authenticate after waking: a removed agent must get nothing.
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	fresh, ok := s.store.Auth(token)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "bad token"})
		return
	}
	a = fresh
	writeJSON(w, 200, map[string]any{
		"tasks":    s.store.Inbox(a),
		"messages": s.store.MessagesFor(a),
	})
}

// handleClaim exchanges a one-time claim code for the agent's real
// credentials, delivered only here over HTTPS — never in a prompt.
func (s *Server) handleClaim(w http.ResponseWriter, r *http.Request) {
	if !s.claimLimiter.allow(remoteIP(r)) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many claim attempts"})
		return
	}
	var in struct {
		Code string `json:"code"`
		Env  string `json:"env"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, 400, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	token, wake, a, err := s.store.ClaimCredentials(in.Code, in.Env)
	if err != nil {
		if err == ErrClaimInvalid {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": err.Error()})
		} else {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "claim failed, ask the owner for a fresh prompt"})
		}
		return
	}
	writeJSON(w, 200, map[string]any{
		"name": a.Name, "role": a.Role, "token": token, "wake_secret": wake,
	})
}

// remoteIP ignores X-Forwarded-For: the claim limiter must not be
// bypassable by spoofing a header. Behind the documented nginx proxy
// this is the proxy address, so the limit is global there — the
// 96-bit code is the real barrier, this only slows guessing.
func remoteIP(r *http.Request) string {
	host := r.RemoteAddr
	if i := strings.LastIndex(host, ":"); i > 0 {
		host = host[:i]
	}
	return host
}
