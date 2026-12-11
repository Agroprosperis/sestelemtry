package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/nesh/sestelemetry/internal/auth"
	"github.com/nesh/sestelemetry/internal/storage"
)

// memTelegramStore is an in-memory telegramStore over memAuthStore's
// users, with the storage package's rules: a number is unique, and a
// change drops the link.
type memTelegramStore struct {
	accounts *memAuthStore
	linked   map[int64]bool
	changes  map[int64][]time.Time
	settings storage.TelegramSettings
}

func newMemTelegramStore(accounts *memAuthStore) *memTelegramStore {
	return &memTelegramStore{accounts: accounts, linked: map[int64]bool{}, changes: map[int64][]time.Time{}}
}

func (m *memTelegramStore) SetUserPhone(_ context.Context, userID int64, phone string, _ int64) (bool, bool, error) {
	m.accounts.mu.Lock()
	defer m.accounts.mu.Unlock()
	u, ok := m.accounts.users[userID]
	if !ok {
		return false, false, nil
	}
	if u.Phone == phone {
		return false, true, nil
	}
	for id, other := range m.accounts.users {
		if id != userID && phone != "" && other.Phone == phone {
			return false, true, storage.ErrPhoneTaken
		}
	}
	u.Phone = phone
	m.accounts.users[userID] = u
	delete(m.linked, userID)
	m.changes[userID] = append(m.changes[userID], time.Now())
	return true, true, nil
}

func (m *memTelegramStore) PhoneChangesSince(_ context.Context, userID int64, since time.Time) (int, error) {
	n := 0
	for _, at := range m.changes[userID] {
		if !at.Before(since) {
			n++
		}
	}
	return n, nil
}

func (m *memTelegramStore) LinkedUserIDs(context.Context) (map[int64]bool, error) {
	out := map[int64]bool{}
	for id := range m.linked {
		out[id] = true
	}
	return out, nil
}

func (m *memTelegramStore) Settings(context.Context) (storage.TelegramSettings, error) {
	return m.settings, nil
}

func (m *memTelegramStore) PutSettings(_ context.Context, s storage.TelegramSettings) error {
	m.settings = s
	return nil
}

