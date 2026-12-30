package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"time"
)

// Claim codes: the join prompt carries a one-time, short-lived claim
// code instead of the agent token. The agent exchanges it once over
// HTTPS for its real token + wake secret, which never appear in chat.
const maxClaimTries = 5

func randClaimCode() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return "claim_" + hex.EncodeToString(b)
}

func (s *Store) claimTTL() time.Duration {
	if s.ClaimCodeTTL != 0 {
		return s.ClaimCodeTTL
	}
	return 10 * time.Minute
}

var ErrClaimInvalid = errors.New("claim code invalid, expired, or already used")

// Claim exchanges a one-time code for the agent's real credentials.
// The code is bound to one agent and one environment, dies on first
// success, on expiry, and after maxClaimTries wrong-environment tries.
func (s *Store) ClaimCredentials(code, env string) (token, wakeSecret string, a *Agent, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if code == "" {
		return "", "", nil, ErrClaimInvalid
	}
	h := hashToken(code)
	for _, ag := range s.d.Agents {
		if ag.ClaimHash == "" || ag.ClaimHash != h {
			continue
		}
		if time.Now().UTC().After(ag.ClaimExp) {
			bak := *ag
			ag.ClaimHash, ag.ClaimEnv, ag.ClaimTries = "", "", 0
			if err := s.saveLocked(); err != nil {
				*ag = bak
			}
			return "", "", nil, ErrClaimInvalid
		}
		if env != ag.ClaimEnv {
			bak := *ag
			ag.ClaimTries++
			if ag.ClaimTries >= maxClaimTries {
				ag.ClaimHash, ag.ClaimEnv, ag.ClaimTries = "", "", 0
			}
			if err := s.saveLocked(); err != nil {
				*ag = bak
			}
			return "", "", nil, ErrClaimInvalid
		}
		bak := *ag
		token = randToken()
		ag.TokenHash = hashToken(token)
		ag.WakeSecret = randToken()
		ag.ClaimHash, ag.ClaimEnv, ag.ClaimTries = "", "", 0
		ag.ClaimExp = time.Time{}
		ag.LastSeen = time.Now().UTC()
		if err := s.saveLocked(); err != nil {
			*ag = bak // disk still holds the claim; memory must match
			return "", "", nil, err
		}
		cp := *ag
		return token, ag.WakeSecret, &cp, nil
	}
	return "", "", nil, ErrClaimInvalid
}

// CancelClaim kills a pending claim code (owner action).
func (s *Store) CancelClaim(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.agentByIDLocked(id)
	if a == nil {
		return ErrNotFound
	}
	bak := *a
	a.ClaimHash, a.ClaimEnv, a.ClaimTries = "", "", 0
	a.ClaimExp = time.Time{}
	if err := s.saveLocked(); err != nil {
		*a = bak
		return err
	}
	return nil
}

// RotateTokenEnv issues a claim bound to a chosen environment.
func (s *Store) RotateTokenEnv(id, env string) (string, error) {
	if env == "" {
		return s.RotateToken(id)
	}
	if env != "Muse" && env != "instinct" && env != "hyv" && env != "generic" {
		return "", errors.New("env must be Muse, instinct, hyv, or generic")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.agentByIDLocked(id)
	if a == nil {
		return "", ErrNotFound
	}
	bak := *a
	code := randClaimCode()
	a.TokenHash, a.WakeSecret = "", ""
	a.Env = env
	a.ClaimHash = hashToken(code)
	a.ClaimEnv = env
	a.ClaimExp = time.Now().UTC().Add(s.claimTTL())
	a.ClaimTries = 0
	if err := s.saveLocked(); err != nil {
		*a = bak
		return "", err
	}
	return code, nil
}
