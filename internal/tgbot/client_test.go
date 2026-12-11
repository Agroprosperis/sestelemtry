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

type scriptedPoller struct {
	mu      sync.Mutex
	offsets []int64
	batches [][]Update
	getMe   int
	done    func()
}

func (p *scriptedPoller) GetMe(context.Context) (User, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.getMe++
	return User{Username: "ses_bot"}, nil
}

func (p *scriptedPoller) GetUpdates(ctx context.Context, offset int64, _ time.Duration) ([]Update, error) {
	p.mu.Lock()
	p.offsets = append(p.offsets, offset)
	if len(p.batches) == 0 {
		p.mu.Unlock()
		p.done()
		<-ctx.Done()
		return nil, ctx.Err()
	}
	b := p.batches[0]
	p.batches = p.batches[1:]
	p.mu.Unlock()
	return b, nil
}

func TestRunConfirmsWhatItHandled(t *testing.T) {
	f := newFixture()
	ctx, cancel := context.WithCancel(context.Background())
	msg := func(id int64) Update {
		return Update{UpdateID: id, Message: &Message{From: &User{ID: annaTg}, Chat: Chat{ID: annaTg, Type: "private"}, Text: "/start"}}
	}
	p := &scriptedPoller{batches: [][]Update{{msg(40), msg(41)}, {}, {msg(45)}}, done: cancel}
	f.bot.Run(ctx, p)
	want := []int64{0, 42, 42, 46}
	if len(p.offsets) != len(want) {
		t.Fatalf("offsets = %v, want %v", p.offsets, want)
	}
	for i := range want {
		if p.offsets[i] != want[i] {
			t.Fatalf("offsets = %v, want %v", p.offsets, want)
		}
	}
	if len(f.send.out) != 3 || p.getMe != 1 {
		t.Fatalf("answers = %d, getMe = %d", len(f.send.out), p.getMe)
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
	for code, want := range map[int]time.Duration{401: tokenBackoff, 404: tokenBackoff, 409: conflictPause} {
		if d := pauseAfter(&APIError{Code: code}, &b); d != want {
			t.Errorf("code %d: %v, want %v", code, d, want)
		}
	}
	if d := pauseAfter(&APIError{Code: 429, RetryAfter: 7 * time.Second}, &b); d != 8*time.Second {
		t.Errorf("429: %v", d)
	}
}
