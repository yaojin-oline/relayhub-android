package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	htmltemplate "html/template"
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

var notificationHTML = htmltemplate.Must(htmltemplate.New("notification_html").Parse(`<!doctype html>
<html lang="zh-CN">
<head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"></head>
<body style="margin:0;padding:24px 12px;background:#09090b;color:#f4f4f5;font-family:Inter,'PingFang SC','Microsoft YaHei',-apple-system,sans-serif;">
  <table role="presentation" width="100%" cellspacing="0" cellpadding="0" style="max-width:560px;margin:0 auto;background:#111113;border:1px solid #27272a;border-radius:16px;overflow:hidden;">
    <tr>
      <td style="padding:20px 24px;border-bottom:1px solid #27272a;background:#0b0b0d;">
        <table role="presentation" width="100%" cellspacing="0" cellpadding="0">
          <tr>
            <td width="40" valign="middle">
              <div style="width:34px;height:34px;border-radius:9px;background:#18181b;border:1px solid #27272a;text-align:center;line-height:34px;">
                <svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64" width="24" height="24" style="vertical-align:middle;">
                  <g transform="rotate(-15 32 32)"><path d="M 32 10 A 22 22 0 0 1 53.78 28.92 A 5.5 5.5 0 0 1 43.00 30.46 A 11 11 0 0 0 32 21 A 5.5 5.5 0 0 1 32 10 Z" fill="#60A5FA"/></g>
                  <g transform="rotate(105 32 32)"><path d="M 32 10 A 22 22 0 0 1 53.78 28.92 A 5.5 5.5 0 0 1 43.00 30.46 A 11 11 0 0 0 32 21 A 5.5 5.5 0 0 1 32 10 Z" fill="#F4F4F5"/></g>
                  <g transform="rotate(225 32 32)"><path d="M 32 10 A 22 22 0 0 1 53.78 28.92 A 5.5 5.5 0 0 1 43.00 30.46 A 11 11 0 0 0 32 21 A 5.5 5.5 0 0 1 32 10 Z" fill="#71717A"/></g>
                  <circle cx="32" cy="32" r="4" fill="#F4F4F5"/>
                </svg>
              </div>
            </td>
            <td valign="middle" style="padding-left:10px;">
              <div style="font-size:15px;font-weight:700;color:#f4f4f5;letter-spacing:-0.01em;">联枢 · RelayHub</div>
              <div style="font-size:10px;color:#71717a;font-family:'JetBrains Mono',Consolas,monospace;letter-spacing:0.16em;">LIANSHU · USAGE ALERT</div>
            </td>
            <td align="right" valign="middle">
              <span style="display:inline-block;padding:3px 10px;border-radius:999px;font-size:11px;font-weight:600;font-family:'JetBrains Mono',Consolas,monospace;background:{{if eq .Level "critical"}}rgba(244,63,94,0.15);color:#fb7185;border:1px solid rgba(251,113,133,0.35){{else}}rgba(245,158,11,0.15);color:#fbbf24;border:1px solid rgba(251,191,36,0.35){{end}};">{{.Level}}</span>
            </td>
          </tr>
        </table>
      </td>
    </tr>
    <tr>
      <td style="padding:24px;">
        <div style="font-size:17px;font-weight:600;color:#f4f4f5;margin:0 0 6px;">检测到异常消费波动</div>
        <div style="font-size:13px;color:#a1a1aa;margin:0 0 18px;">日期 <span style="color:#f4f4f5;font-family:'JetBrains Mono',Consolas,monospace;">{{.Day}}</span> · 触发类别 <span style="color:#60a5fa;font-family:'JetBrains Mono',Consolas,monospace;">{{.Category}}</span></div>
        <table role="presentation" width="100%" cellspacing="0" cellpadding="0" style="border-collapse:separate;border-spacing:8px 0;margin:0 -8px 18px;">
          <tr>
            <td width="33%" style="background:#18181b;border:1px solid #27272a;border-radius:10px;padding:12px;">
              <div style="font-size:11px;color:#a1a1aa;">实际用量</div>
              <div style="font-size:18px;font-weight:700;color:#f4f4f5;font-family:'JetBrains Mono',Consolas,monospace;margin-top:4px;">¥{{printf "%.2f" .Actual}}</div>
            </td>
            <td width="33%" style="background:#18181b;border:1px solid #27272a;border-radius:10px;padding:12px;">
              <div style="font-size:11px;color:#a1a1aa;">预期基准</div>
              <div style="font-size:18px;font-weight:700;color:#a1a1aa;font-family:'JetBrains Mono',Consolas,monospace;margin-top:4px;">¥{{printf "%.2f" .Expected}}</div>
            </td>
            <td width="33%" style="background:#18181b;border:1px solid #27272a;border-radius:10px;padding:12px;">
              <div style="font-size:11px;color:#a1a1aa;">偏离比例</div>
              <div style="font-size:18px;font-weight:700;color:{{if eq .Level "critical"}}#fb7185{{else}}#60a5fa{{end}};font-family:'JetBrains Mono',Consolas,monospace;margin-top:4px;">{{printf "%.2f" .Ratio}}x</div>
            </td>
          </tr>
        </table>
        <div style="font-size:12px;color:#71717a;line-height:1.6;">请登录本地联枢 · RelayHub 控制台查看当日调用明细与用量画像，确认是否存在异常 Key 泄露或高频任务。</div>
      </td>
    </tr>
    <tr>
      <td style="padding:14px 24px;border-top:1px solid #27272a;background:#0b0b0d;font-size:11px;color:#71717a;">
        由本地 联枢 · RelayHub 实例自动发送 · 此邮件无需回复
      </td>
    </tr>
  </table>
</body>
</html>`))

