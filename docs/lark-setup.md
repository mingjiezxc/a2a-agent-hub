# Lark setup

Use one Lark/Feishu custom app for both web login and the bot. The local
deployment reuses the app already configured for this host; the App Secret is
read from a 0600 environment file and is never committed or printed.

## Bind agents before use

A Lark app only works once it is bound to at least one hub agent:

- **Binding is mandatory.** An app can be saved without bindings, but the bot
  never starts: the console shows status `error` with
  「未绑定 Agent，机器人不会启动」, and enabling it returns
  「启用前请先绑定至少一个 Agent」. Bind agents in 控制台 → 飞书应用 → 编辑,
  or with `agent_ids` on `POST`/`PATCH /api/lark/apps` (up to 50 per app).
- **One app can serve several agents.** Every selected agent is bound to the
  same bot. The **default Agent** handles new chats; when no default is chosen
  the current default is kept if it is still bound, otherwise the first bound
  agent is used. The default must be one of the bound agents.
- **The bot only answers with bound agents.** `/agents` lists just the agents
  bound to this app (and still existing), and `/agent <名称或ID>` switches
  only within that set. A per-chat switch is ignored when its agent was
  unbound, deleted or disabled, and the bot falls back to the default (or the
  first available bound agent).
- **Deleted agents stay visible.** A binding whose agent record was deleted is
  marked 已删除 (`agents[].missing: true`) and the app reports
  「绑定的 Agent 已不存在，请重新绑定 Agent」 until it is rebound.

## App console checklist

App ID used in this deployment: `cli_<app-id>`.

1. **Redirect URL** — `https://hub.example.com/api/auth/lark/callback`
   (开放平台 → 开发配置 → 安全设置 → 重定向 URL).
2. **Capabilities** — enable **网页应用** and confirm **机器人** is enabled.
3. **Permissions**
   - User identity: `contact:user.base:readonly` — resolves a person's display
     name on their first bot message (queried by `union_id`, falling back to
     `open_id`). Without it the bot still replies, but users keep an empty name
     until they sign in through Lark OAuth.
   - App identity: `im:message`, `im:message:send_as_bot`,
     `cardkit:card:write`, plus `application:app_slash_command:read` and
     `application:app_slash_command:write` for the native `/` command panel
     (optional but recommended; `im:chat:read` is also useful).
4. **Events** — 事件与回调 → subscription mode **长连接**; subscribe to
   `im.message.receive_v1` **and** the card callback
   `card.action.trigger`（卡片回传交互）. Without the callback subscription
   `/agents` buttons render but clicking them does nothing. For webhook mode
   instead set the request URL to
   `https://hub.example.com/api/lark/events/cli_<app-id>` and configure
   Verification Token / Encrypt Key in the hub UI.
5. **Publish** — create a version and have an admin approve it.
6. **Bot availability** — DM the bot, or add it to a test group. Group replies
   require @mention.

## Users, identity and names

- The bot provisions users just in time, keyed by the tenant-wide `union_id`.
  `open_id` is app-scoped (the same person has a different one in every Lark
  app) and is only kept as a fallback/completion value. A person who signs in
  to the console through Lark OAuth and also DMs the bot therefore lands on one
  `users.id`, so the per-agent access control applies to both entry points.
- On the first message of an identity the hub looks the profile up through
  `GET /open-apis/contact/v3/users/{id}` with `user_id_type=union_id`
  (falling back to `open_id`) and stores the name/avatar. Cards, `/whoami`, the
  user picker and the observability tables then show a real name instead of an
  id. Each identity is attempted at most once per process; a failed or
  forbidden lookup is logged at debug level and never blocks the reply.
- `/whoami` shows name, role, **Union ID** and **User ID**; the open id is no
  longer presented as an identity. 控制台 → 设置 shows the same Union ID /
  User ID fields.

## Native slash commands (`/` panel)

The `/` autocomplete panel is **not configured in the console**; it is managed
by the OpenAPI `application/v7/app_slash_commands`. After granting
`application:app_slash_command:read` + `write` and publishing a version, the
deployment registers `help`, `new`, `agents`, `agent`, `cancel`, `whoami`
(`/whoami` reports name, role, Union ID and User ID).
PC Feishu >= 7.70 / mobile >= 7.71 is required; allow ~5-8 minutes (or restart
the client) for server + client caches. Even without the panel, send `/help`
as a normal message — the bot parses text commands.

## What the bot posts

