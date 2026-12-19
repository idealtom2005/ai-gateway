package secret

import (
	"bytes"
	"testing"
)

func TestBox(t *testing.T) {
	box, _ := NewBox(bytes.Repeat([]byte{1}, 32))
	a, b := box.Seal("sk-test"), box.Seal("sk-test")
	if bytes.Equal(a, b) {
		t.Error("同一个密钥加密两次结果不该一样")
	}
	if got, err := box.Open(a); err != nil || got != "sk-test" {
		t.Errorf("解密得到 %q %v", got, err)
	}
	a[len(a)-1] ^= 1
	if _, err := box.Open(a); err == nil {
		t.Error("密文被改过应该解不开")
	}
	other, _ := NewBox(bytes.Repeat([]byte{2}, 32))
	if _, err := other.Open(b); err == nil {
		t.Error("换了主密钥应该解不开")
	}
}
