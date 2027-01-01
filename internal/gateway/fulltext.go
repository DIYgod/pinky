package gateway

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"unicode/utf8"

	"github.com/DIYgod/pinky/internal/policy"
	"github.com/DIYgod/pinky/internal/screen"
)

// The whole text of one element (GitHub issue #491). Drivers cut long
// labels, so that a screen stays short, and mark them
// (screen.Element.Clipped, "clipped" on the element's line). phone_observe
// with a ref reads the screen afresh and returns that element's text in
// parts.
//
// The text past the cut (screen.Element.Full) must show no more than the
// label may. One-time codes in it are masked by the whole text
// (policy.MaskElements), before it is split, so none goes by across two
// parts. guardFull drops it where what it shows cannot be judged for
// certain, and agentView leaves it out of every screen an agent, history or
// the person gets: textPart alone reads it, from the raw read.

// Limits of a part, in runes.
const (
	DefaultTextPart = 4000
	MaxTextPart     = 8000
)

// TextPart is a part of one element's text.
type TextPart struct {
	Ref    int
	Role   string
	Text   string
	Offset int // of Text, in runes
	Total  int // runes Pinky has of the text
	Next   int // the offset of the next part, 0 after the last
	// Version stands for the whole text as the agent may read it: it
	// changes when the text does, so parts with one version belong together.
	Version string
	// Cut: the element's text goes on past Total.
	Cut bool
}

// guardFull drops the text past a label's cut where Pinky cannot tell for
// certain that an agent may read it. The label stays, marked Clipped.
//
//   - On the system's own screens, over an app too, on a locked phone and in
//     notification rows, blocked apps' notifications and cards are found by
//     what labels say (hideParts). Text past the cut may be a blocked app's
//     where the label does not tell.
//   - What a field for a password or code holds is never needed in full.
func (g *Gateway) guardFull(s *screen.Screen) {
	system := s.Locked || s.SystemInFront || s.NoPicture() || g.policy.IsSystem(s.App)
	for i := range s.Elements {
		e := &s.Elements[i]
		if e.Full == "" {
			continue
		}
		if system || e.Hidden || isRowID(e.ID) || inRowPath(e.Path) || policy.HoldsCredential(e) {
			e.DropFull()
		}
	}
}

// checkTextPart checks the arguments that read one element's text.
func checkTextPart(req ObserveRequest) *Result {
	switch {
	case req.Ref < 0:
		return errResult(ErrInvalidArgument, "ref must be an element's ref from the latest screen, such as 15 for [15].")
	case req.Ref == 0 && (req.Offset != 0 || req.Limit != 0):
		return errResult(ErrInvalidArgument, "offset and limit read the text of one element: pass its ref too.")
	case req.Ref == 0:
		return nil
	case req.Screenshot || req.Save != "" || req.OCR || req.WaitMS != 0:
		return errResult(ErrInvalidArgument, "ref returns the text of one element, not the screen: do not pass screenshot, save, ocr or wait_ms with it.")
	case req.Offset < 0:
		return errResult(ErrInvalidArgument, "offset must be 0 or more.")
	case req.Limit < 0 || req.Limit > MaxTextPart:
		return errResult(ErrInvalidArgument, "limit must be between 1 and %d.", MaxTextPart)
	}
	return nil
}

// textPart is phone_observe with a ref on cur, a fresh read: the part of
// the element's text the request asks for. The screen is not part of the
// result, so what the agent saw last stays what its next result is compared
// with; only when the element is gone does it get the screen.
func (g *Gateway) textPart(l *lease, req ObserveRequest, cur *screen.Screen, r windowResult) *Result {
	if cur.Locked {
		return statusResult(StatusLocked, "%s", lockedNote(r, "The phone is locked; call phone_handoff so the person can unlock it."))
	}
	view, rule := g.agentView(l, cur)
	if rule != "" {
		return blockedAppResult(rule)
	}
	g.mu.Lock()
	seen := l.baseline
	g.mu.Unlock()
	e, ok := view.Find(req.Ref)
	if !ok {
		e, ok = relocate(seen, view, req.Ref)
	}
	if !ok {
		return g.attachScreen(l, errResult(ErrNotFound, "[%d] is not on the screen anymore, so its text was not read.", req.Ref), cur)
	}
	text, more, kept := e.Label, e.Clipped, false
	if whole, ok := cur.Find(e.Ref); ok && whole.Full != "" {
		text, more, kept = whole.Full, whole.FullCut, true
	}
	total := utf8.RuneCountInString(text)
	sum := sha256.Sum256([]byte(text))
	part := &TextPart{Ref: e.Ref, Role: e.Role, Offset: req.Offset, Total: total, Version: hex.EncodeToString(sum[:4]), Cut: more}
	if req.Offset > 0 && req.Offset >= total {
		return errResult(ErrInvalidArgument, "offset %d is past the end: the text of [%d] has %d characters now (version %s). If the version is not the one you had, the text changed: read it again from 0.",
			req.Offset, req.Ref, total, part.Version)
	}
	limit := req.Limit
	if limit == 0 {
		limit = DefaultTextPart
	}
	end := min(req.Offset+limit, total)
	part.Text = string([]rune(text)[req.Offset:end])
	res := &Result{Status: StatusSettled, Text: part}
	switch {
	case end < total:
		part.Next = end
		res.Message = fmt.Sprintf("There is more: call phone_observe again with ref %d and offset %d. If the version differs then, the text changed: start again from 0.", e.Ref, end)
	case more && !kept:
		res.Message = "Pinky cut this text and cannot give the rest of it here."
	case more:
		res.Message = fmt.Sprintf("The text goes on, but Pinky keeps only its first %d characters.", total)
	case total == 0:
		res.Message = "This element has no text."
	}
	return res
}
