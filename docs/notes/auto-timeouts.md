# Automatic hand-back and approval timeouts (2026-12-28)

Settings › Safety › Protections gained two opt-in, global automatic timeout
controls. Both persist in `settings.json`, keep the old behavior when absent,
and take effect at once when changed while Pinky runs. No real phones are
needed to test them.

## Settings

| Control | `ui.Settings` / `settings.json` fields | Default |
| --- | --- | --- |
| Hand back automatically after you stop using the phone | `AutoHandback` | `false` |
| Hand back after | `AutoHandbackAfterSeconds` | `30` |
| When the timer ends | `AutoHandbackAction` (`allow` or `deny`) | `allow` |
| Handoff waits for | `AutoHandbackHandoffAfterSeconds` | `30` |
| When a handoff times out | `AutoHandbackHandoffAction` (`allow` or `deny`) | `allow` |
| Handle approval cards automatically when they time out | `ApprovalAutoTimeout` | `false` |
| Handle after | `ApprovalAutoTimeoutAfterSeconds` | `30` |
| When time runs out | `ApprovalAutoTimeoutAction` (`allow` or `deny`) | `allow` |

The delays use the existing `limitRow`/`Select` pattern: 10 seconds, 30
seconds, 1 minute, 2 minutes and 5 minutes. A positive custom value in
`settings.json` stays in the list and is not normalized away; zero or a
negative value falls back to 30 seconds. `Handoff waits for` and its action
only appear when automatic hand-back is on; with automatic hand-back off,
`phone_handoff` keeps `Options.HandoffTimeout` (15 minutes) and Deny.
`Settings.AutoTimeouts()` converts the file's seconds and actions to
`gateway.AutoTimeouts`. In the app, `startGateway` passes them in
`gateway.Options`, `startSettings` reapplies them, and `applySettings`
forwards changes; the daemon also loads them from `settings.json` at start.

## Gateway

- `gateway.AutoTimeouts` holds the eight choices. `Options.AutoTimeouts` sets
them at construction (`defaults` fills zero delays with 30 seconds and
normalizes the actions to Allow unless Deny); `Gateway.SetAutoTimeouts`
applies them at runtime and `Gateway.AutoTimeouts` reads them back. The zero
value keeps automatic hand-back and automatic approvals off, so existing
tests and callers behave as before.
- Every gateway `approvals.Open`/`OpenOnce` goes through
`openApproval`/`openApprovalOnce`. `approvalPolicyLocked` chooses the timeout,
timeout decision and `AutoTimeout` flag by approval kind: handoffs use
`HandoffAfter`/`HandoffAction` only while automatic hand-back is on; every
other kind (`KindAction`, `KindRequest`, `KindAgent`, `KindAfterStop`) uses
`ApprovalAutoTimeoutAfter`/`ApprovalAutoTimeoutAction` while automatic
approval handling is on; with the relevant switch off, the old
`ApprovalTimeout`/`newAgentTimeout` and Deny return.
- `approval.Request` gained `TimeoutDecision` (`AllowOnce` or `Deny`, empty
means Deny) and `AutoTimeout`. `approval.Center` stores them on the approval,
uses them in `expire` (including the note: `No answer in …; Pinky allowed it
automatically.` or `…handed control back automatically.`), and exposes them
in `Info`/`NeedView`. `Center.Retime(id, deadline, decision, auto)` re-times an
open approval with a generation counter so a replaced timer cannot fire early
or twice; `SetAutoTimeouts` re-times every open approval to the current
policy. Turning automatic approval handling off therefore moves already-open
cards back to their normal timeout and Deny at once, and turning it on
gives open cards the full delay from the change. Changing another
setting leaves the existing countdown alone. The timeout callback runs
before a waiter can collect its decision, so the agent cannot resume while
the gateway is still applying the handoff.
- `OnTimeout` (`Gateway.approvalTimedOut`) handles each special kind once:
  - `KindAfterStop` calls `afterStopDecided` with the timed-out decision, so
    an automatic Allow records the agent's access and a Deny keeps the stop
    cooldown. The waiting call also calls `afterStopDecided`, which is
    idempotent for the same Stop and decision.
  - `KindAgent` with an automatic Allow calls `allowAgent` right away (so an
    agent that ended its turn is still remembered as allowed) and answers
    other open first-connection cards for the same agent, as the person's
    Allow does. A waiting call also calls `allowAgent` idempotently.
  - `KindHandoff` calls `handoffTimedOut` (below).

### Idle automatic hand-back

An idle timer runs per phone (`device.autoBackTimer`/`autoBackGen`) only when
`AutoHandback` is on, the phone is online and not paused, the person is in
control (`d.person`), and there is an active foreground lease (`d.lease` is
not ended and `!l.background()`). Background work does not start or count a
timer, including the background branch of `takeOver`.

