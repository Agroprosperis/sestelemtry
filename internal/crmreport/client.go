package crmreport

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// sendTimeout bounds one POST.
	sendTimeout = 20 * time.Second
	// maxResponseBody is how much of a CRM answer is read.
	maxResponseBody = 64 << 10
	// maxStoredText bounds an error message kept in the ledger.
	maxStoredText = 4000
	// maxRawExcerpt is how much of an answer that is not the CRM's error
	// document is kept.
	maxRawExcerpt = 500
)

// Result is how one POST ended.
type Result struct {
	Status       ReportStatus
	HTTPStatus   int
	ErrorCode    string
	ErrorMessage string
}

// Client posts reports to the CRM. It sends no credentials: inside the
// Agroprosperis network the endpoint takes none.
type Client struct {
	url    string
	origin string
	http   *http.Client
}

// NewClient builds a client for the settings' address and Origin. A nil
// httpClient gets defaultHTTPClient.
func NewClient(s Settings, httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = defaultHTTPClient()
	}
	return &Client{url: s.Endpoint(), origin: s.Origin, http: httpClient}
}

// defaultHTTPClient is the transport the group's other ERP and CRM web
// servers need: they renegotiate TLS in the middle of a request (the way
// IIS looks for a client certificate), which Go refuses unless told
// otherwise. Renegotiation only exists on HTTP/1.1, so HTTP/2 stays off.
func defaultHTTPClient() *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = &tls.Config{Renegotiation: tls.RenegotiateFreelyAsClient}
	tr.ForceAttemptHTTP2 = false
	tr.TLSNextProto = map[string]func(string, *tls.Conn) http.RoundTripper{}
	return &http.Client{Timeout: sendTimeout, Transport: tr}
}

// Send posts one body. It never returns an error: every way the POST can
// end is a Result for the ledger. A refusal of the CRM (4xx) is
// StatusRejected; no answer, a timeout, a 5xx and the answers that say
// "later" (408, 429) are StatusFailed.
func (c *Client) Send(ctx context.Context, body Body) Result {
	payload, err := json.Marshal(body)
	if err != nil {
		return Result{Status: StatusFailed, ErrorMessage: fmt.Sprintf("не вдалося скласти тіло звіту: %v", err)}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(payload))
	if err != nil {
		return Result{Status: StatusFailed, ErrorMessage: fmt.Sprintf("адреса CRM: %v", err)}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if c.origin != "" {
		req.Header.Set("Origin", c.origin)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return Result{Status: StatusFailed, ErrorMessage: clip(fmt.Sprintf("немає відповіді CRM: %v", err), maxStoredText)}
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, maxResponseBody))

	out := Result{HTTPStatus: res.StatusCode}
	switch {
	case res.StatusCode >= 200 && res.StatusCode < 300:
		out.Status = StatusSent
		return out
	case res.StatusCode == http.StatusRequestTimeout, res.StatusCode == http.StatusTooManyRequests:
		out.Status = StatusFailed
	case res.StatusCode >= 400 && res.StatusCode < 500:
		out.Status = StatusRejected
	default:
		out.Status = StatusFailed
	}
	out.ErrorCode, out.ErrorMessage = parseError(res.StatusCode, raw)
	return out
}

// errorDocument is the CRM's error answer (the shape of a Dynamics
// error): {"error":{"code":"0x80044331","message":"…"}}.
type errorDocument struct {
	Error struct {
		Code    json.RawMessage `json:"code"`
		Message string          `json:"message"`
	} `json:"error"`
}

// parseError takes the code and the message out of an error answer as they
// are. An answer of another shape is kept as its status and a short
// excerpt.
func parseError(status int, raw []byte) (code, message string) {
	var doc errorDocument
	if json.Unmarshal(raw, &doc) == nil && (len(doc.Error.Code) > 0 || doc.Error.Message != "") {
		code = rawText(doc.Error.Code)
		if doc.Error.Message != "" {
			return code, clip(doc.Error.Message, maxStoredText)
		}
		return code, fmt.Sprintf("HTTP %d", status)
	}
	excerpt := strings.TrimSpace(string(raw))
	if excerpt == "" {
		return "", fmt.Sprintf("HTTP %d", status)
	}
	return "", fmt.Sprintf("HTTP %d: %s", status, clip(excerpt, maxRawExcerpt))
}

// rawText is a JSON scalar as text: a string unquoted, a number as is.
func rawText(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return string(raw)
}

// clip cuts s to n runes.
func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	runes := []rune(s)
	return string(runes[:n]) + "…"
}
