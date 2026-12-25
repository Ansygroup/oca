# Linux AT-SPI semantic provider

The Linux semantic provider is `linux_atspi`. It uses the GObject-introspection
bindings for libatspi inside the supervised semantic worker. Native accessible
objects remain in that process; responses contain only normalized bounded
contract values, opaque look IDs, opaque element tokens, and hashed provider
node identities.

## Readiness and desktop session

Readiness requires all of the following in the service process:

- Linux with the `Atspi-2.0` typelib and Python GObject bindings;
- `DBUS_SESSION_BUS_ADDRESS` for the interactive user's session bus;
- either `DISPLAY` or `WAYLAND_DISPLAY`; and
- a reachable AT-SPI registry with desktop index zero.

The host setup installs `python3-gi` and `gir1.2-atspi-2.0` on Debian-family
systems, or `python3-gobject` and `at-spi2-core` on Fedora-family systems. The
service virtual environment must retain system site packages. Operators can
check the binding with:

```bash
python -c 'import gi; gi.require_version("Atspi", "2.0"); from gi.repository import Atspi; print(Atspi.get_version())'
```

The service must be launched inside the actual interactive desktop session.
It does not invent a display number, start a private accessibility bus, or copy
another user's D-Bus address. A missing binding, environment variable, registry,
or desktop root reports `ready=false`; native commands fail with a typed
`provider_unavailable` result. X11 and Wayland use the same AT-SPI semantic
path because semantic operations travel over the accessibility D-Bus rather
than through an input backend.

## Root locators

Desktop roots use `desktop` or `system-wide`. Application roots use a PID and
`application:<pid>`. Window roots use the same PID and either
`accessible-id:<id>` or `window-token:<token>` when no ID is available. The
token is used instead of the window's list position. Accessible IDs are
accepted only when exactly one direct window child of the authoritative
application matches.

The worker implements `ENUMERATE_ROOTS` for the HTTP/root-registry seam. It
returns the desktop root plus bounded application and window descriptors, with
PID/process-generation identity and the same native surface locators accepted
by observation.

The root registry supplies the locator. Resolution matches the exact process and surface;
it never substitutes the active application, focused window, title, or a
similar accessible. Missing, duplicate, disconnected, and defunct targets fail
with typed root or element errors.

## Supported capability mapping

Capabilities come from native interfaces, states, and machine-readable AT-SPI
Action names. A role by itself never makes an element actionable.

| Native evidence | Semantic operation |
|---|---|
| Action `click`, `press`, `toggle`, or `check` | `press` |
| Action `activate` or `invoke` | `invoke` |
| Action `select` | `select` |
| Action `expand` / `collapse` | `expand` / `collapse` |
| Action `increment` or `increase` | `increment` |
| Action `decrement` or `decrease` | `decrement` |
| Action `show-menu`, `show-context-menu`, or `popup-menu` | `show_menu` |
| Directional `scroll-*` Action | corresponding semantic scroll |
| Component interface plus `focusable` state | `focus` |
| EditableText interface plus `editable` state | `set_text` |
| Value interface without `read_only` state | numeric `set_value` |

Unknown or ambiguous names such as `open` remain unadvertised. Native action
indices are captured in the immutable look and used exactly during dispatch.
A single left semantic click chooses advertised `press`, then advertised
`invoke`; a single right click requires `show_menu`. Middle and multi-click
semantic actions are refused.

EditableText mutation uses `SetTextContents`. Value mutation accepts only a
finite JSON-safe number and uses `SetCurrentValue`. Focus uses Component
`GrabFocus`. No semantic operation calls AT-SPI mouse/keyboard synthesis,
XTest, PyAutoGUI, coordinates, or any visual-input adapter.

## Observation, bounds, and protection

Traversal reads child count first and requests only the child indices that fit
the remaining node budget. It enforces node, depth, text, field, and absolute
monotonic-deadline bounds. AT-SPI's process-global native timeout is reset from
the remaining request deadline before every native call. Incomplete optional
metadata under-reports; an incomplete child relationship preserves the parent
as an explicit `field_limit` frontier. Required roles, defunct elements,
session loss, and deadlines remain hard failures.

AT-SPI Component bounds are screen-coordinate rectangles. They are emitted as
semantic metadata only when both `visible` and `showing` are present. The
semantic provider never converts those bounds to pixels or uses them to deliver
input.

The `password text` role and explicit password/protected attributes mark an
element protected. Text and value are emitted as `redacted`; native text and
value reads are skipped; and neither `SemanticActionName.SET_TEXT` nor
`SemanticActionName.SET_VALUE` is advertised.

## Native-look lifecycle and outcomes

Each worker retains at most eight immutable looks. A look binds native objects
and exact action indices to the provider generation, worker slot, and worker
generation. The ninth look evicts the oldest. Forged tokens, wrong ownership,
release, shutdown, and worker-generation changes fail exact lookup; this implementation
does not perform fuzzy re-resolution.

Cleanup does not require a live accessibility session: a retained look can be
released after the registry or desktop disappears. Native mutation responses
distinguish call start and return. A deadline during a started mutation is
reported as unknown completion and is never automatically retried. Successful
mutations return bounded text, value, or state readback when available;
readback failure does not erase known provider acceptance.

## Validation

The platform suite uses an injected native backend and the shared
provider conformance mixin. It covers readiness, bounded traversal, topology,
Unicode text, capability mapping, protected redaction, exact and stale looks,
session-loss cleanup, typed faults, mutation/readback causality, and the absence
of system-input fallback on every CI platform.

A live Linux capability run requires an interactive accessibility-enabled
X11 desktop, its session bus and AT-SPI registry, and disposable application
fixtures. Protected-field checks require a fixture that actually publishes a
password role or protected attribute through AT-SPI. The provider does not infer
protection from an application name, window title, or neighboring label.
Native package checks are separate from these provider checks.
