package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// ems_plan_block_client.md §15.1 п.4–5: the lines a user hides — only the
// chart's own; without a signed-in user nothing is kept.
func TestDispatchViewLines(t *testing.T) {
	h := edgeTestHandlers(t, &EdgeIngest{Tokens: map[string]string{"ze": "t"}})
	call := func(method, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/api/v1/dispatch/view?site_id=ze", strings.NewReader(body))
		rec := httptest.NewRecorder()
		h.dispatchView(rec, req)
		return rec
	}
	if rec := call(http.MethodGet, ""); rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"hidden":[]}` {
		t.Fatalf("GET: %d %s", rec.Code, rec.Body)
	}
	if rec := call(http.MethodPut, `{"hidden":["plan"]}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("«План на контролері» is no line now: %d", rec.Code)
	}
	if rec := call(http.MethodPut, `{"hidden":["price","load_estimate","price"]}`); rec.Code != http.StatusOK ||
		strings.TrimSpace(rec.Body.String()) != `{"hidden":["price","load_estimate"]}` {
		t.Fatalf("PUT: %d %s", rec.Code, rec.Body)
	}
}
