# Web app on the tailnet

Run [`mantik web`](../reference/web-app.md) as a user service on the host and
publish it over HTTPS to the tailnet with `tailscale serve`. Nothing here
opens a public route or touches the public edge.

## Access model

`mantik web` listens on `127.0.0.1:40881` only. `tailscale serve` proxies
`https://<host>.<tailnet>.ts.net:8443` to it, with a certificate Tailscale
issues. Devices outside the tailnet cannot resolve or reach that name.

Tailscale accepts tailnet traffic before the host firewall sees it (its
`ts-input` chain runs ahead of ufw), so ufw rules do not limit which tailnet
devices reach port 8443. **The app's sign-in is what limits access.** Every
device on the tailnet can load the sign-in page; only a device that opened a
link from `mantik web link` gets a session.

Port 443 on the host may already be published by another app; check
`tailscale serve status` first and keep 8443, or pick another free HTTPS port,
so this setup does not replace it.

## Install

Needs the `mantik` binary in `~/.local/bin` (from `scripts/install.sh` or
`make install`) and a running service.

1. Install and start the unit:

   ```bash
   install -m 0644 scripts/systemd/mantik-web.service ~/.config/systemd/user/
   systemctl --user daemon-reload
   systemctl --user enable --now mantik-web.service
   systemctl --user status mantik-web.service --no-pager
   curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:40881/sign-in   # 200
   ```

   The unit restarts `mantik web` 10 seconds after a failure. It finds the
   service token the way the terminal app does, so it needs no environment
   file.

2. Publish it on the tailnet:

   ```bash
   tailscale serve status                        # see what is published already
   tailscale serve --bg --https=8443 http://127.0.0.1:40881
   tailscale serve status                        # now also lists :8443
   ```

   Changing serve settings needs root or the Tailscale operator setting
   (`sudo tailscale set --operator=$USER`).

3. Sign in from a device on the tailnet. On the host (over SSH from a phone
   works too):

   ```bash
   mantik web link --url https://<host>.<tailnet>.ts.net:8443
   ```

   Open the link on the device and press **Sign in**. To skip `--url` next
   time, set `MANTIK_WEB_URL=https://<host>.<tailnet>.ts.net:8443` in the
   shell profile.

## Check

- From a device on the tailnet, `https://<host>.<tailnet>.ts.net:8443/sign-in`
  loads over HTTPS with a valid certificate.
- After signing in, the browser's developer tools show the `mantik_session`
  cookie as Secure, HttpOnly and SameSite=Strict. `tailscale serve` sends
  `X-Forwarded-Proto: https` from loopback, which is what marks it Secure.
- From a device outside the tailnet (a phone on mobile data with Tailscale
  off), the name does not resolve and the address does not answer.
- `journalctl --user -u mantik-web.service` shows `mantik web listening` and
  no service token.

## Update

`mantik web` runs the installed binary. `make update` replaces it and
restarts the unit. After `scripts/install.sh` or `make install` replaces it,
restart the unit yourself:

```bash
systemctl --user restart mantik-web.service
```

A restart ends the runs started from the web app.

Sessions survive a restart. A sign-in link used in the minute before a
restart could be used once more until it expires (at most an hour).

## Undo

```bash
tailscale serve --https=8443 off              # stop publishing; leaves port 443 alone
systemctl --user disable --now mantik-web.service
rm ~/.config/systemd/user/mantik-web.service
systemctl --user daemon-reload
```

To also sign out every device, delete `~/.local/state/mantik/web-sign-in.key`;
the next `mantik web` makes a new key.
