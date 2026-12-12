package tgbot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/nesh/sestelemetry/internal/auth"
	"github.com/nesh/sestelemetry/internal/storage"
)

const (
	// maxRefusals failed attempts to link within refusalWindow silence
	// the bot for that Telegram account until the window passes: the
	// phone number is not something to guess at.
	maxRefusals   = 5
	refusalWindow = time.Hour
)

// Texts of the chat. The bot speaks Ukrainian, like the dashboard.
const (
	buttonShareContact = "Поділитися номером"
	buttonMyOrgs       = "Мої організації"

	textAskContact = "Вітаю! Це бот SESTelemetry.\n\n" +
		"Щоб я вас упізнав:\n" +
		"1. Вкажіть свій номер телефону в меню користувача у вебі SESTelemetry.\n" +
		"2. Натисніть кнопку «" + buttonShareContact + "» нижче."
	textOwnContactOnly = "Потрібен ваш власний номер. Натисніть кнопку «" + buttonShareContact + "» нижче."
	textNotRegistered  = "Цей номер не зареєстровано в SESTelemetry.\n\n" +
		"Вкажіть його в меню користувача у вебі SESTelemetry і натисніть «" + buttonShareContact + "» ще раз. " +
		"Якщо не виходить, зверніться до адміністратора."
	textAlreadyLinked = "Ви вже підключені. Щоб відключитися, надішліть /stop."
	textStopped       = "Відключено. Розсилки більше не надходитимуть. Щоб підключитися знову, надішліть /start."
	textNoOrgs        = "У вас поки немає доступу до жодної організації. Зверніться до адміністратора."
	textSoon          = "Розсилки (аварії, зникнення і поява мережі, щодобовий звіт) з'являться в одному з найближчих оновлень. " +
		"Поки що доступні: «" + buttonMyOrgs + "», /help, /stop."
	textHelp = "Що я вмію зараз:\n" +
		"«" + buttonMyOrgs + "» — організації, до яких у вас є доступ\n" +
		"/stop — відключити бота\n\n" +
		"Розсилки з'являться в одному з найближчих оновлень."
)

// Org is a configured organization the bot can name.
type Org struct {
	ID   string
	Name string
}

// Store is the persistence the bot needs.
type Store interface {
	Settings(ctx context.Context) (storage.TelegramSettings, error)
	// BotToken is the token saved on the dashboard's settings page;
	// empty when none.
	BotToken(ctx context.Context) (string, error)
	LinkByTgUser(ctx context.Context, tgUserID int64) (storage.TelegramLinkedUser, bool, error)
	UserByPhone(ctx context.Context, phone string) (storage.UserRow, bool, error)
	UserGrants(ctx context.Context, userID int64) ([]auth.Grant, error)
	PutLink(ctx context.Context, link storage.TelegramLink) error
	DeleteLink(ctx context.Context, tgUserID int64) (bool, error)
	Audit(ctx context.Context, kind string, userID, tgUserID int64, detail string) error
	RefusalsSince(ctx context.Context, tgUserID int64, since time.Time) (int, error)
}

// Sender sends one message to a chat; *Client is the real one.
type Sender interface {
	SendMessage(ctx context.Context, chatID int64, text string, markup any) error
}

// Bot answers the chat.
type Bot struct {
	Store Store
	// Send is where answers go. Run sets it to the client of the token
	// in force; a test of Handle alone sets it itself.
	Send Sender
	// Connect makes the Bot API client for a token; Run calls it when
	// the token appears or changes.
	Connect func(token string) API
	// FallbackToken is used while no token is saved in the settings
	// (the TELEGRAM_BOT_TOKEN environment variable, optional).
	FallbackToken string
	// Orgs are the configured organizations, in the config's order.
	Orgs []Org
	Log  *slog.Logger
	// Now is the clock; nil means time.Now.
	Now func() time.Time
}

func (b *Bot) now() time.Time {
	if b.Now != nil {
		return b.Now()
	}
	return time.Now()
}

func contactKeyboard() map[string]any {
	return map[string]any{
		"keyboard":          [][]map[string]any{{{"text": buttonShareContact, "request_contact": true}}},
		"resize_keyboard":   true,
		"one_time_keyboard": true,
	}
}

func menuKeyboard() map[string]any {
	return map[string]any{
		"keyboard":        [][]map[string]any{{{"text": buttonMyOrgs}}},
		"resize_keyboard": true,
	}
}

func removeKeyboard() map[string]any {
	return map[string]any{"remove_keyboard": true}
}

// usable reports whether the account may use the bot at all under the
// current settings.
func usable(u storage.UserRow, s storage.TelegramSettings) bool {
	if u.Disabled || u.MustChangePassword || u.Phone == "" {
		return false
	}
	return len(s.AllowUserIDs) == 0 || slices.Contains(s.AllowUserIDs, u.ID)
}

// Handle answers one update. It never returns an error: a failure is
// logged and the update is done with, so one bad message can't stall the
// queue behind it.
func (b *Bot) Handle(ctx context.Context, upd Update) {
	defer func() {
		if r := recover(); r != nil {
			b.Log.Error("telegram_update_panic", "update_id", upd.UpdateID, "panic", fmt.Sprint(r))
		}
	}()
	msg := upd.Message
	// Private chats with people only: in a group the answer would be read
	// by people the access rules know nothing about.
	if msg == nil || msg.From == nil || msg.From.IsBot || msg.Chat.Type != "private" {
		return
	}
	if err := b.handle(ctx, msg); err != nil {
		b.Log.Error("telegram_update", "update_id", upd.UpdateID, "tg_user_id", msg.From.ID, "err", err)
	}
}

