package tgbot

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/nesh/sestelemetry/internal/auth"
	"github.com/nesh/sestelemetry/internal/storage"
)

type auditRow struct {
	kind     string
	tgUserID int64
	at       time.Time
}

// memStore is an in-memory Store with the storage package's rules.
type memStore struct {
	settings storage.TelegramSettings
	users    map[int64]storage.UserRow
	grants   map[int64][]auth.Grant
	links    map[int64]storage.TelegramLink // by tg user id
	audit    []auditRow
	now      func() time.Time
	token    string
}

func (m *memStore) BotToken(context.Context) (string, error) { return m.token, nil }

func (m *memStore) Settings(context.Context) (storage.TelegramSettings, error) {
	return m.settings, nil
}

func (m *memStore) LinkByTgUser(_ context.Context, tgUserID int64) (storage.TelegramLinkedUser, bool, error) {
	l, ok := m.links[tgUserID]
	if !ok {
		return storage.TelegramLinkedUser{}, false, nil
	}
	u, ok := m.users[l.UserID]
	if !ok || u.Phone != l.Phone {
		return storage.TelegramLinkedUser{}, false, nil
	}
	return storage.TelegramLinkedUser{Link: l, User: u}, true, nil
}

func (m *memStore) UserByPhone(_ context.Context, phone string) (storage.UserRow, bool, error) {
	for _, u := range m.users {
		if phone != "" && u.Phone == phone {
			return u, true, nil
		}
	}
	return storage.UserRow{}, false, nil
}

func (m *memStore) UserGrants(_ context.Context, userID int64) ([]auth.Grant, error) {
	return m.grants[userID], nil
}

func (m *memStore) PutLink(_ context.Context, link storage.TelegramLink) error {
	u, ok := m.users[link.UserID]
	if !ok || u.Disabled || u.Phone != link.Phone {
		return storage.ErrTelegramLinkStale
	}
	for tg, l := range m.links {
		if l.UserID == link.UserID {
			delete(m.links, tg)
		}
	}
	m.links[link.TgUserID] = link
	return nil
}

func (m *memStore) DeleteLink(_ context.Context, tgUserID int64) (bool, error) {
	_, ok := m.links[tgUserID]
	delete(m.links, tgUserID)
	return ok, nil
}

func (m *memStore) Audit(_ context.Context, kind string, _, tgUserID int64, _ string) error {
	m.audit = append(m.audit, auditRow{kind: kind, tgUserID: tgUserID, at: m.now()})
	return nil
}

func (m *memStore) RefusalsSince(_ context.Context, tgUserID int64, since time.Time) (int, error) {
	n := 0
	for _, a := range m.audit {
		if a.kind == storage.TelegramAuditRefused && a.tgUserID == tgUserID && !a.at.Before(since) {
			n++
		}
	}
	return n, nil
}

type sent struct {
	chatID int64
	text   string
	markup any
}

type memSender struct{ out []sent }

func (s *memSender) SendMessage(_ context.Context, chatID int64, text string, markup any) error {
	s.out = append(s.out, sent{chatID, text, markup})
	return nil
}

type fixture struct {
	bot   *Bot
	store *memStore
	send  *memSender
	clock time.Time
}

const (
	annaID   = int64(1)
	annaTg   = int64(1001)
	annaTel  = "+380501234567"
	strangeT = int64(2002)
)

func newFixture() *fixture {
	f := &fixture{clock: time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC), send: &memSender{}}
	f.store = &memStore{
		settings: storage.TelegramSettings{Enabled: true},
		users: map[int64]storage.UserRow{
			annaID: {ID: annaID, Email: "anna@example.com", Name: "Анна", Phone: annaTel},
			2:      {ID: 2, Email: "off@example.com", Phone: "+380670000002", Disabled: true},
			3:      {ID: 3, Email: "new@example.com", Phone: "+380670000003", MustChangePassword: true},
		},
		grants: map[int64][]auth.Grant{annaID: {{Role: auth.RoleEngineer, OrganizationID: "ze"}, {Role: auth.RoleEconomist, OrganizationID: "ke"}}},
		links:  map[int64]storage.TelegramLink{},
		now:    func() time.Time { return f.clock },
	}
	f.bot = &Bot{
		Store: f.store,
		Send:  f.send,
		Orgs:  []Org{{ID: "pe", Name: "Пирятинський"}, {ID: "ze", Name: "Жмеринський"}, {ID: "ke", Name: "Кролевецький"}},
		Log:   slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now:   func() time.Time { return f.clock },
	}
	return f
}

func (f *fixture) message(tg int64, text string) {
	f.bot.Handle(context.Background(), Update{Message: &Message{From: &User{ID: tg}, Chat: Chat{ID: tg, Type: "private"}, Text: text}})
}

