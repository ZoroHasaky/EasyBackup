package secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
)

// boxVersion 写在密文开头，以后更换算法或轮换主密钥时据此区分旧数据。
const boxVersion = 1

// ErrDecrypt 表示密文被篡改、属于另一条记录（附加数据不符），或者主密钥已更换。
var ErrDecrypt = errors.New("cannot decrypt: wrong master key or tampered data")

// Box 用主密钥做 AES-256-GCM 加密，用于仓库密码、存储凭据、通知渠道的密码（docs/03 §8）。
// 附加认证数据标明密文属于哪张表的哪条记录的哪个字段（AAD），把密文挪到别的记录上解密会失败（docs/03 §8.3）。
type Box struct{ aead cipher.AEAD }

func NewBox(key []byte) (*Box, error) {
	if len(key) != MasterKeySize {
		return nil, fmt.Errorf("master key: want %d bytes, got %d", MasterKeySize, len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Box{aead: aead}, nil
}

// AAD 返回“表名:记录 ID:字段名”形式的附加认证数据。
func AAD(table, id, field string) []byte {
	return []byte(table + ":" + id + ":" + field)
}

// Seal 返回 版本号(1 字节) + 随机 nonce(12 字节) + 密文和认证标签。
func (b *Box) Seal(plaintext, aad []byte) []byte {
	out := make([]byte, 1+b.aead.NonceSize(), 1+b.aead.NonceSize()+len(plaintext)+b.aead.Overhead())
	out[0] = boxVersion
	rand.Read(out[1:])
	return b.aead.Seal(out, out[1:], plaintext, aad) // #nosec G407 -- nonce 刚由 rand.Read 生成
}

func (b *Box) Open(sealed, aad []byte) ([]byte, error) {
	n := b.aead.NonceSize()
	if len(sealed) < 1+n+b.aead.Overhead() || sealed[0] != boxVersion {
		return nil, ErrDecrypt
	}
	plain, err := b.aead.Open(nil, sealed[1:1+n], sealed[1+n:], aad)
	if err != nil {
		return nil, ErrDecrypt
	}
	return plain, nil
}
