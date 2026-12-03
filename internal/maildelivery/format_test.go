package maildelivery

import (
	"bufio"
	"encoding/base64"
	"io"
	"net/mail"
	"strings"
	"testing"
	"time"
)

func TestFormatMessageFullBody(t *testing.T) {
	input := Message{To: "reader@example.test", Subject: "确认邮件", Body: strings.Repeat("数据", 2730) + "end", ID: strings.Repeat("a", 32)}
	wire := formatMessage(input, "sender@example.test", time.Unix(1, 0))
	parsed, err := mail.ReadMessage(strings.NewReader(wire))
	if err != nil {
		t.Fatal(err)
	}
	lines := bufio.NewScanner(parsed.Body)
	var body strings.Builder
	for lines.Scan() {
		line := lines.Text()
		if len(line) > 76 {
			t.Fatal("overlong encoded line", len(line))
		}
		body.WriteString(line)
	}
	if err := lines.Err(); err != nil {
		t.Fatal(err)
	}
	decoded, err := io.ReadAll(base64.NewDecoder(base64.StdEncoding, strings.NewReader(body.String())))
	if err != nil || string(decoded) != input.Body {
		t.Fatal("message lost contents", err)
	}
}

func BenchmarkFormatMessageFullBody(b *testing.B) {
	input := Message{To: "reader@example.test", Subject: "确认邮件", Body: strings.Repeat("x", 16<<10), ID: strings.Repeat("a", 32)}
	date := time.Unix(1, 0)
	b.ReportAllocs()
	for b.Loop() {
		_ = formatMessage(input, "sender@example.test", date)
	}
}
