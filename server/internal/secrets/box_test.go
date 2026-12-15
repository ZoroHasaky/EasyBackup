package secrets

import (
	"bytes"
	"errors"
	"testing"
)

func TestBox(t *testing.T) {
	key := bytes.Repeat([]byte{7}, MasterKeySize)
	b, err := NewBox(key)
	if err != nil {
		t.Fatal(err)
	}
	aad := AAD("repositories", "6f1c2a5e", "password")
	if string(aad) != "repositories:6f1c2a5e:password" {
		t.Fatalf("aad %q", aad)
	}
	sealed := b.Seal([]byte("s3cret p@ss"), aad)
	if bytes.Contains(sealed, []byte("s3cret")) {
		t.Fatal("plaintext visible in ciphertext")
	}
	if sealed[0] != boxVersion || len(sealed) != 1+12+len("s3cret p@ss")+16 {
		t.Fatalf("layout: version %d, %d bytes", sealed[0], len(sealed))
	}
	if again := b.Seal([]byte("s3cret p@ss"), aad); bytes.Equal(again, sealed) {
		t.Fatal("nonce must be random")
	}
	plain, err := b.Open(sealed, aad)
	if err != nil || string(plain) != "s3cret p@ss" {
		t.Fatalf("open: %q %v", plain, err)
	}

	// 密文挪到另一条记录、另一个字段、被篡改、换了主密钥，都打不开
	for name, other := range map[string][]byte{
		"other record": AAD("repositories", "6f1c2a5f", "password"),
		"other field":  AAD("repositories", "6f1c2a5e", "secret"),
		"other table":  AAD("storages", "6f1c2a5e", "password"),
	} {
		if _, err := b.Open(sealed, other); !errors.Is(err, ErrDecrypt) {
			t.Errorf("%s: %v", name, err)
		}
	}
	tampered := bytes.Clone(sealed)
	tampered[len(tampered)-1] ^= 1
	if _, err := b.Open(tampered, aad); !errors.Is(err, ErrDecrypt) {
		t.Errorf("tampered: %v", err)
	}
	otherKey, _ := NewBox(bytes.Repeat([]byte{8}, MasterKeySize))
	if _, err := otherKey.Open(sealed, aad); !errors.Is(err, ErrDecrypt) {
		t.Errorf("other key: %v", err)
	}
	for _, bad := range [][]byte{nil, {boxVersion}, append([]byte{9}, sealed[1:]...)} {
		if _, err := b.Open(bad, aad); !errors.Is(err, ErrDecrypt) {
			t.Errorf("malformed %v: %v", bad, err)
		}
	}
	if _, err := NewBox([]byte("short")); err == nil {
		t.Error("short key should be rejected")
	}
	// 空的明文（例如没有填密码的存储）也能加解密
	empty := b.Seal(nil, aad)
	if p, err := b.Open(empty, aad); err != nil || len(p) != 0 {
		t.Errorf("empty: %q %v", p, err)
	}
}