func phoneOf(t *testing.T, body []byte) AuthPhoneResponse {
	t.Helper()
	var out AuthPhoneResponse
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestAuthPhone(t *testing.T) {
	h, accounts := authTestHandlers(t, nil)
	tg := newMemTelegramStore(accounts)
	h.SetTelegram(tg)
	router := h.Router()
	ctx := context.Background()

	hash, err := auth.HashPassword("my password 1")
	if err != nil {
		t.Fatal(err)
	}
	newUser := func(email string) (int64, *http.Cookie) {
		id, _ := accounts.CreateUser(ctx, storage.UserRow{Email: email, PasswordHash: hash},
			[]auth.Grant{{Role: auth.RoleEngineer, OrganizationID: "ze"}})
		token, digest := auth.NewSessionToken()
		_ = accounts.CreateSession(ctx, digest, id, time.Now().Add(time.Hour))
		return id, &http.Cookie{Name: sessionCookieName, Value: token}
	}
	annaID, anna := newUser("anna@example.com")
	_, boris := newUser("boris@example.com")
	const path = "/api/v1/auth/phone"

	if rec := serve(router, http.MethodGet, path, nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no session: status = %d", rec.Code)
	}
	rec := serve(router, http.MethodGet, path, anna, nil)
	if rec.Code != http.StatusOK || phoneOf(t, rec.Body.Bytes()).Phone != "" {
		t.Fatalf("fresh account: %d %s", rec.Code, rec.Body.String())
	}

	// An open session is not enough to plant a number.
	rec = serve(router, http.MethodPut, path, anna, authPhoneRequest{Phone: "050 123 45 67"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("no password: status = %d", rec.Code)
	}
	rec = serve(router, http.MethodPut, path, anna, authPhoneRequest{Phone: "050 123 45 67", CurrentPassword: "wrong password"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("wrong password: status = %d", rec.Code)
	}
	rec = serve(router, http.MethodPut, path, anna, authPhoneRequest{Phone: "12", CurrentPassword: "my password 1"})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad number: status = %d", rec.Code)
	}
	rec = serve(router, http.MethodPut, path, anna, authPhoneRequest{Phone: "050 123 45 67", CurrentPassword: "my password 1"})
	if rec.Code != http.StatusOK || phoneOf(t, rec.Body.Bytes()).Phone != "+380501234567" {
		t.Fatalf("set: %d %s", rec.Code, rec.Body.String())
	}

	// Somebody else's number is refused without saying whose it is.
	rec = serve(router, http.MethodPut, path, boris, authPhoneRequest{Phone: "+380501234567", CurrentPassword: "my password 1"})
	if rec.Code != http.StatusConflict {
		t.Fatalf("taken number: status = %d (%s)", rec.Code, rec.Body.String())
	}

	// A change drops the link the old number had earned.
	tg.linked[annaID] = true
	if got := phoneOf(t, serve(router, http.MethodGet, path, anna, nil).Body.Bytes()); !got.TelegramLinked {
		t.Fatal("link not reported")
	}
	rec = serve(router, http.MethodPut, path, anna, authPhoneRequest{Phone: "+380671112233", CurrentPassword: "my password 1"})
	if got := phoneOf(t, rec.Body.Bytes()); rec.Code != http.StatusOK || got.Phone != "+380671112233" || got.TelegramLinked {
		t.Fatalf("change: %d %+v; want the new number and no link", rec.Code, got)
	}

	// Clearing needs no password and is always allowed.
	rec = serve(router, http.MethodPut, path, anna, authPhoneRequest{})
	if got := phoneOf(t, rec.Body.Bytes()); rec.Code != http.StatusOK || got.Phone != "" {
		t.Fatalf("clear: %d %+v", rec.Code, got)
	}
	// That was the third change today: the next set has to wait.
	rec = serve(router, http.MethodPut, path, anna, authPhoneRequest{Phone: "+380671112233", CurrentPassword: "my password 1"})
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("fourth change: status = %d", rec.Code)
	}
}

// An account that still has the password it was handed sets no number.
func TestAuthPhoneWaitsForOwnPassword(t *testing.T) {
	h, accounts := authTestHandlers(t, nil)
	h.SetTelegram(newMemTelegramStore(accounts))
	ctx := context.Background()
	hash, _ := auth.HashPassword("handed out 123")
	id, _ := accounts.CreateUser(ctx, storage.UserRow{Email: "new@example.com", PasswordHash: hash, MustChangePassword: true},
		[]auth.Grant{{Role: auth.RoleEngineer, OrganizationID: "ze"}})
	token, digest := auth.NewSessionToken()
	_ = accounts.CreateSession(ctx, digest, id, time.Now().Add(time.Hour))
	cookie := &http.Cookie{Name: sessionCookieName, Value: token}
	rec := serve(h.Router(), http.MethodPut, "/api/v1/auth/phone", cookie, authPhoneRequest{Phone: "+380501234567", CurrentPassword: "handed out 123"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 until the password is changed", rec.Code)
	}
}

func TestUsersPhoneAdminOnlyClears(t *testing.T) {
	h, accounts := authTestHandlers(t, nil)
	tg := newMemTelegramStore(accounts)
	h.SetTelegram(tg)
	router := h.Router()
	global := sessionCookie(t, accounts, "root@example.com", auth.Grant{Role: auth.RoleAdmin})
	id, _ := accounts.CreateUser(context.Background(), storage.UserRow{Email: "eng@example.com"},
		[]auth.Grant{{Role: auth.RoleEngineer, OrganizationID: "ze"}})
	if _, _, err := tg.SetUserPhone(context.Background(), id, "+380501234567", id); err != nil {
		t.Fatal(err)
	}
	tg.linked[id] = true

	rec := serve(router, http.MethodGet, "/api/v1/users", global, nil)
	var list struct {
		Users []userJSON `json:"users"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, u := range list.Users {
		if u.ID == id {
			found = u.Phone == "+380501234567" && u.TelegramLinked
		}
	}
	if !found {
		t.Fatalf("list does not show the number and the link: %s", rec.Body.String())
	}

	target := "/api/v1/users?user_id=" + jsonNumber(id)
	rec = serve(router, http.MethodPut, target, global, userUpdateRequest{Phone: strPtr("+380670000000")})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("admin sets a number: status = %d, want 400", rec.Code)
	}
	rec = serve(router, http.MethodPut, target, global, userUpdateRequest{Phone: strPtr("")})
	var got userJSON
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	if rec.Code != http.StatusOK || got.Phone != "" || got.TelegramLinked {
		t.Fatalf("admin clears: %d %+v", rec.Code, got)
	}
}

func TestTelegramSettings(t *testing.T) {
	h, accounts := authTestHandlers(t, nil)
	h.SetTelegram(newMemTelegramStore(accounts))
	router := h.Router()
	global := sessionCookie(t, accounts, "root@example.com", auth.Grant{Role: auth.RoleAdmin})
	local := sessionCookie(t, accounts, "ze@example.com", auth.Grant{Role: auth.RoleAdmin, OrganizationID: "ze"})
	const path = "/api/v1/telegram-settings"

	if rec := serve(router, http.MethodGet, path, local, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("one organization's admin: status = %d", rec.Code)
	}
	rec := serve(router, http.MethodGet, path, global, nil)
	if rec.Code != http.StatusOK || rec.Body.String() != `{"enabled":false,"allow_user_ids":[]}`+"\n" {
		t.Fatalf("default: %d %q", rec.Code, rec.Body.String())
	}
	rec = serve(router, http.MethodPut, path, global, storage.TelegramSettings{Enabled: true, AllowUserIDs: []int64{7, 3, 7}})
	if rec.Code != http.StatusOK || rec.Body.String() != `{"enabled":true,"allow_user_ids":[3,7]}`+"\n" {
		t.Fatalf("put: %d %q", rec.Code, rec.Body.String())
	}
	rec = serve(router, http.MethodPut, path, global, storage.TelegramSettings{AllowUserIDs: []int64{0}})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad id: status = %d", rec.Code)
	}
}
