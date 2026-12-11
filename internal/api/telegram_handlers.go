package api

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nesh/sestelemetry/internal/auth"
	"github.com/nesh/sestelemetry/internal/storage"
)

const (
	// maxPhoneChangesPerDay bounds how often a user's number changes: a
	// number is the key the Telegram bot lets a person in by, so it is
	// not something to cycle through.
	maxPhoneChangesPerDay = 3
	maxTelegramAllowList  = 500
)

// telegramStore is the persistence behind the phone number and the
// Telegram bot's settings. *TelegramStore implements it on top of
// internal/storage.
type telegramStore interface {
	SetUserPhone(ctx context.Context, userID int64, phone string, by int64) (changed, found bool, err error)
	PhoneChangesSince(ctx context.Context, userID int64, since time.Time) (int, error)
	LinkedUserIDs(ctx context.Context) (map[int64]bool, error)
	Settings(ctx context.Context) (storage.TelegramSettings, error)
	PutSettings(ctx context.Context, s storage.TelegramSettings) error
}

// TelegramStore adapts the storage package's Telegram tables.
type TelegramStore struct {
	pool *pgxpool.Pool
}

func NewTelegramStore(pool *pgxpool.Pool) *TelegramStore { return &TelegramStore{pool: pool} }

func (s *TelegramStore) SetUserPhone(ctx context.Context, userID int64, phone string, by int64) (bool, bool, error) {
	return storage.SetUserPhone(ctx, s.pool, userID, phone, by)
}

func (s *TelegramStore) PhoneChangesSince(ctx context.Context, userID int64, since time.Time) (int, error) {
	return storage.CountTelegramAudit(ctx, s.pool,
		[]string{storage.TelegramAuditPhoneSet, storage.TelegramAuditPhoneCleared}, userID, 0, since)
}

func (s *TelegramStore) LinkedUserIDs(ctx context.Context) (map[int64]bool, error) {
	return storage.TelegramLinkedUserIDs(ctx, s.pool)
}

func (s *TelegramStore) Settings(ctx context.Context) (storage.TelegramSettings, error) {
	return storage.GetTelegramSettings(ctx, s.pool)
}

func (s *TelegramStore) PutSettings(ctx context.Context, v storage.TelegramSettings) error {
	return storage.PutTelegramSettings(ctx, s.pool, v)
}

// SetTelegram turns on the phone number and the Telegram settings
// routes.
func (h *Handlers) SetTelegram(store telegramStore) {
	h.telegram = store
}

// telegramLinked is the set of users with a Telegram link; empty while
// the store is not configured.
func (h *Handlers) telegramLinked(ctx context.Context) (map[int64]bool, error) {
	if h.telegram == nil {
		return map[int64]bool{}, nil
	}
	return h.telegram.LinkedUserIDs(ctx)
}

type authPhoneRequest struct {
	// Phone in any usual spelling; empty takes the number away.
	Phone string `json:"phone"`
	// CurrentPassword is required to set a number: the number lets a
	// Telegram account in with this user's access, so an open session
	// alone must not be enough to plant one.
	CurrentPassword string `json:"current_password"`
}

// AuthPhoneResponse is the signed-in user's number for the Telegram bot.
type AuthPhoneResponse struct {
	// Phone in E.164, or empty.
	Phone string `json:"phone"`
	// TelegramLinked: a Telegram account shared this number with the bot.
	TelegramLinked bool `json:"telegram_linked"`
}

