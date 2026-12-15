package notify

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"easybackup/internal/apierr"
	"easybackup/internal/db"
	"easybackup/internal/logging"
	"easybackup/internal/secrets"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func field(err error) any {
	var e *apierr.Error
	if errors.As(err, &e) {
		return e.Details["field"]
	}
	return nil
}

var msg = Message{Event: EventBackupFailed, Level: LevelError, Title: "[nas] 备份失败：照片", Text: "目标 oss：失败\n错误：Fatal: wrong password", Instance: "nas", Plan: "照片"}

// 签名的参考值用各家官方文档里的示例代码（Python）计算：
//
//	钉钉：base64(hmac_sha256(key=secret, msg=timestamp+"\n"+secret))，拼到地址上时再 URL 编码
//	飞书：base64(hmac_sha256(key=timestamp+"\n"+secret, msg=""))
func TestSign(t *testing.T) {
	// 飞书文档 Java 示例的输入：secret "demo"、timestamp 1599360473
	if got := feishuSign("1599360473", "demo"); got != "l1N0gAcBjdwBvGm1xMjOF0XSyaLRpR7tuO5dHfhAYc8=" {
		t.Errorf("feishu sign %s", got)
	}
	if got := url.QueryEscape(dingtalkSign("1765791600000", "SECthis-is-secret")); got != "bHLMuSIgNwhGBZq8R35wVopx1CSCQYnV0eLxuhkQFbI%3D" {
		t.Errorf("dingtalk sign %s", got)
	}
}

func decodeBody(t *testing.T, r *request) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(r.Body, &m); err != nil {
		t.Fatalf("%s: %v", r.Body, err)
	}
	return m
}

func jsonEq(t *testing.T, name string, got map[string]any, want string) {
	t.Helper()
	var w map[string]any
	if err := json.Unmarshal([]byte(want), &w); err != nil {
		t.Fatal(err)
	}
	g, _ := json.Marshal(got)
	wb, _ := json.Marshal(w)
	if !bytes.Equal(g, wb) {
		t.Errorf("%s body\n got %s\nwant %s", name, g, wb)
	}
}

