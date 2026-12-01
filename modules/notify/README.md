# Notify

Notification channels for UniDash: ntfy, Telegram, Discord, Slack, Gotify, Matrix, Pushover, email and webhooks.
Other modules, the scheduler's rules, reports and UniDash's [on-call](#on-call) send messages through its hidden
`send` action. Its widget lists the channels with how their last send went, has a **Test** button for each, shows
what was sent, and adds, edits and deletes channels.

It's a server source: *Server settings → Server sources → Add → Notify*, under a name like `notify`. Several sources
can hold different sets of channels (`notify`, `notify-oncall`). It's a small Go program (in `collector/`, built
into `bin/` by `build.sh`) that needs nothing installed.

## Channels

Each channel is a row of the source's `channels` [records](#records), made with **New channel** in the widget and
changed with **Edit** in its row's menu. A channel has:

- **Name**: what senders and on-call's routes call it, like `phone` or `team`: letters, digits, `-`, `_` and `.`.
  Two channels can't share a name; the second one says so and isn't used.
- **Sends through**: one of the types below, with that type's fields.
- **Gets the messages that name no channel**: on by default. A message that names no channels goes to every
  channel with this on.
- **Note**: what it's for, if you like.

Changes take effect at once: the source reads them as they're saved.

## Secrets

Paste passwords, tokens and webhook URLs straight into a channel's fields. Since anyone who may see the module can
read its records, the source takes them out at once: it keeps each in its own folder (`$UNIDASH_STATE/secrets.json`,
which nothing in UniDash shows), writes the channel again with `${<channel's key>_<field>}` in its place, like
`${channelmil3x9ab_token}`, and uses it. The channel works straight away; the pasted value sat in the records only
for that moment. To change one, edit the channel and paste the new value over the `${…}`.

What's kept apart: passwords, tokens, Discord's and Slack's webhook URLs, a generic webhook's URL (it may hold a
key), and an ntfy topic on ntfy.sh without a password (anyone who knows one reads it). Servers, chats, rooms, user
names, addresses and topics on servers of your own stay as they are, for everyone who sees the widget to read.

**Secrets by name** still work: the source's **Secrets** setting holds lines of `name=value`, and any field can
name one as `${name}`, in whole or in part (a server as `${ntfy_server}`, say). A line of Secrets wins over a kept
secret of the same name. Secrets are never shown again, never sent to the browser, and errors that would quote one
show `***` instead.

**Who can see what**:

- Anyone who may see the module: each channel's name, type, what it sends to (never a secret: a webhook by its
  service or host), and how its sends went.
- Whoever may edit channels (the `edit-channels` action) also opens their fields in the form, where secrets show as
  `${…}`. When they save a pasted secret, that save is in the audit log like any change of records: a column of
  over 40 bytes by its name alone, a shorter one with its value.
- Only admins set Secrets, and nobody reads them back.

**Who may edit channels can send the secrets elsewhere**: pointing a channel that uses `${mail_password}` at a mail
server of their own would hand them the password. So give `edit-channels` (*Server settings → Users*) only to
people you'd trust with the secrets; *Send test* is the `test` action alone. To stop even them, put the whole
address in Secrets too (`${hook_url}`, a server as `${ntfy_server}`).

## Channel types

### ntfy

- **Server**: empty for ntfy.sh, or your own, like `https://ntfy.example.com`, or `http://192.168.1.10:8080` on your
  network.
- **Topic**: install the ntfy app and subscribe to it. On ntfy.sh anyone who knows a topic can read it, so make it
  long and random; on ntfy.sh without a password the source keeps it out of sight, as it does a password.
- **User** and **Password or access token**: for a server with logins. For an access token (`tk_…`), leave the user
  empty and give the token as the password.

The title goes in the `Title` header, the severity sets `Priority` (info 3, warning 4, critical 5) and an emoji tag,
and a link becomes `Click`.

### Telegram

- **Bot token**: in Telegram, talk to **@BotFather**, send `/newbot` and follow it. It gives you the token,
  `123456789:AAH…`.
