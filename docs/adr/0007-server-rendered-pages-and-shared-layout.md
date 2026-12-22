# 7. Server-rendered pages in one shared layout

- Status: Accepted (2026-12-22)
- Date proposed: 2026-12-22

## Context

`CLAUDE.md` fixes the approach: server-rendered HTML, mobile-first
responsive layout, and light and dark mode via `prefers-color-scheme` plus a
user toggle. Until now the only pages were the two break-glass pages, each
a complete HTML file with its own stylesheet and theme script. Every module
is about to add pages: catalogue, students, enrolments, and admin. They need
one look, one navigation, and one set of security headers, without breaking
the module boundaries.

## Decision

- **Templates.** Pages use Go's `html/template`, which escapes by context.
  There is no front-end framework, build step or Node toolchain.
- **One layout.** It lives in `internal/platform/web` and holds the
  document head, a skip link, the header, the main navigation, the account
  area (sign in, or the user's name and a sign-out button), the footer with
  the theme toggle, and the `main` landmark. The platform package knows
  nothing about identity or any other module: callers pass it a `Viewer`
  (display name, plus a function answering "does this person hold
  permission X?").
- **Module pages.** Each module keeps its own templates, embedded in its own
  package. A page defines a `main` template; `Renderer.Parse` combines it
  with the layout. Handlers still come from the OpenAPI contract: each page
  is an operation with a `text/html` response and an `x-permission`.
- **Rendering.** Each page is rendered into a buffer before anything is
  written, so a template error gives a clean 500, never half a page.
- **Navigation** is one list, built in `cmd/sms`. Each link names the
  permission its page's route declares, and links the viewer cannot use are
  hidden. This is presentation only: the route's own permission check
  remains the access control.
- **Assets.** One stylesheet and one script (`/assets/app.css`,
  `/assets/app.js`) are embedded in the binary and served with
  `Cache-Control: no-cache`. A module may serve its own page script, as
  identity does for passkeys, and list it in `Page.Scripts`. There are no
  external fonts, CDNs or third-party scripts. System fonts are used.
- **Security headers on every page.** The CSP is `default-src 'none'`, with
  only same-origin script, style, fetch and images, `form-action 'self'`,
  `base-uri 'none'` and `frame-ancestors 'none'`. Inline script and style
  are not allowed, and a test checks the layout has none. Pages also send
  `Cache-Control: no-store` (they can show personal details),
  `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer` and
  `Cross-Origin-Opener-Policy: same-origin`.
- **Progressive enhancement.** Pages work without JavaScript. The script
  only adds the theme toggle, which stays hidden without it. The passkey
  pages are the exception, because WebAuthn needs JavaScript.
- **Theme.** `prefers-color-scheme` by default. The toggle cycles through
  system, light and dark, and remembers the choice in `localStorage`. The
  script runs in `<head>` so the remembered theme applies before the page is
  drawn, avoiding a flash of the wrong theme.
- **Accessibility** to WCAG 2.2 AA: `lang="en-AU"`, landmarks, a skip link,
  visible focus, `aria-current` on the current link, touch targets of at
  least 44 px, contrast checked in both themes, and reduced motion
  respected.
- **Home page.** `/` belongs to the identity module for now. Signed out, it
  offers sign-in, and links to break-glass sign-in when that is set up.
  Signed in, it greets the user and lists their roles, or explains that they
  have none yet. When other modules have content for it, it becomes a
  dashboard that reads their public interfaces.
- **Sign-in and sign-out land on `/`.** Sign-in, through the provider or by
  passkey, lands there instead of the `/me` JSON. Sign-out now answers
  `303 See Other` to `/`, so the header's plain HTML form works.

## Alternatives considered

- **htmx, or a single-page app (React, Vue and the like).** Both add a
  JavaScript dependency or build chain, and an SPA contradicts the
  server-rendered rule. htmx may be worth a decision record later, for
  partial page updates, once a page needs them.
- **A CSS framework (Bootstrap, Tailwind).** A few hundred lines of plain
  CSS with custom properties cover what is needed. Tailwind would need a
  build step.
- **Fingerprinted asset names with long cache lifetimes.** Faster repeat
  visits, but it needs a hashing step and a URL map. `no-cache` costs one
  revalidation per asset per page, which is negligible for an internal
  system. Revisit if the assets grow.
- **A separate presentation module owning every page.** It would have to
  reach into every module's data. Keeping pages in the module that owns the
  data respects the boundaries.

## Consequences

- New pages are a contract entry, a template that defines `main`, and a
  handler that calls `Render`. They get the layout, headers and navigation
  automatically.
- The CSP will need changing, through a new decision record, if a page ever
  needs a third-party resource.
- JSON endpoints such as `/me` remain for scripts and tests. Browsers use
  the pages.
- Browser behaviour is checked by hand for now. An automated browser test
  in CI would need its own decision record.