// authPhone handles /api/v1/auth/phone:
//
//	GET — the signed-in user's number and whether Telegram is linked
//	PUT — set it (with the current password) or clear it (empty phone)
//
// Changing or clearing the number drops the Telegram link: the bot asks
// for the contact again.
func (h *Handlers) authPhone(w http.ResponseWriter, r *http.Request) {
	if !h.requireAuthConfigured(w) {
		return
	}
	if h.telegram == nil {
		http.Error(w, "telegram is not configured", http.StatusServiceUnavailable)
		return
	}
	ctx := r.Context()
	p := principalFrom(ctx)
	switch r.Method {
	case http.MethodGet:
	case http.MethodPut:
		if !h.putAuthPhone(w, r, p) {
			return
		}
	default:
		w.Header().Set("Allow", "GET, PUT")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	user, ok, err := h.auth.store.UserByID(ctx, p.UserID)
	if err != nil || !ok {
		h.log.Error("api_auth_phone", "err", err, "found", ok)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	linked, err := h.telegram.LinkedUserIDs(ctx)
	if err != nil {
		h.log.Error("api_auth_phone", "err", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, AuthPhoneResponse{Phone: user.Phone, TelegramLinked: linked[p.UserID]})
}

// putAuthPhone applies the PUT; false means the response is written.
func (h *Handlers) putAuthPhone(w http.ResponseWriter, r *http.Request, p *auth.Principal) bool {
	ctx := r.Context()
	var req authPhoneRequest
	if !decodeStrictJSON(w, r, &req) {
		return false
	}
	phone, err := auth.NormalizePhone(req.Phone)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return false
	}
	user, ok, err := h.auth.store.UserByID(ctx, p.UserID)
	if err != nil || !ok {
		h.log.Error("api_auth_phone", "err", err, "found", ok)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return false
	}
	if user.Phone == phone {
		return true
	}
	if phone != "" {
		var throttled *throttledError
		switch err := h.auth.verifyPassword(ctx, normalizeEmail(p.Email), user.PasswordHash, req.CurrentPassword); {
		case errors.As(err, &throttled):
			writeThrottled(w, throttled)
			return false
		case errors.Is(err, errBadCredentials):
			http.Error(w, "поточний пароль невірний", http.StatusForbidden)
			return false
		case err != nil:
			h.log.Error("api_auth_phone", "err", err)
			http.Error(w, "internal server error", http.StatusInternalServerError)
			return false
		}
		n, err := h.telegram.PhoneChangesSince(ctx, p.UserID, h.auth.now().Add(-24*time.Hour))
		if err != nil {
			h.log.Error("api_auth_phone", "err", err)
			http.Error(w, "internal server error", http.StatusInternalServerError)
			return false
		}
		if n >= maxPhoneChangesPerDay {
			http.Error(w, "номер змінювали надто часто, спробуйте завтра", http.StatusTooManyRequests)
			return false
		}
	}
	_, _, err = h.telegram.SetUserPhone(ctx, p.UserID, phone, p.UserID)
	if errors.Is(err, storage.ErrPhoneTaken) {
		// Deliberately says nothing about whose number it is.
		http.Error(w, "цей номер не можна використати", http.StatusConflict)
		return false
	}
	if err != nil {
		h.log.Error("api_auth_phone", "err", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return false
	}
	h.log.Info("api_auth_phone_ok", "user_id", p.UserID, "cleared", phone == "")
	return true
}

// telegramSettings handles /api/v1/telegram-settings, open to
// administrators of every organization:
//
//	GET — the bot's switch and the pilot list
//	PUT — replace them
//
// The bot token is not here: it is the TELEGRAM_BOT_TOKEN environment
// variable of the telegram-bot service. The service picks a change up
// within half a minute, without a restart.
func (h *Handlers) telegramSettings(w http.ResponseWriter, r *http.Request) {
	if h.telegram == nil {
		http.Error(w, "telegram is not configured", http.StatusServiceUnavailable)
		return
	}
	ctx := r.Context()
	switch r.Method {
	case http.MethodGet:
	case http.MethodPut:
		var req storage.TelegramSettings
		if !decodeStrictJSON(w, r, &req) {
			return
		}
		if len(req.AllowUserIDs) > maxTelegramAllowList {
			http.Error(w, "allow_user_ids is too long", http.StatusBadRequest)
			return
		}
		ids := slices.Clone(req.AllowUserIDs)
		slices.Sort(ids)
		req.AllowUserIDs = slices.Compact(ids)
		if len(req.AllowUserIDs) > 0 && req.AllowUserIDs[0] <= 0 {
			http.Error(w, "allow_user_ids must be user ids", http.StatusBadRequest)
			return
		}
		if err := h.telegram.PutSettings(ctx, req); err != nil {
			h.log.Error("api_telegram_settings", "err", err)
			http.Error(w, "internal server error", http.StatusInternalServerError)
			return
		}
		if p := principalFrom(ctx); p != nil {
			h.log.Info("api_telegram_settings_ok", "by", p.UserID, "enabled", req.Enabled, "allow", len(req.AllowUserIDs))
		}
	default:
		w.Header().Set("Allow", "GET, PUT")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	s, err := h.telegram.Settings(ctx)
	if err != nil {
		h.log.Error("api_telegram_settings", "err", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	if s.AllowUserIDs == nil {
		s.AllowUserIDs = []int64{}
	}
	writeJSON(w, http.StatusOK, s)
}