var verifyEmailHTML = htmltemplate.Must(htmltemplate.New("verify_email_html").Parse(`<!doctype html>
<html lang="zh-CN">
<head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"></head>
<body style="margin:0;padding:24px 12px;background:#09090b;color:#f4f4f5;font-family:Inter,'PingFang SC','Microsoft YaHei',-apple-system,sans-serif;">
  <table role="presentation" width="100%" cellspacing="0" cellpadding="0" style="max-width:520px;margin:0 auto;background:#111113;border:1px solid #27272a;border-radius:16px;overflow:hidden;">
    <tr>
      <td style="padding:20px 24px;border-bottom:1px solid #27272a;background:#0b0b0d;">
        <table role="presentation" cellspacing="0" cellpadding="0">
          <tr>
            <td width="40" valign="middle">
              <div style="width:34px;height:34px;border-radius:9px;background:#18181b;border:1px solid #27272a;text-align:center;line-height:34px;">
                <svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64" width="24" height="24" style="vertical-align:middle;">
                  <g transform="rotate(-15 32 32)"><path d="M 32 10 A 22 22 0 0 1 53.78 28.92 A 5.5 5.5 0 0 1 43.00 30.46 A 11 11 0 0 0 32 21 A 5.5 5.5 0 0 1 32 10 Z" fill="#60A5FA"/></g>
                  <g transform="rotate(105 32 32)"><path d="M 32 10 A 22 22 0 0 1 53.78 28.92 A 5.5 5.5 0 0 1 43.00 30.46 A 11 11 0 0 0 32 21 A 5.5 5.5 0 0 1 32 10 Z" fill="#F4F4F5"/></g>
                  <g transform="rotate(225 32 32)"><path d="M 32 10 A 22 22 0 0 1 53.78 28.92 A 5.5 5.5 0 0 1 43.00 30.46 A 11 11 0 0 0 32 21 A 5.5 5.5 0 0 1 32 10 Z" fill="#71717A"/></g>
                  <circle cx="32" cy="32" r="4" fill="#F4F4F5"/>
                </svg>
              </div>
            </td>
            <td valign="middle" style="padding-left:10px;">
              <div style="font-size:15px;font-weight:700;color:#f4f4f5;">联枢 · RelayHub</div>
              <div style="font-size:10px;color:#71717a;font-family:'JetBrains Mono',Consolas,monospace;letter-spacing:0.16em;">EMAIL VERIFICATION</div>
            </td>
          </tr>
        </table>
      </td>
    </tr>
    <tr>
      <td style="padding:24px;">
        <div style="font-size:16px;font-weight:600;color:#f4f4f5;margin:0 0 8px;">邮箱通知绑定验证</div>
        <div style="font-size:13px;color:#a1a1aa;margin:0 0 18px;line-height:1.6;">您正在为本地 联枢 · RelayHub 绑定异常用量告警邮箱，请在设置页面输入下方验证码完成确认：</div>
        <div style="background:#18181b;border:1px solid rgba(96,165,250,0.38);border-radius:12px;padding:16px;text-align:center;margin:0 0 16px;">
          <div style="font-family:'JetBrains Mono',Consolas,monospace;font-size:20px;font-weight:700;letter-spacing:0.12em;color:#60a5fa;word-break:break-all;">{{.}}</div>
        </div>
        <div style="font-size:12px;color:#71717a;line-height:1.6;">验证码有效期为 <strong style="color:#f4f4f5;">10 分钟</strong>。如非本人操作，请直接忽略此邮件。</div>
      </td>
    </tr>
    <tr>
      <td style="padding:14px 24px;border-top:1px solid #27272a;background:#0b0b0d;font-size:11px;color:#71717a;">
        由本地 联枢 · RelayHub 实例自动发送 · 此邮件无需回复
      </td>
    </tr>
  </table>
</body>
</html>`))

func renderNotification(e model.ProfileEvent) (string, error) {
	var b bytes.Buffer
	err := notificationText.Execute(&b, e)
	return b.String(), err
}

func renderNotificationHTML(e model.ProfileEvent) string {
	var b bytes.Buffer
	if err := notificationHTML.Execute(&b, e); err != nil {
		return ""
	}
	return b.String()
}

func renderVerifyEmailHTML(code string) string {
	var b bytes.Buffer
	if err := verifyEmailHTML.Execute(&b, code); err != nil {
		return ""
	}
	return b.String()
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
