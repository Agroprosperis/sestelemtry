package auth

import "testing"

func TestNormalizePhone(t *testing.T) {
	good := map[string]string{
		"":                    "",
		"  ":                  "",
		"+380501234567":       "+380501234567",
		"380501234567":        "+380501234567",
		"0501234567":          "+380501234567",
		"+38 (050) 123-45-67": "+380501234567",
		"00380501234567":      "+380501234567",
		"+48 601 234 567":     "+48601234567",
		"48601234567":         "+48601234567",
	}
	for in, want := range good {
		got, err := NormalizePhone(in)
		if err != nil || got != want {
			t.Errorf("NormalizePhone(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"abc", "12345", "+0501234567", "+38050123456", "+3805012345678", "050123456", "+380 50 123 45 67 ext 5", "38+0501234567", "1234567890123456"} {
		if got, err := NormalizePhone(in); err == nil {
			t.Errorf("NormalizePhone(%q) = %q, want an error", in, got)
		}
	}
}

// Telegram sends the same number with or without the plus; what the user
// typed on the dashboard must meet both.
func TestNormalizePhoneMeetsTelegramForms(t *testing.T) {
	typed, _ := NormalizePhone("050 123 45 67")
	for _, tg := range []string{"380501234567", "+380501234567"} {
		got, err := NormalizePhone(tg)
		if err != nil || got != typed {
			t.Errorf("telegram %q → %q, %v; the dashboard holds %q", tg, got, err, typed)
		}
	}
}

func TestMaskPhone(t *testing.T) {
	if got := MaskPhone("+380501234567"); got != "+38050•••••67" {
		t.Errorf("MaskPhone = %q", got)
	}
	if got := MaskPhone("+12"); got != "•••" {
		t.Errorf("MaskPhone short = %q", got)
	}
}
