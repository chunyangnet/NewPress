package httpserver

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/mail"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/maildelivery"
)

// Accept one message on loopback, then control the final DATA reply. The relay
// never connects elsewhere; it records only this fixture's synthetic mail.
func accessOutcomeSMTP(t *testing.T, outcome string) (*maildelivery.SMTP, <-chan string) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	payloads := make(chan string, 1)
	go func() {
		defer listener.Close()
		defer close(payloads)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		reader := bufio.NewReader(conn)
		fmt.Fprint(conn, "220 fixture relay\r\n")
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				return
			}
			switch {
			case strings.HasPrefix(line, "EHLO"), strings.HasPrefix(line, "MAIL"), strings.HasPrefix(line, "RCPT"):
				fmt.Fprint(conn, "250 OK\r\n")
			case line == "DATA\r\n":
				fmt.Fprint(conn, "354 send\r\n")
				var body strings.Builder
				for {
					part, err := reader.ReadString('\n')
					if err != nil {
						return
					}
					if part == ".\r\n" {
						break
					}
					body.WriteString(part)
				}
				payloads <- body.String()
				switch outcome {
				case "rejected":
					fmt.Fprint(conn, "451 temporary fixture rejection\r\n")
					return
				case "uncertain":
					return
				case "accepted-quit-lost":
					fmt.Fprint(conn, "250 accepted\r\n")
					return
				default:
					fmt.Fprint(conn, "250 accepted\r\n")
				}
			case line == "QUIT\r\n":
				fmt.Fprint(conn, "221 bye\r\n")
				return
			default:
				return
			}
		}
	}()
	sender, err := maildelivery.NewSMTP(maildelivery.Config{Address: listener.Addr().String(), From: "sender@example.test", Mode: "loopback"})
	if err != nil {
		t.Fatal(err)
	}
	return sender, payloads
}

type observedAccessOutcomeSender struct {
	maildelivery.Sender
	calls int
	last  error
}

func (s *observedAccessOutcomeSender) Send(ctx context.Context, to, subject, body string) error {
	s.calls++
	s.last = s.Sender.Send(ctx, to, subject, body)
	if s.last != nil {
		return fmt.Errorf("private outcome relay diagnostics: %w", s.last)
	}
	return nil
}