- **Chat**: send your bot a message (or add it to a group and say something there), then open
  `https://api.telegram.org/bot<token>/getUpdates` in a browser: `"chat":{"id":987654321` is the chat's id. Groups
  have negative ids (`-100…`); for a channel, make the bot an admin and use `@channelname`.
- **On-call's buttons answer inside Telegram**: see [On-call](#on-call).

Messages are plain text (no parse mode), so nothing in them is read as formatting.

### Discord

- **Webhook URL**: *Server settings → Integrations → Webhooks → New Webhook*, pick the channel, *Copy Webhook URL*,
  and paste it.

Mentions are turned off, so a log line with `@everyone` in it pings nobody. Messages over Discord's 2000 characters
are cut, ending with `…`.

### Slack

Either:

- **Incoming webhook URL**: create an app at api.slack.com/apps, turn on *Incoming Webhooks*, *Add New Webhook to
  Workspace* and pick a channel; paste the URL.
- Or a **Bot token** and a **Channel id**, which can also upload files (the PDFs and PNGs of UniDash's reports): give
  the app the `chat:write` and `files:write` scopes, install it, invite the bot to the channel, and give its token
  (`xoxb-…`) and the channel's id (in the channel's details, `C0123456789`).

### Gotify

- **Server**: like `https://gotify.example.com`, or with a path, `https://example.com/gotify`.
- **App token**: *Apps → Create application*, and copy its token.

Priorities are 4 (info), 7 (warning) and 10 (critical).

### Matrix

- **Homeserver**: the host Element shows as your server's address for the client API, like
  `https://matrix-client.matrix.org` for matrix.org accounts (no `.well-known` lookup is done).
- **Access token**: make an account for the bot (or use your own) and invite it to the room. In Element, *Settings →
  Help & About → Access Token*.
