package auth

import (
	"errors"
	"strings"
)

// ErrInvalidPhone is returned for a number NormalizePhone can't read.
var ErrInvalidPhone = errors.New("номер телефону має бути у форматі +380XXXXXXXXX")

// NormalizePhone brings a phone number to E.164 ("+380501234567"), the
// one form users.phone holds and the Telegram bot compares a shared
// contact with. It takes what a person types — spaces, dashes and
// brackets, a leading "+", "00" or the Ukrainian national "0" — and what
// Telegram sends, which is the international number with or without the
// plus. An empty input stays empty: that is "no number".
func NormalizePhone(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	var digits strings.Builder
	plus := false
	for i, r := range raw {
		switch {
		case r >= '0' && r <= '9':
			digits.WriteRune(r)
		case r == '+' && i == 0:
			plus = true
		case r == ' ' || r == '-' || r == '(' || r == ')' || r == ' ':
		default:
			return "", ErrInvalidPhone
		}
	}
	d := digits.String()
	switch {
	case plus:
	case strings.HasPrefix(d, "00"):
		d = d[2:]
	case len(d) == 10 && d[0] == '0':
		// The national form of a Ukrainian number.
		d = "38" + d
	}
	if len(d) < 8 || len(d) > 15 || d[0] == '0' {
		return "", ErrInvalidPhone
	}
	if strings.HasPrefix(d, "380") && len(d) != 12 {
		return "", ErrInvalidPhone
	}
	return "+" + d, nil
}

// MaskPhone hides the middle of a number for logs: "+38050•••••67".
func MaskPhone(phone string) string {
	if len(phone) < 8 {
		return strings.Repeat("•", len(phone))
	}
	return phone[:6] + strings.Repeat("•", len(phone)-8) + phone[len(phone)-2:]
}
