package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// File transfer: up to 100MB between agents, maestro, and owner.
// Blobs live in a files/ directory beside the data file; metadata in
// the data file. Downloads only for the addressed recipient (agent,
// group members, team, uploader, owner). Files expire after 7 days.
const MaxFileBytes = 100 * 1024 * 1024
const fileQuotaBytes = 2 * 1024 * 1024 * 1024 // total active storage
const fileTTL = 7 * 24 * time.Hour

type FileMeta struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Size        int64     `json:"size"`
	SHA256      string    `json:"sha256"`
	ContentType string    `json:"content_type"`
	From        string    `json:"from"` // agent name or owner
	FromOwner   bool      `json:"from_owner,omitempty"`
	ToAgent     string    `json:"to_agent,omitempty"`
	ToGroup     string    `json:"to_group,omitempty"`
	Team        bool      `json:"team,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	ExpiresAt   time.Time `json:"expires_at"`
}

func (s *Store) filesDir() string {
	return filepath.Join(dataDir(s.path), "files")
}

func (s *Store) filePath(id string) string {
	return filepath.Join(s.filesDir(), filepath.Base(id))
}

var blockedExts = map[string]bool{
	".exe": true, ".dll": true, ".so": true, ".dylib": true, ".com": true,
	".scr": true, ".msi": true, ".bat": true, ".cmd": true, ".ps1": true,
	".sh": true, ".bash": true, ".zsh": true, ".jar": true, ".app": true,
	".deb": true, ".rpm": true, ".bin": true, ".run": true,
	".py": true, ".js": true, ".vbs": true, ".apk": true, ".dmg": true,
	".pkg": true, ".wasm": true, ".hta": true, ".lnk": true, ".php": true,
	".rb": true, ".pl": true, ".psm1": true, ".cpl": true, ".inf": true,
}

func cleanFileName(name string) (string, error) {
	name = filepath.Base(strings.TrimSpace(name))
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\:\n\r") ||
		strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") {
		return "", errors.New("bad file name")
	}
	if blockedExts[strings.ToLower(filepath.Ext(name))] {
		return "", errors.New("executable files are not accepted")
	}
	return name, nil
}

func looksExecutable(head []byte) bool {
	if len(head) >= 2 && head[0] == 'M' && head[1] == 'Z' {
		return true // PE/Windows
	}
	if len(head) >= 4 && head[0] == 0x7f && string(head[1:4]) == "ELF" {
		return true
	}
	if len(head) >= 4 {
		magic := head[:4]
		for _, m := range [][]byte{{0xfe, 0xed, 0xfa, 0xce}, {0xce, 0xfa, 0xed, 0xfe}, {0xfe, 0xed, 0xfa, 0xcf}, {0xcf, 0xfa, 0xed, 0xfe}, {0xca, 0xfe, 0xba, 0xbe}} {
			match := true
			for i := range m {
				if magic[i] != m[i] {
					match = false
				}
			}
			if match {
				return true // Mach-O / Java class
			}
		}
	}
	if len(head) >= 2 && string(head[:2]) == "#!" {
		return true // script
	}
	return false
}

// cleanupExpiredLocked removes expired file metadata and blobs.
func (s *Store) cleanupExpiredLocked() {
	now := time.Now().UTC()
	out := s.d.Files[:0]
	for _, f := range s.d.Files {
		if now.After(f.ExpiresAt) {
			_ = os.Remove(s.filePath(f.ID))
			continue
		}
		out = append(out, f)
	}
	s.d.Files = out
}

func (s *Store) activeFileBytesLocked() int64 {
	var n int64
	for _, f := range s.d.Files {
		n += f.Size
	}
	return n
}

// SaveFile streams r to disk (never fully in memory, never holding the
// store lock while reading the network), enforcing the 100MB cap,
// quotas, recipient rules, and executable refusal.
func (s *Store) SaveFile(from string, fromOwner bool, toAgent, toGroup string, team bool, name string, r io.Reader) (*FileMeta, error) {
	clean, err := cleanFileName(name)
	if err != nil {
		return nil, err
	}
	targets := 0
	for _, set := range []bool{toAgent != "", toGroup != "", team} {
		if set {
			targets++
		}
	}
	if targets > 1 {
		return nil, errors.New("choose one recipient: to_agent, to_group, or team")
	}
	// Validate recipient under the lock, then stream unlocked.
	s.mu.Lock()
	s.cleanupExpiredLocked()
	var sender *Agent
	if !fromOwner {
		sender = s.agentByNameLocked(from)
		if sender == nil {
			s.mu.Unlock()
			return nil, errors.New("sender not found")
		}
	}
	if toAgent != "" && s.agentByNameLocked(toAgent) == nil {
		s.mu.Unlock()
		return nil, errors.New("recipient not found")
	}
	if toGroup != "" {
		found := false
		for _, g := range s.d.Groups {
			if g == toGroup {
				found = true
			}
		}
		if !found {
			s.mu.Unlock()
			return nil, errors.New("group not found")
		}
		if !fromOwner && sender.Role != "maestro" && !inGroup(sender, toGroup) {
			s.mu.Unlock()
			return nil, errors.New("not a member of that group")
		}
	}
	if targets == 0 && !fromOwner {
		s.mu.Unlock()
		return nil, errors.New("recipient required: to_agent, to_group, or team")
	}
	s.mu.Unlock()

	if err := os.MkdirAll(s.filesDir(), 0o700); err != nil {
		return nil, err
	}
	tmpFile, err := os.CreateTemp(s.filesDir(), "upload-*.tmp")
	if err != nil {
		return nil, err
	}
	tmp := tmpFile.Name()
	_ = tmpFile.Chmod(0o600)
	h := sha256.New()
	head := make([]byte, 512)
	nHead, _ := io.ReadFull(r, head)
	head = head[:nHead]
	if looksExecutable(head) {
		tmpFile.Close()
		_ = os.Remove(tmp)
		return nil, errors.New("executable files are not accepted")
	}
	written, err := io.Copy(io.MultiWriter(tmpFile, h), io.MultiReader(bytes.NewReader(head), io.LimitReader(r, MaxFileBytes+1-int64(nHead))))
	if err == nil && written > MaxFileBytes {
		err = fmt.Errorf("file too large: limit is 100MB")
	}
	if cerr := tmpFile.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(tmp)
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.cleanupExpiredLocked()
	var mine int64
	for _, f := range s.d.Files {
		if f.From == from {
			mine += f.Size
		}
	}
	if s.activeFileBytesLocked()+written > fileQuotaBytes || mine+written > fileQuotaBytes/4 {
		_ = os.Remove(tmp)
		return nil, errors.New("team file storage quota reached")
	}
	id := s.nextID("file")
	if err := os.Rename(tmp, s.filePath(id)); err != nil {
		_ = os.Remove(tmp)
		return nil, err
	}
	ct := mime.TypeByExtension(strings.ToLower(filepath.Ext(clean)))
	if ct == "" {
		ct = http.DetectContentType(head)
	}
	now := time.Now().UTC()
	meta := &FileMeta{
		ID: id, Name: clean, Size: written, SHA256: hex.EncodeToString(h.Sum(nil)),
		ContentType: ct, From: from, FromOwner: fromOwner, ToAgent: toAgent,
		ToGroup: toGroup, Team: team, CreatedAt: now, ExpiresAt: now.Add(fileTTL),
	}
	s.d.Files = append(s.d.Files, meta)
	note := fmt.Sprintf("📎 %s (%d bytes, sha256 %s) — download: GET /files/%s", clean, written, meta.SHA256, id)
	msgCount := len(s.d.Messages)
	if fromOwner && toAgent != "" {
		s.appendOwnerMessageLocked(toAgent, note)
	} else if !fromOwner {
		m := &Message{ID: s.nextID("msg"), From: from, ToAgent: toAgent, ToGroup: toGroup, Team: team, Body: note, At: now}
		m.ThreadID = m.ID
		s.d.Messages = append(s.d.Messages, m)
	}
	if err := s.saveLocked(); err != nil {
		s.d.Files = s.d.Files[:len(s.d.Files)-1]
		s.d.Messages = s.d.Messages[:msgCount]
		_ = os.Remove(s.filePath(id))
		return nil, err
	}
	cp := *meta
	return &cp, nil
}

func fileVisibleTo(f *FileMeta, a *Agent) bool {
	if a == nil {
		return false
	}
	if f.From == a.Name || f.ToAgent == a.Name {
		return true
	}
	if !a.CreatedAt.IsZero() && f.CreatedAt.Before(a.CreatedAt) {
		return false
	}
	return f.Team || (f.ToGroup != "" && inGroup(a, f.ToGroup))
}

func (s *Store) FilesFor(a *Agent) []*FileMeta {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cleanupExpiredLocked()
	var out []*FileMeta
	for _, f := range s.d.Files {
		if fileVisibleTo(f, a) {
			cp := *f
			out = append(out, &cp)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

func (s *Store) AllFiles() []*FileMeta {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cleanupExpiredLocked()
	out := make([]*FileMeta, 0, len(s.d.Files))
	for _, f := range s.d.Files {
		cp := *f
		out = append(out, &cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

// OpenFile returns metadata and blob path if a (nil = owner) may download.
func (s *Store) OpenFile(id string, a *Agent, owner bool) (*FileMeta, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cleanupExpiredLocked()
	for _, f := range s.d.Files {
		if f.ID == id {
			if !owner && !fileVisibleTo(f, a) {
				return nil, "", ErrNotFound // do not leak existence
			}
			cp := *f
			return &cp, s.filePath(id), nil
		}
	}
	return nil, "", ErrNotFound
}

func (s *Store) DeleteFile(id string, a *Agent, owner bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, f := range s.d.Files {
		if f.ID == id {
			if !owner && (a == nil || f.From != a.Name) {
				return ErrNotFound
			}
			_ = os.Remove(s.filePath(id))
			s.d.Files = append(s.d.Files[:i], s.d.Files[i+1:]...)
			return s.saveLocked()
		}
	}
	return ErrNotFound
}

// appendOwnerMessageLocked posts into the existing owner thread.
func (s *Store) appendOwnerMessageLocked(toAgent, body string) {
	threadID := ""
	for _, m := range s.d.Messages {
		if m.FromOwner && m.ToAgent == toAgent {
			threadID = m.ThreadID
			break
		}
	}
	m := &Message{ID: s.nextID("msg"), From: OwnerName, FromOwner: true, ToAgent: toAgent, Body: body, At: time.Now().UTC()}
	if threadID == "" {
		threadID = m.ID
	}
	m.ThreadID = threadID
	s.d.Messages = append(s.d.Messages, m)
}

// --- HTTP handlers ---

func (s *Server) handleUploadFile(w http.ResponseWriter, r *http.Request) {
	a := s.authAgent(w, r)
	if a == nil {
		return
	}
	q := r.URL.Query()
	team := q.Get("team") == "1" || q.Get("team") == "true"
	if team && a.Role != "maestro" {
		writeErr(w, 403, errors.New("only the maestro broadcasts to the team"))
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, MaxFileBytes+1024)
	meta, err := s.store.SaveFile(a.Name, false, q.Get("to_agent"), q.Get("to_group"), team, q.Get("name"), r.Body)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	wakeAgents(s.store.targetsForMessage(&Message{From: a.Name, ToAgent: meta.ToAgent, ToGroup: meta.ToGroup, Team: meta.Team}), "file", meta.ID)
	writeJSON(w, 201, meta)
}

func (s *Server) handleListFiles(w http.ResponseWriter, r *http.Request) {
	a := s.authAgent(w, r)
	if a == nil {
		return
	}
	writeJSON(w, 200, map[string]any{"files": s.store.FilesFor(a)})
}

func serveFile(w http.ResponseWriter, r *http.Request, meta *FileMeta, path string) {
	f, err := os.Open(path)
	if err != nil {
		writeErr(w, 404, ErrNotFound)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", meta.ContentType)
	w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(meta.Name))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-SHA256", meta.SHA256)
	http.ServeContent(w, r, meta.Name, meta.CreatedAt, f)
}

func (s *Server) handleDownloadFile(w http.ResponseWriter, r *http.Request) {
	a := s.authAgent(w, r)
	if a == nil {
		return
	}
	meta, path, err := s.store.OpenFile(r.PathValue("id"), a, false)
	if err != nil {
		writeErr(w, 404, err)
		return
	}
	serveFile(w, r, meta, path)
}

func (s *Server) handleDeleteFile(w http.ResponseWriter, r *http.Request) {
	a := s.authAgent(w, r)
	if a == nil {
		return
	}
	if err := s.store.DeleteFile(r.PathValue("id"), a, false); err != nil {
		writeErr(w, 400, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleAdminUploadFile(w http.ResponseWriter, r *http.Request) {
	if !s.authAdmin(w, r) {
		return
	}
	agents := s.store.Agents()
	var target *Agent
	for _, a := range agents {
		if a.ID == r.PathValue("id") {
			target = a
		}
	}
	if target == nil {
		writeErr(w, 404, ErrNotFound)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, MaxFileBytes+1024)
	meta, err := s.store.SaveFile(OwnerName, true, target.Name, "", false, r.URL.Query().Get("name"), r.Body)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	wakeAgents(s.store.targetsForMessage(&Message{From: OwnerName, ToAgent: target.Name}), "file", meta.ID)
	writeJSON(w, 201, meta)
}

func (s *Server) handleAdminDownloadFile(w http.ResponseWriter, r *http.Request) {
	if !s.authAdmin(w, r) {
		return
	}
	meta, path, err := s.store.OpenFile(r.PathValue("id"), nil, true)
	if err != nil {
		writeErr(w, 404, err)
		return
	}
	serveFile(w, r, meta, path)
}

func (s *Server) handleAdminDeleteFile(w http.ResponseWriter, r *http.Request) {
	if !s.authAdmin(w, r) {
		return
	}
	if err := s.store.DeleteFile(r.PathValue("id"), nil, true); err != nil {
		writeErr(w, 400, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}
