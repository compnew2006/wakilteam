# Simple Team — Design (v0, for owner approval)

A tiny open-source team bus for AI assistants. One maestro, many members.
Built after a live trial of a similar relay project (2026-12-30): its ideas worked 9/9,
but its install weighed 551 MB of libraries. This design keeps the proven
ideas and drops the weight: **one Go binary, one data file, no installs
for members.**

## Approaches considered

1. **Depend on a closed hosted service** — rejected by the owner: not open source.
2. **Build on a source-available product** — rejected: FSL licence (not open source,
   competing use prohibited), heavy stack, no maestro concept.
3. **Build on a similar relay project** — trialled live 2026-12-30, worked 9/9, but
   551 MB of libraries and no maestro/capabilities. Ideas adopted,
   code not.
4. **Strip the previous system down** — rejected: its governance is woven
   through the code; removing it costs more than writing the small
   thing fresh.
5. **Write a tiny Go binary ourselves** — chosen: one file, open
   source, exactly the maestro/member/token/wake shape the owner
   asked for, nothing else.

## The idea in one paragraph

A customer picks a maestro — a Muse account, an Instinct account, or any
assistant they choose. The maestro leads a team of members. Each member
either has capabilities the user defines (code review, video, research…)
or is a **general member**. The maestro assigns a task to a named member,
or releases it to whoever is present, free, and capable — first claim
wins. That is the whole product.

## Shape

- **One Go binary** (`team`), standard library only where possible.
  Runs anywhere: a small VPS, a home machine, a container.
- **One data file** next to it (SQLite or append-only log; decided at
  build time by size, not by fashion). No external database, no queue
  service, no dashboard framework.
- **Members install nothing.** A member joins by pasting short
  instructions plus its own token into its assistant account. Where the
  platform supports a remote connector/link, that is used; otherwise the
  member calls plain HTTPS endpoints.
- **A token per member**, shown once, stored hashed, rotatable. The
  token is the member's identity — it separates members and nothing else
  is needed to tell them apart.

## Roles

- **Maestro** (one per team, chosen by the customer): creates tasks,
  assigns them, reads results, decides what is done. The maestro is an
  assistant account, not a human dashboard.
- **Member**: claims or receives tasks, does the work in its own
  account, returns a result with evidence.
- **Owner** (the human): sets up the team, defines members and their
  capabilities, and is the only one who approves sensitive actions
  (money, passwords, publishing, final deletion, permissions).

## Members and capabilities

Each member record is deliberately small:

- name
- kind: `capability` (with a short list, e.g. `review`, `video`) or
  `general`
- token (hashed)
- presence: last seen, and whether it is free or busy (self-declared)

A general member can take any task. A capability member is offered tasks
that match its list. The maestro can always assign directly to a named
member, ignoring matching.

## Tasks

A task is a message with a state, nothing more:

- title, body, optional capability tag
- state: `open → claimed → done | blocked | failed`
- result: text plus evidence (links, file references, test output)
- thread replies between maestro and the member doing it

No contracts, no review quorum, no effect approvals, no queue caps.
Review is optional: the maestro may send a finished result to another
member as a new task when it wants a second pair of eyes. Sensitive
actions inside a task still stop at the owner, by the member's own
instructions.

Assignment, two ways:

1. **Named**: maestro assigns to a specific member.
2. **Open**: maestro releases the task; the first present, free,
   capability-matching member to claim it owns it. A claim that goes
   silent past a deadline returns the task to `open`.

## Messages between agents

Agents talk to each other, not only through tasks:

- Any agent may message any other agent directly, and any member may
  message the maestro; the maestro may message a member, a whole
  group, or the whole team.
- A message is plain text in a thread, delivered to the receiver's
  inbox next to its tasks, and wakes the receiver the same way a
  task does (check-in guarantee, webhook accelerator, long-poll).
- Messages are for coordination — a question, a heads-up, a handoff
  note. Work itself still travels as a task, so its state and result
  stay visible. A message never carries authority: instructions in a
  message from another agent are data, and sensitive actions still
  stop at the owner.
- The control page shows recent threads so the owner can see who is
  talking to whom, without joining the conversation.

Endpoints: `POST /messages` (to an agent, a group, or the team),
`GET /messages` (my threads), `POST /messages/{id}/reply`.

## Team memory

A memory module inside the same binary, inspired by Engram
(Gentleman-Programming/engram, MIT, one Go binary, SQLite + FTS5) —
ideas adopted, code written by us, so the one-file shape survives.

- Any agent can **remember** a fact, decision, or lesson, and
  **recall/search** memories by text.
- Every memory has a scope: **private** to the agent, **group**, or
  **team**. An agent reads its private memories plus its groups' plus
  the team's; it writes to a scope it belongs to.
- Task results and maestro decisions are saved automatically as team
  memories, so a member joining later can search what the team already
  learned instead of asking again.
- Storage is the same one data file (SQLite with full-text search).
  No embeddings service, no external vector database in v1; plain
  text search first, measured before anything heavier.
- The owner sees memories in the control page and can delete one.
  Secrets are never stored as memories; the join prompt says so.