- **Inbound message types**: plain `text`, rich-text `post`, and media messages
  (`image`, `file`, `audio`, `media`/video) are handled. A `post` body is
  flattened to text (link labels are kept, a link without a label falls back to
  its URL, mentions become `@` markup), so the same commands and agent routing
  apply. Rich-text messages with no text but with attachments (or only an
  embedded image) are handled too; messages with neither text nor a
  downloadable attachment (for example a sticker or an empty post) stay
  ignored. In group chats every message, media included, still requires
  @mentioning the bot.
- **Attachments are saved automatically**: every downloadable resource on a
  handled message is streamed from
  `GET /open-apis/im/v1/messages/{message_id}/resources/{file_key}` into the
  configured object store (RustFS, dedicated bucket `a2a-hub-attachments` by
  default; see `ATTACHMENTS_*` in `.env.example`). Supported resources:
  standalone `image`/`file`/`audio`/`media` messages, `post` embedded
  `img`/`media`/`file` nodes, and the `post` top-level `files` attachment zone
  (sent when files accompany a caption or several files are sent at once).
  Each saved attachment gets a durable row in `attachments` (owner, name, kind,
  MIME, size, SHA-256, bucket/object key) and the file name/kind/size/object
  key/console link is appended to the turn text; small files (≤2 MiB each, ≤6
  MiB per message by default) are also inlined into the A2A message as raw
  file parts plus `a2a_hub.attachments` metadata. Larger files reach the agent
  as metadata and description only. The bot replies with a clear error when
  storage is not configured or when every attachment of an attachment-only
  message fails; a text-plus-attachment message still runs with a
  "未能保存的附件" note. Limits: 10 attachments per message (folders are reported
  first and do not consume a slot); one saved file may be at most
  `ATTACHMENTS_MAX_BYTES` (default 50 MiB; the platform caps an unsplit
  download at 100 MB). Not supported: stickers; folders (reported with a clear
  note, including entries inside a `post` `files` array); sub-messages of
  merged-forward messages and resources embedded in cards (the platform refuses
  these downloads). Attachments on slash commands (`/help`, ...) are not saved.
  Downloading needs no extra scope beyond the existing `im:message` (or
  `im:message:readonly` / `im:message.history:readonly`) and the bot must
  still be in the chat. A standalone `folder` message type is not subscribed at
  this time; folder entries sent inside a `post` are handled as above.
- Every reply is an interactive CardKit card. Turn cards keep the agent header,
  a **collapsed** `思考与工具` panel above the streamed answer, and a footer with
  state, duration, tokens, trace id and a web-console link.
- The collapsed panel header carries the counts (`思考 N 字 · 进度 M 条 ·
  工具 K 次`). Expanding it shows the reasoning summaries, progress notes and
  tool calls (name, status, duration). `工具 K 次` counts every tracked tool
  call for the whole turn, even when the rendered detail list is shorter or its
  body is truncated to fit the card budget; the degraded plain-text reply's
  footer count works the same way.
- While the turn is running, the collapsed header animates its trailing dots
  (`进行中.` → `进行中..` → `进行中...`) through a CardKit
  `partial_update_element` call that only replaces the panel header; an
  expanded panel and its body are left intact. The animation stops before the
  final counts are written, and an animation failure is best-effort (it never
  degrades the card).
- Live progress is visible before the turn ends: the running header appends
  the current counts before the running suffix (`思考 N 字 · 进度 M 条 ·
  工具 K 次 · 进行中.`), and the panel body streams the reasoning excerpt,
  progress notes and tool names/status/duration. The body is updated through the
  CardKit element content API on its inner `activity_body` markdown, so
  updating it does not collapse a panel the user expanded. Tool arguments and
  results are intentionally not shown on the card. Body and header writes
  alternate under the shared card-write throttle; a rejected body update stops
  body streaming without degrading the card, and an expired ten-minute
  streaming window is reopened before the update is retried.
- Command replies (`/help`, `/agent`, ...) are static Markdown cards, so bold,
  inline code and lists render instead of literal `**`. `/agents` is the
  exception: each available agent is a bordered, clickable card with its name,
  description and a switch button. The current agent has a blue border and a
  `当前` tag; clicking the card or its button switches the chat binding and
  updates the card in place.
