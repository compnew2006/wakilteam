package main

import (
	_ "embed"
	"net/http"
	"strings"
)

//go:embed web.html
var controlPage []byte

func (s *Server) handleControlPage(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; font-src data:; frame-ancestors 'none'")
	w.Header().Set("X-Frame-Options", "DENY")
	_, _ = w.Write(controlPage)
}

func (s *Server) handleAdminState(w http.ResponseWriter, r *http.Request) {
	if !s.authAdmin(w, r) {
		return
	}
	var agents []map[string]any
	for _, a := range s.store.Agents() {
		agents = append(agents, agentViewAdmin(s.store, a, true, true))
	}
	writeJSON(w, 200, map[string]any{
		"agents": agents, "groups": s.store.Groups(),
		"tasks": s.store.Tasks(), "messages": s.store.RecentMessages(50),
		"threads":  s.store.Threads(""),
		"memories": s.store.AllMemories(), "files": s.store.AllFiles(),
		"video_gens": s.store.AllVideoGens(),
	})
}

func (s *Server) handleAdminAddAgent(w http.ResponseWriter, r *http.Request) {
	if !s.authAdmin(w, r) {
		return
	}
	var in struct {
		Name               string   `json:"name"`
		Role               string   `json:"role"`
		Caps               []string `json:"caps"`
		General            bool     `json:"general"`
		Env                string   `json:"env"`
		Groups             []string `json:"groups"`
		VideoWeeklyLimit   int      `json:"video_weekly_limit"`
		VideoWeeklyMinutes float64  `json:"video_weekly_minutes"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, 400, err)
		return
	}
	if in.Env == "" {
		in.Env = "generic"
	}
	if in.VideoWeeklyLimit < 0 || in.VideoWeeklyMinutes < 0 {
		writeJSON(w, 400, map[string]string{"error": "video limits cannot be negative"})
		return
	}
	a, code, err := s.store.AddAgent(in.Name, in.Role, in.Caps, in.General, in.Env, in.Groups)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	if in.VideoWeeklyLimit > 0 || in.VideoWeeklyMinutes > 0 {
		if err := s.store.SetVideoLimits(a.ID, in.VideoWeeklyLimit, in.VideoWeeklyMinutes); err != nil {
			writeErr(w, 400, err)
			return
		}
	}
	prompt, err := JoinPrompt(a.Role, a.Env, s.serverURL, a.Name, code)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	// The prompt carries a one-time claim code, never a secret.
	writeJSON(w, 201, map[string]any{"agent": agentViewAdmin(s.store, a, true, true), "join_prompt": prompt,
		"claim_expires_at": a.ClaimExp})
}

func (s *Server) handleAdminAgentAction(w http.ResponseWriter, r *http.Request) {
	if !s.authAdmin(w, r) {
		return
	}
	id, action := r.PathValue("id"), r.PathValue("action")
	var in struct {
		Groups             []string `json:"groups"`
		Group              string   `json:"group"`
		Env                string   `json:"env"`
		VideoWeeklyLimit   int      `json:"video_weekly_limit"`
		VideoWeeklyMinutes float64  `json:"video_weekly_minutes"`
	}
	_ = decode(r, &in)
	switch action {
	case "groups": // move / set groups
		if err := s.store.SetAgentGroups(id, in.Groups); err != nil {
			writeErr(w, 400, err)
			return
		}
	case "video-limits": // owner's weekly video generation limits; 0 = record only
		if err := s.store.SetVideoLimits(id, in.VideoWeeklyLimit, in.VideoWeeklyMinutes); err != nil {
			writeErr(w, 400, err)
			return
		}
	case "leave-group":
		if err := s.store.RemoveFromGroup(id, in.Group); err != nil {
			writeErr(w, 400, err)
			return
		}
	case "remove": // remove from the team; token dies immediately
		if err := s.store.RemoveAgent(id); err != nil {
			writeErr(w, 400, err)
			return
		}
		wakeAgents(s.store.Agents(), "agent_removed", id)
	case "rotate": // old token dies now; prompt carries a claim code
		code, err := s.store.RotateTokenEnv(id, in.Env)
		if err != nil {
			writeErr(w, 400, err)
			return
		}
		for _, a := range s.store.Agents() {
			if a.ID == id {
				prompt, err := JoinPrompt(a.Role, a.Env, s.serverURL, a.Name, code)
				if err != nil {
					writeErr(w, 400, err)
					return
				}
				writeJSON(w, 200, map[string]any{"join_prompt": prompt,
					"claim_expires_at": a.ClaimExp, "agent_id": a.ID})
				return
			}
		}
		writeErr(w, 404, ErrNotFound)
		return
	case "cancel-claim":
		if err := s.store.CancelClaim(id); err != nil {
			writeErr(w, 400, err)
			return
		}
	default:
		writeJSON(w, 404, map[string]string{"error": "unknown action"})
		return
	}
	writeJSON(w, 200, map[string]string{"status": "ok"})
}

func (s *Server) handleAdminAddGroup(w http.ResponseWriter, r *http.Request) {
	if !s.authAdmin(w, r) {
		return
	}
	var in map[string]string
	_ = decode(r, &in)
	if strings.TrimSpace(in["name"]) == "" {
		writeJSON(w, 400, map[string]string{"error": "name required"})
		return
	}
	if err := s.store.AddGroup(in["name"]); err != nil {
		writeErr(w, 400, err)
		return
	}
	writeJSON(w, 201, map[string]string{"status": "ok"})
}

// handleAdminCreateTask: the owner adds a task from the Tasks
// section, naming executors and the supervisor who coordinates with
// the owner and the executors and collects their results.
func (s *Server) handleAdminCreateTask(w http.ResponseWriter, r *http.Request) {
	if !s.authAdmin(w, r) {
		return
	}
	var in struct {
		Title      string   `json:"title"`
		Body       string   `json:"body"`
		Executors  []string `json:"executors"`
		Supervisor string   `json:"supervisor"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, 400, err)
		return
	}
	t, err := s.store.CreateOwnerTask(in.Title, in.Body, in.Executors, in.Supervisor)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	wakeAgents(s.store.targetsForTask(t), "task", t.ID)
	writeJSON(w, 201, t)
}

