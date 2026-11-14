# Notify

Notification channels for UniDash: ntfy, Telegram, Discord, Slack, Gotify, Matrix, Pushover, email over SMTP and
webhooks. Other
modules and the rules engine send messages through its hidden `send` action; its widget lists the channels, shows how
the last message went, and has a **Send test** button.

It's a server source: *Server settings → Server sources → Add → Notify*, under a name like `notify`. Several sources
can hold different sets of channels (`notify`, `notify-oncall`).

## Channels

The **Channels** setting holds one channel per line, as a URL. A line can start with a name and a colon, so senders
can pick channels by name; lines starting with `#` are skipped:

```
# my phone, always
phone: ntfy://ntfy.sh/unidash-k3v9x2q7
mail: smtps://me%40gmail.com:abcdefghijklmnop@smtp.gmail.com/?to=me@gmail.com
team: discord://123456789012345678/AbCdEf-token
```

A channel without a name is called by its type (`ntfy`); a second one of the same type gets its line number too
(`ntfy-4`). Names are letters, digits, `-`, `_` and `.`.

**Default channels** lists the names to use when a message names none, like `phone,mail`. Empty means every channel.

In user names, passwords and tokens, write `@` as `%40`, `:` as `%3A`, `/` as `%2F`, `?` as `%3F`, `#` as `%23`, `%`
as `%25` and spaces as `%20`.

### ntfy

```
ntfy://ntfy.sh/<topic>                     the public ntfy.sh server
ntfy://user:pass@ntfy.example.com/alerts   your own server, with a login
ntfy://:tk_AbC123@ntfy.example.com/alerts  with an access token (empty user)
ntfy+http://192.168.1.10:8080/alerts       plain http, on your own network
```

Install the ntfy app and subscribe to the topic. On ntfy.sh anyone who knows a topic can read it, so make it long and
random. The title goes in the `Title` header, the severity sets `Priority` (info 3, warning 4, critical 5) and an emoji
`Tags`, and a link becomes `Click`.

### Telegram

```
telegram://<bot token>@<chat id>
tg: telegram://123456789:AAHk-example-token@987654321
```

1. In Telegram, talk to **@BotFather**, send `/newbot` and follow it. It gives you the bot token,
   `123456789:AAH…`.
2. Send your bot a message (or add it to a group and say something there).
3. Open `https://api.telegram.org/bot<token>/getUpdates` in a browser: `"chat":{"id":987654321` is the chat id.
   Groups have negative ids (`-100…`); for a channel, make the bot an admin and use `@channelname`.

Messages are plain text (no parse mode), so nothing in them is read as formatting.

### Discord

```
discord://<webhook id>/<token>
```

*Server settings → Integrations → Webhooks → New Webhook*, pick the channel, *Copy Webhook URL*. From
`https://discord.com/api/webhooks/123456789012345678/AbCdEf…`, write `discord://123456789012345678/AbCdEf…`.
Mentions are turned off, so a log line with `@everyone` in it pings nobody. Messages over Discord's 2000 characters
are cut, ending with `…`.

### Slack

```
slack://T00000000/B00000000/XXXXXXXXXXXXXXXXXXXXXXXX
```

Create an app at api.slack.com/apps, turn on *Incoming Webhooks*, *Add New Webhook to Workspace* and pick a channel.
From `https://hooks.slack.com/services/T…/B…/X…`, write the part after `services/`.

### Gotify

```
gotify://gotify.example.com/<app token>
gotify+http://192.168.1.10:8080/<app token>    plain http
gotify://example.com/gotify/<app token>        Gotify under a path
```

In Gotify, *Apps → Create application*, and copy its token. Priorities are 4 (info), 7 (warning) and 10 (critical).

### Matrix

```
matrix://<user>:<access token>@<homeserver>/<room id or alias>
mx: matrix://unidash-bot:syt_dW5p_abc123@matrix.example.org/#alerts:example.org
matrix://syt_dW5p_abc123@matrix.example.org/!AbCdEf:example.org
matrix+http://bot:syt_abc@192.168.1.10:8008/#alerts:home      plain http
```

1. Make an account for the bot (or use your own) and invite it to the room.
2. Get its access token: in Element, *Settings → Help & About → Access Token* (or log in with
   `POST /_matrix/client/v3/login`). The user name before the token is only a reminder; it can be left out.
3. The homeserver is the host Element shows as your server's address for the client API, like `matrix-client.matrix.org`
   for matrix.org accounts (no `.well-known` lookup is done).

A room alias (`#alerts:example.org`) is looked up on every message; a room id (`!AbCdEf:example.org`, under the room's
*Settings → Advanced*) skips that. The title is in bold, and each message has a transaction id of its own.

### Pushover

```
pushover://<user key>@<app token>
po: pushover://uQiRzpo4DXghDmr9QzzfQu27cmVRsG@azGDORePK8gMaC0QOYAMyEEuzJnyUi
```

The user key is on your pushover.net dashboard; create an application there (*Create an Application/API Token*) for
the app token. Priorities are -1 (info: no sound), 0 (warning) and 1 (critical: past quiet hours); a link becomes
the message's URL.

