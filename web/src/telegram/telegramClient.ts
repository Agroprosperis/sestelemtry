import { apiError, apiFetch, withBase } from '../api'

// Wire type of /api/v1/telegram-settings (internal/api/telegram_handlers.go):
// the bot's switch, the pilot list and the bot token. The token is never
// returned: only whether one is stored and whose bot it is.
export type TelegramSettings = {
  enabled: boolean
  // When not empty, only these users.id may use the bot.
  allow_user_ids: number[]
  bot_username: string
  bot_token_configured: boolean
}

// TelegramSettingsInput is the PUT body. bot_token omitted or null keeps
// the stored token, '' clears it, anything else is checked with Telegram
// before it is saved.
export type TelegramSettingsInput = {
  enabled: boolean
  allow_user_ids: number[]
  bot_token?: string | null
}

function parse(body: Partial<TelegramSettings>): TelegramSettings {
  return {
    enabled: !!body.enabled,
    allow_user_ids: body.allow_user_ids ?? [],
    bot_username: body.bot_username ?? '',
    bot_token_configured: !!body.bot_token_configured,
  }
}

export async function fetchTelegramSettings(signal?: AbortSignal): Promise<TelegramSettings> {
  const res = await apiFetch(withBase('/api/v1/telegram-settings'), { signal })
  if (!res.ok) throw await apiError(res, 'Не вдалося завантажити налаштування')
  return parse((await res.json()) as Partial<TelegramSettings>)
}

export async function saveTelegramSettings(s: TelegramSettingsInput): Promise<TelegramSettings> {
  const res = await apiFetch(withBase('/api/v1/telegram-settings'), {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(s),
  })
  if (!res.ok) throw await apiError(res, 'Не вдалося зберегти налаштування')
  return parse((await res.json()) as Partial<TelegramSettings>)
}