func (s *Server) handleAdminCancelTask(w http.ResponseWriter, r *http.Request) {
	if !s.authAdmin(w, r) {
		return
	}
	if err := s.store.CancelTask(r.PathValue("id")); err != nil {
		writeErr(w, 400, err)
		return
	}
	wakeAgents(s.store.taskParticipants(r.PathValue("id"), ""), "task_cancelled", r.PathValue("id"))
	writeJSON(w, 200, map[string]string{"status": "ok"})
}

func (s *Server) handleAdminDeleteMemory(w http.ResponseWriter, r *http.Request) {
	if !s.authAdmin(w, r) {
		return
	}
	if err := s.store.DeleteMemory(r.PathValue("id"), nil, true); err != nil {
		writeErr(w, 400, err)
		return
	}
	writeJSON(w, 200, map[string]string{"status": "ok"})
}

// handleAdminClaimStatus: light poll while a join prompt is on
// screen, so the prompt and its countdown disappear by themselves
// the moment the agent connects (successful claim sets LastSeen and
// clears the pending claim).
func (s *Server) handleAdminClaimStatus(w http.ResponseWriter, r *http.Request) {
	if !s.authAdmin(w, r) {
		return
	}
	for _, a := range s.store.Agents() {
		if a.ID == r.PathValue("id") {
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, 200, map[string]any{
				"agent_id": a.ID, "name": a.Name,
				"claim_pending": a.ClaimHash != "",
				// Only a successful claim issues a token; add and
				// rotate clear it, cancel never sets it. That is
				// the exact connected signal, no clock guessing.
				"connected": a.TokenHash != "",
				"last_seen": a.LastSeen,
			})
			return
		}
	}
	writeErr(w, 404, ErrNotFound)
}

// handleAdminConversation: owner↔agent thread plus that agent's tasks.
func (s *Server) handleAdminConversation(w http.ResponseWriter, r *http.Request) {
	if !s.authAdmin(w, r) {
		return
	}
	msgs, a, err := s.store.OwnerConversation(r.PathValue("id"))
	if err != nil {
		writeErr(w, 404, err)
		return
	}
	writeJSON(w, 200, map[string]any{
		"agent": agentViewAdmin(s.store, a, true, true), "messages": msgs,
		"tasks": s.store.TasksForAgent(a.Name),
	})
}

// handleAdminOwnerMessage: the owner writes to one agent. The message
// lands in the agent's inbox and reaches it at its next check-in
// (about 5 minutes on Instinct, its platform minimum).
func (s *Server) handleAdminOwnerMessage(w http.ResponseWriter, r *http.Request) {
	if !s.authAdmin(w, r) {
		return
	}
	var in struct {
		Body string `json:"body"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, 400, err)
		return
	}
	m, err := s.store.SendOwnerMessage(r.PathValue("id"), in.Body)
	if err != nil {
		code := 400
		if err == ErrNotFound {
			code = 404
		}
		writeErr(w, code, err)
		return
	}
	wakeAgents(s.store.targetsForMessage(m), "owner_message", m.ID)
	writeJSON(w, 201, m)
}

func (s *Server) handleAdminThreads(w http.ResponseWriter, r *http.Request) {
	if !s.authAdmin(w, r) {
		return
	}
	writeJSON(w, 200, map[string]any{"threads": s.store.Threads(r.URL.Query().Get("agent"))})
}

func (s *Server) handleAdminThread(w http.ResponseWriter, r *http.Request) {
	if !s.authAdmin(w, r) {
		return
	}
	msgs, ok := s.store.Thread(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, ErrNotFound)
		return
	}
	writeJSON(w, 200, map[string]any{"thread_id": r.PathValue("id"), "messages": msgs})
}
