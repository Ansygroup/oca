# macOS visual adapter

The macOS visual adapter is a fail-closed ScreenCaptureKit and Quartz provider.
It does not import the semantic provider, activate applications, infer visual
targets from Accessibility, write screenshot files, or fall back to
PyAutoGUI.

## Coordinate contract

The frozen `desktop_px` name means Quartz global logical screen units on
macOS. ScreenCaptureKit output dimensions are physical capture pixels. Every
capture reports the exact affine conversion calculated from the encoded image:

```text
desktop_x = bounds.x + capture_x * bounds.width / image_width
desktop_y = bounds.y + capture_y * bounds.height / image_height
```

Quartz's top-left orientation and negative display origins are retained. All
native-to-integer conversion uses the declared nearest-half-away-from-zero
rule, including fractional-scale capture sizing, cursor placement, and
interpolated Quartz motion.
AppKit bottom-left geometry and AX position/size values never enter production
visual transforms.

An aggregate desktop is rendered at the maximum active display scale. Each
display is captured separately with the SCK cursor disabled, placed according
to its logical origin, and genuine topology gaps remain opaque black. The
adapter refuses an aggregate above 100 million pixels instead of lowering its
scale. Partial aggregates are discarded.

## Capture and cursor

Desktop, display, and desktop-independent window filters use the one-shot
`SCScreenshotManager` API. PNG and opaque RGB JPEG data are encoded in memory.
No temporary screenshot path is used.

The real system cursor is sampled once: Quartz supplies visibility and global
position, while AppKit supplies the image and hotspot. It is then composited
through the same affine mapping. This prevents a moving cursor from appearing
in two separately timed display frames. Missing cursor image, hotspot, or
geometry for a visible cursor makes cursor-aware capture unavailable; no arrow
substitute is drawn.

`system_cursor_included=true` means the mandatory real-cursor-aware policy was
used. `composition_confirmed=true` means the adapter proved either that the
visible cursor sprite was composited where it intersects the capture, or that
no cursor pixels belong in the image because the cursor was hidden or wholly
outside the selected display/window bounds. The global cursor position remains
reported in every case.

## Roots and preflight

Discovery returns one desktop, active displays, and safely identified,
ScreenCaptureKit-shareable, on-screen layer-zero windows. Window identity
includes all of:

```text
macos:window:<CGWindowID>:pid:<PID>:start:<process-generation>
```

The process generation comes from `libproc`. A window without that fact is not
published. Action-time preflight re-resolves the complete identity, checks
visibility and bounds, then scans the front-to-back CoreGraphics list at each
point. Unknown shapes, transparency, topology gaps, and ambiguous surfaces
fail closed.

The hit-test excludes only the exact public `com.apple.dock` layer-20 surface
whose bounds equal the complete virtual desktop; this is the Dock's
noninteractive transparent backdrop. Smaller Dock surfaces and every other
positive-layer surface remain eligible occluders.

Accessibility has one narrow use: prove keyboard focus. The adapter resolves
the frontmost PID, reads `AXFocusedWindow`, reads its exact `AXWindowNumber`,
and compares that number with the already-qualified CoreGraphics window. It
does not read AX title, bounds, role, or descendants and has no fuzzy fallback.
Applications which do not expose `AXWindowNumber` cannot receive visual
keyboard dispatch.

Focus re-resolution uses CoreGraphics plus AX and never calls ScreenCaptureKit.
It therefore remains available after Screen Recording permission loss when
Accessibility and Quartz event posting remain authorized. Pointer preflight
continues to require a live ScreenCaptureKit probe. The resulting under-lock
focus precondition is bound to the expected public root ID before keyboard
dispatch.

## Permissions and readiness

The adapter reports these separately:

| Fact | Required use |
|---|---|
| Interactive Aqua session | All native visual operations |
| Screen Recording preflight and live SCK probe | Capture, roots, pointer preflight |
| Accessibility trust | Exact focus proof and visual keyboard |
| Quartz event-post authorization | Pointer and keyboard dispatch |
| Input Monitoring | Informational/degraded only in this implementation |

The live SCK probe is authoritative over the TCC preflight boolean. The service
does not call permission-request APIs or cause a prompt. Held-input release
remains advertised after observation permission loss when its original Quartz
executor and scheduler-owned session remain available.

TCC grants are associated with the running executable's signing identity.
Development Python, an ad-hoc packaged executable, and a signed production
bundle are separate identities. Restart the process after changing a grant.

## Input evidence

The specialized executor creates explicit mouse, drag, scroll, named-key, and
Unicode CGEvent objects and posts only to `kCGHIDEventTap`. It reserves possible
held state before every down post. A normal `CGEventPost` return is recorded as
submitted; an exception is an unknown outcome and is never replayed.

After a failed sequence, cleanup status is derived from the owner-held input
ledger rather than the last native call alone. Button cleanup posts one
same-backend mouse-up at the current system cursor, falling back to the last
successfully submitted pointer position if readback fails. Ledger inspection
and release remain available after cancellation or deadline expiry.

Traces contain only backend, native boundary facts, safe error category, event
kind/ordinal/timestamp, pointer movement, and final cursor readback. Typed text,
titles, process IDs, window IDs, paths, tokens, leases, images, and native
handles are excluded. These are dispatch facts, not application-level
verification. The coordinator records execution and cleanup outcomes; callers
inspect successor observations to establish application effects.

Dispatch results report total native attempts separately from retained event
evidence. Evidence is exhaustive through 10,000 attempts and then retains
ordinals `0..9998` plus the latest attempted event with truncation declared.
Contract-valid drag and text expansion continues past that evidence boundary.
A Quartz exception is retained as an unknown terminal submission and is never
replayed.

## Qualification

Run the non-mutating redacted check with:

```bash
.venv/bin/python -m computer_controller.scripts.qualify_macos_visual_adapter
```

The explicit visible-input mode creates and activates only a disposable AppKit
harness, exercises Quartz input through an isolated physical-input owner,
checks harness-owned state, cleans up held input, restores the cursor where
possible, and closes the window:

```bash
.venv/bin/python -m computer_controller.scripts.qualify_macos_visual_adapter --exercise-input
```

Exit status is 0 for passed, 1 for a failed native check, and 2 for a correctly
reported unavailable environment.
