package history

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Text that is taken out of the steps and titles leaves no copy in the
// database's free space: the file has none once the WAL is in it.
func TestHiddenTextLeavesNoCopy(t *testing.T) {
	const text = "zebra7crossing"
	ctx := context.Background()
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.SaveTask(ctx, Task{ID: "t", Started: time.Now()}); err != nil {
		t.Fatal(err)
	}
	for i := range 20 {
		st := Step{TaskID: "t", Index: i, Tool: "phone_tap", Intent: "Enter " + text, Args: fmt.Sprintf(`{"intent":"Enter %s"}`, text), Started: time.Now()}
		if err := s.SaveStep(ctx, st); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SaveApproval(ctx, Approval{ID: "a", TaskID: "t", Title: "Type “" + text + "”?", Created: time.Now()}); err != nil {
		t.Fatal(err)
	}
	file := func() []byte {
		t.Helper()
		if _, err := s.db.Exec("PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(filepath.Join(dir, "pinky.db"))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	if !bytes.Contains(file(), []byte(text)) {
		t.Fatal("the file never had the text")
	}
	if err := s.HideInSteps(ctx, "t", text, text, "•"); err != nil {
		t.Fatal(err)
	}
	if err := s.HideInTitles(ctx, "t", text, "•"); err != nil {
		t.Fatal(err)
	}
	if n := bytes.Count(file(), []byte(text)); n > 0 {
		t.Errorf("%d copies left in the file", n)
	}
}

// BenchmarkSaveStep is what a step costs to keep: written once as it opens
// and again, longer, as it ends.
func BenchmarkSaveStep(b *testing.B) {
	ctx := context.Background()
	s, err := Open(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	if err := s.SaveTask(ctx, Task{ID: "t", Started: time.Now()}); err != nil {
		b.Fatal(err)
	}
	for i := 0; b.Loop(); i++ {
		st := Step{TaskID: "t", Index: i, Tool: "phone_tap", Args: "{}", Started: time.Now()}
		if err := s.SaveStep(ctx, st); err != nil {
			b.Fatal(err)
		}
		st.ScreenText = strings.Repeat("button \"Settings\" @540,832\n", 100)
		if err := s.SaveStep(ctx, st); err != nil {
			b.Fatal(err)
		}
	}
}
