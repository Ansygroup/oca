# macOS semantic provider

The macOS semantic provider is `macos_ax`. It uses PyObjC's
`ApplicationServices` bindings inside the supervised semantic worker. AX
objects remain in that child process; worker responses contain only normalized
contract values, opaque look IDs, opaque element tokens, and hashed provider
node identities.

## Readiness and authorization

`probe` calls `AXIsProcessTrusted()`. A missing or revoked Accessibility grant
returns `ready=false`; native commands fail with the typed
`provider_unavailable/accessibility_not_authorized` worker error. Authorization
is checked again before every native command, so revocation after readiness
fails closed. The provider does not request permission by showing a system
prompt. Operators must grant Accessibility access to the signed executable in
System Settings and restart it when macOS requires that after a signing change.

Screen Recording permission is unrelated to this provider and is reported by
the macOS visual adapter.

## Root locators

Application roots use a PID and `application:<pid>` as the native surface
identity. Window roots use the same PID and either `window:<AXWindowNumber>` or
`identifier:<AXIdentifier>`. When neither is available, the worker uses a
`window-token:<token>` instead of the window's list position. Desktop roots
omit the PID and use `desktop` or `system-wide`.

The worker implements `ENUMERATE_ROOTS` for the HTTP/root-registry seam. It
returns the desktop root plus bounded application and window descriptors, with
PID/process-generation identity and the same native surface locators accepted
by observation.

The locator is authoritative input from the root registry. The provider resolves it
exactly and returns `root_not_found` when it cannot identify the requested AX
application or window. It never substitutes the focused application or a
similarly titled window.

Desktop scope is a worker-local composite of AX applications reported by
`NSWorkspace`. Discovery has a one-second total budget and a 50 ms AX role
probe per process. Processes that cannot answer AX are excluded; if discovery
exhausts its budget, the desktop root carries an explicit retained frontier
instead of delaying the complete request.

AX position and size attributes are global macOS logical points. They are
serialized only as semantic bounds. The semantic provider performs no
point-to-pixel conversion and never uses those bounds for input fallback.

## Supported mapping

| Native AX evidence | Semantic operation |
|---|---|
| `AXPress` action | `press` |
| `AXConfirm` action | `invoke` |
| `AXIncrement` / `AXDecrement` action | `increment` / `decrement` |
| `AXShowMenu` action | `show_menu` |
| settable `AXFocused` | `focus` |
| settable `AXValue` on text fields/areas | `set_text` |
| settable `AXValue` on other controls | `set_value` |
| settable `AXSelected` | `select` |
| settable `AXExpanded` | `expand` and `collapse` |

A single left semantic click selects advertised `press`, then advertised
`invoke`; a single right click requires `show_menu`. Middle and multi-click
semantic actions are refused. No AX mapping emits pointer, keyboard, Quartz,
or application-activation input. Scroll is not advertised because macOS AX
does not provide a safe directional operation matching the contract.

`AXSecureTextField`, the secure-text subrole, and `AXProtected=true` mark a
node protected. Value and text are always emitted as `redacted`; protected
value mutation returns `protected_value` before a native call starts.

## Bounds and lifecycle

Traversal requests at most the remaining node capacity from `AXChildren`,
checks the absolute deadline around every native operation, configures the AX
messaging timeout from the remaining deadline, and reports node, depth,
deadline, or field truncation explicitly. Native attributes are reduced to
bounded text, JSON-safe scalar, role, state, action, relationship, and geometry
values.

Some applications return generic AX failures for optional attributes or child
relationships that are otherwise safe to omit. Optional attributes then become
`not_supported`; an incomplete child relationship preserves the node as a
`field_limit` frontier. A deadline before the root is complete remains a typed
hard failure; a deadline after at least one complete node preserves that bounded
partial tree with a `deadline` frontier. Required role failures unrelated to a
deadline, authorization loss, invalid native elements, and mutation failures
remain typed hard failures.

Each worker retains at most eight immutable look records. A look binds opaque
tokens to exact worker-local AX objects, provider generation, worker slot, and
worker generation. The ninth observation evicts the oldest look. Release,
restart, shutdown, a forged token, or a stale generation fails exact lookup;
there is no fuzzy re-resolution in this implementation.

## Validation

The platform suite uses an injected AX backend to cover authorization
missing/restored, bounded traversal, topology, role/action mapping, protected
redaction, exact and stale looks, native faults, mutation/readback causality,
and the shared provider conformance contract on every CI platform.

Live validation requires an Accessibility-authorized desktop and a disposable
application fixture. Exercise permission loss/restoration, bounded observation,
retained-look integrity, native mutation/readback, and target termination.
Native package signing and notarization checks are separate from provider tests.
