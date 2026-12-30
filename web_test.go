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
	// Manage team stays tidy: one groups picker (no duplicated side
	// panel), short video-limit labels, balanced two-column form, and
	// equal agent-card action buttons in a grid.
	for _, want := range []string{"Weekly video limits", "Videos / week", "Minutes / week",
		".limitrow{", ".acct .acts{display:grid", "grid-template-columns:repeat(2,minmax(0,1fr))",
		// Creating a group from either picker saves it on the server at
		// once; touch targets stay full-size on coarse pointers.
		"createGroup", "api('/admin/groups'",
		".grouppick button,.acct .acts button,input,select,textarea,.check{min-height:2.75rem}",
		".chip button::after{content:\"\";position:absolute;inset:-.7rem}"} {
		if !strings.Contains(page, want) {
			t.Fatalf("tidy manage/agent-card piece missing from web.html: %s", want)
		}
	}
	for _, gone := range []string{`id="g-name"`, "Weekly video limit (count", "Weekly video limit (minutes"} {
		if strings.Contains(page, gone) {
			t.Fatalf("duplicated/long manage piece must be gone from web.html: %s", gone)
		}
	}
	// @ mention picker in the owner composer: search while typing,
	// arrows/Enter/Escape, tap to pick, inserted as @name.
	for _, want := range []string{`id="mention-pop"`, "mentionQuery", "renderMentions",
		"pickMention", "closeMentions", "ArrowDown", "ArrowUp", "Escape",
		"data-mention", "mentionHtml", "type @ to mention an agent",
		".mentionpop{", ".mentionrow.sel{"} {
		if !strings.Contains(page, want) {
			t.Fatalf("mention picker piece missing from web.html: %s", want)
		}
	}
	// Add task: owner picks executors and a supervisor by tapping
	// names in an in-page form; Tasks shows supervisor + part states.
	for _, want := range []string{"+ Add task", "addTask", `id="m-task-wrap"`,
		`id="m-task-title"`, `id="m-task-execs"`, `id="m-task-sup"`,
		"Executors — tap to select", "Supervisor — coordinates",
		"api('/admin/tasks'", "<th>Supervisor</th>", "<th>Executors</th>"} {
		if !strings.Contains(page, want) {
			t.Fatalf("add-task piece missing from web.html: %s", want)
		}
	}
	// Join prompt + countdown hide themselves once the agent
	// connects: light claim-status poll while the prompt is shown.
	for _, want := range []string{"hidePrompt", "pollClaim", "claim-status",
		"connected — join prompt hidden", "setInterval(pollClaim,2000)"} {
		if !strings.Contains(page, want) {
			t.Fatalf("claim auto-hide piece missing from web.html: %s", want)
		}
	}
	if strings.Index(page, `id="overlay"`) > strings.Index(page, "<script>") {
		t.Fatal("modal markup must precede the script in web.html")
	}
}
