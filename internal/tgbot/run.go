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
	conflictPause = time.Minute
	// sameLogEvery is how often an unchanged complaint is repeated in
	// the log while its cause lasts.
	sameLogEvery = 10 * time.Minute
)

// API is the Bot API as the bot uses it; *Client is the real one.
type API interface {
	Sender
	GetMe(ctx context.Context) (User, error)
	GetUpdates(ctx context.Context, offset int64, wait time.Duration) ([]Update, error)
}

// Run receives messages and answers them until ctx ends.
//
// Everything it needs is read from the database on every round: the
// switch, and the bot token saved on the dashboard's settings page. So
// turning the bot on or off, or replacing the token, takes effect within
// half a minute with no restart and no change on the server. While the
// bot is off or has no token, Run does not talk to Telegram at all.
//
// The offset lives in memory: Telegram keeps an update until a later
// getUpdates confirms it, so after a restart the unconfirmed ones simply
// arrive again, and every handler is safe to repeat.
func (b *Bot) Run(ctx context.Context) {
	var (
		api       API
		token     string
		offset    int64
		announced bool
		backoff   = minBackoff
		state     string // what was last said about being idle
		lastErr   string
		lastErrAt time.Time
	)
	idle := func(why string) {
		if state != why {
			b.Log.Info("telegram_bot_idle", "why", why)
			state = why
		}
		announced = false
		sleep(ctx, idleCheck)
	}
	// complain logs a failure, but not the same one over and over.
	complain := func(msg string, err error) {
		text := msg + ": " + err.Error()
		if text == lastErr && b.now().Sub(lastErrAt) < sameLogEvery {
			return
		}
		lastErr, lastErrAt = text, b.now()
		b.Log.Error(msg, "err", err)
	}
	for ctx.Err() == nil {
		settings, err := b.Store.Settings(ctx)
		if err != nil {
			complain("telegram_settings", err)
			sleep(ctx, idleCheck)
			continue
		}
		if !settings.Enabled {
			idle("switched off in the settings")
			continue
		}
		want, err := b.Store.BotToken(ctx)
		if err != nil {
			complain("telegram_settings", err)
			sleep(ctx, idleCheck)
			continue
		}
		if want == "" {
			want = b.FallbackToken
		}
		if want == "" {
			idle("no bot token in the settings")
			continue
		}
		if want != token || api == nil {
			// Another token is another bot with its own queue.
			api, token, offset, announced, backoff = b.Connect(want), want, 0, false, minBackoff
			b.Send = api
		}
		if !announced {
			me, err := api.GetMe(ctx)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				complain("telegram_get_me", err)
				sleep(ctx, pauseAfter(err, &backoff))
				continue
			}
			b.Log.Info("telegram_bot_enabled", "bot", me.Username, "pilot_users", len(settings.AllowUserIDs))
			announced, state, lastErr = true, "", ""
		}
		updates, err := api.GetUpdates(ctx, offset, pollWait)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			complain("telegram_get_updates", err)
			sleep(ctx, pauseAfter(err, &backoff))
			continue
		}
		backoff, lastErr = minBackoff, ""
		for _, upd := range updates {
			b.Handle(ctx, upd)
			if upd.UpdateID >= offset {
				offset = upd.UpdateID + 1
			}
		}
	}
}

// pauseAfter picks how long to wait after a failed call and grows the
// backoff for plain failures. No pause is longer than a couple of
// minutes: a corrected token on the settings page must be picked up
// soon.
func pauseAfter(err error, backoff *time.Duration) time.Duration {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		switch {
		case apiErr.Code == 401 || apiErr.Code == 404:
			// A wrong or revoked token: only a new one on the settings
			// page helps, and the next round looks for it.
			return idleCheck
		case apiErr.Code == 409:
			// Somebody else polls with the same token.
			return conflictPause
		case apiErr.RetryAfter > 0:
			return min(apiErr.RetryAfter+time.Second, maxBackoff)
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
