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
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; frame-ancestors 'none'")
	w.Header().Set("X-Frame-Options", "DENY")
	_, _ = w.Write(controlPage)
}

func (s *Server) handleAdminState(w http.ResponseWriter, r *http.Request) {
	if !s.authAdmin(w, r) {
		return
	}
	var agents []map[string]any
	for _, a := range s.store.Agents() {
		agents = append(agents, agentView(s.store, a))
	}
	writeJSON(w, 200, map[string]any{
		"agents": agents, "groups": s.store.Groups(),
		"tasks": s.store.Tasks(), "messages": s.store.RecentMessages(50),
		"memories": s.store.AllMemories(),
	})
}

func (s *Server) handleAdminAddAgent(w http.ResponseWriter, r *http.Request) {
	if !s.authAdmin(w, r) {
		return
	}
	var in struct {
		Name    string   `json:"name"`
		Role    string   `json:"role"`
		Caps    []string `json:"caps"`
		General bool     `json:"general"`
		Env     string   `json:"env"`
		Groups  []string `json:"groups"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, 400, err)
		return
	}
	if in.Env == "" {
		in.Env = "generic"
	}
	a, token, err := s.store.AddAgent(in.Name, in.Role, in.Caps, in.General, in.Env, in.Groups)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	prompt, err := JoinPrompt(a.Role, a.Env, s.serverURL, a.Name, token, a.WakeSecret)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	// The prompt (with the token) is shown once, here.
	writeJSON(w, 201, map[string]any{"agent": agentView(s.store, a), "join_prompt": prompt})
}

func (s *Server) handleAdminAgentAction(w http.ResponseWriter, r *http.Request) {
	if !s.authAdmin(w, r) {
		return
	}
	id, action := r.PathValue("id"), r.PathValue("action")
	var in struct {
		Groups []string `json:"groups"`
		Group  string   `json:"group"`
		Env    string   `json:"env"`
	}
	_ = decode(r, &in)
	switch action {
	case "groups": // move / set groups
		if err := s.store.SetAgentGroups(id, in.Groups); err != nil {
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
	case "rotate":
		token, err := s.store.RotateToken(id)
		if err != nil {
			writeErr(w, 400, err)
			return
		}
		for _, a := range s.store.Agents() {
			if a.ID == id {
				env := in.Env
				if env == "" {
					env = a.Env
				}
				prompt, err := JoinPrompt(a.Role, env, s.serverURL, a.Name, token, a.WakeSecret)
				if err != nil {
					writeErr(w, 400, err)
					return
				}
				writeJSON(w, 200, map[string]any{"join_prompt": prompt})
				return
			}
		}
		writeErr(w, 404, ErrNotFound)
		return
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

func (s *Server) handleAdminCancelTask(w http.ResponseWriter, r *http.Request) {
	if !s.authAdmin(w, r) {
		return
	}
	if err := s.store.CancelTask(r.PathValue("id")); err != nil {
		writeErr(w, 400, err)
		return
	}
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
