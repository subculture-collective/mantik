# ADR-0004: Web frontend for the terminal app

Status: accepted
Date: 2026-12-12

## Context

The owner wants a web frontend that does everything the
[terminal app](../reference/terminal-app.md) does, so Mantik can be used from
any of the owner's devices.

The terminal app is more than a client of the service API. Its 9 tabs and 40
sections (`tuiTabs()` in `internal/cli/tui_sections.go`) read from four
places:

1. **The service's `/v1` routes.** About 230 handlers on the standard library
   router, behind one bearer token. The API has no OpenAPI description and no
   streaming route.
2. **The host.** `systemctl --user`, `journalctl`, `docker ps` and
   `docker logs` for Mantik's background services, and the free space of the
   state directory.
3. **The app's private files** under `~/.local/state/mantik`: the stock
   watchlist, investigations and daily briefs.
4. **Child processes.** Every change except the watchlist runs a `mantik` or
   `systemctl --user` command as a background job, and the app shows its
   output under Runs › Output. Some of these commands read `DATABASE_URL` from
   a settings file the owner names. Changes to a paper book or a background service, and
   commands that can place paper orders, start only after a confirmation.

A browser can reach only the first of these, and only if it holds the token.
The section loaders return terminal drawing functions
(`func(width int) []string`), so they cannot serve a browser as they are.

## Decision

1. **Backend: a `mantik web` command in the existing binary.** It runs on the
   host as the owner's user, like the terminal app, and:
   - serves the built frontend from `embed.FS`;
   - forwards `/v1/*` to the service and adds the token itself, found the way
     the terminal app finds it, so the browser never sees the token;
   - adds local JSON routes for what the service does not publish: background
     services and their logs, the watchlist, investigations, briefs, the
     command list, and jobs (start, stop, list), with job output streamed as
     server-sent events;
   - starts jobs with the same arguments and confirmation terms as the
     terminal app. An owner book action still names the book version and
     confirmation pin, and the service still refuses a stale one.

   The parts of the terminal app's environment that both apps need (the job
   runner, the service and log readers, the private-file readers) move out of
   the terminal code into a package both use. Loaders that format for the
   terminal stay where they are; the web routes return data.

2. **Frontend: a React and TypeScript single-page app built with Vite.**
   - TanStack Query fetches each section and refetches it on the section's
     interval, as the terminal app does.
   - TanStack Router keeps the tab, section, opened row, filter and sort in the
     URL, so a link opens the same view on another device.
   - TanStack Table with TanStack Virtual draws tables. All stocks has about
     13,200 rows.
   - Lightweight Charts draws the price charts that `ntcharts` draws now.
   - Tailwind CSS and shadcn/ui (Radix) components for layout and dialogs, and
     cmdk for a command palette like `:`. The terminal app's single-key
     actions work in the browser too.
   - tygo generates TypeScript types from the Go types the frontend reads. CI
     regenerates them and fails when they differ from the checked-in copy.
   - pnpm, with Node pinned in `mise.toml` beside Go. Vitest for unit tests
     and a few Playwright flows end to end.

3. **Access: the tailnet only.** The web app can stop services, run any
   `mantik` command and change the paper book, so it is never routed through
   the public edge. It listens on loopback and is published to the tailnet
   with `tailscale serve`, or binds to the host's tailnet address. Tailscale
   accepts tailnet traffic before the host firewall sees it, so the firewall
   does not limit who reaches the app. The app therefore has its own sign-in:
   a session cookie checked against a secret in the private state directory
   (mode 0600). Routes that change anything accept only POST and check that
   the request comes from the app's own origin.

4. **Parity.** The web app is complete when it covers every section in
   `tuiTabs()` and every action in the terminal app reference. The terminal
   app stays; neither replaces the other.

## Alternatives considered

- **Next.js or another Node server.** It adds a second server next to Go, and
  server rendering does nothing for a single-user tool. The host commands,
  private files and jobs would still need Go.
- **Server-rendered HTML with htmx and templ.** One language and no Node
  toolchain. But the app refreshes 40 sections on their own intervals,
  filters 13,000 rows and streams job output, so much of it would still be
  hand-written JavaScript.
- **A desktop app (Wails or Tauri).** It needs an install on each device. A
  browser on the tailnet reaches all of them.
- **Calling the service from the browser.** It covers only the first of the
  four sources and puts the service token in the browser.

## Delivery

Each step is a reviewable PR:

1. The `mantik web` skeleton: embedded assets, the `/v1` forward, sign-in, and
   the Home tab end to end.
2. The read-only tabs that read `/v1`: Stocks, Portfolio, Social, Trading,
   Research and Records.
3. The local routes, and the System and Runs tabs with streamed job output.
4. Actions, with confirmation dialogs.
5. A systemd user unit and `tailscale serve` setup in `scripts/`, with an
   install runbook.

## Consequences

The repository gains a Node toolchain and a frontend build. Go embeds only
files that exist at build time, so `make verify` and the release build must
build the frontend first, and CI needs Node. Built assets stay out of Git.

The service API does not change; the web app adds no route to it. The web
backend can do what a shell on the host can do as the owner, so its sign-in
and tailnet-only listener are part of its safety contract, not optional
hardening.

Research, evaluation and operations stay separate. Like the terminal app, the
web app shows retained records and starts commands. It never places an order
itself, and it treats nothing it displays as evidence.

## Decisions recorded

On 2026-12-12 the owner asked for a web frontend with the terminal app's
functions, accepted the stack above, and asked for this record.
