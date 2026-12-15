package secrets

import (
	"bytes"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestMasterKeySources(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}

	// 数据目录：首次生成，之后读到同一个
	k1, src, err := s.MasterKey(nil, "")
	if err != nil || len(k1) != MasterKeySize || src != SourceGenerated {
		t.Fatalf("generate: %d bytes, %s, %v", len(k1), src, err)
	}
	k2, src, err := s.MasterKey(nil, "")
	if err != nil || !bytes.Equal(k1, k2) || src != SourceDataDir {
		t.Fatalf("reload: %s, %v", src, err)
	}
	if runtime.GOOS != "windows" {
		st, err := os.Stat(s.Path(masterKeyFile))
		if err != nil || st.Mode().Perm() != 0o600 {
			t.Fatalf("mode %v, err %v", st.Mode().Perm(), err)
		}
	}

	// 环境变量优先于文件和数据目录
	env := bytes.Repeat([]byte{1}, MasterKeySize)
	if k, src, err := s.MasterKey(env, filepath.Join(dir, "nope")); err != nil || !bytes.Equal(k, env) || src != SourceEnv {
		t.Fatalf("env: %s, %v", src, err)
	}
	if _, _, err := s.MasterKey([]byte("short"), ""); err == nil {
		t.Fatal("short env key accepted")
	}

	// 密钥文件：原始 32 字节或 base64 文本
	raw := bytes.Repeat([]byte{2}, MasterKeySize)
	rawFile := filepath.Join(dir, "raw.key")
	b64File := filepath.Join(dir, "b64.key")
	os.WriteFile(rawFile, raw, 0o600)
	os.WriteFile(b64File, []byte(base64.StdEncoding.EncodeToString(raw)+"\n"), 0o600)
	for _, f := range []string{rawFile, b64File} {
		if k, src, err := s.MasterKey(nil, f); err != nil || !bytes.Equal(k, raw) || src != SourceFile {
			t.Fatalf("%s: %s, %v", f, src, err)
		}
	}
	bad := filepath.Join(dir, "bad.key")
	os.WriteFile(bad, []byte("hello"), 0o600)
	if _, _, err := s.MasterKey(nil, bad); err == nil {
		t.Fatal("bad key file accepted")
	}
	// 指定的文件不存在时报错，不悄悄退回到数据目录
	if _, _, err := s.MasterKey(nil, filepath.Join(dir, "missing")); err == nil {
		t.Fatal("missing key file accepted")
	}
}

func TestRejectsCorruptKey(t *testing.T) {
	dir := t.TempDir()
	s, _ := Open(dir)
	os.WriteFile(s.Path(masterKeyFile), []byte("short"), 0o600)
	if _, _, err := s.MasterKey(nil, ""); err == nil {
		t.Fatal("corrupt master.key accepted")
	}
}

func TestSetupCode(t *testing.T) {
	s, _ := Open(t.TempDir())
	if _, err := s.SetupCode(); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("before generation: %v", err)
	}
	code, err := s.NewSetupCode()
	if err != nil || len(code) != setupCodeLen {
		t.Fatalf("code %q, err %v", code, err)
	}
	for _, c := range code {
		if !strings.ContainsRune(setupCodeAlphabet, c) {
			t.Fatalf("code %q has %q", code, c)
		}
	}
	if got, err := s.SetupCode(); err != nil || got != code {
		t.Fatalf("read back %q, err %v", got, err)
	}
	if next, _ := s.NewSetupCode(); next == code {
		t.Fatal("new code should differ (40 bits of randomness)")
	}
	if err := s.RemoveSetupCode(); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveSetupCode(); err != nil {
		t.Fatal("removing twice should be fine:", err)
	}
	if _, err := s.SetupCode(); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("after removal: %v", err)
	}
}
