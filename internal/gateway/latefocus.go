package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/DIYgod/pinky/internal/driver"
	"github.com/DIYgod/pinky/internal/policy"
	"github.com/DIYgod/pinky/internal/screen"
)

// A field that takes the focus after the screen was read (GitHub issue
// #490): a typing is judged by a read made before it, and a prompt may open
// between that read and the text. The gateway tells the driver what was
// judged (typeJudged), and the driver, which alone can look right before the
// keys, refuses another field (driver.FocusTakenError). That leaves a small gap, as
// a field may still take the focus between its last look and the key.
//
// So phone_type without ref in phone_batch still starts from the read that
// ended the step before it (startScreen): a read of its own would cost up to
// seconds and close nothing, as a prompt may open after it too. What only
// the gateway's rules can tell, such as a code field by its name, goes by
// that read, which is under reuseAge old and of a screen that had settled.

// typeJudged says what the rules let the text of p go into, on cur.
func (g *Gateway) typeJudged(p *prep, cur *screen.Screen) *driver.TypeJudged {
	j := &driver.TypeJudged{Field: p.target}
	if p.target != nil {
		j.Credential = policy.IsCredentialField(p.target)
	} else {
		// Allowed outright, on a screen with such a field.
		j.Credential = p.secret && g.policy.CredentialTypingAllowed(p.input)
	}
	if cur == nil {
		return j
	}
	j.App, j.ReadAt = cur.App, cur.CapturedAt
	for _, e := range cur.Elements {
		if e.Has(screen.StatePassword) {
			j.Secure = append(j.Secure, e)
		}
	}
	if f := p.target; f != nil && j.Credential {
		n := 0
		for i := range cur.Elements {
			e := &cur.Elements[i]
			if policy.TakesCredential(e) && e.ID == f.ID && e.Hint == f.Hint && driver.NameOfField(e.Label) == driver.NameOfField(f.Label) {
				n++
			}
		}
		j.Alike = n > 1
	}
	return j
}

// focusTaken is the result of a phone_type that stopped because a field the
// rules did not judge had the focus.
func focusTaken(e *driver.FocusTakenError, a Action) *Result {
	var b strings.Builder
	status, rule := StatusBlocked, policy.RuleCredentials
	switch e.Taken {
	case driver.FocusOtherApp:
		b.WriteString("Another app came to the front after the screen was read, and a field of its has the focus. ")
		status, rule = StatusStale, ""
		if e.Typed {
			status = StatusUncertain
		}
	case driver.FocusOtherSecure:
		b.WriteString("Another password field than the one this was allowed for took the focus after the screen was read, as when a prompt opens late. ")
	default:
		if e.Unsure {
			b.WriteString("A password field came onto the screen after it was read, and the phone does not say which field has the focus. ")
			break
		}
		b.WriteString("A password field took the focus after the screen was read, as when a prompt opens late. ")
	}
	switch {
	case e.Typed:
		b.WriteString("Nothing was typed into it, but the text may be in the field that had the focus before")
		if a.Submit {
			b.WriteString(", and Enter was not pressed")
		}
		b.WriteString(". ")
	case e.Cleared:
		b.WriteString("Nothing was typed, but the field that had the focus before may have been emptied. ")
	default:
		b.WriteString("Nothing was typed. ")
	}
	if e.Taken == driver.FocusOtherApp {
		b.WriteString("Look at the screen and decide again.")
	} else {
		b.WriteString("Call phone_handoff if the person should fill it, or observe again and type into the field you mean.")
	}
	return &Result{Status: status, Rule: rule, Message: b.String()}
}

// hideLate makes the text of a typing a secret that was not known to be one
// when it began, as a credential field was about to take it: its step is
// recorded with the mask (shown), and what history kept of the task before
// loses the text: the intents of earlier steps, in their arguments too, and
// the title of the approval that allowed it.
func (g *Gateway) hideLate(l *lease, a Action, p *prep) {
	if p.secret {
		return
	}
	p.secret = true
	id := l.task.id
	text := strings.TrimSpace(a.Text)
	if scrubSecret(text, text) == text {
		text = "" // too short to tell from ordinary words
	}
	js, _ := json.Marshal(text)
	inArgs := string(js[1 : len(js)-1])
	if text != "" {
		g.mu.Lock()
		for i := range l.task.steps {
			st := &l.task.steps[i]
			st.Args = strings.ReplaceAll(st.Args, inArgs, secretMask)
		}
		g.mu.Unlock()
	}
	if g.store == nil || a.Text == "" {
		return
	}
	// As approvalTitle and sayAction clip it.
	titles := []string{"“" + clip(a.Text, 80) + "”", "“" + clip(a.Text, 60) + "”"}
	g.rec.do(func(ctx context.Context) error {
		for _, t := range titles {
			if err := g.store.HideInTitles(ctx, id, t, "“"+secretMask+"”"); err != nil {
				return err
			}
		}
		if text == "" {
			return nil
		}
		return g.store.HideInSteps(ctx, id, text, inArgs, secretMask)
	})
}

// credentialRefused reports whether err stopped a typing because of a
// credential field.
func credentialRefused(err error) bool {
	var taken *driver.FocusTakenError
	if errors.As(err, &taken) {
		return taken.Taken != driver.FocusOtherApp
	}
	var no *noFocusError
	return errors.As(err, &no) && no.verdict.Rule == policy.RuleCredentials
}