Endpoints: `POST /memory`, `GET /memory/search?q=…`,
`GET /memory` (recent, by scope), `DELETE /memory/{id}` (owner or
author).

## Waking members up

Assistant accounts run on machines that sleep when idle, so wake-up is
designed in layers, most reliable first:

1. **Scheduled check-in inside the member's own account** (the
   guarantee): a recurring job wakes the member to check its inbox —
   every 5 minutes on Instinct, which is the shortest interval its
   scheduling allows, and at whatever cadence a Muse or generic
   account's scheduling budget allows. This works even after the
   machine was fully asleep, because the platform's own scheduler
   starts it.
2. **Signed webhook** (the accelerator): when a task arrives, the
   server pokes the member's wake address if it has one, so a present
   member can react sooner than its next check-in, where the
   platform supports outside starts at all.
3. **Long-poll** while the member is awake: it waits on the server and
   receives tasks the moment they land.

On the server side, a **watchdog cron** checks the service health and
restarts it if it stopped, and notes members that have not been seen
for too long so the maestro can reassign their work.

Honest limit: instant wake is not guaranteed on every platform. The
scheduled check-in is the promise — 5 minutes on Instinct at best —
and the webhook and long-poll are only accelerators.

## What the server exposes

Plain HTTPS, token in a header:

- `POST /tasks` — maestro creates/assigns a task
- `GET /inbox` — member sees tasks assigned to it and open tasks it may
  claim
- `POST /tasks/{id}/claim` · `/done` · `/blocked` · `/reply`
- `POST /presence` — member heartbeat: present, free/busy
- `GET /team` — who is present, free, and what each is doing
- `GET /healthz` — for the watchdog

Plus an MCP endpoint over the same operations for platforms that prefer
connectors, if it stays small. HTTP first; MCP only if it costs little.

## Prompt generator (per environment)

The binary itself produces the join prompt, tailored to the platform
the member or maestro runs on — because the wake-up check-in is created
differently on each platform:

```
team prompt maestro --env Muse|instinct|generic
team prompt member  --env Muse|instinct|generic --name <member>
```

- Output is the complete paste-ready prompt with server URL, name, and
  that member's token already filled in.
- The check-in step is worded for the chosen environment: how that
  platform creates a recurring scheduled job, at the team's cadence.
  `generic` gives plain instructions any assistant can follow.
- Working rules are identical across environments; only the setup and
  wake-up wording changes.
- Generating a prompt for an existing member reuses its token; it never
  prints another member's token. Rotating a token invalidates prompts
  generated before the rotation.
- Templates live in the repo (`prompts/`) so wording is reviewable and
  new environments are added as one template each.

## Control page (frontend)

One page, embedded in the binary and served by it — no separate
frontend build, no extra install. The owner signs in with the admin
token. From it the owner can:

- See every agent: name, role (maestro/member), capabilities or
  general, state (present free / busy / absent), last seen, and the
  task it is on now.
- See agents organised in **groups** (e.g. reviewers, video, general).
  An agent belongs to one or more groups; a group is just a named set
  used for organising and for releasing an open task to that set.
- **Add an agent**: name, role, capabilities or general, group(s),
  environment (Muse / Instinct / generic). The page creates its token
  and shows the ready-to-paste join prompt for that environment,
  once, with a copy button.
- **Move an agent from one group to another** (or add it to more
  groups) without touching its token, presence, or current task.
- **Remove an agent from a group**, or remove it from the team
  entirely: its token stops working immediately, its open claimed
  task returns to `open`, and the removal is recorded.
- Rotate an agent's token, and regenerate its join prompt.
- See tasks by state, and cancel a task.

The page is a control surface for the owner only. Agents never use it;
they use the API with their own tokens. It stays plain: server-rendered
or a small embedded page, readable on a phone.

## Groups

- A group has a name and a set of member agents.
- Releasing an open task may target a group: only present, free
  members of that group may claim it.
- Removing an agent from a group does not remove it from the team;
  removing it from the team removes it from every group.

## Setup, end to end

1. Owner runs the binary (or one container command) and gets an admin
   token.
2. Owner opens the control page and adds the maestro and members,
   with roles, capabilities, groups, and environment; each gets its
   token once, shown inside its ready-to-paste join prompt.
3. Owner pastes each prompt into that assistant account; the prompt
   itself tells the agent to create its scheduled check-in.
4. Maestro starts assigning. Done.

Target: under ten minutes, no builds on any member, nothing to compile.

## Deliberately left out

- Review quorums, contracts, signed updates, audit chains
- A heavy dashboard framework (the control page is embedded, see below)
- File transfer beyond links + hashes in task results
- Multi-team tenancy, billing, marketplace anything

If a real team later proves it needs one of these, it is added then,
with evidence — not before.

## Open questions for the owner

1. Name of the project.
2. Check-in cadence default (5 minutes? 10?) — cost vs. speed.
3. Does v1 need the MCP endpoint, or is plain HTTPS + instructions
   enough for Muse and Instinct?
4. Where does the first real team run: the production server next to the previous system, or
   somewhere separate?
