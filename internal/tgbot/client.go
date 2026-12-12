// Package tgbot is the Telegram bot of SESTelemetry: a small Bot API
// client over net/http and the chat logic that links a Telegram account
// to a dashboard user by the phone number the user gave on the dashboard.
//
// The bot only reads: it has no command that controls a site. What a
// person may see is decided by the same role grants the dashboard uses,
// read again on every message.
package tgbot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// DefaultBaseURL is the Bot API host.
const DefaultBaseURL = "https://api.telegram.org"

// maxResponseBody bounds what is read from one Bot API answer: a batch of
// a hundred text messages is far below it.
const maxResponseBody = 8 << 20

// Update is one incoming event. Only messages are asked for.
type Update struct {
	UpdateID int64    `json:"update_id"`
	Message  *Message `json:"message"`
}

// Message is the part of a Telegram message the bot reads.
type Message struct {
	MessageID int64    `json:"message_id"`
	From      *User    `json:"from"`
	Chat      Chat     `json:"chat"`
	Text      string   `json:"text"`
	Contact   *Contact `json:"contact"`
}

// User is a Telegram account.
type User struct {
	ID        int64  `json:"id"`
	IsBot     bool   `json:"is_bot"`
	FirstName string `json:"first_name"`
	Username  string `json:"username"`
}

// Chat is where a message was written; Type is "private" for a
// one-to-one chat with the bot.
type Chat struct {
	ID   int64  `json:"id"`
	Type string `json:"type"`
}

// Contact is a shared phone contact. UserID is the Telegram account the
// number belongs to; it equals the sender's id only when a person shares
// their own number.
type Contact struct {
	PhoneNumber string `json:"phone_number"`
	UserID      int64  `json:"user_id"`
}

// APIError is a refusal of the Bot API.
type APIError struct {
	Method      string
	Code        int
	Description string
	// RetryAfter is set on 429: how long Telegram asks to wait.
	RetryAfter time.Duration
}

func (e *APIError) Error() string {
	return fmt.Sprintf("telegram %s: %d %s", e.Method, e.Code, e.Description)
}

// Client calls the Bot API. The token is part of every request URL, so
// errors are scrubbed of it before they leave the client.
type Client struct {
	token string
	base  string
	http  *http.Client
}

// NewClient returns a client for the bot token. baseURL is for tests;
// empty means the real API.
func NewClient(token, baseURL string, httpClient *http.Client) *Client {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	if httpClient == nil {
		// No client-wide timeout: a long poll is bounded by its context.
		httpClient = &http.Client{}
	}
	return &Client{token: strings.TrimSpace(token), base: baseURL, http: httpClient}
}

type apiResponse struct {
	OK          bool            `json:"ok"`
	Result      json.RawMessage `json:"result"`
	ErrorCode   int             `json:"error_code"`
	Description string          `json:"description"`
	Parameters  struct {
		RetryAfter int `json:"retry_after"`
	} `json:"parameters"`
}

func (c *Client) scrub(err error) error {
	if err == nil || c.token == "" {
		return err
	}
	if msg := err.Error(); strings.Contains(msg, c.token) {
		scrubbed := errors.New(strings.ReplaceAll(msg, c.token, "<token>"))
		// Keep cancellation recognisable for the caller.
		switch {
		case errors.Is(err, context.Canceled):
			return fmt.Errorf("%w: %v", context.Canceled, scrubbed)
		case errors.Is(err, context.DeadlineExceeded):
			return fmt.Errorf("%w: %v", context.DeadlineExceeded, scrubbed)
		}
		return scrubbed
	}
	return err
}

func (c *Client) call(ctx context.Context, method string, params, out any) error {
	body, err := json.Marshal(params)
	if err != nil {
		return fmt.Errorf("telegram %s: encode: %w", method, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/bot"+c.token+"/"+method, bytes.NewReader(body))
	if err != nil {
		return c.scrub(fmt.Errorf("telegram %s: %w", method, err))
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := c.http.Do(req)
	if err != nil {
		return c.scrub(fmt.Errorf("telegram %s: %w", method, err))
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxResponseBody))
	if err != nil {
		return c.scrub(fmt.Errorf("telegram %s: read: %w", method, err))
	}
	var parsed apiResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return fmt.Errorf("telegram %s: HTTP %d, not a Bot API answer", method, res.StatusCode)
	}
	if !parsed.OK {
		code := parsed.ErrorCode
		if code == 0 {
			code = res.StatusCode
		}
		return &APIError{
			Method:      method,
			Code:        code,
			Description: parsed.Description,
			RetryAfter:  time.Duration(parsed.Parameters.RetryAfter) * time.Second,
		}
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(parsed.Result, out); err != nil {
		return fmt.Errorf("telegram %s: decode result: %w", method, err)
	}
	return nil
}

// GetMe returns the bot's own account; it is how the token and the
// network path are checked at start.
func (c *Client) GetMe(ctx context.Context) (User, error) {
	var u User
	err := c.call(ctx, "getMe", struct{}{}, &u)
	return u, err
}

// GetUpdates long-polls for messages after offset, holding the request
// open for up to wait.
func (c *Client) GetUpdates(ctx context.Context, offset int64, wait time.Duration) ([]Update, error) {
	ctx, cancel := context.WithTimeout(ctx, wait+15*time.Second)
	defer cancel()
	var out []Update
	err := c.call(ctx, "getUpdates", map[string]any{
		"offset":          offset,
		"timeout":         int(wait / time.Second),
		"allowed_updates": []string{"message"},
	}, &out)
	return out, err
}

// SendMessage sends plain text to a chat. markup is a reply_markup
// object or nil.
func (c *Client) SendMessage(ctx context.Context, chatID int64, text string, markup any) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	params := map[string]any{
		"chat_id": chatID,
		"text":    text,
		"link_preview_options": map[string]any{
			"is_disabled": true,
		},
	}
	if markup != nil {
		params["reply_markup"] = markup
	}
	return c.call(ctx, "sendMessage", params, nil)
}
