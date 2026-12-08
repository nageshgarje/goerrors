package obs

import (
	"io"
	"log/slog"
	"regexp"
	"strings"
)

// Redacted replaces sensitive values in logs.
const Redacted = "[REDACTED]"

// NewLogger returns a JSON slog logger that redacts sensitive data. slog is
// the logging abstraction for the whole service: to log through Zap or
// Zerolog instead, build the *slog.Logger on their slog handler
// (go.uber.org/zap/exp/zapslog, github.com/samber/slog-zerolog) and keep
// Redact as its ReplaceAttr.
func NewLogger(w io.Writer, level slog.Leveler) *slog.Logger {
	return slog.New(slog.NewJSONHandler(w, &slog.HandlerOptions{
		Level:       level,
		ReplaceAttr: Redact,
	}))
}

// sensitiveKeys are attribute keys whose value is never logged.
var sensitiveKeys = map[string]bool{
	"authorization": true, "proxy_authorization": true, "cookie": true, "set_cookie": true,
	"password": true, "passwd": true, "secret": true, "client_secret": true,
	"token": true, "access_token": true, "refresh_token": true, "id_token": true,
	"api_key": true, "apikey": true, "x_api_key": true, "private_key": true,
	"card_number": true, "pan": true, "cvv": true, "cvc": true, "ssn": true,
}

func isSensitiveKey(key string) bool {
	k := strings.ToLower(strings.ReplaceAll(key, "-", "_"))
	return sensitiveKeys[k] ||
		strings.HasSuffix(k, "_token") || strings.HasSuffix(k, "_secret") ||
		strings.HasSuffix(k, "_password") || strings.HasSuffix(k, "_api_key")
}

// Redact is a slog ReplaceAttr function. It hides the value of sensitive
// keys and scrubs secrets out of string and error values.
func Redact(_ []string, a slog.Attr) slog.Attr {
	if isSensitiveKey(a.Key) {
		return slog.String(a.Key, Redacted)
	}
	switch a.Value.Kind() {
	case slog.KindString:
		a.Value = slog.StringValue(Scrub(a.Value.String()))
	case slog.KindAny:
		if err, ok := a.Value.Any().(error); ok {
			a.Value = slog.StringValue(Scrub(err.Error()))
		}
	}
	return a
}

var (
	authSchemeRE = regexp.MustCompile(`(?i)\b(bearer|basic)\s+[A-Za-z0-9._~+/=-]+`)
	secretKVRE   = regexp.MustCompile(`(?i)\b(password|passwd|pwd|secret|token|api[_-]?key|access[_-]?key|client[_-]?secret|authorization)(\s*[=:]\s*)("[^"]*"|[^\s&,;)\]}'"]+)`)
	panRE        = regexp.MustCompile(`\b\d(?:[ -]?\d){12,18}\b`)
)

// Scrub removes credentials and card numbers from free text, such as an
// error message that embeds a DSN or an upstream response.
func Scrub(s string) string {
	s = authSchemeRE.ReplaceAllString(s, "$1 "+Redacted)
	s = secretKVRE.ReplaceAllString(s, "$1$2"+Redacted)
	return panRE.ReplaceAllStringFunc(s, func(m string) string {
		if luhnValid(m) {
			return "[REDACTED_PAN]"
		}
		return m
	})
}

// luhnValid reports whether the digits in s pass the Luhn check used by
// card numbers, so ordinary long numbers are left alone.
func luhnValid(s string) bool {
	sum, double, n := 0, false, 0
	for i := len(s) - 1; i >= 0; i-- {
		c := s[i]
		if c < '0' || c > '9' {
			continue
		}
		d := int(c - '0')
		if double {
			if d *= 2; d > 9 {
				d -= 9
			}
		}
		sum += d
		double = !double
		n++
	}
	return n >= 13 && sum%10 == 0
}
