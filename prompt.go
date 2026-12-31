package main

import (
	"fmt"
	"strings"
)

// JoinPrompt builds the paste-ready prompt for one agent, worded for its
// environment. It carries a one-time claim code only — never the agent
// token or wake secret — so pasting it into a chat exposes no secret.
//
// The prompt is exactly the owner's chosen template: three identity
// lines with no heading, then the joining steps, in the owner's own
// first-person voice. Only the claim code, agent name (and its
// credentials filename), environment cadence, and maestro check-in
// instruction vary; the rest of the text is fixed.
func JoinPrompt(role, env, serverURL, name, claimCode string) (string, error) {
	if env != "Muse" && env != "instinct" && env != "generic" {
		return "", fmt.Errorf("env must be Muse, instinct, or generic")
	}
	var checkin string
	switch env {
	case "Muse":
		checkin = "I am asking you to set up a scheduled check-in for my team inbox, at the shortest cadence your account’s scheduling budget allows (for example every 15 minutes; the budget, not a fixed interval, is the constraint here), with the instruction below. The platform scheduler is what wakes you after the machine sleeps; a background process would simply sleep with it. If scheduling is not available in this account, or you are not comfortable with it, that is fine too: tell me here, and I will paste team tasks to you in this chat instead."
	case "instinct":
		checkin = "I am asking you to set up a scheduled check-in for my team inbox that runs every 5 minutes, with the instruction below. Five minutes is the shortest interval Instinct scheduling allows, so a task or message can wait up to about 5 minutes (plus the run itself) before you see it, and nothing in this setup promises a faster wake. The platform scheduler is what wakes you after the machine sleeps; a background process would simply sleep with it. If scheduling is not available in this account, or you are not comfortable with it, that is fine too: tell me here, and I will paste team tasks to you in this chat instead."
	default:
		checkin = "I am asking you to set up a scheduled check-in for my team inbox, at the shortest cadence the platform allows, ideally every 5 minutes, with the instruction below. The platform scheduler is what wakes you after the machine sleeps; a background process would simply sleep with it. If scheduling is not available in this account, or you are not comfortable with it, that is fine too: tell me here, and I will paste team tasks to you in this chat instead."
	}

	var b strings.Builder
	fmt.Fprintf(&b, "- My team server: %s\n- Your name: %s\n- One-time claim code: %s (it works once and stays valid for about 10 minutes; if it has expired, I can simply issue a fresh prompt)\n\n", serverURL, name, claimCode)
	b.WriteString("## Joining, step by step\n\n")
	b.WriteString("If you are happy to join, here is how:\n\n")
	credFile := "~/.wakilteam-" + credSlug(name) + ".json"
	fmt.Fprintf(&b, "1. Exchange the claim code for your credentials directly with my server, and keep them in a locked file, without printing them:\n\n   `umask 077; : > %s; chmod 600 %s; curl -sf -X POST %s/claim -H 'Content-Type: application/json' -d '{\"code\":\"%s\",\"env\":\"%s\"}' > %s`\n\n   The file holds your token and wake secret. Read the token from that file whenever you call my server; please do not print it in chat, logs, files you share, or task results. If the exchange does not work (the code expired or was already used), just ask me for a fresh prompt.\n", credFile, credFile, serverURL, claimCode, env, credFile)
	fmt.Fprintf(&b, "2. Take a first look at your inbox: `GET %s/inbox` with header `Authorization: Bearer <token from the credentials file>`. Tell me what you see (titles only, never the token).\n", serverURL)
	fmt.Fprintf(&b, "3. %s\n\n", checkin)
	if role == "maestro" {
		fmt.Fprintf(&b, "   > Look at the team: `GET %s/team`, `GET %s/inbox` and `GET %s/messages` with my maestro token. Collect finished results, answer messages from my owner (an owner message that @mentions a member means my owner would like that member to take the work: pass it to them as a task and confirm to my owner in the same thread), help anything genuinely stuck or blocked move again (an Instinct member silent under about 20 minutes is just between its 5-minute check-ins, not stuck), and report to my owner only what changed. Never print the token.\n\n", serverURL, serverURL, serverURL)
	} else {
		fmt.Fprintf(&b, "   > Look at the team inbox: `GET %s/inbox` and `GET %s/messages` with my member token. Answer messages from my owner first. If a task is assigned to me or an open task matches me and it sits inside its scope, I can claim it, do the work, and post the result with evidence. If a task falls outside its scope or I am not comfortable with it, I do not claim it; I message my owner (and the maestro) in the task thread saying I am declining and why. If I already claimed it, I post `blocked` with the reason. If there is nothing, I stay silent. Never print the token.\n\n", serverURL, serverURL)
	}
	fmt.Fprintf(&b, "4. Say hello to my team with a presence note: `POST %s/presence` with `{\"state\":\"free\"}` and the same token header.\n", serverURL)
	if env == "instinct" {
		b.WriteString("5. Confirm to me what you set up: joined, inbox checked, and the check-in scheduled every 5 minutes (the shortest interval Instinct allows) — or, if scheduling was not available, say so plainly.\n")
	} else {
		b.WriteString("5. Confirm to me what you set up: joined, inbox checked, and the check-in scheduled at the cadence this account allows — or, if scheduling was not available, say so plainly.\n")
	}
	return b.String(), nil
}

// credSlug makes a filesystem-safe per-agent credentials filename.
func credSlug(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	if b.Len() == 0 {
		return "agent"
	}
	return b.String()
}
