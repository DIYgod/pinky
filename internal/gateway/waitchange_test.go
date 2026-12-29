package gateway

import (
	"context"
	"testing"
	"time"

	"github.com/DIYgod/pinky/internal/screen"
)

// TestWaitChangeIgnoresOCR: phone_observe's wait lasts while the screen stays
// as it is, though the agent's last read held text from OCR, which the reads
// of the wait leave out (GitHub issue #470). A change still ends it.
func TestWaitChangeIgnoresOCR(t *testing.T) {
	g, x := newLockGateway(t)
	s, _ := connect(t, g, "Lunch")
	addOCR := func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		l := g.devices["pixel"].lease
		b := *l.baseline
		b.Elements = append(append([]screen.Element(nil), b.Elements...), screen.Element{Source: screen.SourceOCR, Label: "sticker"})
		l.baseline = &b
	}
	addOCR()
	at := time.Now()
	s.Observe(context.Background(), ObserveRequest{WaitMS: 600})
	if took := time.Since(at); took < 600*time.Millisecond {
		t.Errorf("waited %v on a screen that did not change, want 600ms", took)
	}
	addOCR()
	time.AfterFunc(100*time.Millisecond, func() { _ = x.Launch(context.Background(), "Dinely") })
	at = time.Now()
	s.Observe(context.Background(), ObserveRequest{WaitMS: 8000})
	if took := time.Since(at); took > 5*time.Second {
		t.Errorf("waited %v although the screen changed", took)
	}
}

// TestWaitChangeSparseTree: where the tree says next to nothing, as in a game
// or a page inside an app, the wait goes by the text OCR reads: a screen
// whose text is gone ends it.
func TestWaitChangeSparseTree(t *testing.T) {
	g, _ := newLockGateway(t)
	s, _ := connect(t, g, "Lunch")
	g.mu.Lock()
	l := g.devices["pixel"].lease
	b := *l.baseline
	b.Elements = nil
	for _, text := range []string{"a", "b", "c", "d", "e", "f", "g", "h"} {
		b.Elements = append(b.Elements, screen.Element{Source: screen.SourceOCR, Label: text})
	}
	l.baseline = &b
	g.mu.Unlock()
	if !sparseTree(&b) {
		t.Fatal("the screen is not sparse")
	}
	at := time.Now()
	s.Observe(context.Background(), ObserveRequest{WaitMS: 8000})
	if took := time.Since(at); took > 5*time.Second {
		t.Errorf("waited %v although the text is gone", took)
	}
}
