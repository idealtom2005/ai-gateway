// Package secret 管两种密钥，存法不一样：
//   - 应用密钥（我们发给别人的）：只要能核对，存 SHA-256 哈希，谁也还原不出来
//   - 上游 API 密钥（别人发给我们的）：转发时要用原文，只能加密存，用的时候解密
package secret

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
)

// NewAppKey 生成一个应用密钥。32 字节随机数猜不出来，所以哈希用快的 SHA-256 就够；
// 密码才需要 bcrypt 这种故意很慢的哈希，因为人起的密码能被猜。
func NewAppKey() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return "gw-" + base64.RawURLEncoding.EncodeToString(b)
}

func Hash(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

func Tail(key string) string {
	if len(key) < 12 {
		return "" // 太短的密钥露 4 位就露太多了
	}
	return key[len(key)-4:]
}

// Box 用 AES-256-GCM 加解密。GCM 除了加密还带校验：密文被改过，解密会直接报错。
type Box struct{ aead cipher.AEAD }

func NewBox(masterKey []byte) (*Box, error) {
	block, err := aes.NewCipher(masterKey)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Box{aead}, nil
}

// Seal 返回 随机数 + 密文。随机数（nonce）每次都不同，同一个密钥加密两次结果也不一样；它不用保密，跟密文放一起。
func (b *Box) Seal(plain string) []byte {
	nonce := make([]byte, b.aead.NonceSize())
	_, _ = rand.Read(nonce)
	return b.aead.Seal(nonce, nonce, []byte(plain), nil)
}

func (b *Box) Open(data []byte) (string, error) {
	n := b.aead.NonceSize()
	if len(data) < n {
		return "", errors.New("密文太短")
	}
	plain, err := b.aead.Open(nil, data[:n], data[n:], nil)
	if err != nil {
		return "", errors.New("解密失败：MASTER_KEY 换过，或数据被改过")
	}
	return string(plain), nil
}