func (f *fixture) contact(tg, owner int64, phone string) {
	f.bot.Handle(context.Background(), Update{Message: &Message{
		From: &User{ID: tg}, Chat: Chat{ID: tg, Type: "private"},
		Contact: &Contact{PhoneNumber: phone, UserID: owner},
	}})
}

// last returns the newest answer and forgets all of them.
func (f *fixture) last(t *testing.T) sent {
	t.Helper()
	if len(f.send.out) == 0 {
		t.Fatal("the bot said nothing")
	}
	s := f.send.out[len(f.send.out)-1]
	f.send.out = nil
	return s
}

func (f *fixture) silent(t *testing.T, what string) {
	t.Helper()
	if len(f.send.out) != 0 {
		t.Fatalf("%s: the bot answered %q", what, f.send.out[0].text)
	}
}

func TestStartAsksForTheContact(t *testing.T) {
	f := newFixture()
	f.message(annaTg, "/start")
	got := f.last(t)
	if got.text != textAskContact || got.chatID != annaTg {
		t.Fatalf("answer = %+v", got)
	}
	kb := got.markup.(map[string]any)["keyboard"].([][]map[string]any)
	if kb[0][0]["request_contact"] != true {
		t.Fatalf("no contact button: %v", got.markup)
	}
}

func TestOwnContactLinksAndListsOnlyGrantedOrgs(t *testing.T) {
	f := newFixture()
	// Telegram sends the number without the plus.
	f.contact(annaTg, annaTg, "380501234567")
	got := f.last(t)
	if !strings.Contains(got.text, "Вітаю, Анна!") {
		t.Fatalf("welcome = %q", got.text)
	}
	if !strings.Contains(got.text, "Жмеринський") || !strings.Contains(got.text, "Кролевецький") || strings.Contains(got.text, "Пирятинський") {
		t.Fatalf("organizations in %q; want ze and ke only", got.text)
	}
	if l, ok := f.store.links[annaTg]; !ok || l.UserID != annaID || l.Phone != annaTel {
		t.Fatalf("link = %+v, %v", l, ok)
	}

	// Access is read anew on every message.
	f.store.grants[annaID] = []auth.Grant{{Role: auth.RoleEngineer, OrganizationID: "pe"}}
	f.message(annaTg, buttonMyOrgs)
	if got := f.last(t); !strings.Contains(got.text, "Пирятинський") || strings.Contains(got.text, "Жмеринський") {
		t.Fatalf("after the grants changed: %q", got.text)
	}
	f.store.grants[annaID] = nil
	f.message(annaTg, "/orgs")
	if got := f.last(t); got.text != textNoOrgs {
		t.Fatalf("no grants: %q", got.text)
	}
}

func TestForeignContactIsRefused(t *testing.T) {
	f := newFixture()
	// Anna's real number, but sent by another Telegram account as a
	// forwarded contact card.
	f.contact(strangeT, annaTg, annaTel)
	if got := f.last(t); got.text != textOwnContactOnly {
		t.Fatalf("answer = %q", got.text)
	}
	// And with no owner at all (a contact from the phone book).
	f.contact(strangeT, 0, annaTel)
	if got := f.last(t); got.text != textOwnContactOnly {
		t.Fatalf("answer = %q", got.text)
	}
	if len(f.store.links) != 0 {
		t.Fatalf("linked by a foreign contact: %+v", f.store.links)
	}
}

// Unknown number, disabled account, temporary password, outside the
// pilot: the same words, so the bot doesn't tell which numbers exist.
func TestRefusalsSayTheSame(t *testing.T) {
	for name, phone := range map[string]string{
		"unknown":       "+380990000000",
		"disabled":      "+380670000002",
		"temp password": "+380670000003",
		"garbage":       "12",
	} {
		f := newFixture()
		f.contact(strangeT, strangeT, phone)
		if got := f.last(t); got.text != textNotRegistered {
			t.Errorf("%s: answer = %q", name, got.text)
		}
		if len(f.store.links) != 0 {
			t.Errorf("%s: linked", name)
		}
	}
	f := newFixture()
	f.store.settings.AllowUserIDs = []int64{99}
	f.contact(annaTg, annaTg, annaTel)
	if got := f.last(t); got.text != textNotRegistered || len(f.store.links) != 0 {
		t.Fatalf("outside the pilot: %q, links %v", got.text, f.store.links)
	}
	f.store.settings.AllowUserIDs = []int64{99, annaID}
	f.contact(annaTg, annaTg, annaTel)
	if got := f.last(t); !strings.Contains(got.text, "Ви підключені") {
		t.Fatalf("in the pilot: %q", got.text)
	}
}

