// Package secrets 管理主密钥和初始化码（docs/03 §8.2、§9）。
//
// 文件在数据目录下：master.key（主密钥，32 字节）、setup-code（尚未初始化时的初始化码）。权限 0600。
package secrets

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	masterKeyFile = "master.key"
	setupCodeFile = "setup-code"

	// MasterKeySize 是主密钥的字节数（AES-256）
	MasterKeySize = 32
	// 初始化码去掉了容易混淆的 0、O、1、I、L，8 位共 40 比特
	setupCodeAlphabet = "23456789ABCDEFGHJKMNPQRSTUVWXYZ"
	setupCodeLen      = 8
)

// KeySource 说明主密钥从哪里来，启动日志里记录。
type KeySource string

const (
	SourceEnv       KeySource = "env"       // EASYBACKUP_MASTER_KEY
	SourceFile      KeySource = "file"      // EASYBACKUP_MASTER_KEY_FILE
	SourceGenerated KeySource = "generated" // 首次启动时在数据目录生成
	SourceDataDir   KeySource = "data_dir"  // 数据目录里已有的 master.key
)

type Store struct{ dir string }

// Open 打开（必要时创建）数据目录。
func Open(dataDir string) (*Store, error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	return &Store{dir: dataDir}, nil
}

func (s *Store) Path(name string) string { return filepath.Join(s.dir, name) }

// MasterKey 按 docs/03 §8.2 的顺序取主密钥：fromEnv（已由 config 解码）、keyFile 指向的文件、数据目录里的 master.key。
// 前两者都没有、数据目录里也没有时生成一个新的。
//
// keyFile 的内容可以是 32 字节的原始数据，也可以是 base64 文本（openssl rand -base64 32 的输出）。
func (s *Store) MasterKey(fromEnv []byte, keyFile string) ([]byte, KeySource, error) {
	if fromEnv != nil {
		if len(fromEnv) != MasterKeySize {
			return nil, "", fmt.Errorf("master key from env: want %d bytes, got %d", MasterKeySize, len(fromEnv))
		}
		return fromEnv, SourceEnv, nil
	}
	if keyFile != "" {
		b, err := os.ReadFile(keyFile)
		if err != nil {
			return nil, "", fmt.Errorf("EASYBACKUP_MASTER_KEY_FILE: %w", err)
		}
		key, err := decodeKey(b)
		if err != nil {
			return nil, "", fmt.Errorf("%s: %w", keyFile, err)
		}
		return key, SourceFile, nil
	}
	path := s.Path(masterKeyFile)
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		key := make([]byte, MasterKeySize)
		rand.Read(key)
		if err := s.create(masterKeyFile, key); err != nil {
			return nil, "", err
		}
		return key, SourceGenerated, nil
	}
	if err != nil {
		return nil, "", err
	}
	if len(b) != MasterKeySize {
		return nil, "", fmt.Errorf("%s: want %d bytes, got %d", path, MasterKeySize, len(b))
	}
	return b, SourceDataDir, nil
}

func decodeKey(b []byte) ([]byte, error) {
	if len(b) == MasterKeySize {
		return b, nil
	}
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(b)))
	if err != nil || len(key) != MasterKeySize {
		return nil, fmt.Errorf("want %d raw bytes or their base64 encoding", MasterKeySize)
	}
	return key, nil
}

// NewSetupCode 生成新的初始化码，覆盖原来的文件。每次以未初始化状态启动时调用（docs/03 §9）。
func (s *Store) NewSetupCode() (string, error) {
	buf := make([]byte, setupCodeLen)
	for i := range buf {
		buf[i] = setupCodeAlphabet[randIndex(len(setupCodeAlphabet))]
	}
	code := string(buf)
	if err := s.write(setupCodeFile, []byte(code+"\n")); err != nil {
		return "", err
	}
	return code, nil
}

// SetupCode 读取当前的初始化码。已初始化或尚未生成时返回 os.ErrNotExist。
func (s *Store) SetupCode() (string, error) {
	b, err := os.ReadFile(s.Path(setupCodeFile))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

// RemoveSetupCode 在初始化完成后删除初始化码文件。
func (s *Store) RemoveSetupCode() error {
	err := os.Remove(s.Path(setupCodeFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// create 只在文件不存在时写入，防止两个进程同时生成不同的密钥。
func (s *Store) create(name string, data []byte) error {
	f, err := os.OpenFile(s.Path(name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(s.Path(name))
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// write 先写临时文件再改名，覆盖时不会留下写了一半的文件。
func (s *Store) write(name string, data []byte) error {
	tmp, err := os.CreateTemp(s.dir, "."+name+".tmp*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), s.Path(name))
}

// randIndex 返回 [0, n) 中均匀分布的随机数。
func randIndex(n int) int {
	limit := 256 - 256%n // 拒绝采样，避免取模偏差
	var b [1]byte
	for {
		rand.Read(b[:])
		if int(b[0]) < limit {
			return int(b[0]) % n
		}
	}
}
