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
		"Chats", `id="threads"`, "renderThreads", "openDiscussion", "selectAgent", "data-acct", "data-ownerchat", `class="shell"`,
		"conv-tasks"} {
		if !strings.Contains(string(controlPage), want) {
			t.Fatalf("conversation/discussion piece missing from web.html: %s", want)
		}
	}
	page := string(controlPage)
	// The page must fit any screen: fluid grids with min(…,100%) floors,
	// safe-area padding, and small-screen reflow rules stay in place.
	for _, want := range []string{"viewport-fit=cover", "env(safe-area-inset-left)",
		"minmax(min(19rem,100%),1fr)", "@media(max-width:420px)",
		"@media(pointer:coarse)", "width:min(100%,100rem)"} {
		if !strings.Contains(page, want) {
			t.Fatalf("responsive-fit rule missing from web.html: %s", want)
		}
	}
	for _, want := range []string{"", "clearAddForm();toast('Agent added"} {
		if !strings.Contains(page, want) {
			t.Fatalf("add-form clearing missing from web.html: %s", want)
		}
	}
	// Groups are picked by tapping chips, never typed freehand, in both
	// add-agent and move-groups; video ledger pieces stay in place.
	for _, want := range []string{`id="n-groups-pick"`, "pickedGroups", "renderGroupPick",
		"aria-pressed", `id="m-groups"`, "groups:{selected:cur}", "addPickedGroup",
		"videoBar", "conv-videos", "saveVideo", "videoLimits", "n-vlimit"} {
		if !strings.Contains(page, want) {
			t.Fatalf("group-picker/video piece missing from web.html: %s", want)
		}
	}
	if strings.Contains(page, `id="n-groups"`) {
		t.Fatal("freehand groups input must be gone from web.html")
	}
	if strings.Index(page, `id="overlay"`) > strings.Index(page, "<script>") {
		t.Fatal("modal markup must precede the script in web.html")
	}
}
