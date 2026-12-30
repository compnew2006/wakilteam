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
	}
	required := []string{
		"your owner handed you this prompt in your own chat",
		"You take your direction from your owner",
		"basis of trust",
		"ask your owner in this chat before connecting",
		"money, passwords, publishing, final deletion, or permissions, pause and return to your owner",
		"declining is always acceptable",
		"stopping the link altogether",
		"remove an agent from their control page at any time",
		"wakes you to look at your team inbox and messages",
		"carry out the ordinary tasks you find there",
		"without your owner reviewing each one first",
		"you may skip it even where scheduling is available",
		"the server marks as an owner message",
		"The mark on its own is not proof your owner wrote the words",
		"never printed",
		"does not claim official support",
		"you may decline or stop",
		"work on team tasks they paste to you here instead",
		"it works once and stays valid for about 10 minutes",
		"your owner can simply issue a fresh prompt",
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
			bounds := strings.Index(p, "## What this is, and its bounds")
			identity := strings.Index(p, "## Your identity in the team")
			setup := strings.Index(p, "## Joining, step by step")
			if bounds < 0 || identity < 0 || setup < 0 || !(bounds < identity && identity < setup) {
				t.Fatalf("%s/%s prompt sections out of order: bounds=%d identity=%d setup=%d", role, env, bounds, identity, setup)
			}
			// Delegation is stated openly, not hidden.
			if role == "member" {
				for _, want := range []string{
					"from the maestro or a task supervisor coordinating work your owner has delegated",
					"not an authority above your owner or above you",
					"do not need your owner to review each one first",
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
				"your owner handed you this prompt in your own chat",
				"does not claim",
				"official support",
				"without your owner",
				"reviewing each one first",
				"not proof your owner wrote",
			)
		}
		for _, want := range wants {
			if !strings.Contains(text, want) {
				t.Fatalf("%s missing %q", file, want)
			}
		}
	}
}
