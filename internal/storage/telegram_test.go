package storage

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// telegramTestPool opens the database named by TELEGRAM_TEST_DATABASE_URL
// (any PostgreSQL 15+; the tables are created and emptied here). The
// tests are skipped without it, like the other database tests.
func telegramTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("TELEGRAM_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TELEGRAM_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := InitAuthSchema(ctx, pool); err != nil {
		t.Fatal(err)
	}
	// Twice: both are run at every start of two services.
	for i := 0; i < 2; i++ {
		if err := InitTelegramSchema(ctx, pool); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx, `TRUNCATE users, telegram_links, telegram_audit, telegram_settings RESTART IDENTITY CASCADE`); err != nil {
		t.Fatal(err)
	}
	return pool
}

func TestTelegramSettingsRoundTrip(t *testing.T) {
	pool := telegramTestPool(t)
	ctx := context.Background()
	got, tokenSet, err := GetTelegramSettings(ctx, pool)
	if err != nil || got.Enabled || len(got.AllowUserIDs) != 0 || tokenSet {
		t.Fatalf("default = %+v, %v, %v; want off and no token", got, tokenSet, err)
	}
	if token, err := GetTelegramBotToken(ctx, pool); err != nil || token != "" {
		t.Fatalf("default token = %q, %v", token, err)
	}
	// A save without a token on an empty table stores none.
	if err := PutTelegramSettings(ctx, pool, TelegramSettings{AllowUserIDs: []int64{3, 7}}, nil, 1); err != nil {
		t.Fatal(err)
	}
	if _, tokenSet, _ := GetTelegramSettings(ctx, pool); tokenSet {
		t.Fatal("a token appeared from nowhere")
	}
	token := "123:secret"
	if err := PutTelegramSettings(ctx, pool, TelegramSettings{Enabled: true, AllowUserIDs: []int64{3}, BotUsername: "ses_bot"}, &token, 1); err != nil {
		t.Fatal(err)
	}
	// nil keeps the token.
	if err := PutTelegramSettings(ctx, pool, TelegramSettings{Enabled: true, AllowUserIDs: []int64{3}, BotUsername: "ses_bot"}, nil, 1); err != nil {
		t.Fatal(err)
	}
	got, tokenSet, err = GetTelegramSettings(ctx, pool)
	if err != nil || !got.Enabled || len(got.AllowUserIDs) != 1 || got.AllowUserIDs[0] != 3 || got.BotUsername != "ses_bot" || !tokenSet {
		t.Fatalf("stored = %+v, %v, %v", got, tokenSet, err)
	}
	if stored, err := GetTelegramBotToken(ctx, pool); err != nil || stored != token {
		t.Fatalf("token = %q, %v", stored, err)
	}
	// The settings blob never holds the token.
	var blob string
	if err := pool.QueryRow(ctx, `SELECT settings::text FROM telegram_settings`).Scan(&blob); err != nil || strings.Contains(blob, "secret") {
		t.Fatalf("settings blob = %q, %v", blob, err)
	}
	empty := ""
	if err := PutTelegramSettings(ctx, pool, TelegramSettings{}, &empty, 2); err != nil {
		t.Fatal(err)
	}
	if stored, _ := GetTelegramBotToken(ctx, pool); stored != "" {
		t.Fatalf("token after clearing = %q", stored)
	}
	// The journal names who changed the token and never the token.
	rows, err := pool.Query(ctx, `SELECT kind, user_id, detail FROM telegram_audit ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var seen []string
	for rows.Next() {
		var kind, detail string
		var by int64
		if err := rows.Scan(&kind, &by, &detail); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(detail, "secret") {
			t.Fatalf("token in the journal: %q", detail)
		}
		seen = append(seen, fmt.Sprintf("%s by %d", kind, by))
	}
	if want := "token_set by 1, token_cleared by 2"; strings.Join(seen, ", ") != want {
		t.Fatalf("journal = %v, want %s", seen, want)
	}
}

func TestUserPhoneAndTelegramLink(t *testing.T) {
	pool := telegramTestPool(t)
	ctx := context.Background()
	anna, err := InsertUser(ctx, pool, UserRow{Email: "anna@example.com"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	boris, err := InsertUser(ctx, pool, UserRow{Email: "boris@example.com"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	const phone = "+380501234567"

	// Two accounts without a number don't collide on the unique index.
	if u, _, _ := GetUser(ctx, pool, boris); u.Phone != "" {
		t.Fatalf("fresh phone = %q", u.Phone)
	}
	if _, found, err := GetUserByPhone(ctx, pool, ""); found || err != nil {
		t.Fatalf("empty phone found a user: %v", err)
	}

	changed, found, err := SetUserPhone(ctx, pool, anna, phone, anna)
	if err != nil || !changed || !found {
		t.Fatalf("set: %v %v %v", changed, found, err)
	}
	if changed, _, err := SetUserPhone(ctx, pool, anna, phone, anna); err != nil || changed {
		t.Fatalf("same number again: changed=%v err=%v", changed, err)
	}
	if _, _, err := SetUserPhone(ctx, pool, boris, phone, boris); !errors.Is(err, ErrPhoneTaken) {
		t.Fatalf("taken number: err = %v", err)
	}
	if _, found, err := SetUserPhone(ctx, pool, 999, phone, 999); found || err != nil {
		t.Fatalf("no such user: found=%v err=%v", found, err)
	}
	u, ok, err := GetUserByPhone(ctx, pool, phone)
	if err != nil || !ok || u.ID != anna || u.Phone != phone {
		t.Fatalf("by phone = %+v, %v, %v", u, ok, err)
	}
	if list, err := ListUsers(ctx, pool); err != nil || len(list) != 2 || list[0].Phone != phone {
		t.Fatalf("list = %+v, %v", list, err)
	}

	// A link is made only for the number the user has right now.
	if err := PutTelegramLink(ctx, pool, TelegramLink{UserID: anna, TgUserID: 1001, ChatID: 1001, Phone: "+380990000000"}); !errors.Is(err, ErrTelegramLinkStale) {
		t.Fatalf("link with another number: err = %v", err)
	}
	if err := PutTelegramLink(ctx, pool, TelegramLink{UserID: anna, TgUserID: 1001, ChatID: 1001, Phone: phone}); err != nil {
		t.Fatal(err)
	}
	got, ok, err := GetTelegramLinkByTgUser(ctx, pool, 1001)
	if err != nil || !ok || got.User.ID != anna || got.Link.Phone != phone || got.Link.ChatID != 1001 {
		t.Fatalf("link = %+v, %v, %v", got, ok, err)
	}
	// Another Telegram account proving the same number takes over.
	if err := PutTelegramLink(ctx, pool, TelegramLink{UserID: anna, TgUserID: 2002, ChatID: 2002, Phone: phone}); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := GetTelegramLinkByTgUser(ctx, pool, 1001); ok {
		t.Fatal("the old Telegram account is still linked")
	}
	// And a Telegram account that moves to another user leaves the first.
	if _, _, err := SetUserPhone(ctx, pool, boris, "+380671112233", boris); err != nil {
		t.Fatal(err)
	}
	if err := PutTelegramLink(ctx, pool, TelegramLink{UserID: boris, TgUserID: 2002, ChatID: 2002, Phone: "+380671112233"}); err != nil {
		t.Fatal(err)
	}
	linked, err := TelegramLinkedUserIDs(ctx, pool)
	if err != nil || len(linked) != 1 || !linked[boris] {
		t.Fatalf("linked = %v, %v", linked, err)
	}

	// Changing the number drops the link in the same transaction.
	if _, _, err := SetUserPhone(ctx, pool, boris, "+380672223344", anna); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := GetTelegramLinkByTgUser(ctx, pool, 2002); ok {
		t.Fatal("link survived a change of the number")
	}

	// A disabled account can't be linked.
	off := true
	if _, err := UpdateUser(ctx, pool, anna, UserUpdate{Disabled: &off}); err != nil {
		t.Fatal(err)
	}
	if err := PutTelegramLink(ctx, pool, TelegramLink{UserID: anna, TgUserID: 1001, ChatID: 1001, Phone: phone}); !errors.Is(err, ErrTelegramLinkStale) {
		t.Fatalf("link of a disabled account: err = %v", err)
	}

	// Deleting the account takes the link along; the journal stays.
	on := false
	_, _ = UpdateUser(ctx, pool, anna, UserUpdate{Disabled: &on})
	if err := PutTelegramLink(ctx, pool, TelegramLink{UserID: anna, TgUserID: 1001, ChatID: 1001, Phone: phone}); err != nil {
		t.Fatal(err)
	}
	if _, err := DeleteUser(ctx, pool, anna); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := GetTelegramLinkByTgUser(ctx, pool, 1001); ok {
		t.Fatal("link survived its account")
	}
	since := time.Now().Add(-time.Hour)
	n, err := CountTelegramAudit(ctx, pool, []string{TelegramAuditPhoneSet, TelegramAuditPhoneCleared}, boris, 0, since)
	if err != nil || n != 2 {
		t.Fatalf("boris's phone changes = %d, %v; want 2", n, err)
	}
	if n, _ := CountTelegramAudit(ctx, pool, []string{TelegramAuditLinked}, anna, 0, since); n != 3 {
		t.Fatalf("anna's links in the journal = %d, want 3", n)
	}
}

func TestTelegramUnlinkAndRefusals(t *testing.T) {
	pool := telegramTestPool(t)
	ctx := context.Background()
	id, _ := InsertUser(ctx, pool, UserRow{Email: "anna@example.com"}, nil)
	_, _, _ = SetUserPhone(ctx, pool, id, "+380501234567", id)
	if err := PutTelegramLink(ctx, pool, TelegramLink{UserID: id, TgUserID: 1001, ChatID: 1001, Phone: "+380501234567"}); err != nil {
		t.Fatal(err)
	}
	if ok, err := DeleteTelegramLink(ctx, pool, 1001); err != nil || !ok {
		t.Fatalf("unlink: %v %v", ok, err)
	}
	if ok, err := DeleteTelegramLink(ctx, pool, 1001); err != nil || ok {
		t.Fatalf("unlink again: %v %v", ok, err)
	}
	for i := 0; i < 3; i++ {
		if err := InsertTelegramAudit(ctx, pool, TelegramAuditRefused, 0, 5005, "unknown number"); err != nil {
			t.Fatal(err)
		}
	}
	_ = InsertTelegramAudit(ctx, pool, TelegramAuditRefused, 0, 6006, "unknown number")
	n, err := CountTelegramAudit(ctx, pool, []string{TelegramAuditRefused}, 0, 5005, time.Now().Add(-time.Hour))
	if err != nil || n != 3 {
		t.Fatalf("refusals = %d, %v", n, err)
	}
	if n, _ := CountTelegramAudit(ctx, pool, []string{TelegramAuditRefused}, 0, 5005, time.Now().Add(time.Hour)); n != 0 {
		t.Fatalf("refusals in the future = %d", n)
	}
}