func TestRefusalsSilenceTheAccountForAnHour(t *testing.T) {
	f := newFixture()
	for i := 0; i < maxRefusals; i++ {
		f.contact(strangeT, strangeT, "+380990000000")
		f.last(t)
	}
	f.contact(strangeT, strangeT, annaTel)
	f.silent(t, "sixth attempt")
	f.message(strangeT, "/start")
	f.silent(t, "/start while silenced")
	if len(f.store.links) != 0 {
		t.Fatal("linked while silenced")
	}
	// Somebody else is not affected.
	f.message(annaTg, "/start")
	f.last(t)
	f.clock = f.clock.Add(refusalWindow + time.Minute)
	f.message(strangeT, "/start")
	if got := f.last(t); got.text != textAskContact {
		t.Fatalf("after the window: %q", got.text)
	}
}

func TestLinkDiesWithTheAccountOrTheNumber(t *testing.T) {
	cases := map[string]func(u *storage.UserRow){
		"disabled":       func(u *storage.UserRow) { u.Disabled = true },
		"number changed": func(u *storage.UserRow) { u.Phone = "+380671112233" },
		"number cleared": func(u *storage.UserRow) { u.Phone = "" },
	}
	for name, change := range cases {
		f := newFixture()
		f.contact(annaTg, annaTg, annaTel)
		f.last(t)
		u := f.store.users[annaID]
		change(&u)
		f.store.users[annaID] = u
		f.message(annaTg, buttonMyOrgs)
		if got := f.last(t); got.text != textAskContact {
			t.Errorf("%s: answer = %q, want the request for a contact", name, got.text)
		}
	}
	// A deleted account takes its link along (ON DELETE CASCADE).
	f := newFixture()
	f.contact(annaTg, annaTg, annaTel)
	f.last(t)
	delete(f.store.users, annaID)
	f.message(annaTg, buttonMyOrgs)
	if got := f.last(t); got.text != textAskContact {
		t.Errorf("deleted: answer = %q", got.text)
	}
}

func TestStopUnlinks(t *testing.T) {
	f := newFixture()
	f.contact(annaTg, annaTg, annaTel)
	f.last(t)
	f.message(annaTg, "/stop")
	if got := f.last(t); got.text != textStopped {
		t.Fatalf("answer = %q", got.text)
	}
	if len(f.store.links) != 0 {
		t.Fatal("link kept")
	}
	f.message(annaTg, "hello")
	if got := f.last(t); got.text != textAskContact {
		t.Fatalf("after /stop: %q", got.text)
	}
}

func TestSilentOutsidePrivateChatsAndWhenOff(t *testing.T) {
	f := newFixture()
	ctx := context.Background()
	for _, typ := range []string{"group", "supergroup", "channel"} {
		f.bot.Handle(ctx, Update{Message: &Message{From: &User{ID: annaTg}, Chat: Chat{ID: -5, Type: typ}, Text: "/start"}})
		f.bot.Handle(ctx, Update{Message: &Message{From: &User{ID: annaTg}, Chat: Chat{ID: -5, Type: typ}, Contact: &Contact{PhoneNumber: annaTel, UserID: annaTg}}})
	}
	f.bot.Handle(ctx, Update{Message: &Message{From: &User{ID: 7, IsBot: true}, Chat: Chat{ID: 7, Type: "private"}, Text: "/start"}})
	f.bot.Handle(ctx, Update{})
	f.silent(t, "groups, bots, empty updates")
	if len(f.store.links) != 0 {
		t.Fatal("linked from a group")
	}

	f.store.settings.Enabled = false
	f.message(annaTg, "/start")
	f.contact(annaTg, annaTg, annaTel)
	f.silent(t, "switched off")
}

func TestLinkedUserCommands(t *testing.T) {
	f := newFixture()
	f.contact(annaTg, annaTg, annaTel)
	f.last(t)
	want := map[string]string{
		"/help":             textHelp,
		"/help@ses_bot":     textHelp,
		"хочу звіт":         textSoon,
		"/start":            "Ви підключені",
		"/start payload":    "Ви підключені",
		"  " + buttonMyOrgs: "Ваші організації:",
	}
	for in, sub := range want {
		f.message(annaTg, in)
		if got := f.last(t); !strings.Contains(got.text, sub) {
			t.Errorf("%q → %q, want it to contain %q", in, got.text, sub)
		}
	}
	f.contact(annaTg, annaTg, annaTel)
	if got := f.last(t); got.text != textAlreadyLinked {
		t.Errorf("contact again: %q", got.text)
	}
}

// A Telegram account that proves another user's number takes over: the
// user's previous Telegram account is let go.
func TestOneTelegramAccountPerUser(t *testing.T) {
	f := newFixture()
	f.contact(annaTg, annaTg, annaTel)
	f.last(t)
	f.contact(3003, 3003, annaTel)
	f.last(t)
	if _, old := f.store.links[annaTg]; old || f.store.links[3003].UserID != annaID {
		t.Fatalf("links = %+v", f.store.links)
	}
}