// 请求的格式对照各家的官方文档：
//
//	企业微信：developer.work.weixin.qq.com/document/path/91770（文本消息，content 最长 2048 字节）
//	钉钉：open.dingtalk.com/document/robots/custom-robot-access 和 customize-robot-security-settings
//	飞书：open.feishu.cn/document/client-docs/bot-v3/add-custom-bot（文本消息；签名时请求体带 timestamp、sign）
//	Bark：github.com/Finb/bark-server/blob/master/docs/API_V2.md（POST /push）
//	Telegram：core.telegram.org/bots/api#sendmessage
//	ntfy：docs.ntfy.sh/publish/#publish-as-json（POST 到根地址，topic 在请求体里）
func TestBuildRequest(t *testing.T) {
	now := time.UnixMilli(1765791600123)
	text := msg.Title + "\n\n" + msg.Text
	tj, _ := json.Marshal(text)
	cases := []struct {
		ch     Channel
		url    string
		body   string
		header map[string]string
	}{
		{Channel{Type: TypeWecom, Secret: Secret{URL: "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=k1"}},
			"https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=k1",
			`{"msgtype":"text","text":{"content":` + string(tj) + `}}`, nil},
		{Channel{Type: TypeDingtalk, Secret: Secret{URL: "https://oapi.dingtalk.com/robot/send?access_token=t1"}},
			"https://oapi.dingtalk.com/robot/send?access_token=t1",
			`{"msgtype":"text","text":{"content":` + string(tj) + `}}`, nil},
		{Channel{Type: TypeDingtalk, Secret: Secret{URL: "https://oapi.dingtalk.com/robot/send?access_token=t1", SignSecret: "SECabc"}},
			"https://oapi.dingtalk.com/robot/send?access_token=t1&timestamp=1765791600123&sign=" + url.QueryEscape(dingtalkSign("1765791600123", "SECabc")),
			`{"msgtype":"text","text":{"content":` + string(tj) + `}}`, nil},
		{Channel{Type: TypeFeishu, Secret: Secret{URL: "https://open.feishu.cn/open-apis/bot/v2/hook/h1", SignSecret: "demo"}},
			"https://open.feishu.cn/open-apis/bot/v2/hook/h1",
			`{"msg_type":"text","content":{"text":` + string(tj) + `},"timestamp":"1765791600","sign":"` + feishuSign("1765791600", "demo") + `"}`, nil},
		{Channel{Type: TypeBark, Config: Config{Server: "https://api.day.app"}, Secret: Secret{DeviceKey: "dk"}},
			"https://api.day.app/push",
			`{"device_key":"dk","title":"[nas] 备份失败：照片","body":"目标 oss：失败\n错误：Fatal: wrong password","group":"EasyBackup","level":"timeSensitive"}`, nil},
		{Channel{Type: TypeTelegram, Config: Config{Server: "https://api.telegram.org", ChatID: "-100123"}, Secret: Secret{BotToken: "123:abc"}},
			"https://api.telegram.org/bot123:abc/sendMessage",
			`{"chat_id":"-100123","text":` + string(tj) + `,"disable_web_page_preview":true}`, nil},
		{Channel{Type: TypeNtfy, Config: Config{Server: "https://ntfy.sh"}, Secret: Secret{Topic: "eb-x", Token: "tk_1"}},
			"https://ntfy.sh/",
			`{"topic":"eb-x","title":"[nas] 备份失败：照片","message":"目标 oss：失败\n错误：Fatal: wrong password","tags":["rotating_light"],"priority":4}`,
			map[string]string{"Authorization": "Bearer tk_1"}},
		{Channel{Type: TypeWebhook, Config: Config{Method: "PUT", ContentType: "application/json", BodyTemplate: DefaultBodyTemplate},
			Secret: Secret{URL: "https://hook.example.com/x", Headers: map[string]string{"X-Token": "s3"}}},
			"https://hook.example.com/x",
			`{"title":"[nas] 备份失败：照片","text":"目标 oss：失败\n错误：Fatal: wrong password","event":"backup.failed","level":"error"}`,
			map[string]string{"X-Token": "s3", "Content-Type": "application/json"}},
	}
	for _, tc := range cases {
		r, err := buildRequest(&tc.ch, msg, now)
		if err != nil {
			t.Fatalf("%s: %v", tc.ch.Type, err)
		}
		if r.URL != tc.url {
			t.Errorf("%s url %s, want %s", tc.ch.Type, r.URL, tc.url)
		}
		jsonEq(t, tc.ch.Type, decodeBody(t, r), tc.body)
		for k, v := range tc.header {
			if r.Header.Get(k) != v {
				t.Errorf("%s header %s = %q", tc.ch.Type, k, r.Header.Get(k))
			}
		}
	}
}

func TestTruncate(t *testing.T) {
	long := strings.Repeat("备份", 2000) // 12000 字节
	c := &Channel{Type: TypeWecom, Secret: Secret{URL: "https://x.example.com"}}
	r, _ := buildRequest(c, Message{Title: "t", Text: long}, time.Now())
	content := decodeBody(t, r)["text"].(map[string]any)["content"].(string)
	if len(content) > 2048 || !strings.HasSuffix(content, "…") || !strings.HasPrefix(content, "t\n\n备份") {
		t.Fatalf("wecom content %d bytes", len(content))
	}
	if got := truncateRunes(long+long, 4096); len([]rune(got)) != 4096 {
		t.Fatalf("runes %d", len([]rune(got)))
	}
}

