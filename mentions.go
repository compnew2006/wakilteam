package main

import (
	"sort"
	"strings"
	"unicode"
)

// parseMentionsLocked finds @name mentions of current agents in body.
// The longest agent name wins at each @, matching is case-insensitive
// for Latin names, and the mention must end at a word boundary so
// @instinct-sa2 never matches instinct-sa and an email-like a@b never
// matches at all. Returns canonical agent names, each once, in order.
func (s *Store) parseMentionsLocked(body string) []string {
	names := make([]string, 0, len(s.d.Agents))
	for _, a := range s.d.Agents {
		names = append(names, a.Name)
	}
	sort.Slice(names, func(i, j int) bool { return len(names[i]) > len(names[j]) })
	runes := []rune(body)
	var out []string
	seen := map[string]bool{}
	for i := 0; i < len(runes); i++ {
		if runes[i] != '@' {
			continue
		}
		if i > 0 && (unicode.IsLetter(runes[i-1]) || unicode.IsDigit(runes[i-1])) {
			continue // email-like, not a mention
		}
		for _, name := range names {
			nr := []rune(name)
			if len(runes)-i-1 < len(nr) {
				continue
			}
			end := i + 1 + len(nr)
			if !strings.EqualFold(string(runes[i+1:end]), name) {
				continue
			}
			if end < len(runes) {
				c := runes[end]
				if unicode.IsLetter(c) || unicode.IsDigit(c) || c == '-' || c == '_' {
					continue
				}
			}
			if !seen[name] {
				seen[name] = true
				out = append(out, name)
			}
			i = end - 1
			break
		}
	}
	return out
}

func mentioned(m *Message, name string) bool {
	for _, n := range m.Mentions {
		if n == name {
			return true
		}
	}
	return false
}
