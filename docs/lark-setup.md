# Lark setup

Use one Lark/Feishu custom app for both web login and the bot. The local
deployment reuses the app already configured for this host; the App Secret is
read from a 0600 environment file and is never committed or printed.

## App console checklist

App ID used in this deployment: `cli_a9afd4da65395bd7`.

1. **Redirect URL** — `https://a2a.majorc.eu.org/api/auth/lark/callback`
   (开放平台 → 开发配置 → 安全设置 → 重定向 URL).
2. **Capabilities** — enable **网页应用** and confirm **机器人** is enabled.
3. **Permissions**
   - User identity: `contact:user.base:readonly`
   - App identity: `im:message`, `im:message:send_as_bot`,
     `cardkit:card:write` (optional `im:chat:readonly`)
4. **Events** — 事件与回调 → subscription mode **长连接**; subscribe to
   `im.message.receive_v1`. For webhook mode instead set the request URL to
   `https://a2a.majorc.eu.org/api/lark/events/cli_a9afd4da65395bd7` and configure
   Verification Token / Encrypt Key in the hub UI.
5. **Publish** — create a version and have an admin approve it.
6. **Bot availability** — DM the bot, or add it to a test group. Group replies
   require @mention.

## Troubleshooting

- Authorize page shows `20029` / “重定向 URL 有误”: the exact redirect URL
  `https://a2a.majorc.eu.org/api/auth/lark/callback` is missing from the app's
  **安全设置 → 重定向 URL** list, or it differs by scheme/trailing slash/case.
  Add the exact value and republish the app version.
- The bot connects (long-connection status `active`) but never replies: confirm
  `im.message.receive_v1` is subscribed, the app version is published and
  approved, and the bot is in the chat (group messages require @mention).
- Card replies degrade to plain text: grant `cardkit:card:write` and publish a
  new app version.

## Notes

- Do not run the `lark-cli` event daemon against the same app while the hub's
  long connection is active; Feishu delivers each event to one consumer.
- Card buttons / `card.action.trigger` callbacks are not part of v0.1. Cancel a
  running turn with `/cancel` in chat.
- The bot needs `cardkit:card:write`; without it the hub falls back to plain-text
  replies.
