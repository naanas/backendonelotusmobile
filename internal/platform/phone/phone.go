// Package phone: nomor HP disimpan & dikirim E.164 (+62…); input 08…/62…/8… dinormalisasi (backend-spec §3).
package phone

import (
	"regexp"
	"strings"
)

var (
	nonDigit = regexp.MustCompile(`\D`)
	valid    = regexp.MustCompile(`^\+62[0-9]{8,13}$`)
)

// Normalize mengembalikan ("", true) bila kosong, (nomor, false) bila tidak valid.
func Normalize(s string) (string, bool) {
	d := nonDigit.ReplaceAllString(s, "")
	switch {
	case d == "":
		return "", true
	case strings.HasPrefix(d, "0"):
		d = "62" + d[1:]
	case strings.HasPrefix(d, "8"):
		d = "62" + d
	}
	out := "+" + d
	return out, valid.MatchString(out)
}

// Mask: ••••4417 (§10) untuk peminta tanpa izin patients.contact.read.
func Mask(p string) string {
	if len(p) < 4 {
		return "••••"
	}
	return "••••" + p[len(p)-4:]
}
