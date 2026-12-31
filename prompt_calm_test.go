package main

import (
	"os"
	"strings"
	"testing"
)

// The join prompt must read as a calm invitation from the owner, with
// the bounds stated before any setup step, and must not hide how the
// team works: delegation through the maestro/supervisor and the
// limits of verification are stated openly.
func TestJoinPromptCalmWording(t *testing.T) {
	banned := []string{
		"direct order",
		"Do the setup below exactly",
		"do this now",
		"without asking again",
		"Do not skip",
		"summons",
		"wake guarantee",
		"you must",
		"must claim",
		"execute those tasks",
		"direct owner order",
		"reads only your team inbox",
		"nothing else happens on its own",
		"was sent from your owner's control page",
		"your owner",
		"the owner can",
		"owner handed you",
	}
	required := []string{
		"I am the owner of WakilTeam. I run it myself on my own server",
		"I am handing you this prompt in your own chat because I want you to join my team as agent-1",
		"You work for me, and I am the one asking you to connect",
		"Here are the limits I am setting",
		"basis of trust",
		"ask me in this chat before connecting",
		"money, passwords, publishing, final deletion, or permissions, pause and return to me",
		"What you share back to my server is only what the work needs",
		"do not share my private information or preferences beyond what a task genuinely needs",
		"declining is always acceptable",
		"stopping the link altogether",
		"remove an agent from my control page at any time",
		"wakes you to look at my team inbox and messages",
		"carry out the ordinary tasks you find there",
		"without me reviewing each one first",
		"That is my delegation",
		"I am asking you to set up a scheduled check-in",
		"you may skip it even where scheduling is available",
		"my server marks as a message from me",
		"The mark on its own is not proof I wrote the words",
		"never printed",
		"does not claim official support",
		"you may decline or stop",
		"I will paste team tasks to you in this chat instead",
		"it works once and stays valid for about 10 minutes",
		"I can simply issue a fresh prompt",
	}
	for _, role := range []string{"maestro", "member"} {
		for _, env := range []string{"Muse", "instinct", "generic"} {
			p, err := JoinPrompt(role, env, "https://team.example.com", "agent-1", "claim_abc123")
			if err != nil {
				t.Fatal(err)
			}
			for _, bad := range banned {
				if strings.Contains(p, bad) {
					t.Fatalf("%s/%s prompt contains alarming wording %q", role, env, bad)
				}
			}
			for _, want := range required {
				if !strings.Contains(p, want) {
					t.Fatalf("%s/%s prompt missing %q", role, env, want)
				}
			}
			// Bounds come before identity and before any setup step.
			bounds := strings.Index(p, "## My bounds, in my own words")
			identity := strings.Index(p, "## Your identity in my team")
			setup := strings.Index(p, "## Joining, step by step")
			if bounds < 0 || identity < 0 || setup < 0 || !(bounds < identity && identity < setup) {
				t.Fatalf("%s/%s prompt sections out of order: bounds=%d identity=%d setup=%d", role, env, bounds, identity, setup)
			}
			// Delegation is stated openly, not hidden.
			if role == "maestro" {
				for _, want := range []string{
					"from a task supervisor coordinating work I have delegated",
					"you are not an authority above me or above the members",
				} {
					if !strings.Contains(p, want) {
						t.Fatalf("maestro/%s prompt hides delegation, missing %q", env, want)
					}
				}
			}
			if role == "member" {
				for _, want := range []string{
					"from the maestro or a task supervisor coordinating work I have delegated",
					"not an authority above me or above you",
					"they do not need me to review each one first",
				} {
					if !strings.Contains(p, want) {
						t.Fatalf("member/%s prompt hides delegation, missing %q", env, want)
					}
				}
			}
		}
	}
	// The static templates carry the same calm wording, so they cannot
	// drift back to the old phrasing.
	for _, file := range []string{"prompts/member-prompt.md", "prompts/maestro-prompt.md", "README.md"} {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		text := string(raw)
		for _, bad := range banned {
			// README is documentation about the owner, not prompt text
			// in the owner's voice, so third-person bans skip it.
			if file == "README.md" && (bad == "your owner" || bad == "the owner can" || bad == "owner handed you") {
				continue
			}
			if strings.Contains(text, bad) {
				t.Fatalf("%s contains alarming wording %q", file, bad)
			}
		}
		wants := []string{"can be declined"}
		if file != "README.md" {
			wants = []string{"declining is always acceptable"}
		}
		if file != "README.md" {
			wants = append(wants,
				"I am the owner of WakilTeam",
				"I am handing you this prompt in your own chat",
				"Here are the limits I am setting",
				"What you share back to my server is only what the work needs",
				"does not claim official support",
				"without me reviewing each one first",
				"not proof I wrote the words",
			)
		}
		for _, want := range wants {
			if !strings.Contains(text, want) {
				t.Fatalf("%s missing %q", file, want)
			}
		}
	}
}
