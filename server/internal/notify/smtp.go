package notify

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"time"
)

// buildMail 生成邮件的原文：纯文本，UTF-8，quoted-printable。
func buildMail(c *Channel, m Message, now time.Time) []byte {
	var b strings.Builder
	from, _ := mail.ParseAddress(c.Config.From)
	id := make([]byte, 12)
	rand.Read(id)
	domain := "easybackup"
	if from != nil {
		if _, d, ok := strings.Cut(from.Address, "@"); ok {
			domain = d
		}
	}
	h := func(k, v string) { b.WriteString(k + ": " + v + "\r\n") }
	h("From", c.Config.From)
	h("To", strings.Join(c.Config.To, ", "))
	h("Subject", mime.QEncoding.Encode("utf-8", m.Title))
	h("Date", now.Format(time.RFC1123Z))
	h("Message-ID", "<"+hex.EncodeToString(id)+"@"+domain+">")
	h("MIME-Version", "1.0")
	h("Content-Type", "text/plain; charset=utf-8")
	h("Content-Transfer-Encoding", "quoted-printable")
	h("X-Mailer", "EasyBackup")
	b.WriteString("\r\n")
	w := quotedprintable.NewWriter(&b)
	w.Write([]byte(strings.ReplaceAll(m.Text, "\n", "\r\n")))
	w.Close()
	return []byte(b.String())
}

// sendMail 连接 SMTP 服务器发送邮件。ssl 是一连上就 TLS（通常 465），starttls 是明文连上后升级（通常 587）。
// 需要认证时用 PLAIN：net/smtp 只在加密的连接上（或连本机时）发送密码。
func sendMail(ctx context.Context, c *Channel, msg []byte, timeout time.Duration) error {
	cfg := c.Config
	addr := net.JoinHostPort(strings.Trim(cfg.Host, "[]"), strconv.Itoa(cfg.Port))
	deadline := time.Now().Add(timeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	dialer := &net.Dialer{Deadline: deadline}
	tlsCfg := &tls.Config{ServerName: strings.Trim(cfg.Host, "[]"), MinVersion: tls.VersionTLS12}
	var conn net.Conn
	var err error
	if cfg.Security == SecuritySSL {
		conn, err = (&tls.Dialer{NetDialer: dialer, Config: tlsCfg}).DialContext(ctx, "tcp", addr)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return err
	}
	conn.SetDeadline(deadline)
	// ctx 取消时（停止服务）关掉连接，让下面的读写立即返回
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	client, err := smtp.NewClient(conn, cfg.Host)
	if err != nil {
		conn.Close()
		return err
	}
	defer client.Close()
	if err := client.Hello("easybackup"); err != nil {
		return err
	}
	if cfg.Security == SecuritySTARTTLS {
		if ok, _ := client.Extension("STARTTLS"); !ok {
			return fmt.Errorf("server %s does not support STARTTLS", addr)
		}
		if err := client.StartTLS(tlsCfg); err != nil {
			return err
		}
	}
	if cfg.Username != "" {
		if err := client.Auth(smtp.PlainAuth("", cfg.Username, c.Secret.Password, cfg.Host)); err != nil {
			return fmt.Errorf("authentication: %w", err)
		}
	}
	from, err := mail.ParseAddress(cfg.From)
	if err != nil {
		return err
	}
	if err := client.Mail(from.Address); err != nil {
		return err
	}
	for _, to := range cfg.To {
		if err := client.Rcpt(to); err != nil {
			return fmt.Errorf("recipient %s: %w", to, err)
		}
	}
	w, err := client.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(msg); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return client.Quit()
}
