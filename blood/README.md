# clack-blood

A small Slack client on the [Blood](https://github.com/anomalyco/blood) UI toolkit (v0.0.21). It reads
the channels you're in and their latest messages with Go Clack's sign-in. It can't send.

## Run

Download `clack-blood-*` from a `blood` workflow run, unpack it and run `./clack-blood`. Sign in with Go
Clack first. On Linux keep `libwgpu_native.so` beside the binary.

- `CLACK_CONFIG_DIR` (or `CLACK_HOME`): where `creds.json` is, if not Clack's usual directory.
- `CLACK_GO_BIN`: the Go Clack that **Return to Go Clack** starts. Default: `clack` from `PATH`, then
  `/Applications/Clack.app`.
- `--demo`: made-up content, no sign-in, no network.

## Limits

- Requests go through the system `curl`. Slack's Enterprise Grid has signed sessions out over an
  unfamiliar TLS handshake ([SIGNOUT-AUDIT](../docs/SIGNOUT-AUDIT.md)), and curl's hasn't been tested
  against it. Use an account you can sign back in to.
- DPoP-bound sessions are refused.
- No realtime socket: the open channel reloads every 30 s, and ⌘R / Ctrl+R reloads now.
- Channels only (no DMs), the latest 40 messages, plain text.
- Don't run it beside Go Clack on the same sign-in: both save rotated cookies to `creds.json`.
