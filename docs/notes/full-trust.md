# Full trust in agents (2026-12-28)

Settings › Safety › Protections has a global **Full trust in agents** switch first
(`ui.Settings.FullTrust`, `settings.json` field `FullTrust`, default
`false`). It is an explicit opt-in: while it is on, agents get the phone
without ordinary risk approvals or safety blocks, on every phone. Turning
it off restores every saved protection; no rules, blocked apps, scopes or
other settings are rewritten while it is on.

## What stays

Full trust does not remove technical or hard safety limits:

- Agents cannot open, act on, install, uninstall or stop Pinky's own apps
  on the phone or the iPhone helper (`policy.IsPinkyScreen`,
  `policy.IsPinkyApp`).
- Pinky never types the phone's own passcode or system passcode:
  `policy.PhoneLockScreen` still refuses typing into credential fields on a
  locked screen, in system/settings apps or behind passcode words, and an
  app's hidden passcode keypad stays refused there. The gateway also keeps
  its lock, needs-setup, offline and background-display state constraints.
- Links Pinky refuses to open (`policy.LinkRefused`, `policy.linkAppRefused`,
  such as `file:`, `javascript:` or Shortcuts) are still refused.
- Emergency Stop (and its After Stop reconnect confirmation), user
  takeover/person input, `phone_handoff`, `phone_request_approval` and the
  automatic hand-back/handoff timeout settings still work as before.
- The phone's own screen lock, unlock windows, setup steps and other real
  device state checks are unchanged.

## Policy

`policy.Engine.FullTrust()` / `SetFullTrust(bool)` is a runtime switch
(kept by `settings.json`, not `rules.yaml`). `Evaluate` checks Pinky's on-
screen app, `PhoneLockScreen` for credential fields, and unsafe links first;
when Full trust is on it then returns Allow before scopes, task app lists,
credentials, presets/rules and read-only checks. `appChangeLocked` keeps
the Pinky-app refusal and otherwise allows install/uninstall/stop.

- `Blocked` returns false for blocked apps under Full trust (Pinky's own
  screen stays blocked), so the gateway no longer hides them, their
  notifications or cards, or their screen text and pictures; `BlockedApps`
  still lists the configured blocked apps so Settings keeps them.
- `FilterEventsNamed` no longer masks one-time codes or drops blocked apps'
  notifications; `MaskScreen` and `policy.MaskCodesOn()` stop masking codes
  while `HideCodes()` still reports the saved setting. `LogsRefused` allows
  finance, password-manager and system-app logs; Pinky's own apps/helper
  stay refused.
- `Evaluate` still returns a `Verdict`, so the rest of the pipeline keeps
  its ordinary execution and validation paths (settle, snapshots, app
  target checks, etc.).

## Gateway

- `gateway.Options.FullTrust` applies it before the first discovery at
  start; `Gateway.SetFullTrust(on)` (and `Gateway.FullTrust()`) applies it
  at runtime for policy and gateway together. `cmd/pinky` passes the
  setting at start and applies changes through `applySettings`, and the
  daemon reads it from `settings.json`.
- `scopeOfLocked` reports `ScopeEverything` while Full trust is on, so
  read-only, watch-only and app-scope gates let actions, app listing,
  logs, traffic, switches, connection moves and file pushes through. The
  stored agent scopes are untouched and return when Full trust is off.
- Every risk-approval entry checks Full trust: `pipeline.act`/`runUnread`
  (Ask verdicts), `unblockAsk`, `settingsVerdict` (read-only/language
  changes), `switches.switchRefusal`/`askSettings`/`settingsAsk`,
  `files.askToPush`, `logs.askForLogs`, `traffic.askForTraffic`,
  `save.askRecordings`, `appchange.askApp` and the system-app checks in
  `appTarget`. `approveAgent` bypasses a first-connection card without
  calling `allowAgent`, so a new agent is never remembered as approved.
  `phone_handoff`, `phone_request_approval` and `afterstop.approveAfterStop`
  are not bypassed.
- Turning Full trust on also resolves approvals that were already open:
  active, non-taken-over `KindAction` cards are decided AllowOnce with the
  Full trust note (the waiting call still goes through its normal gate and
  re-check); open `KindAgent` cards are withdrawn with
  `reasonFullTrust`, and `approveAgent` returns success without approving
  the agent. `KindHandoff`, `KindRequest` and `KindAfterStop` stay open; a
  card whose lease ended, whose phone is paused/offline or whose person is
  in control (`d.person`) is withdrawn and never silently allowed.
