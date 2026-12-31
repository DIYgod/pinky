package ios

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/DIYgod/pinky/internal/screen"
)

// formPhone is an iPad with a full-screen app of Notes' that shows a
// button, "Change password", at y 100 and field at y 200, read whole
// through a scripted remoteAXService.
type formPhone struct {
	*windowPhone
	field raxElement
}

func newFormPhone(field raxElement) *formPhone {
	p := &formPhone{windowPhone: newWindowPhone(), field: field}
	p.d.rax = p.session()
	p.d.raxDialFn = func(context.Context, time.Duration) (*raxSession, error) { return p.session(), nil }
	return p
}

func (p *formPhone) session() *raxSession {
	s := idleRAX()
	app, button, field := &axpObject{PID: 951, ID: 1, IsApp: true}, &axpObject{PID: 951, ID: 2}, &axpObject{PID: 951, ID: 3}
	s.answer = func(r axpRequest) (*axpResponse, error) {
		ok := func(v any) (*axpResponse, error) { return &axpResponse{RequestType: r.Type, Result: v}, nil }
		switch {
		case r.Type == axpReqFrontmostApp:
			return ok(app)
		case r.Type == axpReqAttributes && r.Object.ID == app.ID:
			return ok(axpDict{axpAttrFrame: axpRect{W: 1376, H: 1032}, axpAttrChildren: []any{button, field}})
		case r.Type == axpReqAttributes && r.Object.ID == button.ID:
			return ok(axpDict{axpAttrFrame: axpRect{X: 100, Y: 100, W: 300, H: 44}, axpAttrLabel: "Change password", axpAttrIsElement: true,
				axpAttrIsVisible: true, axpAttrAutomationType: uint64(xcButton), axpAttrRole: uint64(axpRoleButton), axpAttrTraits: uint64(traitButton)})
		case r.Type == axpReqAttributes && r.Object.ID == field.ID:
			f := p.field
			return ok(axpDict{axpAttrFrame: axpRect{X: 100, Y: 200, W: 300, H: 44}, axpAttrLabel: f.Label, axpAttrValue: f.Value,
				axpAttrPlaceholder: f.Placeholder, axpAttrIsElement: true, axpAttrIsVisible: true, axpAttrIsFocused: f.Focused,
				axpAttrAutomationType: uint64(f.Type), axpAttrRole: uint64(f.AXRole), axpAttrTraits: f.Traits})
		}
		return nil, fmt.Errorf("test: no answer to request %d, attribute %d", r.Type, r.Attribute)
	}
	return s
}

// read returns the button and the field of a whole read.
func (p *formPhone) read(t *testing.T) (button, field screen.Element) {
	t.Helper()
	at := p.observe(t, false, mayCapture)
	button = at["Change password"]
	for l, e := range at {
		if l != "Change password" {
			field = e
		}
	}
	if len(at) != 2 || button.Role != screen.RoleButton {
		t.Fatalf("read %+v", at)
	}
	return button, field
}

// An element the phone marks as a secure text field is one whatever role
// it is listed with; a button named after a password is not.
func TestSecureFieldOfAnyRole(t *testing.T) {
	for _, tc := range []struct {
		name string
		el   raxElement
		role string
	}{
		{"button", raxElement{Type: xcButton, AXRole: axpRoleButton, Traits: traitButton | traitSecureText}, screen.RoleButton},
		{"button, role text field", raxElement{Type: xcButton, AXRole: axpRoleTextField, Traits: traitButton | traitSecureText}, screen.RoleButton},
		{"text", raxElement{Type: xcStaticText, Traits: traitSecureText}, screen.RoleText},
		{"plain text field's type", raxElement{Type: xcTextField, Traits: traitSecureText}, screen.RoleInput},
		{"secure type", raxElement{Type: xcSecureTextField}, screen.RoleInput},
		{"no type, a button's role", raxElement{AXRole: axpRoleButton, Traits: traitSecureText}, screen.RoleButton},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.el.Label = "Entry"
			p := newFormPhone(tc.el)
			button, field := p.read(t)
			if len(button.States) != 0 || button.Content != "" {
				t.Errorf("the button reads %+v", button)
			}
			if field.Role != tc.role || !field.Has(screen.StatePassword) || !field.Has(screen.StateEditable) || field.Has(screen.StateFocused) {
				t.Errorf("the field reads %+v", field)
			}
			// Focused, with dots in it, then with its text showing.
			p.field.Focused, p.field.Value = true, "••••"
			if _, field = p.read(t); !field.Has(screen.StateFocused) || field.Content != "" {
				t.Errorf("focused, it reads %+v", field)
			}
			p.field.Value = "hunter2"
			if _, field = p.read(t); field.Content != "hunter2" || field.Label != "Entry, hunter2" {
				t.Errorf("showing its text, it reads %+v", field)
			}
		})
	}
}

// Its placeholder names a secure field of any role, as it does a text field.
func TestSecureFieldHint(t *testing.T) {
	_, field := newFormPhone(raxElement{Type: xcButton, Traits: traitSecureText, Placeholder: "Entry", Value: "hunter2"}).read(t)
	if field.Hint != "Entry" || field.Content != "hunter2" || !slices.Contains(field.States, screen.StatePassword) {
		t.Errorf("the field reads %+v", field)
	}
}
