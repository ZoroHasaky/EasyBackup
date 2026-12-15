package rclone

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestParseSection(t *testing.T) {
	sec, name, err := ParseSection(`
# rclone config show onedrive
[onedrive]
type = onedrive
token = {"access_token":"a1","token_type":"Bearer","refresh_token":"r1","expiry":"2026-12-15T10:00:00+08:00"}
drive_id = b!abc
drive_type = personal
`)
	if err != nil || name != "onedrive" || sec.Type() != "onedrive" || !sec.HasToken() || sec.Get("drive_id") != "b!abc" {
		t.Fatalf("%+v %q %v", sec, name, err)
	}
	// 渲染后段名是 eb，键的顺序不变，值里的 = 和空格保留
	got := string(sec.render())
	if !strings.HasPrefix(got, "[eb]\ntype = onedrive\ntoken = {\"access_token\"") || !strings.Contains(got, "drive_id = b!abc\n") {
		t.Fatalf("render:\n%s", got)
	}

	// 只复制了键值对、没有段名，也接受
	if sec, _, err := ParseSection("type = webdav\nurl = https://dav.example.com\n"); err != nil || sec.Get("url") != "https://dav.example.com" {
		t.Fatalf("no header: %v", err)
	}

	for text, want := range map[string]error{
		"":                   ErrEmpty,
		"# only a comment\n": ErrEmpty,
		"[a]\ntype = webdav\n[b]\ntype = webdav\n":  ErrMultiple,
		"[a]\nurl = https://x\n":                    ErrNoType,
		"[secret]\ntype = crypt\nremote = gdrive:x": ErrWrapperType,
		"[u]\ntype = union\nupstreams = a: b:":      ErrWrapperType,
	} {
		if _, _, err := ParseSection(text); !errors.Is(err, want) {
			t.Errorf("%q: %v, want %v", text, err, want)
		}
	}
	if _, _, err := ParseSection("[a]\ntype webdav\n"); err == nil {
		t.Error("line without = accepted")
	}
}

func TestWriteAndRefreshedToken(t *testing.T) {
	runDir := filepath.Join(t.TempDir(), "run")
	sec, _, _ := ParseSection("[x]\ntype = drive\ntoken = {\"access_token\":\"old\"}\n")
	c, err := Write(runDir, sec)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(c.Path())
	if err != nil || !strings.HasPrefix(string(b), "[eb]\n") {
		t.Fatalf("%q %v", b, err)
	}
	if runtime.GOOS != "windows" {
		for p, want := range map[string]os.FileMode{filepath.Dir(c.Path()): 0o700, c.Path(): 0o600} {
			if st, _ := os.Stat(p); st.Mode().Perm() != want {
				t.Errorf("%s: %v, want %v", p, st.Mode().Perm(), want)
			}
		}
	}
	if tok, err := c.RefreshedToken(); err != nil || tok != "" {
		t.Fatalf("unchanged: %q %v", tok, err)
	}
	// rclone 刷新令牌后会改写配置文件
	if err := os.WriteFile(c.Path(), []byte("[eb]\ntype = drive\ntoken = {\"access_token\":\"new\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if tok, err := c.RefreshedToken(); err != nil || tok != `{"access_token":"new"}` {
		t.Fatalf("refreshed: %q %v", tok, err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Dir(c.Path())); !os.IsNotExist(err) {
		t.Fatal("temp dir not removed")
	}
}

// 用 dev/bin 下的真实 rclone 核对 obscure（docs/05 §2.3）。没有下载时跳过。
func TestObscureWithRealRclone(t *testing.T) {
	name := "rclone"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	bin, _ := filepath.Abs(filepath.Join("..", "..", "..", "dev", "bin", name))
	if _, err := os.Stat(bin); err != nil {
		t.Skip("dev/bin/" + name + " not downloaded (bash dev/get-engines.sh)")
	}
	o := Obscurer{Path: bin}
	got, err := o.Obscure(context.Background(), "s3cret pass")
	if err != nil || got == "" || strings.Contains(got, "s3cret") {
		t.Fatalf("%q %v", got, err)
	}
	// rclone reveal 能还原，说明格式正确
	out, err := exec.Command(bin, "reveal", got).Output()
	if err != nil || strings.TrimSpace(string(out)) != "s3cret pass" {
		t.Fatalf("reveal %q %v", out, err)
	}
}
