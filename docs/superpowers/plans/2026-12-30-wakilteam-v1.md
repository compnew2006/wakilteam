# WakilTeam v1 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** One Go binary + one data file: a maestro leads members (capabilities or general) in groups, with per-agent tokens, tasks, agent-to-agent messages, presence, team memory, wake layers, per-environment join prompts, and an embedded owner control page.

**Architecture:** Standard-library-only Go. All state in one JSON data file written atomically under a mutex; in-memory indexes rebuilt on load. HTTP JSON API with bearer tokens; owner control page embedded via `go:embed`; signed webhooks + long-poll for wake; scheduled check-in inside each agent account is the wake guarantee, taught by the generated join prompt.

**Tech Stack:** Go 1.26, stdlib only (`net/http`, `crypto/*`, `encoding/json`, `embed`). No external modules.

**Spec:** `docs/superpowers/specs/2026-12-30-wakilteam-design.md`

## Global Constraints

- One binary, one data file, no member installs, no external database.
- Code and docs in English, MIT licence, no secrets or owner quotes in the repo.
- HTTPS + instructions in v1, no MCP endpoint.
- Untagged task: any free member. Tagged task: matching capability or general member.
- One claimed task per member at a time.
- Maestro may return finished work for repair; blocked goes to the maestro first.
- Scheduled check-in cadence: every 5 minutes on Instinct (its
  platform minimum, owner fact 2026-12-30); Muse/generic accounts
  use the cadence their scheduling budget allows.
- Tokens shown once, stored as SHA-256 hashes, rotatable, revocable.
- Sensitive actions (money, passwords, publishing, final deletion, permissions) stop at the owner — stated in join prompts.

## Review Focus

- Token of a removed agent must stop working immediately, including long-poll.
- Two members claiming the same open task: exactly one wins.
- A member must never read another member's private memory or messages.
- Data file must survive kill -9 mid-write (atomic rename, no torn JSON).
- Webhook wake must not leak task bodies to an unverified URL (signed, minimal payload).

---

### Task 1: Store, agents, groups, auth

**Files:** Create `go.mod`, `store.go`, `auth.go`, `store_test.go`
**Interfaces:** `OpenStore(path) (*Store, error)`; `Store.AddAgent(name, role string, caps []string, general bool, env string) (*Agent, string, error)` returns agent + one-time token; `Store.Auth(token) (*Agent, bool)`; `Store.RotateToken(id) (string, error)`; `Store.RemoveAgent(id) error`; groups: `AddGroup`, `SetAgentGroups(id, []string)`, `RemoveFromGroup(id, group)`.

- [ ] Write failing tests: token auth round-trip, hash-only storage, rotate invalidates old, remove invalidates, persistence reload, group move keeps token.
- [ ] Implement; run `go test ./...`; commit.

### Task 2: Tasks and presence

**Files:** Create `tasks.go`, `tasks_test.go`
**Interfaces:** `CreateTask(by *Agent, title, body, tag, assignee, group string) (*Task, error)`; `Claim(taskID, agentID) error` (one winner, one claimed per member, tag/group eligibility); `Finish(taskID, agentID, state, result string) error`; `ReplyTask`; `ReturnForRepair` (maestro); `Inbox(agent) []Task`; `SetPresence(agentID, state)`; claim silence deadline returns task to open.

- [ ] Write failing tests: named assign, open claim race, tag eligibility (match/general yes, other capability no), group-targeted claim, one-task limit, done saves team memory, blocked visible to maestro, repair return, stale claim reopen.
- [ ] Implement; tests pass; commit.

### Task 3: Messages and memory

**Files:** Create `messages.go`, `memory.go`, `messages_test.go`, `memory_test.go`
**Interfaces:** `SendMessage(from *Agent, toAgent, toGroup string, team bool, body string)`; `Threads(agent)`; `ReplyMessage`; `Remember(agent, scope, group, text)`; `SearchMemory(agent, q)` scope-filtered token search; `DeleteMemory(id, by)`.

- [ ] Write failing tests: direct/group/team delivery, reply thread, private memory isolation, group memory visibility, team search, delete by author/owner only.
- [ ] Implement; tests pass; commit.

### Task 4: HTTP API, wake, long-poll

**Files:** Create `api.go`, `wake.go`, `api_test.go`
**Interfaces:** routes `POST /tasks`, `GET /inbox`, `POST /tasks/{id}/claim|done|blocked|failed|reply|return`, `POST /presence`, `GET /team`, `GET /healthz`, `POST/GET /messages`, `POST /messages/{id}/reply`, `POST/GET /memory`, `GET /memory/search`, `DELETE /memory/{id}`, `GET /wait?since=` long-poll; webhook POST with `X-WakilTeam-Signature: sha256=…` minimal payload on task/message arrival.

- [ ] Write failing tests: auth required, maestro-only task create, end-to-end task over HTTP, long-poll wakes on new task, webhook signed and minimal.
- [ ] Implement; tests pass; commit.

### Task 5: Prompt generator

**Files:** Create `prompt.go`, `prompt_test.go`, templates under `prompts/`
**Interfaces:** `JoinPrompt(role, env, serverURL, name, token string) (string, error)` for env `Muse|instinct|generic`; CLI `wakilteam prompt …` reads store.

- [ ] Write failing tests: each env prompt contains server, name, token, check-in wording for that env (Instinct: every 5 minutes as platform minimum, no faster wake promised; Muse: account-budget cadence), sensitive-action rule, no other agent's token.
- [ ] Implement; tests pass; commit.

### Task 6: Owner control page + main + docs

**Files:** Create `web.go`, `web.html` (embedded), `main.go`, `README.md`, `LICENSE`, `.github/workflows/ci.yml`, `deploy/` (systemd unit, watchdog script, nginx snippet)
**Interfaces:** admin-token login (cookie, HttpOnly); page lists agents (name, role, caps/general, state, last seen, current task, groups), add agent (shows join prompt once), move/remove from group, remove from team, rotate token, tasks by state + cancel, recent threads, memories + delete. CLI: `wakilteam serve --addr --data --admin-token-file`, `wakilteam prompt`.

- [ ] Write failing tests: admin auth gate, add agent returns prompt once, remove agent kills token, move group.
- [ ] Implement; full `go test ./...` + `go vet`; README with 10-minute setup; commit.

### Task 7: Publish and host

- [ ] Create public repo `compnew2006/wakilteam`, push main, CI green.
- [ ] the production server: isolated user + systemd + watchdog cron + new subdomain with HTTPS; existing services untouched; stop/rollback documented.
- [ ] Live check: health, control page, dummy maestro+member end-to-end task/message/memory, then delete dummies and their secrets. No real member invited.