- **Room**: an alias, `#alerts:example.org`, looked up on every message, or a room id, `!AbCdEf:example.org` (the
  room's *Settings → Advanced*), which skips that.

The title is in bold, and each message has a transaction id of its own.

### Pushover

- **App token**: create an application on pushover.net (*Create an Application/API Token*).
- **User key**: on your pushover.net dashboard.

Priorities are -1 (info: no sound), 0 (warning) and 1 (critical: past quiet hours); a link becomes the message's URL.

### Email

- **Mail server**, like `smtp.gmail.com`, and its **Encryption**:
  - *STARTTLS* (port 587 by default) fails rather than send anything unencrypted, the password above all.
  - *TLS from the start* (port 465 by default).
  - *None* (port 25 by default): only for a relay on the same machine or network.
- **Port**: empty for the encryption's.
- **User** and **Password**: the login, when the server wants one (PLAIN or LOGIN).
- **From**: the sender; empty, the user when it's an address. **To**: addresses separated by commas; empty, the
  sender, so mailing yourself needs neither.

**Gmail**: turn on 2-Step Verification, then create an app password at myaccount.google.com/apppasswords, and put
its 16 letters, without the spaces, as the password.

Messages are plain text in UTF-8, with the severity's emoji in front of the subject for warnings and critical ones.
Lines longer than SMTP's 998 bytes are broken onto several, on whole characters.

### Webhook

- **URL**: `https://…` or `http://…`.
- **User** and **Password**: a login (basic auth), if it wants one.

It POSTs JSON, with the title as the text when there's no text, so no service gets an empty message:

```json
{"title": "Backup failed", "text": "nightly: exit 2", "severity": "critical", "link": "", "source": "UniDash",
 "time": "2026-11-14T10:00:00Z"}
```

A service's own webhook URL is sent in that service's format instead, and the widget says so (*Discord, from a
webhook URL*): Discord's (`https://discord.com/api/webhooks/…`, also `discordapp.com`), Slack's
(`https://hooks.slack.com/services/…`), a Telegram bot's `https://api.telegram.org/bot<token>/sendMessage?chat_id=…`,
an ntfy.sh topic (`https://ntfy.sh/<topic>`) and Gotify's `https://<server>/message?token=…`.

## Moving from version 1

Version 1 kept the channels in a **Channels** setting, one URL per line, and the names for messages that name none
in **Default channels**. When version 2 starts, it moves them into the channels table once, and takes both settings
away:

- Each line becomes a channel of the same name (a line without one is called by its type, `ntfy`, and a second of
  the same type gets its line number too, `ntfy-4`), so senders and on-call's routes still find it. Default channels
  becomes each channel's *Gets the messages that name no channel* (every channel, when it was empty).
- Its passwords, tokens and webhook URLs, and an ntfy topic on ntfy.sh without a login, are kept by the source in
  its own folder, as [pasted ones are](#secrets), and the channel names them as `${<channel>_<field>}`, like
  `${phone_password}`. To change one, paste the new value in the channel, or add a line of that name to **Secrets**.
- A line it can't read becomes a channel without a type, whose note says why; its text is kept as the secret
  `${<name>_line}`. Pick a type for it, or delete it.
- Until the move has happened, sends still use the old setting.

Version 1's widget, `test.sh` and `curl` are gone.

## Own channels

**Own channels** (`no` by default) lets on-call contact routes give a whole channel URL of a person's own: see
[On-call](#on-call).

## The widget

On top, a problem when there's one, a note after the move from version 1, and the counts: channels, notifications
sent in the last 24 hours, and those that failed on a channel. Then two tabs:

- **Channels**: **New channel** and **Send test** (to every channel), and a row per channel: its state (*Sent*,
  *Failed*, *New* for one that sent nothing yet, *Broken* for one that can't be used, with why), name, what it sends
  to, whether it gets the messages that name none, when it last sent and how that went. **Test** sends it a test
  message; its menu has **Edit**, **Duplicate** and **Delete**.
- **Sent**: the last 30 notifications, the newest first: whether every channel took it, when, its title and
  severity, and how each channel did.

Buttons show only to people who may press them, and reports leave them out.

**Card options** (the card's *Edit* dialog):

- *Shows*: the channels and what was sent (the default), or one of them.
- *Channels as*: a table with buttons (the default), or a list, for small cards.
- *Counts at the top*: on by default.

**Viewer's choice** (the corner menu): *Sent*: everything, or the failures only.

## Sending from other modules

Run the source's hidden `send` action through the API, with the module's own `$UNIDASH_URL` and `$UNIDASH_TOKEN`
(`notify` is the source's name), through `unidash api` so the token stays off the command line:

```sh
"$UNIDASH_BIN" api POST /api/feeds/server/notify/actions/send \
  '{"args":{"title":"Backup failed","text":"nightly: exit 2","severity":"critical","channels":"phone,mail"}}'
```

| Argument | |
|---|---|
| `title` | the subject or title (default `UniDash`) |
| `text` | the message |
| `severity` | `info` (default), `warning` or `critical` |
| `link` | optional, `http://` or `https://`: ntfy opens it on a tap, the others add it to the text |
| `channels` | optional channel names, separated by commas; default the channels that get the messages that name none |
| `to` | optional, for [on-call](#on-call): a person's address on those channels, or a channel URL of their own |
| `ack`, `resolve` | optional, for [on-call](#on-call): `http://` or `https://` links that acknowledge and resolve a page, made buttons on ntfy and Telegram |
| `files` | optional, for UniDash's reports: files to attach, one per line, as `/api/reports/files/<key>/<name>` (fetched from `$UNIDASH_URL`, up to 25 MB each). Email attaches them to the message; Telegram, Discord, ntfy and Slack with a bot token send them after it; the other channels have the link only, and say so: `go: sent, with the link instead of 2 files` |

It answers with one line per channel, like `phone: sent` or `mail: failed: 535 Login denied`, and a name it doesn't
have as `nosuch: failed: no such channel`. When every channel failed, the action fails too (HTTP 502, with the same
lines). Arguments it refuses (a bad severity, link or address, nothing to send) fail it with a line saying why.

- Channels are sent to side by side. A request has 20 seconds; one whose connection was refused, or that the service
  answered with 429, 502, 503 or 504, is tried once more after 2 seconds. A send ends within 50 seconds.
- UniDash allows at most 16 arguments of up to 4096 bytes each; line breaks are fine, carriage returns and NULs aren't.
- Build the JSON with a real encoder (`jq -n --arg t "$title" '{args: {title: $t}}'`, or `json.dumps`): a quote or
  backslash in a text pasted into a string breaks it.
- Only server sources can press buttons: agents' modules can't send. A source with *Runs as* set needs a user that
  may run `send` (*Server settings → Users*).
- The `test` action sends "UniDash test notification" to every channel, or with `channel` to that one.

## On-call

UniDash's on-call (its `docs/oncall.md`) pages people through this module. Each person's contact route names a
notify source, a channel and their **address** on it, passed as `to`:

| Channel | `to` |
|---|---|
| Email | an email address (or several, with commas), instead of the channel's *To* |
| Telegram | a chat id (`987654321`, `-100…` for groups) or `@channelname`, instead of the channel's chat |
| ntfy | a topic, instead of the channel's (on the same server) |
| Pushover | the person's user key; the app token stays the channel's |
| Matrix | a room: `#alerts:example.org` or `!AbCdEf:example.org` |
| Discord, Slack, Gotify, Webhook | none: the channel is the address, so a person needs a channel of their own |

So one SMTP login and one Telegram bot serve everyone.

A `to` that is a whole channel URL is a **channel of the person's own**: the message goes only there. Since the server
then sends to an address a user typed, this source takes them only when its **Own channels** setting is `yes`;
otherwise the send fails with "its Own channels setting is off". UniDash keeps such URLs secret. They're written as
version 1's channels were (`${name}` in them isn't read: they can't use the source's secrets):

```
ntfy://ntfy.sh/<topic>                     ntfy+http://192.168.1.10:8080/<topic>   ntfy://user:pass@ntfy.example.com/alerts
telegram://<bot token>@<chat id>           discord://<webhook id>/<token>          slack://T000/B000/XXXX
slack://xoxb-bot-token@C0123456789         gotify://gotify.example.com/<app token> matrix://user:token@matrix.example.org/#room:example.org
pushover://<user key>@<app token>          smtps://user:pass@smtp.example.com/?from=a@b.org&to=c@d.org
smtp://… (STARTTLS)  smtp+plain://… (none) webhook://example.com/path?key=abc      webhook+http://host:8123/api/webhook/x
```

In user names, passwords and tokens, write `@` as `%40`, `:` as `%3A`, `/` as `%2F`, `?` as `%3F`, `#` as `%23`, `%`
as `%25` and spaces as `%20`.

**Buttons**: with `ack` and `resolve`,

- **ntfy** messages get *Acknowledge* and *Resolve* action buttons, which the ntfy app POSTs to those links (the
  phone must reach UniDash). Tapping the message opens `link`.
- **Telegram** messages get an *Acknowledge or resolve* button that opens `link` (only when it's `https://`:
  Telegram refuses some other links, and the message with them). With *On-call's buttons answer inside Telegram*
  on, they get *Acknowledge* and *Resolve* buttons that answer inside Telegram instead: point the bot's webhook at
  UniDash once, `https://api.telegram.org/bot<token>/setWebhook?url=https://<UniDash's public address>/api/oncall/telegram`.
  A bot with a webhook no longer answers `getUpdates`, so find chat ids first (`deleteWebhook` undoes it).
- Others have the link in the text, which does the same in a browser. Slack's and Discord's incoming webhooks can't
  carry buttons that call back.

## Who may do what

| Action | |
|---|---|
| `test` | *Send test* and each channel's *Test* |
| `send` | hidden: sending, for other modules, the scheduler, reports and on-call |
| `edit-channels` | hidden: adding, editing and deleting channels; see [Secrets](#secrets) before giving it to anyone |

Admins may do all of it; others as *Server settings → Users* allows them.

## Security and escaping

- Secrets stay in the **Secrets** setting or the source's folder; pasted into a channel, they're in its record only
  until the source reads it, a moment later. They're never in the widget's messages or the results it keeps; a
  kept secret goes once no channel names it. Errors have every secret the channel uses, and a webhook's path and
  query, replaced with `***`, and request errors leave out the URL.
- It doesn't follow redirects, so a webhook that moved says so rather than taking the message elsewhere.
- In an organization other than the main one, unless a server admin allows internal addresses for the source, it
  won't connect to the server itself, loopback or link-local addresses (cloud metadata), checked after DNS on every
  connection.
- Titles lose their line breaks before going in a header, so a text can't add headers of its own; email addresses
  are checked, and links must be http or https. The `ack` and `resolve` links can't have spaces, commas, semicolons
  or quotes (ntfy's action header would read them), and an address is checked for its channel type.
- A channel of a person's own (`to` with `://`) is only taken with **Own channels** set to `yes`, and can't use the
  source's secrets.
- JSON is built by Go's encoder. Slack's `&`, `<` and `>` are escaped; Matrix's bold title and text are
  HTML-escaped; Telegram gets plain text; Discord mentions are off.
- Email subjects are RFC 2047 encoded when they aren't plain ASCII, folded on whole characters; the body's line
  breaks become CRLF and lines that start with a dot are escaped.

## Records

The `channels` table, written by `edit-channels`:

| Column | |
|---|---|
| `id` | the row's key (`channel…` for one made in the widget; the name, for one moved from version 1) |
| `name` | text: what senders call it |
| `default` | bool: it gets the messages that name no channel (missing means yes) |
| `note` | text |
| `ntfy`, `telegram`, `discord`, `slack`, `gotify`, `matrix`, `pushover`, `email`, `webhook` | json: the type's fields; a row has one of them, as in [Channel types](#channel-types): `{"server", "topic", "user", "password"}`, `{"token", "chat", "callbacks"}`, `{"webhook"}`, `{"webhook"}` or `{"token", "channel"}`, `{"server", "token"}`, `{"server", "token", "room"}`, `{"token", "user"}`, `{"server", "security", "port", "user", "password", "from", "to"}`, `{"url", "user", "password"}` |

## What it sends

A message when it starts and whenever the channels or what was sent change:

```json
{"channels": [{"id": "phone", "name": "phone", "kind": "ntfy", "where": "ntfy · ntfy.sh/${phone_topic}", "default": true,
               "state": "sent", "detail": "sent", "time": "2026-11-14T10:00:00Z"}],
 "problem": "", "note": "", "kept": ["phone_topic"],
 "recent": [{"time": "2026-11-14T10:00:00Z", "title": "Backup failed", "severity": "critical",
             "results": [{"channel": "phone", "ok": true, "detail": "sent"}], "state": "sent", "summary": "phone: sent"}],
 "failures": [], "counts": {"channels": 1, "sent": 1, "failed": 0},
 "last": {"time": "2026-11-14T10:00:00Z", "title": "Backup failed", "severity": "critical", "results": [...]}}
```

- `channels`: every channel, by name: `state` is `sent`, `failed`, `new` or `broken`, `detail` how its last send
  went or what's wrong with it, `time` when it last sent; `where` never has a secret's value. On-call lists a
  source's channels from these names.
- `kept`: the names of the secrets the source keeps (pasted, or moved from version 1) that no line of Secrets
  replaces.
- `recent`: the last 30 notifications, newest first (`test` for a test), `state` `sent`, `partly` or `failed`;
  `failures` those that failed somewhere; `counts` over the last 24 hours. `last` is the latest, as version 1 had it.

It keeps the last 50 notifications in `$UNIDASH_STATE/sent.json` (starting from version 1's `last.json`), and the
secrets it keeps apart in `secrets.json`.

## Building and testing

- `build.sh` builds `bin/linux-amd64`, `bin/linux-arm64` and `bin/linux-arm` (ARMv6 and up) with Go; `run` picks
  the one for the machine.
- `go test ./...` in `collector/` sends to every channel type against fake servers on 127.0.0.1 (HTTP, HTTPS, SMTP
  with STARTTLS, TLS and none): headers, JSON with quotes, backslashes, line breaks, tabs, control characters and
  Unicode, the email's encoding, the Matrix alias lookup, Discord's 2000 characters and email's 998-byte lines,
  errors without secrets, retries, choosing channels, on-call's addresses, own channels and buttons, attachments,
  the move from version 1, pasted secrets kept apart (and the rows written again, once), services' webhook URLs
  in a generic webhook, and following the records.
- `unidash module test .` runs its `test.json`: the move from version 1, reading channels and secrets from records,
  and what a send refuses.
