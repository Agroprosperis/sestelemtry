import { apiError, apiFetch, withBase } from '../api'

// Wire type of /api/v1/telegram-settings (internal/api/telegram_handlers.go):
// the bot's switch and the pilot list. The bot token is not here: it is the
// TELEGRAM_BOT_TOKEN variable of the telegram-bot service.
export type TelegramSettings = {
  enabled: boolean
  // When not empty, only these users.id may use the bot.
  allow_user_ids: number[]
}

export async function fetchTelegramSettings(signal?: AbortSignal): Promise<TelegramSettings> {
  const res = await apiFetch(withBase('/api/v1/telegram-settings'), { signal })
  if (!res.ok) throw await apiError(res, 'Не вдалося завантажити налаштування')
  const body = (await res.json()) as TelegramSettings
  return { enabled: !!body.enabled, allow_user_ids: body.allow_user_ids ?? [] }
}

export async function saveTelegramSettings(s: TelegramSettings): Promise<TelegramSettings> {
  const res = await apiFetch(withBase('/api/v1/telegram-settings'), {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(s),
  })
  if (!res.ok) throw await apiError(res, 'Не вдалося зберегти налаштування')
  const body = (await res.json()) as TelegramSettings
  return { enabled: !!body.enabled, allow_user_ids: body.allow_user_ids ?? [] }
}
