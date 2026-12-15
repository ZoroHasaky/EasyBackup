// Package auth 实现初始化、密码、会话和登录限速（docs/03 §9）。
package auth

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

// argon2id 参数取 RFC 9106 推荐的第二组：内存 64 MiB、迭代 3 次、并行度 4（docs/03 §9）。
const (
	argonMemoryKiB = 64 * 1024
	argonTime      = 3
	argonThreads   = 4
	argonKeyLen    = 32
	argonSaltLen   = 16

	MinPasswordLen = 8
	MaxPasswordLen = 128
)

// WeakPasswordError 表示密码强度不够，Reason 供客户端显示具体原因。
type WeakPasswordError struct{ Reason string }

func (e *WeakPasswordError) Error() string { return "weak password: " + e.Reason }

// 弱密码原因
const (
	WeakTooShort   = "too_short"
	WeakTooLong    = "too_long"
	WeakCommon     = "common"
	WeakAsUsername = "same_as_username"
)

//go:embed weak-passwords.txt
var weakList []byte

var weakPasswords = func() map[string]struct{} {
	m := make(map[string]struct{}, 2100)
	sc := bufio.NewScanner(bytes.NewReader(weakList))
	for sc.Scan() {
		if w := strings.TrimSpace(sc.Text()); w != "" {
			m[w] = struct{}{}
		}
	}
	return m
}()

// CheckPassword 检查密码强度：至少 8 位，不在常见弱密码表中，不等于用户名。
func CheckPassword(password, username string) error {
	n := utf8.RuneCountInString(password)
	switch {
	case n < MinPasswordLen:
		return &WeakPasswordError{WeakTooShort}
	case len(password) > MaxPasswordLen:
		return &WeakPasswordError{WeakTooLong}
	}
	lower := strings.ToLower(password)
	if _, ok := weakPasswords[lower]; ok {
		return &WeakPasswordError{WeakCommon}
	}
	if username != "" && strings.EqualFold(password, username) {
		return &WeakPasswordError{WeakAsUsername}
	}
	return nil
}

// Hasher 计算 argon2id 哈希。每个哈希占 64 MiB 内存，同时最多计算 2 个，防止大量登录请求耗尽 NAS 内存。
type Hasher struct{ sem chan struct{} }

func NewHasher() *Hasher { return &Hasher{sem: make(chan struct{}, 2)} }

func (h *Hasher) acquire(ctx context.Context) error {
	select {
	case h.sem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (h *Hasher) release() { <-h.sem }

// Hash 返回 PHC 格式的哈希：$argon2id$v=19$m=65536,t=3,p=4$<salt>$<hash>
func (h *Hasher) Hash(ctx context.Context, password string) (string, error) {
	if err := h.acquire(ctx); err != nil {
		return "", err
	}
	defer h.release()
	salt := make([]byte, argonSaltLen)
	rand.Read(salt)
	key := argon2.IDKey([]byte(password), salt, argonTime, argonMemoryKiB, argonThreads, argonKeyLen)
	b64 := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, argonMemoryKiB, argonTime, argonThreads, b64.EncodeToString(salt), b64.EncodeToString(key)), nil
}

var errBadHash = errors.New("malformed password hash")

// Verify 校验密码。哈希中的参数按哈希里记录的值使用，以后调整参数时旧哈希仍可校验。
func (h *Hasher) Verify(ctx context.Context, password, encoded string) (bool, error) {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false, errBadHash
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return false, errBadHash
	}
	var m uint32
	var t uint32
	var p uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &m, &t, &p); err != nil || m == 0 || m > 256*1024 || t == 0 || t > 16 || p == 0 {
		return false, errBadHash
	}
	b64 := base64.RawStdEncoding
	salt, err := b64.DecodeString(parts[4])
	if err != nil {
		return false, errBadHash
	}
	want, err := b64.DecodeString(parts[5])
	if err != nil || len(want) == 0 {
		return false, errBadHash
	}
	if err := h.acquire(ctx); err != nil {
		return false, err
	}
	defer h.release()
	got := argon2.IDKey([]byte(password), salt, t, m, p, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1, nil
}

// dummyHash 用于用户不存在时也计算一次哈希，使响应时间与用户存在时相同，避免借此探测用户名。
var dummyHash = sync.OnceValue(func() string {
	salt := make([]byte, argonSaltLen)
	key := argon2.IDKey([]byte("dummy password"), salt, argonTime, argonMemoryKiB, argonThreads, argonKeyLen)
	b64 := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, argonMemoryKiB, argonTime, argonThreads, b64.EncodeToString(salt), b64.EncodeToString(key))
})
