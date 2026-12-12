-- 033: the Telegram bot — a user's phone number, the bot's switch, the
-- links between Telegram accounts and users, and their journal.
-- Mirror of storage.InitAuthSchema (users.phone) and
-- storage.InitTelegramSchema, which the API and the telegram-bot service
-- run at startup — apply manually only when running migrations by hand.
-- Apply locally with: supabase migration up

-- The number the user gave for the bot, E.164 ("+380501234567"); '' is
-- none. The user sets it on the dashboard; the bot links the Telegram
-- account that shares a contact with the same number.
ALTER TABLE users ADD COLUMN IF NOT EXISTS phone text NOT NULL DEFAULT '';
CREATE UNIQUE INDEX IF NOT EXISTS users_phone ON users (phone) WHERE phone <> '';

-- The bot's settings: one row, edited on the dashboard by administrators
-- of every organization. settings holds enabled / allow_user_ids /
-- bot_username. The token from @BotFather has its own column and is
-- never returned by the API, only whether one is stored.
CREATE TABLE IF NOT EXISTS telegram_settings (
    id         smallint PRIMARY KEY DEFAULT 1 CHECK (id = 1),
    settings   jsonb NOT NULL,
    bot_token  text NOT NULL DEFAULT '',
    updated_at timestamptz NOT NULL DEFAULT now()
);
ALTER TABLE telegram_settings ADD COLUMN IF NOT EXISTS bot_token text NOT NULL DEFAULT '';

-- One Telegram account per user and one user per Telegram account. phone
-- is the number the link was proven with; a link whose number differs
-- from users.phone is dead.
CREATE TABLE IF NOT EXISTS telegram_links (
    user_id    bigint PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    tg_user_id bigint NOT NULL UNIQUE,
    chat_id    bigint NOT NULL,
    phone      text NOT NULL,
    linked_at  timestamptz NOT NULL DEFAULT now()
);

-- What happened: phone_set, phone_cleared, linked, unlinked,
-- link_refused, token_set, token_cleared. No foreign keys on purpose: the journal outlives a
-- deleted account.
CREATE TABLE IF NOT EXISTS telegram_audit (
    id         bigserial PRIMARY KEY,
    at         timestamptz NOT NULL DEFAULT now(),
    kind       text NOT NULL,
    user_id    bigint,
    tg_user_id bigint,
    detail     text NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS telegram_audit_user ON telegram_audit (user_id, kind, at);
CREATE INDEX IF NOT EXISTS telegram_audit_tg_user ON telegram_audit (tg_user_id, kind, at);