### Email

```
smtp://user:pass@host[:port]/?from=a@example.com&to=b@example.com,c@example.com
smtps://user:pass@host[:port]/?…
smtp+plain://host[:port]/?…
```

- `smtp://` uses STARTTLS (port 587 by default) and fails rather than send anything unencrypted.
- `smtps://` is TLS from the start (port 465 by default).
- `smtp+plain://` has no encryption at all (port 25 by default): only for a relay on the same machine or network.
- `from` defaults to the user name when it's an address; `to` defaults to `from`, so mailing yourself needs neither.

**Gmail**: turn on 2-Step Verification, then create an app password at myaccount.google.com/apppasswords. Write its
16 letters without the spaces:

```
mail: smtps://me%40gmail.com:abcdefghijklmnop@smtp.gmail.com
```

Messages are plain text in UTF-8, with the severity in front of the subject for warnings and critical ones. Lines
longer than SMTP's 998 bytes are broken onto several, on whole characters.

### Webhook

```
webhook://example.com/hooks/unidash?key=abc     https
webhook://user:pass@example.com/hooks/unidash   with a login
webhook+http://homeassistant.local:8123/api/webhook/unidash-alerts
```

It POSTs JSON:

```json
{"title": "Backup failed", "text": "nightly: exit 2", "severity": "critical", "link": "", "source": "UniDash",
 "time": "2026-11-14T10:00:00Z"}
```

## Sending from other modules

Run the source's hidden `send` action through the API, with the module's own `$UNIDASH_URL` and `$UNIDASH_TOKEN`
(`notify` is the source's name):

```sh
curl -fsS -X POST -H "Authorization: Bearer $UNIDASH_TOKEN" -H 'Content-Type: application/json' \
  -d '{"args":{"title":"Backup failed","text":"nightly: exit 2","severity":"critical","channels":"phone,mail"}}' \
  "$UNIDASH_URL/api/feeds/server/notify/actions/send"
```

| Argument | |
|---|---|
| `title` | the subject or title (default `UniDash`) |
| `text` | the message |
| `severity` | `info` (default), `warning` or `critical` |
| `link` | optional, `http://` or `https://`: ntfy opens it on a tap, the others add it to the text |
| `channels` | optional channel names, separated by commas; default the **Default channels** setting, else all |

It answers with one line per channel, like `phone: sent` or `mail: failed: (67) Login denied`. When every channel
failed, the action fails too (HTTP 502, with the same lines).

- UniDash allows at most 1024 bytes per argument, and no line breaks in them.
- Build the JSON with a real encoder (`jq -n --arg t "$title" '{args: {title: $t}}'`, or `json.dumps`): a quote or
  backslash in a text pasted into a string breaks it.
- Only server sources can press buttons: agents' modules can't send. A source with *Runs as* set needs a user that
  may run `send` (*Server settings → Users*).
- The `test` action sends "UniDash test notification" to every channel, ignoring the default.

## Security and escaping

- **Channels** is a secret setting: it's never sent back to the browser. The widget only gets each channel's name
  and type.
- URLs and passwords go to curl in a config on its standard input, never on its command line, where any user on the
  machine could read them.
- Errors are shown in the widget to everyone who sees the dashboard, so tokens, passwords, paths and query strings in
  them are replaced with `***`.
- Titles lose their line breaks before going in a header, so a text can't add headers of its own; email addresses
  are checked, and links must be http or https.
- JSON strings are escaped byte by byte (quotes, backslashes, line breaks, other control characters as `\u00XX`);
  UTF-8 passes through. Slack's `&`, `<` and `>` are escaped; Matrix's bold title and text are HTML-escaped;
  Telegram gets plain text; Discord mentions are off.
- Email subjects are RFC 2047 encoded when they aren't plain ASCII, folded on whole characters; curl turns the body's
  line breaks into CRLF and escapes lines that start with a dot.
- curl reads the server user's `~/.curlrc`, so a proxy or CA set there applies.

## The widget's data

The script runs on with nothing to do and prints a status when it starts and after every send:

```json
{"channels": [{"name": "phone", "type": "ntfy"}, {"name": "mail", "type": "smtps"}],
 "errors": ["line 4: unknown channel type: ftp"],
 "last": {"time": "2026-11-14T10:00:00Z", "title": "Backup failed",
          "results": [{"channel": "phone", "ok": true, "detail": "sent"}]}}
```

The last results are kept in `$UNIDASH_STATE/last.json`.

## Testing

`sh test.sh` checks every channel type against fake servers on 127.0.0.1 (HTTP, HTTPS and SMTP, written in Python,
needing `python3` and `openssl`): headers, JSON escaping with quotes, backslashes, line breaks, tabs, control
characters and Unicode, the email's encoding, the Matrix alias lookup, Discord's 2000 characters and email's
998-byte lines, errors without secrets, choosing channels, and the status. It runs in
a network namespace of its own when it can (`unshare -rn`), so nothing can reach a real service.
