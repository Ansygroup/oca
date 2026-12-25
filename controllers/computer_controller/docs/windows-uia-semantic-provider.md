# Windows UI Automation semantic provider

The Windows semantic provider is `windows_uia`. It uses the native Windows UI
Automation COM client interfaces through `comtypes` inside the supervised
semantic worker. UIA elements and control-pattern interfaces remain in that
process; responses contain only bounded contract values and opaque look and
element identities.

## Readiness and COM ownership

Readiness requires Windows, `UIAutomationCore.dll`, the Windows-only `comtypes`
dependency, an interactive user session, and access to the target process.
Both source and packaged service entrypoints strictly establish per-monitor-v2
DPI awareness before importing the application runtime. The health-only ASGI
application and its lifespan do not mutate the DPI state of embedding hosts,
test runners, or reload controllers. The worker-side UIA backend verifies the
process-wide context before importing `comtypes` and remains unavailable when
it cannot prove per-monitor-v2 awareness. This covers direct provider and
reload-child startup without collecting UIA geometry under an incompatible
context.

The worker owns one MTA COM apartment on its non-UI worker thread. All UIA
creation, traversal, retained elements, pattern calls, and cleanup stay on that
thread. This follows Microsoft's guidance for desktop-wide UIA clients:
<https://learn.microsoft.com/en-us/windows/win32/winauto/uiauto-threading>.
COM initialization, typelib generation, or UIA object-creation failures leave
the backend unavailable with no retained partial binding state, allowing the
worker to report readiness instead of crashing.

Every native boundary checks the absolute monotonic request deadline before and
after the COM call. A COM call that does not return is bounded by the parent
worker transport deadline; the supervisor terminates that worker generation.
The request is never replayed after a mutating call may have started.

UIA cannot cross the Windows security boundary into every elevated or
different-user process. Access denial reports a typed `provider_unavailable`
error. The service does not attempt elevation or substitute system input.

## Root locators and process identity

The UIA worker implements `ENUMERATE_ROOTS`, so semantic discovery does not
depend on a visual adapter. Unfiltered discovery returns the desktop plus
bounded immediate top-level UIA control-view windows. A PID-filtered request
returns every exact top-level window for that PID and no desktop root. A caller
requiring a unique window accepts exactly one result, reports not found for
zero, and reports ambiguity for more than one; the provider never picks the
focused, largest, or first match.

Top-level discovery uses the UIA Control View walker. It retains at most 10,000
children and performs one additional sibling probe to detect overflow before
returning the typed capacity failure. Walker navigation observes a mutable UIA
tree, so a candidate that disappears while its identity is read is skipped
because it is no longer an authoritative live root.

Desktop roots use `desktop` and provider identity `uia:desktop`. Exact
top-level window roots use `window:<decimal HWND>` together with PID and
`process_generation`. Window provider identity is a bounded digest of HWND and
UIA RuntimeId, so reuse of an HWND inside the same process is detectable. The
process generation is safe-integer Unix-epoch microseconds derived from the
creation `FILETIME` returned by `GetProcessTimes`. Runtime identity and process
generation are verified again during resolution.

Root enumeration snapshots the foreground HWND once and marks only its exact
top-level descriptor active. The separate focused flag continues to represent
`CurrentHasKeyboardFocus` on that top-level UIA element, so a window remains
active when one of its descendants owns keyboard focus.

Provider generation equals the supervised worker generation in this implementation. A
worker replacement therefore invalidates prior discovery and requires fresh
enumeration. `application:<pid>` is deliberately unsupported: the Windows implementation
roots are exact top-level HWNDs, not synthetic application aggregates. Root
resolution never substitutes the foreground window, a title match, or a
similar process.

## Supported pattern mapping

Control patterns are mutation authority; `ControlType` is descriptive only.
Pattern availability is queried for each observed element, and read-only Value
or RangeValue patterns do not advertise mutation.

Toggle and ExpandCollapse state serialization preserves every documented UIA
enum value, including indeterminate, partially expanded, and leaf states.

