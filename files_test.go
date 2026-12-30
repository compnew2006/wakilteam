package main

import (
	"bytes"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

type repeatReader struct {
	b byte
	n int64
}

func (r *repeatReader) Read(p []byte) (int, error) {
	if r.n <= 0 {
		return 0, io.EOF
	}
	n := int64(len(p))
	if n > r.n {
		n = r.n
	}
	for i := int64(0); i < n; i++ {
		p[i] = r.b
	}
	r.n -= n
	return int(n), nil
}

func TestFileTransferLimitIsolationExecutable(t *testing.T) {
	s := testStore(t)
	maestro, _ := mustAgent(t, s, "boss", "maestro", nil, false, nil)
	a, _ := mustAgent(t, s, "a", "member", nil, true, nil)
	b, _ := mustAgent(t, s, "b", "member", nil, true, nil)

	// exactly 100MB accepted
	meta, err := s.SaveFile("boss", false, "a", "", false, "big.bin.txt", &repeatReader{b: 'x', n: MaxFileBytes})
	if err != nil {
		t.Fatalf("100MB upload refused: %v", err)
	}
	if meta.Size != MaxFileBytes || meta.SHA256 == "" {
		t.Fatalf("bad meta %+v", meta)
	}
	// recipient can open, third agent cannot (existence not leaked)
	if _, path, err := s.OpenFile(meta.ID, a, false); err != nil {
		t.Fatal(err)
	} else if st, _ := os.Stat(path); st.Size() != MaxFileBytes {
		t.Fatalf("blob size %d", st.Size())
	}
	if _, _, err := s.OpenFile(meta.ID, b, false); err == nil {
		t.Fatal("third agent downloaded addressed file")
	}
	if got := s.FilesFor(b); len(got) != 0 {
		t.Fatal("third agent sees addressed file in list")
	}
	// recipient got a message with sha
	found := false
	for _, m := range s.MessagesFor(a) {
		if strings.Contains(m.Body, meta.SHA256) {
			found = true
		}
	}
	if !found {
		t.Fatal("recipient not notified with sha256")
	}
	// over 100MB refused
	if _, err := s.SaveFile("boss", false, "a", "", false, "too.txt", &repeatReader{b: 'y', n: MaxFileBytes + 1}); err == nil {
		t.Fatal("over-100MB upload accepted")
	}
	// executables refused by extension and by magic
	if _, err := s.SaveFile("boss", false, "a", "", false, "evil.exe", strings.NewReader("hi")); err == nil {
		t.Fatal("exe accepted")
	}
	if _, err := s.SaveFile("boss", false, "a", "", false, "evil.txt", bytes.NewReader([]byte{'M', 'Z', 1, 2})); err == nil {
		t.Fatal("PE magic accepted")
	}
	if _, err := s.SaveFile("boss", false, "a", "", false, "../escape.txt", strings.NewReader("hi")); err != nil {
		// basename-cleaned is acceptable; traversal must not escape
		t.Logf("traversal name refused: %v", err)
	}
	// owner upload lands in owner thread; delete by owner works
	om, err := s.SaveFile(OwnerName, true, "a", "", false, "note.txt", strings.NewReader("hello"))
	if err != nil {
		t.Fatal(err)
	}
	msgs, _, _ := s.OwnerConversation(a.ID)
	ok := false
	for _, m := range msgs {
		if strings.Contains(m.Body, "note.txt") {
			ok = true
		}
	}
	if !ok {
		t.Fatal("owner file not announced in owner thread")
	}
	if err := s.DeleteFile(om.ID, b, false); err == nil {
		t.Fatal("non-uploader deleted file")
	}
	if err := s.DeleteFile(om.ID, nil, true); err != nil {
		t.Fatal(err)
	}
	// expiry cleanup
	em, err := s.SaveFile("boss", false, "a", "", false, "old.txt", strings.NewReader("x"))
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	for _, f := range s.d.Files {
		if f.ID == em.ID {
			f.ExpiresAt = time.Now().Add(-time.Hour)
		}
	}
	s.mu.Unlock()
	if _, _, err := s.OpenFile(em.ID, a, false); err == nil {
		t.Fatal("expired file still downloadable")
	}
	if _, err := os.Stat(s.filePath(em.ID)); !os.IsNotExist(err) {
		t.Fatal("expired blob not cleaned")
	}
	_ = maestro
}

func TestFileGroupRulesAndReservedNames(t *testing.T) {
	s := testStore(t)
	maestro, _ := mustAgent(t, s, "boss", "maestro", nil, false, nil)
	a, _ := mustAgent(t, s, "a", "member", nil, true, []string{"g1"})
	_ = a
	if _, err := s.SaveFile("a", false, "", "other", false, "x.txt", strings.NewReader("hi")); err == nil {
		t.Fatal("upload to nonexistent/foreign group accepted")
	}
	if _, err := s.SaveFile("a", false, "boss", "g1", false, "x.txt", strings.NewReader("hi")); err == nil {
		t.Fatal("dual recipient accepted")
	}
	if _, _, err := s.AddAgent("a (removed agent-2)", "member", nil, true, "generic", nil); err == nil {
		t.Fatal("archived-label name accepted")
	}
	// team history before identity creation is not inherited
	if _, err := s.SendMessage(maestro, "", "", true, "old team note"); err != nil {
		t.Fatal(err)
	}
	fresh, _ := mustAgent(t, s, "fresh", "member", nil, true, nil)
	for _, m := range s.MessagesFor(fresh) {
		if strings.Contains(m.Body, "old team note") {
			t.Fatal("fresh agent inherited pre-creation team history")
		}
	}
}
