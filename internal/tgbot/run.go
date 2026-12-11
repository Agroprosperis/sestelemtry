package tgbot

import (
	"context"
	"errors"
	"time"
)

const (
	pollWait      = 50 * time.Second
	idleCheck     = 30 * time.Second
	minBackoff    = 5 * time.Second
	maxBackoff    = 2 * time.Minute
	tokenBackoff  = 10 * time.Minute
	conflictPause = time.Minute
)

// Poller is the receiving side of the Bot API; *Client is the real one.
type Poller interface {
	GetMe(ctx context.Context) (User, error)
	GetUpdates(ctx context.Context, offset int64, wait time.Duration) ([]Update, error)
}

// Run receives messages and answers them until ctx ends. While the bot
// is switched off in the settings it only looks at the switch every half
// a minute and does not talk to Telegram at all.
//
// The offset lives in memory: Telegram keeps an update until a later
// getUpdates confirms it, so after a restart the unconfirmed ones simply
// arrive again, and every handler is safe to repeat.
func (b *Bot) Run(ctx context.Context, api Poller) {
	var (
		offset    int64
		announced bool
		backoff   = minBackoff
	)
	for ctx.Err() == nil {
		settings, err := b.Store.Settings(ctx)
		if err != nil {
			b.Log.Error("telegram_settings", "err", err)
			sleep(ctx, idleCheck)
			continue
		}
		if !settings.Enabled {
			if announced {
				b.Log.Info("telegram_bot_disabled")
				announced = false
			}
			sleep(ctx, idleCheck)
			continue
		}
		if !announced {
			me, err := api.GetMe(ctx)
			if err != nil {
				b.Log.Error("telegram_get_me", "err", err)
				sleep(ctx, pauseAfter(err, &backoff))
				continue
			}
			b.Log.Info("telegram_bot_enabled", "bot", me.Username, "pilot_users", len(settings.AllowUserIDs))
			announced = true
		}
		updates, err := api.GetUpdates(ctx, offset, pollWait)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			b.Log.Error("telegram_get_updates", "err", err)
			sleep(ctx, pauseAfter(err, &backoff))
			continue
		}
		backoff = minBackoff
		for _, upd := range updates {
			b.Handle(ctx, upd)
			if upd.UpdateID >= offset {
				offset = upd.UpdateID + 1
			}
		}
	}
}

// pauseAfter picks how long to wait after a failed call and grows the
// backoff for plain failures.
func pauseAfter(err error, backoff *time.Duration) time.Duration {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		switch {
		case apiErr.Code == 401 || apiErr.Code == 404:
			// A wrong or revoked token: retrying fast only fills the log.
			return tokenBackoff
		case apiErr.Code == 409:
			// Somebody else polls with the same token.
			return conflictPause
		case apiErr.RetryAfter > 0:
			return apiErr.RetryAfter + time.Second
		}
	}
	d := *backoff
	if *backoff *= 2; *backoff > maxBackoff {
		*backoff = maxBackoff
	}
	return d
}

func sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}
