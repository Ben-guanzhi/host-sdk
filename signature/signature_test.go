package signature

// T5.2 的验收核心：**篡改件被拒**。这里把四种攻击各测一遍 ——
// 改字节、换 key、换算法、改摘要 —— 加上白名单与信封格式的错误路径。

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"
)

func newKey(t *testing.T, keyID, source string) (Signer, KeyEntry) {
	t.Helper()
	seed, pub, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewSigner(keyID, seed)
	if err != nil {
		t.Fatal(err)
	}
	return *s, KeyEntry{KeyID: keyID, Algorithm: AlgorithmEd25519, PublicKey: base64.StdEncoding.EncodeToString(pub), Source: source}
}

func TestVerifyAcceptsASignedArtifact(t *testing.T) {
	signer, key := newKey(t, "publisher-a", "vivastudio")
	allow, err := NewAllowList([]KeyEntry{key})
	if err != nil {
		t.Fatal(err)
	}
	artifact := []byte("plugin binary bytes")
	env := signer.Sign(artifact, []byte(`{"builder":"ci"}`))
	if err := Verify(allow, env, artifact); err != nil {
		t.Fatalf("合法签名被拒: %v", err)
	}
}

// 验收要求：签名覆盖的字节被改动即拒绝。
func TestVerifyRefusesTamperedArtifact(t *testing.T) {
	signer, key := newKey(t, "publisher-a", "vivastudio")
	allow, _ := NewAllowList([]KeyEntry{key})
	artifact := []byte("plugin binary bytes")
	env := signer.Sign(artifact, []byte(`{"builder":"ci"}`))

	tampered := append([]byte(nil), artifact...)
	tampered[len(tampered)-1] ^= 0x01
	if err := Verify(allow, env, tampered); !errors.Is(err, ErrDigestMismatch) {
		t.Fatalf("篡改后的 artifact 被接受了: %v", err)
	}
}

// 改 attestation payload（签名覆盖的一部分）同样要失败。
func TestVerifyRefusesTamperedPayload(t *testing.T) {
	signer, key := newKey(t, "publisher-a", "vivastudio")
	allow, _ := NewAllowList([]KeyEntry{key})
	artifact := []byte("bytes")
	env := signer.Sign(artifact, []byte(`{"builder":"ci"}`))
	env.Payload = base64.StdEncoding.EncodeToString([]byte(`{"builder":"evil"}`))
	if err := Verify(allow, env, artifact); !errors.Is(err, ErrSignatureInvalid) {
		t.Fatalf("改 payload 后仍通过: %v", err)
	}
}

func TestVerifyRefusesUnknownKeyAndWrongAlgorithm(t *testing.T) {
	signer, key := newKey(t, "publisher-a", "vivastudio")
	allow, _ := NewAllowList([]KeyEntry{key})

	if err := Verify(allow, signer.Sign([]byte("x"), nil), []byte("x")); err != nil {
		t.Fatalf("基线: %v", err)
	}
	env := signer.Sign([]byte("x"), nil)
	env.KeyID = "someone-else"
	if err := Verify(allow, env, []byte("x")); !errors.Is(err, ErrUnknownKey) {
		t.Errorf("白名单外的 key = %v", err)
	}
	env = signer.Sign([]byte("x"), nil)
	env.Algorithm = "COSIGN_ECDSA_P256"
	if err := Verify(allow, env, []byte("x")); !errors.Is(err, ErrUnsupportedAlgorithm) {
		t.Errorf("未实现的算法 = %v", err)
	}
	env = signer.Sign([]byte("x"), nil)
	env.ArtifactDigest = "sha256:" + strings.Repeat("0", 64)
	if err := Verify(allow, env, []byte("x")); !errors.Is(err, ErrDigestMismatch) {
		t.Errorf("伪造摘要 = %v", err)
	}
	env = signer.Sign([]byte("x"), nil)
	env.Signature = base64.StdEncoding.EncodeToString([]byte("not a signature"))
	if err := Verify(allow, env, []byte("x")); !errors.Is(err, ErrSignatureInvalid) {
		t.Errorf("坏签名 = %v", err)
	}
}

// 空白的名单等于不给装 —— 调用方应当靠 Empty 提前拒绝。
func TestEmptyAllowList(t *testing.T) {
	l := &AllowList{}
	if !l.Empty() {
		t.Error("nil 白名单不算空")
	}
	// 用一把合法签名的信封去撞空名单：报的应该是「key 不在名单」，不是格式错误。
	signer, _ := newKey(t, "publisher-a", "")
	allow, err := NewAllowList(nil)
	if err != nil {
		t.Fatal(err)
	}
	if !allow.Empty() {
		t.Error("没有 key 的白名单不算空")
	}
	env := signer.Sign([]byte("x"), nil)
	if err := Verify(allow, env, []byte("x")); !errors.Is(err, ErrUnknownKey) {
		t.Errorf("空名单 = %v", err)
	}
}

func TestAllowListRejectsUnsupportedKeys(t *testing.T) {
	if _, err := NewAllowList([]KeyEntry{{KeyID: "k", Algorithm: "COSIGN_RSA_PSS", PublicKey: "x"}}); !errors.Is(err, ErrUnsupportedAlgorithm) {
		t.Errorf("不支持的算法进了白名单: %v", err)
	}
	if _, err := NewAllowList([]KeyEntry{{KeyID: "k", PublicKey: base64.StdEncoding.EncodeToString([]byte("short"))}}); err == nil {
		t.Error("长度不对的公钥被接受")
	}
	_, err := NewAllowList([]KeyEntry{{KeyID: "k", PublicKey: base64.StdEncoding.EncodeToString(make([]byte, 32))}, {KeyID: "k", PublicKey: base64.StdEncoding.EncodeToString(make([]byte, 32))}})
	if err == nil || !strings.Contains(err.Error(), "重复") {
		t.Errorf("重复 key id = %v", err)
	}
}

// 来源白名单：名单里有 source 条目时，不在名单里的来源要被拒。
func TestSourceAllowList(t *testing.T) {
	_, key := newKey(t, "publisher-a", "vivastudio")
	allow, _ := NewAllowList([]KeyEntry{key})
	if !allow.AllowsSource("vivastudio") || allow.AllowsSource("evil-mirror") {
		t.Error("来源白名单判断反了")
	}
	// 没有 source 条目时不做来源限制（key 白名单仍是硬约束）。
	open, _ := NewAllowList([]KeyEntry{{KeyID: key.KeyID, PublicKey: key.PublicKey}})
	if !open.AllowsSource("anything") {
		t.Error("没有 source 条目却限制了来源")
	}
}

// 信封格式错误要走 Malformed 而不是 panic。
func TestMalformedEnvelope(t *testing.T) {
	signer, key := newKey(t, "k", "")
	allow, _ := NewAllowList([]KeyEntry{key})
	env := signer.Sign([]byte("x"), nil)
	env.ArtifactDigest = "md5:abc"
	if err := Verify(allow, env, []byte("x")); !errors.Is(err, ErrMalformedEnvelope) {
		t.Errorf("坏摘要格式 = %v", err)
	}
	env = signer.Sign([]byte("x"), nil)
	env.Payload = "!!!not base64!!!"
	if err := Verify(allow, env, []byte("x")); !errors.Is(err, ErrMalformedEnvelope) {
		t.Errorf("坏 payload = %v", err)
	}
}
