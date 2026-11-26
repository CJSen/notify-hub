package secret

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

var ErrKeyMissing = errors.New("master key missing or invalid")

// Keyring 提供通道密钥的 AES-256-GCM 加解密（NFR-S-01）。
type Keyring struct {
	aead cipher.AEAD
}

// Load 优先用环境变量中的 base64 密钥，否则读取/生成 dataDir/master.key。
func Load(dataDir, b64 string) (*Keyring, error) {
	var key []byte
	if b64 != "" {
		k, err := base64.StdEncoding.DecodeString(b64)
		if err != nil {
			return nil, fmt.Errorf("NH_MASTER_KEY 不是合法 base64: %w", err)
		}
		if len(k) != 32 {
			return nil, fmt.Errorf("NH_MASTER_KEY 必须为 32 字节，实际 %d", len(k))
		}
		key = k
	} else {
		path := filepath.Join(dataDir, "master.key")
		b, err := os.ReadFile(path)
		switch {
		case err == nil:
			k, derr := base64.StdEncoding.DecodeString(string(trimNL(b)))
			if derr != nil || len(k) != 32 {
				return nil, fmt.Errorf("%s 内容非法（需 base64 的 32 字节）", path)
			}
			key = k
		case errors.Is(err, os.ErrNotExist):
			k := make([]byte, 32)
			if _, err := rand.Read(k); err != nil {
				return nil, err
			}
			if err := os.WriteFile(path, []byte(base64.StdEncoding.EncodeToString(k)+"\n"), 0o600); err != nil {
				return nil, err
			}
			key = k
		default:
			return nil, err
		}
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Keyring{aead: aead}, nil
}

// Encrypt 输出 nonce||ciphertext，可直接存 BLOB。
func (k *Keyring) Encrypt(plain []byte) ([]byte, error) {
	nonce := make([]byte, k.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return k.aead.Seal(nonce, nonce, plain, nil), nil
}

func (k *Keyring) Decrypt(blob []byte) ([]byte, error) {
	ns := k.aead.NonceSize()
	if len(blob) < ns {
		return nil, ErrKeyMissing
	}
	plain, err := k.aead.Open(nil, blob[:ns], blob[ns:], nil)
	if err != nil {
		return nil, fmt.Errorf("解密失败（主密钥不匹配？）: %w", err)
	}
	return plain, nil
}

func trimNL(b []byte) []byte {
	for len(b) > 0 && (b[len(b)-1] == '\n' || b[len(b)-1] == '\r' || b[len(b)-1] == ' ') {
		b = b[:len(b)-1]
	}
	return b
}
