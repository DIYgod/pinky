package gateway

import (
	"errors"
	"testing"
	"time"
)

// TestRecorderPacesItsOwnReads: GitHub issue #381. While an iPhone's
// accessibility service is silent, its reads fail at once (the driver paces
// them), and the recorder, holding packets older than videoConfirm, read the
// screen again at the next packet: every 20 to 40 ms, each read a line in the
// log. It now reads at most once every videoConfirmGap.
func TestRecorderPacesItsOwnReads(t *testing.T) {
	v := newVideoDev("pixel")
	g := newVideoGateway(t, v)
	g.SetRecording(true)
	connect(t, g, "Lunch")
	st := newStreamer(t, v.open(t))
	st.config()
	st.pictures(1, true)

	g.mu.Lock()
	rec := g.devices["pixel"].video
	g.mu.Unlock()
	if rec == nil {
		t.Fatal("no recording")
	}
	v.mu.Lock()
	v.readErr = errors.New("remote accessibility: no answer within 5s")
	v.mu.Unlock()

	// Packets 30 ms apart, the first held videoConfirm ago: count the reads
	// the recorder starts over one second of them.
	rec.mu.Lock()
	codec := rec.codec
	rec.mu.Unlock()
	at := stamp().Add(videoConfirm)
	reads := 0
	send := func(after time.Duration) {
		t.Helper()
		rec.packet(timedPacket{p: st.plain[reads%len(st.plain)], at: at.Add(after)}, codec)
		rec.mu.Lock()
		started := rec.reading
		rec.mu.Unlock()
		if started {
			reads++
		}
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
			rec.mu.Lock()
			done := !rec.reading
			rec.mu.Unlock()
			if done {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("the recorder's read did not end")
			}
		}
	}
	for i := 0; i < 34; i++ {
		send(time.Duration(i) * 30 * time.Millisecond)
	}
	if reads != 1 {
		t.Fatalf("the recorder read the screen %d times in a second of failed reads, want once", reads)
	}
	// Once videoConfirmGap has passed, it reads again.
	send(videoConfirmGap)
	if reads != 2 {
		t.Fatalf("the recorder read the screen %d times after videoConfirmGap, want twice", reads)
	}
}