func TestAccountAccessMailOutcomes(t *testing.T) {
	for _, flow := range []string{auth.AccessRegister, auth.AccessRecover, "recover-unknown", auth.AccessInvite} {
		for _, outcome := range []string{"uncertain", "rejected", "accepted", "accepted-quit-lost"} {
			t.Run(flow+"/"+outcome, func(t *testing.T) {
				s, handler, m, users, _, cookie, owner := newProfileCommitServer(t)
				setRegistration(t, s, "open")
				kind, email := flow, "outcome-recipient@example.test"
				if flow == auth.AccessRecover {
					u, _, _ := createAndLoginTestUser(t, m, owner, "outcome-recover", email, "Recovery reader", "subscriber")
					if u.Email != email {
						t.Fatal("bad recovery fixture")
					}
				}
				if flow == "recover-unknown" {
					kind = auth.AccessRecover
				}
				relay, payloads := accessOutcomeSMTP(t, outcome)
				sender := &observedAccessOutcomeSender{Sender: relay}
				s.mailSender = sender
				path, body, headers := "https://example.test/api/v1/social/access/request", currencyJSON(t, map[string]string{"kind": kind, "email": email}), registrationHeaders
				var session *http.Cookie
				if flow == auth.AccessInvite {
					path, body, headers, session = "https://example.test/api/v1/admin/invitations", currencyJSON(t, map[string]string{"email": email}), authenticatedAPIHeaders(owner), cookie
				}
				beforeUsers, err := users.ListUsers(t.Context(), auth.UserQuery{})
				if err != nil {
					t.Fatal(err)
				}
				response := serveContentAPI(handler, session, "POST", path, body, headers)
				var payload string
				select {
				case payload = <-payloads:
				case <-time.After(time.Second):
					t.Fatal("relay received no message")
				}
				message, err := mail.ReadMessage(strings.NewReader(payload))
				if err != nil {
					t.Fatal(err)
				}
				decoded, err := io.ReadAll(base64.NewDecoder(base64.StdEncoding, message.Body))
				if err != nil {
					t.Fatal(err)
				}
				mailbox := &accessMailbox{messages: []capturedAccessMail{{recipient: email, body: string(decoded)}}}
				raw, mailKind := accessMailToken(t, mailbox)
				if mailKind != kind {
					t.Fatal("wrong mail kind")
				}
				hash, err := auth.AccessHash(raw)
				if err != nil {
					t.Fatal(err)
				}
				disk, err := os.ReadFile(users.path)
				if err != nil {
					t.Fatal(err)
				}
				var document struct {
					Tokens []auth.AccessToken `json:"access_tokens"`
				}
				if err := json.Unmarshal(disk, &document); err != nil {
					t.Fatal(err)
				}
				if len(document.Tokens) != 1 || document.Tokens[0].Hash != hash || document.Tokens[0].ConsumedAt != nil {
					t.Fatal("delivery result discarded or consumed committed link")
				}
				if bytes.Contains(disk, []byte(raw)) {
					t.Error("raw bearer secret persisted")
				}
				reopened, err := auth.NewFileUserStore(users.path)
				if err != nil {
					t.Fatal(err)
				}
				_, lookupErr := reopened.LookupAccess(t.Context(), hash, kind, time.Now())
				if flow == "recover-unknown" {
					if !errors.Is(lookupErr, auth.ErrAccessInvalid) {
						t.Error("unknown account got usable recovery link")
					}
				} else if lookupErr != nil {
					t.Fatal("committed link not usable", lookupErr)
				}
				want := http.StatusAccepted
				if flow == auth.AccessInvite {
					want = http.StatusCreated
				}
				if outcome == "uncertain" {
					want = http.StatusServiceUnavailable
				}
				if outcome == "rejected" {
					want = http.StatusServiceUnavailable
				}
				if response.Code != want {
					t.Errorf("status=%d want=%d", response.Code, want)
				}
				if outcome == "uncertain" {
					if !errors.Is(sender.last, maildelivery.ErrUncertain) {
						t.Fatal("real relay lost-ack was not uncertain", sender.last)
					}
					if !strings.Contains(response.Body.String(), `"code":"auth.delivery_uncertain"`) || !strings.Contains(response.Body.String(), "请先检查收件箱") || strings.Contains(response.Body.String(), "一分钟后重试") {
						t.Error("uncertain delivery treated as an ordinary failure with retry advice")
					}
					if response.Header().Get("Retry-After") != "" {
						t.Error("uncertain delivery advertised automatic retry")
					}
				} else if outcome == "rejected" {
					if sender.last == nil || errors.Is(sender.last, maildelivery.ErrUncertain) {
						t.Fatal("explicit rejection not preserved")
					}
				} else if sender.last != nil {
					t.Fatal("accepted DATA lost success", sender.last)
				}
				for _, secret := range []string{raw, hash, email, "private outcome relay"} {
					if strings.Contains(response.Body.String(), secret) {
						t.Error("response leaked fixture credential or private relay state")
					}
				}
				if !strings.Contains(response.Header().Get("Cache-Control"), "no-store") {
					t.Error("mail result is cacheable")
				}
				retry := serveContentAPI(handler, session, "POST", path, body, headers)
				retryWant := http.StatusAccepted
				if flow == auth.AccessInvite {
					retryWant = http.StatusTooManyRequests
				}
				if retry.Code != retryWant || sender.calls != 1 {
					t.Error("immediate retry redelivered or broke rate window", retry.Code, sender.calls)
				}
				afterDisk, err := os.ReadFile(users.path)
				if err != nil || !bytes.Equal(disk, afterDisk) {
					t.Error("immediate retry rotated durable link", err)
				}
				afterUsers, err := users.ListUsers(t.Context(), auth.UserQuery{})
				if err != nil || !reflect.DeepEqual(beforeUsers, afterUsers) {
					t.Error("mail-only operation changed account", err)
				}
			})
		}
	}
}