- Turning Full trust off withdraws any `KindAction` decision created by
  Full trust that no call picked up yet (`PolicyAllowed`), and ends
  leases of agents that were never approved (unless `TrustNewAgents` or
  `Trusted`); their next `phone_connect` asks for approval normally. An
  agent already approved before Full trust keeps its approval.
- Calls capture a revocation counter in `callCtx`. Turning Full trust off
  invalidates pending writes even after the call has collected a temporary
  allowance. Turning it back on cannot revive that call. Screen actions,
  app changes, file pushes, device settings, logs and traffic check for
  revocation. Recording exports check the counter separately in `Release`.
- App changes and file pushes use `beginWrite` under the device action lock
  to check control again and register a cancellable driver call. Installation
  checks again after staging, and a batch of files checks between copies.
  Taking over requests cancellation. It cannot undo work the phone has
  already performed.
- Credential helpers keep hard limits while allowing normal apps:
  `prepare`'s unfocused-password screen check and `onHiddenKeypad` let
  Full trust through only when `policy.PhoneLockScreen` is false.
- History/screenshot/hidden paths inherit `Blocked` false, `MaskScreen`
  off, `FilterEventsNamed` off, `MaskCodesOn` off and
  `hideBlocked` early return; `coverCodes`/`writeShotLocked` use
  `MaskCodesOn`, so agent screenshots and recordings include what was
  blocked or code-masked before.

## Client UI

The switch is the first row of Settings › Safety › Protections with a full warning
of what it turns off (approvals, rules, blocked apps, read-only, app
scopes, password/code limits, code hiding, hidden notifications, and new
agents connecting directly) and what still applies (Stop, takeover, locked
phones, handoffs, agent questions). While it is on, an amber notice says
which protections are overridden/disabled and that choices are kept, and
each overridden group (presets, blocked apps, Always allowed, Rules) shows
an amber “Overridden by Full trust” note; the
preset group, blocked apps, Always allowed, rules, Read-only, Hide codes and
credential switches are disabled and dimmed through `offWhile`, `alwaysAllowed`
and `rulesSection`. Auto hand-back, handoff timeouts, approval timeouts,
unlock from this computer, Stop and handoff/request cards remain usable.
`FullTrust` is persisted in `settings.json` via `OnSettings` and applied
synchronously through `applySettings` and `Gateway.SetFullTrust`.
The task read-only notes are suppressed in the client while Full trust
overrides them. English, Simplified Chinese and Japanese copy is in
`cmd/pinky/locales` and `catalog_gen.go` is regenerated.

A retry with an approval ID still checks its binding and collects the original
decision, so the card cannot block the next call. A policy allowance on a
pending blocked-app launch never unblocks that app for the task. The approval
center records its source independently of any note the person can type.

## Tests

- `internal/gateway/trust_race_test.go` covers revocation during a payment
  re-check, including turning trust back on, and takeover before an app
  change or during file preparation.
- `internal/policy/fulltrust_test.go`: payment/message/delete/blocked/
  read-only/scope/credential allowance, Pinky screen/app/helper refusal,
  PhoneLockScreen refusal, unsafe-link refusal, app changes, Blocked,
  FilterEvents (codes/notifications), MaskScreen/MaskCodesOn/HideCodes,
  LogsRefused, BlockedApps, and complete restore after turning off.
- `internal/gateway/fulltrust_test.go`: payment/message without cards,
  blocked app opening/screenshot/notifications/codes visible, credential
  typing/hidden keypad/no-ref and lock-page hard refusals, watch-only +
  read-only actions/switches/language/files, new agent direct connect with
  open-card withdrawal and no permanent approval, Stop/AfterStop, takeover,
  locked/offline, handoff/request and handoff timeout, open active approval
  auto-allow, unused allowance withdrawal, taken-over card withdrawal, and
  logs/app changes/files/traffic/recordings/Pinky screen subsystems.
- `ui/fulltrust_test.go`: default off, Settings toggle, warning/overridden
  notice, disabled controls keeping saved choices, localized copy, restore
  after off and changes reported through `OnSettings`.
- `cmd/pinky/settings_test.go`, `cmd/pinky/app_test.go`: old-file default,
  settings round-trip and start/apply to the real gateway.

All tests use the demo/fake drivers; no real phones were touched.
