package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"mime"
	"mime/multipart"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"strconv"
	"strings"
	"text/template"
	"time"

	"relayhub/internal/model"
)

var notificationText = template.Must(template.New("notification").Parse(`RelayHub 异常用量通知
日期：{{.Day}}
等级：{{.Level}}
类别：{{.Category}}
实际用量：{{printf "%.2f" .Actual}} CNY
预期用量：{{printf "%.2f" .Expected}} CNY
偏离比例：{{printf "%.2f" .Ratio}}
`))

func renderNotification(e model.ProfileEvent) (string, error) {
	var b bytes.Buffer
	err := notificationText.Execute(&b, e)
	return b.String(), err
}

// buildNotificationMail has no network side effects. HTML, when provided by a
// trusted caller, is an alternative to the template-rendered plain text body.
func buildNotificationMail(from, to string, msg NotifyMessage, now time.Time) ([]byte, error) {
	sender, err := mail.ParseAddress(from)
	if err != nil || strings.ContainsAny(from, "\r\n") {
		return nil, fmt.Errorf("smtp: invalid sender")
	}
	recipient, err := mail.ParseAddress(to)
	if err != nil || strings.ContainsAny(to, "\r\n") {
		return nil, fmt.Errorf("smtp: invalid recipient")
	}
	subject, text := msg.Subject, msg.Text
	if subject == "" {
		e := msg.Delivery.Notification.Event
		subject = fmt.Sprintf("[RelayHub][%s] %s 异常用量", e.Level, e.Day)
	}
	if strings.ContainsAny(subject, "\r\n") {
		return nil, fmt.Errorf("smtp: invalid subject")
	}
	if text == "" {
		text, err = renderNotification(msg.Delivery.Notification.Event)
		if err != nil {
			return nil, err
		}
	}
	var b bytes.Buffer
	fmt.Fprintf(&b, "From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nMIME-Version: 1.0\r\n", sender.String(), recipient.String(), mime.QEncoding.Encode("utf-8", subject), now.Format(time.RFC1123Z))
	// Stable Message-ID aids recipient-side dedupe after an ambiguous SMTP DATA
	// result. SMTP itself cannot provide an exactly-once delivery guarantee.
	h := sha256.Sum256([]byte(fmt.Sprintf("%d:%s:%s:%s", msg.Delivery.ID, to, subject, text)))
	fmt.Fprintf(&b, "Message-ID: <%x@relayhub.local>\r\n", h[:16])
	encode := func(v string) string {
		s := base64.StdEncoding.EncodeToString([]byte(strings.ReplaceAll(strings.ReplaceAll(v, "\r\n", "\n"), "\n", "\r\n")))
		var out strings.Builder
		for len(s) > 76 {
			out.WriteString(s[:76] + "\r\n")
			s = s[76:]
		}
		out.WriteString(s + "\r\n")
		return out.String()
	}
	if msg.HTML == "" {
		b.WriteString("Content-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: base64\r\n\r\n")
		b.WriteString(encode(text))
		return b.Bytes(), nil
	}
	var body bytes.Buffer
	multi := multipart.NewWriter(&body)
	for _, part := range []struct{ kind, value string }{{"text/plain", text}, {"text/html", msg.HTML}} {
		h := textproto.MIMEHeader{}
		h.Set("Content-Type", part.kind+"; charset=utf-8")
		h.Set("Content-Transfer-Encoding", "base64")
		w, err := multi.CreatePart(h)
		if err != nil {
			return nil, err
		}
		if _, err = w.Write([]byte(encode(part.value))); err != nil {
			return nil, err
		}
	}
	if err = multi.Close(); err != nil {
		return nil, err
	}
	fmt.Fprintf(&b, "Content-Type: multipart/alternative; boundary=%q\r\n\r\n", multi.Boundary())
	b.Write(body.Bytes())
	return b.Bytes(), nil
}

type smtpNotifier struct {
	settings model.Settings
	// Tests inject an in-memory transport; no SMTP server is contacted.
	deliver func(context.Context, model.Settings, string, []byte) error
}

func (*smtpNotifier) Name() string { return "email" }
func (s *smtpNotifier) Send(ctx context.Context, msg NotifyMessage) error {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(s.settings.SMTPTimeoutSeconds)*time.Second)
	defer cancel()
	raw, err := buildNotificationMail(s.settings.SMTPFrom, msg.Delivery.Address, msg, time.Now())
	if err != nil {
		return fmt.Errorf("smtp message: %w", ErrNotifyTransport)
	}
	send := s.deliver
	if send == nil {
		send = sendSMTP
	}
	if err = send(ctx, s.settings, msg.Delivery.Address, raw); err != nil {
		return fmt.Errorf("smtp send: %w", ErrNotifyTransport)
	}
	return nil
}

func sendSMTP(ctx context.Context, s model.Settings, to string, raw []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	addr := net.JoinHostPort(s.SMTPHost, strconv.Itoa(s.SMTPPort))
	cfg := &tls.Config{ServerName: s.SMTPHost, MinVersion: tls.VersionTLS12}
	dialer := &net.Dialer{}
	var conn net.Conn
	var err error
	if s.SMTPTLSMode == "tls" {
		conn, err = (&tls.Dialer{NetDialer: dialer, Config: cfg}).DialContext(ctx, "tcp", addr)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return err
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		if err = conn.SetDeadline(deadline); err != nil {
			return err
		}
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	client, err := smtp.NewClient(conn, s.SMTPHost)
	if err != nil {
		return err
	}
	defer client.Close()
	if s.SMTPTLSMode == "starttls" {
		if err = client.StartTLS(cfg); err != nil {
			return err
		}
	}
	if s.SMTPUsername != "" {
		if err = client.Auth(smtp.PlainAuth("", s.SMTPUsername, s.SMTPPassword, s.SMTPHost)); err != nil {
			return err
		}
	}
	from, err := mail.ParseAddress(s.SMTPFrom)
	if err != nil {
		return err
	}
	recipient, err := mail.ParseAddress(to)
	if err != nil {
		return err
	}
	if err = client.Mail(from.Address); err != nil {
		return err
	}
	if err = client.Rcpt(recipient.Address); err != nil {
		return err
	}
	w, err := client.Data()
	if err != nil {
		return err
	}
	if _, err = w.Write(raw); err != nil {
		return err
	}
	if err = w.Close(); err != nil {
		return err
	}
	// DATA's positive acknowledgement commits the message; a lost QUIT reply
	// must not cause a duplicate resend.
	_ = client.Quit()
	return nil
}
