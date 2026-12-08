package obs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"testing"
)

func TestScrub(t *testing.T) {
	cases := []struct {
		name, in, want string
	}{
		{"bearer token", "Authorization: Bearer abc.def.ghi", "Authorization: " + Redacted + " " + Redacted},
		{"dsn password", "dial postgres://app:x@db password=hunter2 sslmode=off", "dial postgres://app:x@db password=" + Redacted + " sslmode=off"},
		{"api key", "upstream said api_key=sk_live_123", "upstream said api_key=" + Redacted},
		{"closing bracket kept", "failure (api_key=sk_live_51Hx)", "failure (api_key=" + Redacted + ")"},
		{"card number", "card 4242 4242 4242 4242 declined", "card [REDACTED_PAN] declined"},
		{"non-card number kept", "order 1234567890123 failed", "order 1234567890123 failed"},
		{"plain text kept", "payment not found", "payment not found"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Scrub(c.in); got != c.want {
				t.Errorf("got  %q\nwant %q", got, c.want)
			}
		})
	}
}

func TestLoggerRedactsKeysAndValues(t *testing.T) {
	var buf bytes.Buffer
	logger := NewLogger(&buf, slog.LevelInfo)
	logger.Info("call failed",
		"authorization", "Bearer xyz",
		"X-Api-Key", "k-123",
		slog.Group("headers", "cookie", "session=abc"),
		"err", errors.New("connect: password=hunter2"),
		"card", "4111111111111111",
	)
	out := buf.String()
	for _, secret := range []string{"xyz", "k-123", "session=abc", "hunter2", "4111111111111111"} {
		if strings.Contains(out, secret) {
			t.Errorf("log leaked %q: %s", secret, out)
		}
	}
	var line map[string]any
	if err := json.Unmarshal(buf.Bytes(), &line); err != nil {
		t.Fatalf("log is not JSON: %v", err)
	}
	if line["msg"] != "call failed" {
		t.Errorf("unexpected log line: %v", line)
	}
}

func TestContextAndInjectHeaders(t *testing.T) {
	ctx := WithRequestID(context.Background(), "req-1")
	ctx = WithTrace(ctx, "4bf92f3577b34da6a3ce929d0e0e4736", "00f067aa0ba902b7")
	h := http.Header{}
	InjectHeaders(ctx, h)
	if h.Get(HeaderRequestID) != "req-1" {
		t.Errorf("request id header: %q", h.Get(HeaderRequestID))
	}
	if want := "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"; h.Get(HeaderTraceparent) != want {
		t.Errorf("traceparent: got %q want %q", h.Get(HeaderTraceparent), want)
	}
	if Logger(context.Background()) != slog.Default() {
		t.Error("Logger outside a request should be slog.Default()")
	}
}
