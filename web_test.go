package main

import (
	"regexp"
	"strings"
	"testing"
)

// The control page must never use browser dialogs; confirmations and
// messages are in-page popups in the page theme.
func TestWebPageHasNoBrowserDialogs(t *testing.T) {
	dialog := regexp.MustCompile(`(^|[^A-Za-z])(alert|confirm|prompt)\s*\(`)
	if m := dialog.FindString(string(controlPage)); m != "" {
		t.Fatalf("browser dialog call found in web.html: %q", m)
	}
	for _, want := range []string{`id="overlay"`, `id="toasts"`, "confirmBox", "openModal", "toast("} {
		if !strings.Contains(string(controlPage), want) {
			t.Fatalf("in-page popup piece missing from web.html: %s", want)
		}
	}
	for _, want := range []string{`id="conv-card"`, `id="conv-input"`, "openConv", "sendOwner",
		"Discussions", `id="threads"`, `id="thread-filter"`, "renderThreads", "openDiscussion",
		"conv-tasks"} {
		if !strings.Contains(string(controlPage), want) {
			t.Fatalf("conversation/discussion piece missing from web.html: %s", want)
		}
	}
	page := string(controlPage)
	if strings.Index(page, `id="overlay"`) > strings.Index(page, "<script>") {
		t.Fatal("modal markup must precede the script in web.html")
	}
}
