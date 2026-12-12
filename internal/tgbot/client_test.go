package tgbot

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nesh/sestelemetry/internal/storage"
)

const testToken = "123456:SECRET-token"

func TestClientCalls(t *testing.T) {
	var gotPath string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotBody = nil
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		switch {
		case strings.HasSuffix(r.URL.Path, "/getMe"):
			_, _ = io.WriteString(w, `{"ok":true,"result":{"id":5,"is_bot":true,"username":"ses_bot"}}`)
		case strings.HasSuffix(r.URL.Path, "/getUpdates"):
			_, _ = io.WriteString(w, `{"ok":true,"result":[{"update_id":10,"message":{"message_id":1,"from":{"id":7},"chat":{"id":7,"type":"private"},"contact":{"phone_number":"380501234567","user_id":7}}}]}`)
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"ok":false,"error_code":429,"description":"Too Many Requests: retry after 7","parameters":{"retry_after":7}}`)
		}
	}))
	defer srv.Close()
	c := NewClient(testToken, srv.URL, nil)
	ctx := context.Background()

	me, err := c.GetMe(ctx)
	if err != nil || me.Username != "ses_bot" {
		t.Fatalf("GetMe = %+v, %v", me, err)
	}
	if gotPath != "/bot"+testToken+"/getMe" {
		t.Fatalf("path = %q", gotPath)
	}

	ups, err := c.GetUpdates(ctx, 11, 50*time.Second)
	if err != nil || len(ups) != 1 || ups[0].UpdateID != 10 || ups[0].Message.Contact.UserID != 7 {
		t.Fatalf("GetUpdates = %+v, %v", ups, err)
	}
	if gotBody["offset"] != float64(11) || gotBody["timeout"] != float64(50) {
		t.Fatalf("getUpdates body = %v", gotBody)
	}

	err = c.SendMessage(ctx, 7, "привіт", map[string]any{"remove_keyboard": true})
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Code != 429 || apiErr.RetryAfter != 7*time.Second {
		t.Fatalf("SendMessage err = %v", err)
	}
	if gotBody["chat_id"] != float64(7) || gotBody["text"] != "привіт" || gotBody["reply_markup"] == nil {
		t.Fatalf("sendMessage body = %v", gotBody)
	}
	if _, has := gotBody["parse_mode"]; has {
		t.Fatal("messages go as plain text: a name or a site's text must not be read as markup")
	}
}

// The token is in the URL, and Go's transport errors quote the URL.
func TestClientErrorsNeverCarryTheToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := srv.URL
	srv.Close() // connection refused from now on
	c := NewClient(testToken, url, nil)
	_, err := c.GetMe(context.Background())
	if err == nil {
		t.Fatal("want a transport error")
	}
	if strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("token leaked: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = c.GetUpdates(ctx, 0, time.Second)
	if err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("cancelled call: %v", err)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation not recognisable: %v", err)
	}

	html := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = io.WriteString(w, "<html>proxy</html>")
	}))
	defer html.Close()
	_, err = NewClient(testToken, html.URL, nil).GetMe(context.Background())
	if err == nil || strings.Contains(err.Error(), "SECRET") || !strings.Contains(err.Error(), "502") {
		t.Fatalf("non-JSON answer: %v", err)
	}
}

// scriptedAPI is one bot's Bot API: it hands out its batches and then
// calls done, and records what was sent through it.
type scriptedAPI struct {
	mu      sync.Mutex
	token   string
	offsets []int64
	batches [][]Update
	getMe   int
	getMeEr error
	sent    []string
	// done is called when the batches run out; the call then waits for
	// the context to end, unless goOn is set.
	done func()
	goOn bool
}

func (p *scriptedAPI) GetMe(context.Context) (User, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.getMe++
	return User{Username: "bot_" + p.token}, p.getMeEr
}

func (p *scriptedAPI) SendMessage(_ context.Context, _ int64, text string, _ any) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sent = append(p.sent, text)
	return nil
}

func (p *scriptedAPI) GetUpdates(ctx context.Context, offset int64, _ time.Duration) ([]Update, error) {
	p.mu.Lock()
	p.offsets = append(p.offsets, offset)
	if len(p.batches) == 0 {
		p.mu.Unlock()
		p.done()
		if p.goOn {
			return nil, nil
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}
	b := p.batches[0]
	p.batches = p.batches[1:]
	p.mu.Unlock()
	return b, nil
}

func startMsg(id int64) Update {
	return Update{UpdateID: id, Message: &Message{From: &User{ID: annaTg}, Chat: Chat{ID: annaTg, Type: "private"}, Text: "/start"}}
}

func TestRunConfirmsWhatItHandled(t *testing.T) {
	f := newFixture()
	f.store.token = "A"
	ctx, cancel := context.WithCancel(context.Background())
	p := &scriptedAPI{token: "A", batches: [][]Update{{startMsg(40), startMsg(41)}, {}, {startMsg(45)}}, done: cancel}
	f.bot.Connect = func(token string) API {
		if token != "A" {
			t.Errorf("connected with %q", token)
		}
		return p
	}
	f.bot.Run(ctx)
	want := []int64{0, 42, 42, 46}
	if len(p.offsets) != len(want) {
		t.Fatalf("offsets = %v, want %v", p.offsets, want)
	}
	for i := range want {
		if p.offsets[i] != want[i] {
			t.Fatalf("offsets = %v, want %v", p.offsets, want)
		}
	}
	if len(p.sent) != 3 || p.getMe != 1 {
		t.Fatalf("answers = %d, getMe = %d", len(p.sent), p.getMe)
	}
}

// The token is a setting: a new one saved on the dashboard is taken up
// on the next round, with a fresh queue, and answers go out through it.
func TestRunFollowsTheTokenInTheSettings(t *testing.T) {
	f := newFixture()
	f.store.token = "A"
	ctx, cancel := context.WithCancel(context.Background())
	b := &scriptedAPI{token: "B", batches: [][]Update{{startMsg(7)}}, done: cancel}
	// Once bot A's batch is answered, its token is replaced on the
	// dashboard.
	a := &scriptedAPI{token: "A", batches: [][]Update{{startMsg(40)}}, goOn: true}
	a.done = func() { f.store.token = "B" }
	var connected []string
	f.bot.Connect = func(token string) API {
		connected = append(connected, token)
		if token == "A" {
			return a
		}
		return b
	}
	f.bot.Run(ctx)
	if len(connected) != 2 || connected[0] != "A" || connected[1] != "B" {
		t.Fatalf("connected = %v", connected)
	}
	if len(b.offsets) == 0 || b.offsets[0] != 0 {
		t.Fatalf("the new bot's queue did not start afresh: %v", b.offsets)
	}
	if len(a.sent) != 1 || len(b.sent) != 1 || b.getMe != 1 {
		t.Fatalf("sent through A %d, through B %d, B getMe %d", len(a.sent), len(b.sent), b.getMe)
	}
}

// Off, or on without a token: not a single call to Telegram. The
// environment's token serves only while the settings hold none.
func TestRunIdlesWithoutSwitchOrToken(t *testing.T) {
	for name, prep := range map[string]func(f *fixture){
		"off":      func(f *fixture) { f.store.settings.Enabled = false; f.store.token = "A" },
		"no token": func(f *fixture) {},
	} {
		f := newFixture()
		prep(f)
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
		f.bot.Connect = func(string) API { t.Errorf("%s: connected to Telegram", name); return nil }
		f.bot.Run(ctx)
		cancel()
	}

	for saved, want := range map[string]string{"": "ENV", "DB": "DB"} {
		f := newFixture()
		f.bot.FallbackToken = "ENV"
		f.store.token = saved
		ctx, cancel := context.WithCancel(context.Background())
		var got string
		f.bot.Connect = func(token string) API {
			got = token
			return &scriptedAPI{token: token, done: cancel}
		}
		f.bot.Run(ctx)
		cancel()
		if got != want {
			t.Fatalf("saved %q: connected with %q, want %q", saved, got, want)
		}
	}
}

type failingStore struct{ *memStore }

func (failingStore) Settings(context.Context) (storage.TelegramSettings, error) {
	panic("boom")
}

// A message that breaks the handler is dropped, not retried forever.
func TestHandleSurvivesAPanic(t *testing.T) {
	f := newFixture()
	f.bot.Store = failingStore{f.store}
	f.bot.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	f.message(annaTg, "/start")
	f.silent(t, "panic")
}

func TestPauseAfter(t *testing.T) {
	b := minBackoff
	if d := pauseAfter(errors.New("net"), &b); d != minBackoff || b != 2*minBackoff {
		t.Fatalf("plain failure: %v, next %v", d, b)
	}
	b = maxBackoff
	pauseAfter(errors.New("net"), &b)
	if b != maxBackoff {
		t.Fatalf("backoff grew past the cap: %v", b)
	}
	for code, want := range map[int]time.Duration{401: idleCheck, 404: idleCheck, 409: conflictPause} {
		if d := pauseAfter(&APIError{Code: code}, &b); d != want {
			t.Errorf("code %d: %v, want %v", code, d, want)
		}
	}
	if d := pauseAfter(&APIError{Code: 429, RetryAfter: 7 * time.Second}, &b); d != 8*time.Second {
		t.Errorf("429: %v", d)
	}
	if d := pauseAfter(&APIError{Code: 429, RetryAfter: time.Hour}, &b); d != maxBackoff {
		t.Errorf("429 with a long wait: %v", d)
	}
}