- **Human-in-the-loop cards**: after a turn pauses on a kagent HITL request,
  the confirmation form is inserted **into the original streaming card**, below
  the answer and above the footer (a `form` with `select_static` /
  `multi_select_static` / `input` and a submit button). Tool approvals show the
  tool name and complete arguments with approve/reject selects; `ask_user`
  questions render single/multi select or a text field. Both kinds also carry
  an optional multiline `备注（可选）` field (`note`, 1000 chars max in the
  Lark card; CardKit rejects `max_length` above 1000) sent with the decision.
  A long question already rendered in the card body is not repeated by the
  form. Only the user who started the turn can submit; in group chats
  other members get a "only the initiator" toast. Confirmation options always
  live on the turn's original card (no standalone confirmation card): after a
  decision is submitted from either the card or the Web console, the old form
  is replaced by a persistent `确认记录` block showing the question/tool
  arguments and the chosen result above the answer, and the resumed turn
  streams into that same card. If a later pause occurs, its form is embedded
  into the same card again. If the card cannot host the form at all, the bot
  sends a text fallback with the Web console link instead of a second card.
  Web submissions also update the original Lark card and mirror the resumed
  turn into it; a Web cancel replaces the form with the canceled state.
- **Queued messages**: messages arriving while a turn of the same chat is
  still running are no longer superseded or canceled. Each message gets its
  own card and is accepted into the chat service's durable per-conversation
  FIFO queue; the card shows the `排队中` status while waiting and starts when
  the conversation's previous turn finishes. A HITL decision jumps ahead of
  ordinary queued messages. `/cancel` and the card stop button cancel all
  active/queued turns of that chat (and an open confirmation when no turn is
  active). A card/connection being closed does not cancel an accepted turn.
- Every turn card has a top action bar: **停止** (same effect as `/cancel`, also
  cancels a waiting confirmation) and **在网页中查看** (`open_url`). The footer
  shows only state/duration, tokens and Trace; tool counts live in the
  collapsed activity panel and the web link is not repeated at the bottom.
  **在网页中查看** (and the HITL Web-console links) open
  `<PUBLIC_BASE_URL>/?c=<conversation id>` so the console selects that
  conversation.
- Agents that mark reasoning with `kagent.dev/a2a/thought` and tool data parts
  with `kagent.dev/a2a/part-type` get the clean split; unmarked intermediate
  narration still streams as part of the answer.
- Without `cardkit:card:write` every reply degrades to plain text (Markdown is
  not rendered) and `lark.card.error` is audited. The admin **发送测试消息**
  button now sends a card, so it doubles as a permission probe.

## Troubleshooting

- Authorize page shows `20029` / “重定向 URL 有误”: the exact redirect URL
  `https://hub.example.com/api/auth/lark/callback` is missing from the app's
  **安全设置 → 重定向 URL** list, or it differs by scheme/trailing slash/case.
  Add the exact value and republish the app version.
- The bot connects (long-connection status `active`) but never replies: confirm
  `im.message.receive_v1` is subscribed, the app version is published and
  approved, and the bot is in the chat (group messages require @mention). Check
  that the message type is supported: plain `text`, rich-text `post`, and
  media messages (`image`, `file`, `audio`, `media`) are handled. A media
  message that the bot ignores (no text, no parsed attachment, for example a
  sticker) is expected.
- Attachment message gets 「附件保存功能未启用」: `ATTACHMENTS_S3_ENDPOINT` is
  empty or the S3 settings are incomplete (check the startup log line
  `attachment storage configured` / `disabled`).
- Attachment message gets 「未能保存的附件」 or 「附件保存失败」: check the hub log
  for `lark attachment download failed` / `lark attachment save failed`.
  Common Lark codes: `234038` (message restricted/not visible to the bot),
  `234043` (resource in a merged-forward sub-message or card is not
  downloadable via the API), permission errors when `im:message` /
  `im:message:readonly` / `im:message.history:readonly` is missing or the bot
  left the chat; files over `ATTACHMENTS_MAX_BYTES` or 100 MB are refused.
  A folder attachment is reported as 「文件夹暂不支持下载」 by design.
- Card replies (including `/help`) arrive as plain text: grant
  `cardkit:card:write`, publish a new app version, and use the admin
  **发送测试消息** button to confirm the card path.
- `/agents` buttons do nothing / clicking shows an interaction error: subscribe
  `card.action.trigger`（卡片回传交互）in 事件与回调, publish the app version,
  and make sure the long connection is active.

## Notes

- Do not run the `lark-cli` event daemon against the same app while the hub's
  long connection is active; Feishu delivers each event to one consumer.
- `/agents` uses the new `card.action.trigger` callback (3-second response
  budget); the card is updated in place after a switch. Cancel a running turn
  with `/cancel` in chat.
- The bot needs `cardkit:card:write`; without it the hub falls back to plain-text
  replies.
