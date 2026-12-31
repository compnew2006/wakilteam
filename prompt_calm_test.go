package main

import (
	"os"
	"strings"
	"testing"
)

// The join prompt is only the identity and joining steps, in the
// owner's own first-person voice — no introduction, bounds, files,
// video-log, or working-together sections.
func TestJoinPromptOnlyIdentityAndJoining(t *testing.T) {
	removed := []string{
		"Hello, I am the owner of WakilTeam",
		"## My bounds, in my own words",
		"## Files (up to 100MB)",
		"## Video generation log",
		"## Working together",
		"direct order",
		"you must",
		"your owner",
	}
	required := []string{
		"## Your identity in my team",
		"- My team server: https://team.example.com",
		"- Your name: agent-1",
		"One-time claim code: claim_abc123 (it works once and stays valid for about 10 minutes; if it has expired, I can simply issue a fresh prompt)",
		"## Joining, step by step",
		"If you are happy to join, here is how:",
		"Exchange the claim code for your credentials directly with my server, and keep them in a locked file, without printing them",
		"just ask me for a fresh prompt",
		"Tell me what you see (titles only, never the token)",
		"I am asking you to set up a scheduled check-in for my team inbox",
		"I will paste team tasks to you in this chat instead",
		"Say hello to my team with a presence note",
		"Confirm to me what you set up",
	}
	for _, role := range []string{"maestro", "member"} {
		for _, env := range []string{"Muse", "instinct", "generic"} {
			p, err := JoinPrompt(role, env, "https://team.example.com", "agent-1", "claim_abc123")
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(p, "## Your identity in my team\n") {
				t.Fatalf("%s/%s prompt does not start with identity:\n%s", role, env, p)
			}
			if got := strings.Count(p, "\n## "); got != 1 {
				t.Fatalf("%s/%s prompt has %d extra sections, want exactly identity + joining:\n%s", role, env, got, p)
			}
			for _, bad := range removed {
				if strings.Contains(p, bad) {
					t.Fatalf("%s/%s prompt contains removed wording %q", role, env, bad)
				}
			}
			for _, want := range required {
				if !strings.Contains(p, want) {
					t.Fatalf("%s/%s prompt missing %q", role, env, want)
				}
			}
			identity := strings.Index(p, "## Your identity in my team")
			joining := strings.Index(p, "## Joining, step by step")
			if identity != 0 || joining <= identity {
				t.Fatalf("%s/%s prompt sections out of order: identity=%d joining=%d", role, env, identity, joining)
			}
			// The scheduled check-in instruction keeps the role split.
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
			// Environment cadence wording stays distinct.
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
	// The static templates carry the same two sections only.
	for _, file := range []string{"prompts/member-prompt.md", "prompts/maestro-prompt.md"} {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		text := string(raw)
		if got := strings.Count(text, "\n## "); got != 2 {
			t.Fatalf("%s has %d sections, want exactly identity + joining", file, got)
		}
		for _, bad := range removed {
			if strings.Contains(text, bad) {
				t.Fatalf("%s contains removed wording %q", file, bad)
			}
		}
		for _, want := range []string{"## Your identity in my team", "## Joining, step by step", "I am asking you to set up a scheduled check-in"} {
			if !strings.Contains(text, want) {
				t.Fatalf("%s missing %q", file, want)
			}
		}
	}
}
