# Telegram setup

## Bot

1. Create a bot with BotFather and copy its token.
2. In **Admin → Sağlayıcılar** (bot onboarding is under the Telegram API in
   `internal/telegram`), register the token. The backend calls `getMe` to capture the
   numeric bot id, encrypts the token with the master key, and returns only a masked
   secret.
3. Choose API mode (`cloud` for files ≤50 MB, `local_bot_api` for larger lossless
   files) and update mode (`polling` or `webhook`).

## Target (channel/group/DM)

1. Add the bot to the channel or group with the minimum rights needed to post.
2. Enter the numeric chat id (or a public username) in the admin panel.
3. The backend calls `getChat` for the stable numeric id and title, and confirms
   membership/permissions before the target can be used.
4. A "test send" is a separate, explicit admin action recorded in the audit log.

## Native re-delivery (cache hits)

A `file_id` is issued to one specific bot. The platform stores `bot_id`, `chat_id`,
`message_id`, `file_id`, `file_unique_id` and media kind. On a cache hit it resends
that `file_id` with the **same** bot — no upload, no provider call. A reference that
fails is marked `missing` and the platform looks for another authorized location or
falls back to web delivery when the user consented.

Never reuse one bot's `file_id` with another bot: the platform rejects such a send,
marks the location unusable, and reports `telegram_file_unavailable`.

## Local Bot API

For files above the cloud 50 MB upload limit, run the official
`tdlib/telegram-bot-api` on the internal Compose network:

```bash
export TELEGRAM_API_ID=...      # from my.telegram.org
export TELEGRAM_API_HASH=...
docker compose -f deploy/compose.yml -f deploy/compose.local-telegram.yml up -d
```

The overlay sets `PLATFORM_TELEGRAM_LOCAL_BASE_URL` and keeps the daemon off any
published host port. Its `--temp-dir` is a bounded tmpfs and only the small key state
volume persists — the "no persistent server media" rule applies to the daemon too.
Register the bot with `api_mode=local_bot_api` in the admin panel after it is running.

The client clamps a cloud bot to the documented 50 MB upload ceiling even if a larger
limit is configured, so a misconfiguration cannot silently produce rejected uploads.
