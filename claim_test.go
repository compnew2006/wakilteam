package main

import (
	"strings"
	"testing"
	"time"
)

func TestClaimOnceAndPromptHasNoSecret(t *testing.T) {
	s := testStore(t)
	a, code, err := s.AddAgent("m1", "member", nil, true, "Muse", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Auth(code); ok {
		t.Fatal("claim code works as a token")
	}
	p, err := JoinPrompt(a.Role, a.Env, "https://team.example.com", a.Name, code)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(p, "wt_") {
		t.Fatal("prompt contains a secret")
	}
	// Wrong environment: refused, code survives a few tries.
	if _, _, _, err := s.ClaimCredentials(code, "instinct"); err == nil {
		t.Fatal("wrong-env claim accepted")
	}
	tok, wake, got, err := s.ClaimCredentials(code, "Muse")
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "m1" || tok == "" || wake == "" {
		t.Fatal("claim returned incomplete credentials")
	}
	if _, ok := s.Auth(tok); !ok {
		t.Fatal("claimed token does not authenticate")
	}
	// Second use of the same code: refused.
	if _, _, _, err := s.ClaimCredentials(code, "Muse"); err == nil {
		t.Fatal("claim code reused")
	}
	// Wrong code: refused.
	if _, _, _, err := s.ClaimCredentials("claim_deadbeef", "Muse"); err == nil {
		t.Fatal("wrong claim code accepted")
	}
}

func TestClaimExpiryAttemptsAndCancel(t *testing.T) {
	s := testStore(t)
	s.ClaimCodeTTL = -time.Minute // already expired
	_, code, err := s.AddAgent("m1", "member", nil, true, "generic", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.ClaimCredentials(code, "generic"); err == nil {
		t.Fatal("expired claim accepted")
	}

	s.ClaimCodeTTL = 10 * time.Minute
	a2, code2, err := s.AddAgent("m2", "member", nil, true, "Muse", nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < maxClaimTries; i++ {
		_, _, _, _ = s.ClaimCredentials(code2, "instinct")
	}
	if _, _, _, err := s.ClaimCredentials(code2, "Muse"); err == nil {
		t.Fatal("claim survived max wrong tries")
	}

	code3, err := s.RotateToken(a2.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CancelClaim(a2.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.ClaimCredentials(code3, "Muse"); err == nil {
		t.Fatal("cancelled claim accepted")
	}
}

func TestRotateKillsOldTokenImmediately(t *testing.T) {
	s := testStore(t)
	a, tok := mustAgent(t, s, "m1", "member", nil, true, nil)
	code, err := s.RotateToken(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Auth(tok); ok {
		t.Fatal("old token alive after rotate, before claim")
	}
	tok2, _, _, err := s.ClaimCredentials(code, "generic")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Auth(tok2); !ok {
		t.Fatal("new token fails after claim")
	}
}