| Native UIA evidence | Semantic operation |
|---|---|
| Invoke pattern | `press`, `invoke` |
| Toggle pattern | `press` |
| SelectionItem pattern | `press`, `select` |
| non-leaf ExpandCollapse pattern | `press`, `expand`, `collapse` |
| writable Value pattern | `set_text` |
| writable RangeValue pattern | numeric `set_value` |
| writable RangeValue with positive finite SmallChange | `increment`, `decrement` |
| currently vertical Scroll pattern | `scroll_up`, `scroll_down` |
| currently horizontal Scroll pattern | `scroll_left`, `scroll_right` |
| `IsEnabled == true` and `IsKeyboardFocusable == true` | `focus` through `SetFocus` |

Focus is the one explicit property-authorized exception to the pattern rule.
It is advertised only when both UIA properties are known true, and both are
read again immediately before `SetFocus`. A missing, unavailable, false, or
changed property refuses the operation before a native mutation starts.
`SetFocus` does not activate a window and has no system-input fallback.

For semantic scrolling, `amount` is an exact count of UIA semantic steps. One
Windows UIA step is one `ScrollPattern.Scroll` call with `LargeIncrement` or
`LargeDecrement` on the requested axis and `NoAmount` on the other axis. A
successful result reports `scroll_unit="uia_large_increment"` together with
`requested_units` and `completed_units`. If a later step fails, the typed
failure carries the same unit and the known completed count in `safe_details`;
the provider does not replay the remaining steps. A native scroll call that
returns before the post-call deadline check is included in the completed count.

A single left semantic click uses the existing Windows fallback order: Invoke,
Toggle, SelectionItem, then ExpandCollapse. Right, middle, and multi-click
semantic actions are refused.

The provider advertises mutation capabilities only for supported standard UIA patterns. A control without an applicable pattern receives no semantic mutation capability. Standard UIA patterns exposed through OS proxies follow the same policy.

No coordinates, `ElementFromPoint`, `PostMessage`, `SendInput`, or keyboard/
mouse fallback is part of this provider.

## Observation, bounds, and protected values

The provider traverses the UIA control view breadth-first under node, depth,
field, child-query, and deadline bounds. Immediate children are streamed with
`ControlViewWalker.GetFirstChildElement` and `GetNextSiblingElement`; at most the
remaining node budget or 10,000 children are retained, followed by one overflow
probe. Required control type, root identity, defunct elements, session loss,
and deadlines are hard failures. Optional metadata and unavailable patterns
under-report. UIA bounding rectangles are serialized as semantic
screen-coordinate metadata only; they never ground input.

Optional-property read failures also under-report without discarding the node.
An unreadable `IsPassword` property is treated as protected so observation
fails closed.

TextPattern reads request at most the configured limit plus one character so
truncation is detected without requesting an unbounded document range.
ValuePattern and RangeValuePattern provide bounded serialized value evidence.
`IsPassword` marks an element protected: serialized `text` and `value` are
`redacted`, native Text/Value reads are skipped, and `SET_TEXT`, `SET_VALUE`,
`INCREMENT`, and `DECREMENT` are neither advertised nor dispatched. Protection
is rechecked immediately before any retained element performs one of those
value-changing operations.

## Native looks, outcomes, and diagnostics

Each worker retains at most eight immutable looks. A look binds UIA elements,
the exact patterns/actions observed, provider generation, worker slot, and
worker generation. The ninth look evicts the oldest. Forged tokens, wrong
ownership, release, shutdown, or worker replacement fail exact lookup; this implementation
does not fuzzy re-resolve a target.

Mutation responses distinguish native call start from return. Successful
Value, RangeValue, SelectionItem, Toggle, and ExpandCollapse calls return safe
readback when available. A readback failure after a known successful mutation
does not erase provider acceptance. COM exception text and native objects are
never placed in public errors or telemetry.

RangeValue set, increment, and decrement operations are exact. A computed value
outside the element's current minimum and maximum is rejected before native
mutation rather than silently clamped to a boundary.