func TestResponseChecks(t *testing.T) {
	for name, tc := range map[string]struct {
		check func([]byte) error
		body  string
		ok    bool
	}{
		"wecom ok":      {errcodeCheck, `{"errcode":0,"errmsg":"ok"}`, true},
		"wecom bad key": {errcodeCheck, `{"errcode":93000,"errmsg":"invalid webhook url"}`, false},
		"ding sign":     {errcodeCheck, `{"errcode":310000,"errmsg":"sign not match"}`, false},
		"ding html":     {errcodeCheck, `<html>`, false},
		"feishu ok":     {feishuCheck, `{"code":0,"data":{},"msg":"success"}`, true},
		"feishu old ok": {feishuCheck, `{"Extra":null,"StatusCode":0,"StatusMessage":"success"}`, true},
		"feishu sign":   {feishuCheck, `{"code":19021,"msg":"sign match fail or timestamp is not within one hour from current time"}`, false},
		"bark ok":       {barkCheck, `{"code":200,"message":"success","timestamp":1}`, true},
		"bark bad":      {barkCheck, `{"code":400,"message":"failed to get device token"}`, false},
		"telegram ok":   {telegramCheck, `{"ok":true,"result":{}}`, true},
		"telegram chat": {telegramCheck, `{"ok":false,"error_code":400,"description":"Bad Request: chat not found"}`, false},
	} {
		err := tc.check([]byte(tc.body))
		if (err == nil) != tc.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestNormalize(t *testing.T) {
	c := &Channel{Name: " 邮件 ", Type: TypeSMTP, Config: Config{Host: "smtp.qq.com", Security: SecuritySTARTTLS, Username: "me@qq.com",
		From: "EasyBackup <me@qq.com>", To: []string{"a@example.com", " ", "b@example.com"}, Server: "leftover"}, Secret: Secret{Password: "pw", URL: "x"}}
	if err := c.normalize(); err != nil {
		t.Fatal(err)
	}
	if c.Name != "邮件" || c.Config.Port != 587 || len(c.Config.To) != 2 || c.Config.Server != "" || c.Secret.URL != "" ||
		c.Config.Summary != "a@example.com, b@example.com" || c.Config.From != `"EasyBackup" <me@qq.com>` {
		t.Fatalf("%+v", c)
	}
	b := &Channel{Name: "bark", Type: TypeBark, Secret: Secret{DeviceKey: "k"}}
	if err := b.normalize(); err != nil || b.Config.Server != DefaultBarkServer {
		t.Fatalf("%+v %v", b, err)
	}
	n := &Channel{Name: "ntfy", Type: TypeNtfy, Config: Config{Server: "https://ntfy.example.com/"}, Secret: Secret{Topic: "t"}}
	if err := n.normalize(); err != nil || n.Config.Server != "https://ntfy.example.com" {
		t.Fatalf("%+v %v", n, err)
	}
	w := &Channel{Name: "w", Type: TypeWebhook, Secret: Secret{URL: "https://h.example.com/a?token=x", Headers: map[string]string{"x-key": "v"}}}
	if err := w.normalize(); err != nil || w.Config.Method != "POST" || w.Config.BodyTemplate != DefaultBodyTemplate ||
		w.Secret.Headers["X-Key"] != "v" || w.Config.Summary != "POST h.example.com" {
		t.Fatalf("%+v %v", w, err)
	}

	for name, tc := range map[string]struct {
		c     Channel
		field string
	}{
		"empty name":    {Channel{Name: " ", Type: TypeBark}, "name"},
		"unknown type":  {Channel{Name: "x", Type: "sms"}, "type"},
		"smtp host":     {Channel{Name: "x", Type: TypeSMTP, Config: Config{Host: "smtp.qq.com:465"}}, "host"},
		"smtp no pass":  {Channel{Name: "x", Type: TypeSMTP, Config: Config{Host: "h", Username: "u", From: "a@b.c", To: []string{"a@b.c"}}}, "password"},
		"smtp from":     {Channel{Name: "x", Type: TypeSMTP, Config: Config{Host: "h", From: "nobody", To: []string{"a@b.c"}}}, "from"},
		"smtp no to":    {Channel{Name: "x", Type: TypeSMTP, Config: Config{Host: "h", From: "a@b.c"}}, "to"},
		"smtp bad to":   {Channel{Name: "x", Type: TypeSMTP, Config: Config{Host: "h", From: "a@b.c", To: []string{"x"}}}, "to"},
		"smtp security": {Channel{Name: "x", Type: TypeSMTP, Config: Config{Host: "h", Security: "tls"}}, "security"},
		"wecom url":     {Channel{Name: "x", Type: TypeWecom, Secret: Secret{URL: "qyapi.weixin.qq.com"}}, "url"},
		"url userinfo":  {Channel{Name: "x", Type: TypeWebhook, Secret: Secret{URL: "https://u:p@h.example.com"}}, "url"},
		"bark key":      {Channel{Name: "x", Type: TypeBark}, "deviceKey"},
		"tg token":      {Channel{Name: "x", Type: TypeTelegram, Config: Config{ChatID: "1"}}, "botToken"},
		"tg chat":       {Channel{Name: "x", Type: TypeTelegram, Secret: Secret{BotToken: "1:a"}}, "chatId"},
		"ntfy topic":    {Channel{Name: "x", Type: TypeNtfy, Secret: Secret{Topic: "a/b"}}, "topic"},
		"ntfy server":   {Channel{Name: "x", Type: TypeNtfy, Config: Config{Server: "ntfy.sh"}, Secret: Secret{Topic: "a"}}, "server"},
		"method":        {Channel{Name: "x", Type: TypeWebhook, Config: Config{Method: "GET"}, Secret: Secret{URL: "https://h"}}, "method"},
		"template":      {Channel{Name: "x", Type: TypeWebhook, Config: Config{BodyTemplate: "{{.Nope}}"}, Secret: Secret{URL: "https://h"}}, "bodyTemplate"},
		"header":        {Channel{Name: "x", Type: TypeWebhook, Secret: Secret{URL: "https://h", Headers: map[string]string{"a b": "v"}}}, "headers"},
		"header crlf":   {Channel{Name: "x", Type: TypeWebhook, Secret: Secret{URL: "https://h", Headers: map[string]string{"a": "v\r\nX: 1"}}}, "headers"},
	} {
		c := tc.c
		if err := c.normalize(); field(err) != tc.field {
			t.Errorf("%s: %v (field %v)", name, err, field(err))
		}
	}
}

func newService(t *testing.T) (*Service, *logging.Secrets) {
	t.Helper()
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "eb.db"), quiet)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	box, _ := secrets.NewBox(bytes.Repeat([]byte{5}, secrets.MasterKeySize))
	sec := &logging.Secrets{}
	s := NewService(d, box, sec, quiet)
	s.InstanceName = func(context.Context) string { return "nas" }
	return s, sec
}

