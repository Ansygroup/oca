# Dashboard UI checklist

The VM dashboard (`assets/index.html`, `assets/app.css`, `assets/app.js`) is
OCA's face: one white page, nothing shown until the user asks, then a
view-only live desktop with OCA's own cursor. This file records the
2026-12-25 UI pass so the next change can re-run the same checks instead of
re-deriving them.

Method: UI/UX Pro Max priorities 1–10 applied from the read methodology
(no external code installed or run, no text copied; its LICENSE file was
not inspected, so no licence claim is made here) and the unslop process —
audit, direction, nine passes, checklist. Unslop is by Damir Sokolovsky
(@heydamir), https://github.com/heydamir/unslop, CC BY 4.0; see
THIRD_PARTY_NOTICES.md.

## Direction (5 lines)

- Product: a quiet page over working desktops; ask, and it shows you.
- Character: calm, exact, honest about state; never decorative noise.
- World: one white page (black in dark scheme), one accent, system type.
- Moments: the greeting, the one status pill, the live window, the cursor.
- Signature: nothing appears until asked; state is words first, colour second.

## Audit findings fixed in this pass

1. Row titles inherited the faint colour from `.row span` and rendered at
   3.51:1. Titles are now `--text`; the faintest text token is `#6e6e73`
   (5.07:1 on white, 4.91:1 on the page background).
2. The footer composer ("Tell OCA what to do… Start") had no backend
   endpoint and did nothing. Removed; the view switcher is the only
   footer control. Do not re-add a composer until a real endpoint exists.
3. The live window always said "live", including while disconnected or
   failed. The indicator now follows the real connection state:
   Connecting / Live / Disconnected / Unavailable / No desktop.
4. The status pill claimed every desktop was "working". Counts are now
   honest: total, working, needs you, or all quiet.
5. The clock element existed but was never populated. It now shows the
   local time and updates every 30 seconds.
6. Mobile chips wrapped to two lines inside 40px page padding. Padding is
   20px under 640px, chips never wrap their labels, and the address bar
   hides under 480px instead of squeezing the live indicator.
7. Motion ran 450–550ms. Panel rise is 240ms, cursor travel 280ms, click
   ring 300ms, hover/active 150–180ms; `prefers-reduced-motion` disables
   all of it, not just the panel and cursor.
8. An unreachable desktop read as "all quiet" under a hero claiming
   "Your desktops are working." Unreachable/degraded/offline now count
   as needs-you (word-boundary tokens, so "inactive" is not active),
   and the hero line follows the same counts as the pill.
9. The live subtitle statically said "Watching OCA work" while the
   badge said Unavailable (unsupported desktop type). The subtitle now
   follows the connection state; "Watching" appears only when live.
10. Show me logged a console 404: the cursor endpoint resolved
    credentials via `store.Get`, so a registered VM pending credential
    migration answered 404 and EventSource retried it. Existence is
    now checked against the registry list (unknown VM still 404);
    the password endpoint answers 409 for unresolved credentials and
    200-empty for none stored; the inventory carries
    `hasDesktopPassword` so the page states unavailable states before
    making any request. A data-URI favicon removes the icon request.

## Pre-delivery checklist

Accessibility (priority 1)

- [x] Every text colour ≥ 4.5:1 on its background, light and dark:
      text 16.28:1 / 19.3:1, muted 7.65:1 / 12.5:1, faint 4.91:1 / 6.61:1
      (on card), accent button label 4.70:1, orange 5.33:1 / 9.54:1,
      green 5.08:1 / 8.42:1. Measured with the WCAG relative-luminance
      formula, not eyeballed.
- [x] Visible focus on every interactive element: 3px accent outline,
      2px offset (inset on rows so it is not clipped by the group).
- [x] Keyboard: all controls are native buttons; view changes move focus
      to the new heading; Escape returns to the quiet page; skip link.
- [x] aria: view chips carry `aria-pressed`, the status pill is labelled
      "Show all desktops" with a polite live region, rows are labelled
      "name, status. Show desktop", the live status is `role="status"`,
      decorative dots/chevrons/logo are `aria-hidden`.
- [x] Status is never colour-only: counts, group labels and the live
      indicator are words; colour only reinforces them.
- [x] `forced-colors` borders for cards, chips and the window.

Touch and interaction (priorities 2–3)

- [x] Every target ≥ 44×44px: chips 44px tall, status pill 48px, rows
      68px; gaps ≥ 8px between targets.
- [x] Hover and active states on chips, rows and the status pill;
      transitions 150–180ms, no layout shift.
- [x] No dead controls: every button does what its label says.

Layout and type (priorities 4–6)

- [x] No horizontal scroll and no clipped text at 390px or 1280px
      (verified in headless Chromium with synthetic data).
- [x] Body 16px, line-height 1.5; secondary text 14–15px at ≥ 4.5:1;
      tabular numerals for the clock and address.
- [x] One accent, one neutral ramp, two type weights per role, sentence
      case, no emoji anywhere; icons are inline SVG (chevrons, cursor).

Motion and feedback (priorities 7–8)

- [x] All motion 150–300ms, one easing family, no loops.
- [x] `prefers-reduced-motion` disables animation and transitions.
- [x] Loading, empty, error and disconnected states are explicit text,
      announced via live regions; the empty state says the page refreshes
      on its own (it polls every 15s).

Honesty (priorities 9–10)

- [x] No invented claims or data: counts come from `/api/vms`, the live
      indicator from the real RFB connection events, the cursor only
      from real agent events.
- [x] Screenshots for this pass used synthetic desktops and are labelled
      as such wherever they are shown.
- [x] `go test ./internal/vmdashboard/` passes; asset tests pin the 44px
      chip, the faint token, reduced motion, aria wiring and the absence
      of the dead composer.

## Re-running the visual check

Serve `assets/` with any static server, stub `/api/vms` with synthetic
desktops (one waiting, one running, one idle), and screenshot idle / all /
live at 1280×900 and 390×844, light and dark. Read every word in the
screenshots before shipping; check target sizes and `scrollWidth` in the
DOM rather than trusting the picture.
