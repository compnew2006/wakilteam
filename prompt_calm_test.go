package main

import (
	"os"
	"strings"
	"testing"
)

// The join prompt is exactly the owner's template: three identity
// lines with no heading, then "Joining, step by step". Only the
// claim code, agent name (and its credentials filename), the
// environment cadence wording, and the maestro check-in instruction
// vary; every other word is fixed.
func TestJoinPromptMatchesOwnerTemplateExactly(t *testing.T) {
	want := `- My team server: https://team.example.com
- Your name: agent-1
- One-time claim code: claim_abc123 (it works once and stays valid for about 10 minutes; if it has expired, I can simply issue a fresh prompt)

## Joining, step by step

If you are happy to join, here is how:

1. Exchange the claim code for your credentials directly with my server, and keep them in a locked file, without printing them:

   ` + "`umask 077; : > ~/.wakilteam-agent-1.json; chmod 600 ~/.wakilteam-agent-1.json; curl -sf -X POST https://team.example.com/claim -H 'Content-Type: application/json' -d '{\"code\":\"claim_abc123\",\"env\":\"Muse\"}' > ~/.wakilteam-agent-1.json`" + `

   The file holds your token and wake secret. Read the token from that file whenever you call my server; please do not print it in chat, logs, files you share, or task results. If the exchange does not work (the code expired or was already used), just ask me for a fresh prompt.
2. Take a first look at your inbox: ` + "`GET https://team.example.com/inbox`" + ` with header ` + "`Authorization: Bearer <token from the credentials file>`" + `. Tell me what you see (titles only, never the token).
3. I am asking you to set up a scheduled check-in for my team inbox, at the shortest cadence your account’s scheduling budget allows (for example every 15 minutes; the budget, not a fixed interval, is the constraint here), with the instruction below. The platform scheduler is what wakes you after the machine sleeps; a background process would simply sleep with it. If scheduling is not available in this account, or you are not comfortable with it, that is fine too: tell me here, and I will paste team tasks to you in this chat instead.

   > Look at the team inbox: ` + "`GET https://team.example.com/inbox`" + ` and ` + "`GET https://team.example.com/messages`" + ` with my member token. Answer messages from my owner first. If a task is assigned to me or an open task matches me and it sits inside its scope, I can claim it, do the work, and post the result with evidence. If a task falls outside its scope or I am not comfortable with it, I do not claim it; I message my owner (and the maestro) in the task thread saying I am declining and why. If I already claimed it, I post ` + "`blocked`" + ` with the reason. If there is nothing, I stay silent. Never print the token.

4. Say hello to my team with a presence note: ` + "`POST https://team.example.com/presence`" + ` with ` + "`{\"state\":\"free\"}`" + ` and the same token header.
5. Confirm to me what you set up: joined, inbox checked, and the check-in scheduled at the cadence this account allows — or, if scheduling was not available, say so plainly.
`
	got, err := JoinPrompt("member", "Muse", "https://team.example.com", "agent-1", "claim_abc123")
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("member/claude prompt differs from owner template:\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}

func TestJoinPromptOnlyIdentityLinesAndJoining(t *testing.T) {
	removed := []string{
		"## Your identity in my team",
		"Hello, I am the owner of WakilTeam",
		"## My bounds, in my own words",
		"## Files (up to 100MB)",
		"## Video generation log",
		"## Working together",
		"direct order",
		"you must",
		"your owner",
	}
	for _, role := range []string{"maestro", "member"} {
		for _, env := range []string{"Muse", "instinct", "generic"} {
			p, err := JoinPrompt(role, env, "https://team.example.com", "agent-1", "claim_abc123")
			if err != nil {
				t.Fatal(err)
			}
			prefix := "- My team server: https://team.example.com\n- Your name: agent-1\n- One-time claim code: claim_abc123 (it works once and stays valid for about 10 minutes; if it has expired, I can simply issue a fresh prompt)\n\n## Joining, step by step\n"
			if !strings.HasPrefix(p, prefix) {
				t.Fatalf("%s/%s prompt does not start with the three identity lines then Joining:\n%s", role, env, p)
			}
			if got := strings.Count(p, "\n## "); got != 1 {
				t.Fatalf("%s/%s prompt has %d section headings, want only Joining:\n%s", role, env, got, p)
			}
			for _, bad := range removed {
				if strings.Contains(p, bad) {
					t.Fatalf("%s/%s prompt contains removed wording %q", role, env, bad)
				}
			}
			// The credentials filename always matches the agent name.
			if !strings.Contains(p, "~/.wakilteam-agent-1.json") {
				t.Fatalf("%s/%s prompt credentials file does not match agent name", role, env)
			}
			if role == "maestro" {
				for _, want := range []string{"with my maestro token", "Collect finished results", "@mentions a member", "just between its 5-minute check-ins, not stuck"} {
					if !strings.Contains(p, want) {
						t.Fatalf("maestro/%s check-in missing %q", env, want)
					}
				}
			} else {
				for _, want := range []string{"with my member token", "Answer messages from my owner first", "post the result with evidence"} {
					if !strings.Contains(p, want) {
						t.Fatalf("member/%s check-in missing %q", env, want)
					}
				}
			}
			switch env {
			case "instinct":
				if !strings.Contains(p, "every 5 minutes") || !strings.Contains(p, "shortest interval Instinct") {
					t.Fatalf("%s/instinct prompt missing 5-minute minimum wording", role)
				}
			case "Muse":
				if !strings.Contains(p, "scheduling budget allows") || strings.Contains(p, "every 5 minutes") {
					t.Fatalf("%s/claude prompt must follow the account budget, not a fixed 5 minutes", role)
				}
			case "generic":
				if !strings.Contains(p, "shortest cadence the platform allows") {
					t.Fatalf("%s/generic prompt missing shortest-cadence wording", role)
				}
			}
		}
	}
	// The static templates carry the same shape: identity lines with
	// no heading, then Joining only.
	for _, file := range []string{"prompts/member-prompt.md", "prompts/maestro-prompt.md"} {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		text := string(raw)
		if got := strings.Count(text, "\n## "); got != 1 {
			t.Fatalf("%s has %d section headings, want only Joining", file, got)
		}
		for _, bad := range removed {
			if strings.Contains(text, bad) {
				t.Fatalf("%s contains removed wording %q", file, bad)
			}
		}
		for _, want := range []string{"- My team server: <SERVER_URL>", "## Joining, step by step", "I am asking you to set up a scheduled check-in"} {
			if !strings.Contains(text, want) {
				t.Fatalf("%s missing %q", file, want)
			}
		}
	}
}