func TestService(t *testing.T) {
	ctx := context.Background()
	s, sec := newService(t)
	var mu sync.Mutex
	var got []map[string]any
	fail := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m map[string]any
		json.NewDecoder(r.Body).Decode(&m)
		mu.Lock()
		defer mu.Unlock()
		if fail > 0 {
			fail--
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		m["_auth"] = r.Header.Get("Authorization")
		got = append(got, m)
	}))
	defer srv.Close()

	c, err := s.Create(ctx, &Channel{Name: "hook", Type: TypeWebhook, Enabled: true,
		Secret: Secret{URL: srv.URL + "/hook?token=very-secret-token", Headers: map[string]string{"Authorization": "Bearer hdr-secret-1"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(ctx, &Channel{Name: "hook", Type: TypeBark, Secret: Secret{DeviceKey: "k"}}); !errors.Is(err, ErrNameTaken) {
		t.Fatalf("duplicate name: %v", err)
	}
	// 凭据登记过，日志里会被替换
	if out := sec.Redact("POST " + srv.URL + "/hook?token=very-secret-token hdr-secret-1"); strings.Contains(out, "very-secret-token") || strings.Contains(out, "hdr-secret-1") {
		t.Fatalf("not redacted: %s", out)
	}
	// 修改：不传敏感字段时保持原值；类型不能改
	up, err := s.Update(ctx, c.ID, &Channel{Name: "hook2", Enabled: true, Config: Config{Method: "PUT"}})
	if err != nil || up.Secret.URL != c.Secret.URL || up.Secret.Headers["Authorization"] != "Bearer hdr-secret-1" || up.Config.Method != "PUT" {
		t.Fatalf("%+v %v", up, err)
	}
	if _, err := s.Update(ctx, c.ID, &Channel{Name: "x", Type: TypeBark}); field(err) != "type" {
		t.Fatalf("type change: %v", err)
	}
	res := s.Test(ctx, up)
	if !res.OK || len(got) != 1 || got[0]["event"] != EventTest || !strings.Contains(got[0]["title"].(string), "[nas]") || got[0]["_auth"] != "Bearer hdr-secret-1" {
		t.Fatalf("%+v %v", res, got)
	}

	// 失败重试：前两次 502，第三次成功
	retryDelays = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
	fail = 2
	s.Send(ctx, []string{c.ID, c.ID, "missing"}, msg)
	s.Wait()
	if len(got) != 2 || got[1]["event"] != EventBackupFailed {
		t.Fatalf("%v", got)
	}
	// 停用的渠道不发
	if _, err := s.SetEnabled(ctx, c.ID, false); err != nil {
		t.Fatal(err)
	}
	s.Send(ctx, []string{c.ID}, msg)
	s.Wait()
	if len(got) != 2 {
		t.Fatalf("disabled channel sent: %v", got)
	}
	// 测试失败时消息里没有凭据
	fail = 1
	if res := s.Test(ctx, up); res.OK || !strings.Contains(res.Message, "HTTP 502") {
		t.Fatalf("%+v", res)
	}
	if err := s.Delete(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, c.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}

// fakeSMTP 是一个只支持明文、接受 AUTH PLAIN 的 SMTP 服务器，记录收到的邮件。
func fakeSMTP(t *testing.T) (port int, mails chan string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	mails = make(chan string, 4)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				r := bufio.NewReader(conn)
				w := func(s string) { conn.Write([]byte(s + "\r\n")) }
				w("220 fake ESMTP")
				var env strings.Builder
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						return
					}
					cmd := strings.ToUpper(strings.TrimSpace(line))
					switch {
					case strings.HasPrefix(cmd, "EHLO"):
						w("250-fake")
						w("250 AUTH PLAIN")
					case strings.HasPrefix(cmd, "AUTH PLAIN"):
						env.WriteString("AUTH\n")
						w("235 ok")
					case strings.HasPrefix(cmd, "MAIL FROM"), strings.HasPrefix(cmd, "RCPT TO"):
						env.WriteString(strings.TrimSpace(line) + "\n")
						w("250 ok")
					case cmd == "DATA":
						w("354 go")
						var data strings.Builder
						for {
							l, err := r.ReadString('\n')
							if err != nil {
								return
							}
							if l == ".\r\n" {
								break
							}
							data.WriteString(l)
						}
						mails <- env.String() + "\n" + data.String()
						w("250 queued")
					case cmd == "QUIT":
						w("221 bye")
						return
					default:
						w("250 ok")
					}
				}
			}()
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port, mails
}

func TestSMTP(t *testing.T) {
	ctx := context.Background()
	s, _ := newService(t)
	port, mails := fakeSMTP(t)
	c, err := s.Create(ctx, &Channel{Name: "mail", Type: TypeSMTP, Enabled: true,
		Config: Config{Host: "127.0.0.1", Port: port, Security: SecurityNone, Username: "u", From: "EasyBackup <eb@example.com>",
			To: []string{"a@example.com", "b@example.com"}}, Secret: Secret{Password: "pw"}})
	if err != nil {
		t.Fatal(err)
	}
	if res := s.Test(ctx, c); !res.OK {
		t.Fatalf("%+v", res)
	}
	m := <-mails
	for _, want := range []string{"AUTH", "MAIL FROM:<eb@example.com>", "RCPT TO:<a@example.com>", "RCPT TO:<b@example.com>",
		"Subject: =?utf-8?q?", "Content-Type: text/plain; charset=utf-8", "Content-Transfer-Encoding: quoted-printable"} {
		if !strings.Contains(m, want) {
			t.Errorf("mail lacks %q:\n%s", want, m)
		}
	}
	// STARTTLS：服务器不支持时报错，不退回明文
	c.Config.Security = SecuritySTARTTLS
	if res := s.Test(ctx, c); res.OK || !strings.Contains(res.Message, "STARTTLS") {
		t.Fatalf("%+v", res)
	}
}