func (b *Bot) handle(ctx context.Context, msg *Message) error {
	settings, err := b.Store.Settings(ctx)
	if err != nil {
		return err
	}
	if !settings.Enabled {
		return nil
	}
	tgID, chatID := msg.From.ID, msg.Chat.ID
	linked, ok, err := b.Store.LinkByTgUser(ctx, tgID)
	if err != nil {
		return err
	}
	if ok && !usable(linked.User, settings) {
		// The account was disabled, lost its number or left the pilot.
		if _, err := b.Store.DeleteLink(ctx, tgID); err != nil {
			return err
		}
		ok = false
	}
	if !ok {
		return b.handleStranger(ctx, msg, settings)
	}

	text := strings.TrimSpace(msg.Text)
	command, _, _ := strings.Cut(text, " ")
	command, _, _ = strings.Cut(command, "@")
	switch {
	case msg.Contact != nil:
		return b.Send.SendMessage(ctx, chatID, textAlreadyLinked, menuKeyboard())
	case command == "/stop":
		if _, err := b.Store.DeleteLink(ctx, tgID); err != nil {
			return err
		}
		b.Log.Info("telegram_unlinked", "user_id", linked.User.ID, "tg_user_id", tgID)
		return b.Send.SendMessage(ctx, chatID, textStopped, removeKeyboard())
	case command == "/start":
		return b.sendWelcome(ctx, chatID, linked.User)
	case command == "/help":
		return b.Send.SendMessage(ctx, chatID, textHelp, menuKeyboard())
	case command == "/orgs" || text == buttonMyOrgs:
		orgs, err := b.orgsOf(ctx, linked.User.ID)
		if err != nil {
			return err
		}
		return b.Send.SendMessage(ctx, chatID, orgsText(orgs), menuKeyboard())
	default:
		return b.Send.SendMessage(ctx, chatID, textSoon, menuKeyboard())
	}
}

// handleStranger talks to a Telegram account that has no link: it asks
// for the contact and tries to link by it.
func (b *Bot) handleStranger(ctx context.Context, msg *Message, settings storage.TelegramSettings) error {
	tgID, chatID := msg.From.ID, msg.Chat.ID
	refusals, err := b.Store.RefusalsSince(ctx, tgID, b.now().Add(-refusalWindow))
	if err != nil {
		return err
	}
	if refusals >= maxRefusals {
		return nil
	}
	if msg.Contact == nil {
		return b.Send.SendMessage(ctx, chatID, textAskContact, contactKeyboard())
	}

	refuse := func(reason, reply string) error {
		if err := b.Store.Audit(ctx, storage.TelegramAuditRefused, 0, tgID, reason); err != nil {
			return err
		}
		b.Log.Warn("telegram_link_refused", "tg_user_id", tgID, "reason", reason)
		return b.Send.SendMessage(ctx, chatID, reply, contactKeyboard())
	}
	// A forwarded or picked contact carries somebody else's number; only
	// the «share my number» button yields the sender's own, which
	// Telegram itself vouches for.
	if msg.Contact.UserID != tgID {
		return refuse("foreign contact", textOwnContactOnly)
	}
	phone, err := auth.NormalizePhone(msg.Contact.PhoneNumber)
	if err != nil || phone == "" {
		return refuse("unreadable number", textNotRegistered)
	}
	masked := auth.MaskPhone(phone)
	user, found, err := b.Store.UserByPhone(ctx, phone)
	if err != nil {
		return err
	}
	// One answer for every reason, so the bot can't be used to find out
	// which numbers have an account.
	switch {
	case !found:
		return refuse("unknown number "+masked, textNotRegistered)
	case !usable(user, settings):
		return refuse(fmt.Sprintf("user %d not allowed", user.ID), textNotRegistered)
	}
	err = b.Store.PutLink(ctx, storage.TelegramLink{UserID: user.ID, TgUserID: tgID, ChatID: chatID, Phone: phone})
	if errors.Is(err, storage.ErrTelegramLinkStale) {
		return refuse(fmt.Sprintf("user %d changed meanwhile", user.ID), textNotRegistered)
	}
	if err != nil {
		return err
	}
	b.Log.Info("telegram_linked", "user_id", user.ID, "tg_user_id", tgID)
	return b.sendWelcome(ctx, chatID, user)
}

func (b *Bot) sendWelcome(ctx context.Context, chatID int64, user storage.UserRow) error {
	orgs, err := b.orgsOf(ctx, user.ID)
	if err != nil {
		return err
	}
	name := strings.TrimSpace(user.Name)
	hello := "Вітаю!"
	if name != "" {
		hello = "Вітаю, " + name + "!"
	}
	text := hello + " Ви підключені до SESTelemetry.\n\n" + orgsText(orgs) + "\n\n" +
		"Розсилки з'являться в одному з найближчих оновлень. Відключитися: /stop."
	return b.Send.SendMessage(ctx, chatID, text, menuKeyboard())
}

// orgsOf lists the configured organizations the user's grants reach,
// read from the database now: a grant taken away a minute ago is gone
// here too.
func (b *Bot) orgsOf(ctx context.Context, userID int64) ([]Org, error) {
	grants, err := b.Store.UserGrants(ctx, userID)
	if err != nil {
		return nil, err
	}
	p := &auth.Principal{UserID: userID, Grants: grants}
	out := make([]Org, 0, len(b.Orgs))
	for _, o := range b.Orgs {
		if p.Covers(o.ID) {
			out = append(out, o)
		}
	}
	return out, nil
}

func orgsText(orgs []Org) string {
	if len(orgs) == 0 {
		return textNoOrgs
	}
	var sb strings.Builder
	sb.WriteString("Ваші організації:")
	for _, o := range orgs {
		name := o.Name
		if name == "" {
			name = o.ID
		}
		sb.WriteString("\n• " + name)
	}
	return sb.String()
}
