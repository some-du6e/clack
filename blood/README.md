# clack-blood

A small Slack client on the [Blood](https://github.com/anomalyco/blood) UI toolkit (v0.0.21). It reads
the channels you're in and their messages with Go Clack's sign-in, opens threads, adds and removes
reactions, and sends plain-text messages and replies.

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
- No realtime socket: the open channel asks for new messages every 3.5 s and reloads in full
  every 30 s, and so does the open thread; ⌘R / Ctrl+R reloads now. Sending is plain text only (no
  edits or uploads).
- A thread opens beside the channel, from the reply bar or the Reply button on a hovered message.
  Escape closes it. Replies can't also be sent to the channel, and there's no Threads view or
  unread marks. A thread over 1,000 replies loads the rest as it polls.
- Reactions: clicking a pill adds or removes yours, and the hover `+` button next to Reply opens a
  quick reaction picker with common Slack shortcodes and a filter box for any custom shortcode.
  Common emoji draw as emoji on macOS; the rest, workspace emoji among them, read `:name:`. On Linux
  every pill does, because Blood's Linux renderer has no colour fonts. Reactions other people change
  show up on the 30 s reload.
- Channel quick-switcher: press ⌘K / Ctrl+K (or click **Jump to…** in the sidebar) to filter
  channels and DMs by name (`#` for channels, `@` for DMs) and jump with Enter.
- Messages load 40 at a time, with **Load older messages** at the top for the page before. They're
  decoded: Slack mrkdwn (links, mentions, entities), attachments
  and Block Kit blocks (headers, sections, context, dividers, rich text and lists) become
  plain lines and cards; a message with only blocks or attachments shows them instead of
  `(message with no plain text)`. Channels, private channels and DMs are listed, channels
  first; DMs are named after their partner.
- Don't run it beside Go Clack on the same sign-in: both save rotated cookies to `creds.json`.
