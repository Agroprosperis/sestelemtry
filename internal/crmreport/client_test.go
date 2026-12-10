package crmreport

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

var testBody = Body{Date: "2026-12-08", EDRPOU: "35599189", SenderID: "sestelemetry-ab", Events: "[]"}

// crmExample is the validation error the CRM sent as its sample.
const crmExample = `{"error":{"code":"0x80044331","message":"A validation error occurred.  The length of the 'ap_senderid' attribute of the 'ap_outagereport' entity exceeded the maximum allowed length of '100'."}}`

func send(t *testing.T, h http.HandlerFunc) Result {
	t.Helper()
	srv := httptest.NewServer(h)
	defer srv.Close()
	return NewClient(srv.URL, srv.Client()).Send(context.Background(), testBody)
}

func TestSendPostsTheBodyWithoutCredentials(t *testing.T) {
	var gotMethod, gotType, gotAuth string
	var gotBody Body
	res := send(t, func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotType, gotAuth = r.Method, r.Header.Get("Content-Type"), r.Header.Get("Authorization")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.WriteHeader(http.StatusOK)
	})
	if res.Status != StatusSent || res.HTTPStatus != 200 {
		t.Fatalf("result = %+v", res)
	}
	if gotMethod != http.MethodPost || !strings.HasPrefix(gotType, "application/json") {
		t.Fatalf("method %q content-type %q", gotMethod, gotType)
	}
	if gotAuth != "" {
		t.Fatalf("Authorization sent: %q", gotAuth)
	}
	if gotBody != testBody {
		t.Fatalf("body = %+v", gotBody)
	}
}

func TestSendAnyTwoXXIsSent(t *testing.T) {
	for _, code := range []int{200, 201, 204} {
		res := send(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(code) })
		if res.Status != StatusSent || res.HTTPStatus != code {
			t.Errorf("%d: %+v", code, res)
		}
	}
}

func TestSendValidationErrorIsRejectedWithTheCRMsCodeAndMessage(t *testing.T) {
	res := send(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, crmExample)
	})
	if res.Status != StatusRejected || res.HTTPStatus != 400 {
		t.Fatalf("result = %+v", res)
	}
	if res.ErrorCode != "0x80044331" {
		t.Fatalf("code = %q", res.ErrorCode)
	}
	if !strings.HasPrefix(res.ErrorMessage, "A validation error occurred.  The length of the 'ap_senderid'") ||
		!strings.HasSuffix(res.ErrorMessage, "maximum allowed length of '100'.") {
		t.Fatalf("message must be kept whole, got %q", res.ErrorMessage)
	}
}

func TestSendServerErrorsAndLaterAnswersAreFailedNotRejected(t *testing.T) {
	for _, code := range []int{500, 502, 503, 408, 429} {
		res := send(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(code) })
		if res.Status != StatusFailed || res.HTTPStatus != code {
			t.Errorf("%d: %+v", code, res)
		}
	}
}

func TestSendNumericCodeIsKeptAsText(t *testing.T) {
	res := send(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = io.WriteString(w, `{"error":{"code":12345,"message":"bad"}}`)
	})
	if res.Status != StatusRejected || res.ErrorCode != "12345" || res.ErrorMessage != "bad" {
		t.Fatalf("result = %+v", res)
	}
}

func TestSendAnswerOfAnotherShapeKeepsStatusAndExcerpt(t *testing.T) {
	res := send(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"detail":"something else"}`)
	})
	if res.ErrorCode != "" || res.ErrorMessage != `HTTP 400: {"detail":"something else"}` {
		t.Fatalf("result = %+v", res)
	}

	res = send(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = io.WriteString(w, "<html>"+strings.Repeat("x", 2000)+"</html>")
	})
	if res.Status != StatusFailed || len([]rune(res.ErrorMessage)) > maxRawExcerpt+20 {
		t.Fatalf("excerpt must be cut: %d runes", len([]rune(res.ErrorMessage)))
	}

	res = send(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusForbidden) })
	if res.Status != StatusRejected || res.ErrorMessage != "HTTP 403" {
		t.Fatalf("empty body: %+v", res)
	}
}

func TestSendNoAnswerIsFailed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := srv.URL
	srv.Close()
	res := NewClient(url, &http.Client{Timeout: time.Second}).Send(context.Background(), testBody)
	if res.Status != StatusFailed || res.HTTPStatus != 0 || res.ErrorMessage == "" {
		t.Fatalf("result = %+v", res)
	}
}

func TestSendTimeoutIsFailed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
	}))
	defer srv.Close()
	res := NewClient(srv.URL, &http.Client{Timeout: 50 * time.Millisecond}).Send(context.Background(), testBody)
	if res.Status != StatusFailed {
		t.Fatalf("result = %+v", res)
	}
}

func TestNewClientDefaultsTheAddress(t *testing.T) {
	if c := NewClient("", nil); c.url != DefaultURL {
		t.Fatalf("url = %q", c.url)
	}
}