`takeOver` (mirror `Touch`/`Key`/`Text`/`Pinch`/switches, `PersonTouched` from
`driver.PersonWatcher`, and the client's `TakeOver` button) resets the timer
on every call, even when the person was already in control. This also
restarts the handoff countdown for that lease. The earlier timer wins.
Direct touches count only on drivers that report them (Android). On iOS,
Pinky can detect mirror input and the Take over button. The callback
checks the device identity, generation and lease id again under `g.mu`, so a
stale timer cannot act on a new takeover or lease. `HandBack`, `Stop`,
`StopAll`, `PauseDevice`, lease end, device offline, device removal,
gateway `Close`, an explicit handoff answer, and turning the setting off all
cancel and invalidate the timer.

When it fires:

- **Allow** calls the same state change as `HandBack` (`handBackLocked`):
  clears `d.person`/`d.personInput`, `quietPerson`/`quietHandoff`, queues a
  work-state update on the phone, sets a running task back to `Working`, and
  keeps the lease alive. Open handoffs for the lease are answered with
  `AllowOnce` and the automatic note; when no handoff is open, the lease keeps
  a `handoffAnswer` with the automatic note so the next `phone_handoff`
  returns it as `HandBack` does. An explicit or timed-out Deny already kept
  for the agent is not overwritten.
- **Deny** refuses every open handoff for the lease with `Deny` and keeps
  `d.person` and the quiet-person state so the person stays in control. With
  no open handoff it does nothing.

### Handoff timeout with automatic hand-back

While automatic hand-back is on, a new handoff approval waits `HandoffAfter`
(default 30 seconds) and times out with `HandoffAction` (default Allow). An
Allow clears `d.person`, `d.personInput` and the quiet flags and sets a paused
task back to `Working` while keeping the lease, so the agent's next action is
not stopped by `gate`; it also stores the answer for the next handoff (and for
a waiting call to pick up). A Deny keeps manual control, clears only the
handoff's quiet flag, and likewise stores the declined answer for a late
handoff. `approvalTimedOut` runs without the approval lock held and checks
that the lease is still active and belongs to the card; a Stop or pause that
already ended the lease wins, and an explicit HandBack/Deny answer already on
the lease is not overwritten. With automatic hand-back off, the old
`Options.HandoffTimeout` (15 minutes) and Deny behavior is untouched and no
automatic state clearing happens.

`approval.Info.ArmedAt` records the start of the latest countdown. If input
arrives after that start and the timer expires before the input can reset
it, Pinky withdraws the stale result before the waiting call receives it.
The idle timer answers open handoffs and changes control under the same
gateway lock. A handoff timeout that already decided Deny keeps the person
in control even if its callback is still waiting for that lock.

### Automatic approval timeout

`ApprovalAutoTimeout` is independent of automatic hand-back. When it is on,
non-handoff cards time out after `ApprovalAutoTimeoutAfter` with
`ApprovalAutoTimeoutAction`:

- **Allow** gives `approval.AllowOnce` (never `AllowTask`/`AllowAlways`).
  Waiting calls receive it through the normal `Wait`/`approval_id` path; the
existing re-check in `runApproved` (gate, screen snapshot, policy) still runs,
so a screen that changed while waiting returns `stale` and does nothing. An
agent that returns later with the approval id gets the kept decision; after
`Keep` expires its step is recorded as timed out/allowed in history.
- **Deny** takes the existing Deny path and messages (`No answer in …`), and
the waiting call is refused without acting.
- With the switch off, `ApprovalTimeout` (60 seconds), `NewAgentTimeout` (5
  minutes, or longer than `ApprovalTimeout`), and their Deny behavior stay.

## Client UI

- `Settings › Safety › Protections` renders the two switches and, while each
  is on, their delay/action selects (`ui/settings.go`). A positive custom delay
  is kept. A change calls `changed()` and reaches the gateway once via
  `OnSettings` and `applySettings`, in the same order as persistence.
- Cards whose timeout is governed by one of the new settings show what will
  happen and the time left: `needsAutoAllowIn`, `needsAutoDenyIn`,
  `needsAutoHandBackIn`, `needsAutoDeclineIn` in the right panel and the
  Settings › Agents first-connection card. The floating approval panel's
  countdown says `Allows in`, `Hands back in`, `Declines in` when the action
  is automatic instead of the silent `Denies in`/`Ends in`.
- While automatic hand-back is on, the control banner above the mirror adds
  the automatic hand-back or handoff-timeout sentence (`phoneBannerAuto…`,
  `phoneBannerHandoffAuto…`), including the configured delay. The banner
  omits it when the person controls a phone with no active task, where no
  timer runs.
- `NeedView` gained additive fields `AutoTimeout bool` and
  `TimeoutDecision Decision` (shared `internal/gateway/api.go` contract, no
  existing fields changed).

## Tests

- `internal/gateway/trust_race_test.go` covers input during handoff expiry
  and an idle hand-back racing a handoff refusal.
- `internal/approval/approval_test.go`: `TestTimeoutAllowOnce` and `TestRetime`
  (per-request timeout decision, `OnTimeout` snapshot, early/late re-timing,
  generation invalidation, decided approval no-op).
- `internal/gateway/auto_test.go`: defaults and old behavior; hand-back started
  by mirror input, `PersonTouched` and `TakeOver`; input resets; Deny action;
  background exclusion, lease end, Stop, offline, pause, manual `HandBack`,
  settings off/on and explicit Deny; handoff timeout Allow/Deny/off and idle
  Allow answering a waiting handoff; automatic approval Allow (with re-check
  and stale), Deny, pending/retry, `KindRequest`, `KindAgent` (waiting and
  later pickup, Allow and Deny), `KindAfterStop` (Allow/Deny, pending),
  turning automatic approvals off/on retimes open cards, and per-kind policy.
- `ui/auto_test.go`: settings defaults/conversion/custom delay, Settings UI
  switches and selects reporting through `OnSettings`, card/panel hints for allow/deny/handoff, and control banner hints.
- `cmd/pinky/settings_test.go`: old-file defaults and custom positive delay
  round-trip; `cmd/pinky/app_test.go`: `startSettings`/`applySettings` reach
  the real gateway.

No real-device tests were run; all tests use the demo/extra fake drivers and
short injected delays.
