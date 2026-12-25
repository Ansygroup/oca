# Windows visual adapter

This document describes the Windows visual implementation in
`computer_controller`. The adapter translates the common visual
protocol to Win32 observation and `SendInput`; it does not own scheduling,
state, target selection, or semantic automation.

## Runtime architecture

```text
normalized visual request
        |
        v
WindowsVisualAdapter
  - validates platform and advertised method
  - resolves the scheduler-owned PhysicalInputSession
  - translates typed request/result models
        |
        +---------------- observation ----------------+
        |                                             |
        v                                             v
WindowsVisualNative                           CtypesWindowsApi
  - absolute deadline checks                    - virtual/display geometry
  - session/provider generation                 - GDI screen capture
  - bounded capture encoding                    - real cursor composition
  - desktop/display/window roots                - HWND bounds/focus/hit test
        |
        +------------------ input --------------------+
                                                      v
                                           WindowsSendInputExecutor
                                             - one ordered INPUT array when
                                               no timing boundary exists
                                             - accepted-prefix accounting
                                             - owner-bound held-input ledger
                                             - real cursor readback
                                                      |
                                                      v
                                              user32.SendInput only
```

There is no UI Automation lookup, `PostMessage`, `SendMessage`, automatic
activation, or PyAutoGUI fallback in this adapter path. The Windows UI Automation semantic provider owns UIA access.

## Availability and startup

The source launcher and packaged launcher request Per-Monitor-V2 DPI awareness
before importing and starting the application. The native adapter then verifies
that effective awareness and checks all of the following on every capability
probe:

- the process has a Windows session ID;
- its window station is visible;
- `OpenInputDesktop` can open the current input desktop; and
- the input desktop is `Default`, not a secure or disconnected desktop.

If any check fails, observation and input methods are not advertised.
`GET /health/ready` reports the visual adapter unavailable and returns HTTP 503.
Changing the Windows session or desktop advances the provider generation after
the adapter becomes available again. The held-input release method remains
available when its scheduler and `SendInput` executor still exist, allowing
owner cleanup to be attempted after a session/desktop transition; failed or
unconfirmed releases continue to keep readiness false.

## Coordinates, DPI, and capture

All public coordinates and bounds are signed physical desktop pixels. The
virtual desktop can have a negative origin. Display geometry comes from
`EnumDisplayMonitors` and each effective display scale is reported as
`dpi / 96`. Desktop capture uses scale `1.0` because a mixed-DPI virtual desktop
is one physical-pixel mosaic; display and window captures report their actual
scale.

The rounding declaration is `nearest_half_away_from_zero`. `SendInput` pointer
records normalize a physical point over the complete virtual desktop to
`0..65535` and set both `MOUSEEVENTF_ABSOLUTE` and
`MOUSEEVENTF_VIRTUALDESK`.

Capture behavior is:

- desktop: the complete virtual-screen bounds;
- display: the selected monitor bounds;
- window root: the visible intersection of the current DWM extended-frame
  bounds and virtual desktop, with `GetWindowRect` as the geometry fallback;
- pixels: screen pixels copied with GDI `BitBlt`, so current occlusion is
  preserved rather than hidden with `PrintWindow`;
- cursor: the real visible cursor is composed with `GetCursorInfo`,
  `GetIconInfo`, and `DrawIconEx`; cursor position and composition confirmation
  are returned with the image; and
- output: PNG or RGB JPEG, with a 100-million-pixel native allocation ceiling.

## Roots and preflight

Enumeration returns desktop, display, top-level window, dialog, menu, and
owned-popover descriptors. HWNDs are kept only as opaque native surface
identities. A window descriptor includes the PID only when process creation
time is also available, preventing PID reuse from masquerading as the same
process generation.

Pointer preflight refreshes current bounds, visibility, minimized state, and
`WindowFromPoint` hit-test facts. Focus preflight reads the foreground root and
the focused GUI-thread root. It never activates, restores, moves, or focuses a
window. The common policy layer refuses changed, minimized, occluded, or
wrong-focus targets before dispatch.

## Input translation and cleanup

The adapter uses one complete `SendInput` implementation for:

- move, click, mouse-down, mouse-up, drag;
- vertical and horizontal wheel input in 120-unit Windows detents;
- Unicode typing using UTF-16 down/up records, including surrogate pairs;
- named key press, hotkey, and timed hold; and
- owner-bound button/key cleanup.

Events with no requested delay are submitted as one ordered `INPUT` array.
Intervals and durations create explicit, cancellation-aware timing boundaries.
The executor validates the `SendInput` accepted count. A partial return settles
only the accepted prefix; an exception after the call begins is treated as
unknown. Any possibly held key or button remains in the originating
`PhysicalInputSession` ledger until same-backend cleanup confirms its release.
No event is replayed through another backend.

The emitted-event evidence list is capped before native dispatch. Text content,
key identities, owner IDs, lease IDs, HWNDs, and local paths are not included in
native evidence or error categories. `PASTE` intentionally fails before native
dispatch because clipboard mutation requires a coordinator-owned plan.

## Deadlines and native call boundaries

The adapter checks the absolute monotonic deadline before and after observation
calls and at iteration/timing checkpoints. Win32 calls are synchronous and
cannot be safely interrupted midway. Consequently, a call that returns after
the deadline fails as expired, while a `SendInput` exception after entry reports
unknown acceptance and leaves cleanup ownership intact.

## Verification

Run deterministic conformance and fault-injection coverage with:

```bash
python -m unittest computer_controller.tests.test_windows_visual_adapter -v
python -m unittest discover -s computer_controller/tests -p "test*.py" -v
```

From an interactive Windows `Default` desktop, run the non-mutating native
qualification probe with:

```powershell
python -m computer_controller.scripts.qualify_windows_visual_adapter |
  Tee-Object -FilePath windows-visual-qualification.json
```

Exit code `0` means the DPI, session, geometry, PNG/JPEG capture, cursor,
aggregate-root, and `SendInput` availability checks passed. Exit code `2` means
the adapter correctly declared itself unavailable. Exit code `1` means a native
check failed. The report does not contain screenshot bytes, window titles,
application names, handles, process identities, or local paths. The probe never
submits input; controlled native input qualification remains a separate step
that must use an isolated disposable window.

Release qualification still requires real Windows VM evidence for:

- 100%, 125%, 150%, and mixed-DPI displays;
- multiple displays with a negative virtual origin;
- moved, resized, minimized, occluded, and wrong-focus windows;
- every pointer and keyboard operation plus injected partial/failing cleanup;
- lock, disconnect, and secure-desktop transitions; and
- PNG/JPEG capture with visible and hidden real-cursor states.

Deterministic tests prove translation, fail-closed policy, resource cleanup,
redaction, and native-call accounting. They do not prove that a real interactive
Windows desktop accepted or visibly rendered native input.
