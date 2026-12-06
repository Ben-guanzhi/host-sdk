// Package signature 是 P5 的签名链（T5.2）：Ed25519 签名 + 来源白名单。
//
// 契约面（L0 `supply-chain-attestation.schema.json`）允许四种算法，其中
// Ed25519 是 P5 为离线分发增补的：校验只需要一把公钥，不需要 cosign 工具链、
// 在线 transparency log 或 OCI 仓库（T5.4 的内网离线安装包因此才成立）。
// 实现只用 Go 标准库 —— 契约里那句「不要发明密码学」的意思是不自造算法，
// 不是不用算法。
//
// 签名覆盖 **artifact digest + attestation payload**（契约原文），两者任一
// 被改动都校验失败。哈希证明字节，签名证明来源与发布者，两者都需要。
package signature

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// 校验失败的原因。调用方（安装器、市场）按错误种类给用户不同的说法。
var (
	ErrDigestMismatch       = errors.New("signature: artifact digest mismatch")
	ErrUnknownKey           = errors.New("signature: key id not in allow-list")
	ErrSourceNotAllowed     = errors.New("signature: source not allowed")
	ErrUnsupportedAlgorithm = errors.New("signature: unsupported algorithm")
	ErrSignatureInvalid     = errors.New("signature: signature does not verify")
	ErrMalformedEnvelope    = errors.New("signature: malformed envelope")
)

// AlgorithmEd25519 是本包实现的算法，与 L0 契约的 wire 字面量一致。
const AlgorithmEd25519 = "ED25519"

// Envelope 是签名信封，字段与 L0 契约的 signature 对象一一对应。
type Envelope struct {
	PayloadType    string `json:"payloadType"`
	Payload        string `json:"payload"`   // base64
	Signature      string `json:"signature"` // base64
	KeyID          string `json:"keyId"`
	Algorithm      string `json:"algorithm"`
	ArtifactDigest string `json:"artifactDigest"` // sha256:<hex>
}

// AllowList 是来源白名单：一组受信任的签名公钥，外加可选的来源标识。
//
// 白名单的作用不是「有公钥就能装」，而是「只有名单里的发布者能装」——
// 公钥从构建产物里带进来是不算的，必须由宿主/管理员配置。
type AllowList struct {
	keys    map[string]ed25519.PublicKey
	sources map[string]bool
}

// AllowListDocument 是落盘的白名单格式。
type AllowListDocument struct {
	// Keys 是受信任的签名公钥；KeyID 与签名信封的 keyId 对应。
	Keys []KeyEntry `json:"keys"`
	// Sources 是允许的来源标识（发布者/仓库名），空表示不额外限制。
	Sources []string `json:"sources,omitempty"`
}

// KeyEntry 一把受信任的公钥。
type KeyEntry struct {
	KeyID     string `json:"keyId"`
	Algorithm string `json:"algorithm"`
	// PublicKey 是 base64 的原始 Ed25519 公钥（32 字节）。
	PublicKey string `json:"publicKey"`
	// Source 是可选的发布者标识；给了就参与来源白名单。
	Source string `json:"source,omitempty"`
}

// NewAllowList 从条目构造白名单。算法不是 ED25519 的公钥直接拒绝 ——
// 混进一把不支持的算法会让「白名单看起来配了、实际永远验不过」。
func NewAllowList(keys []KeyEntry) (*AllowList, error) {
	l := &AllowList{keys: map[string]ed25519.PublicKey{}, sources: map[string]bool{}}
	for _, k := range keys {
		if k.Algorithm != "" && k.Algorithm != AlgorithmEd25519 {
			return nil, fmt.Errorf("%w: key %s is %s", ErrUnsupportedAlgorithm, k.KeyID, k.Algorithm)
		}
		raw, err := base64.StdEncoding.DecodeString(k.PublicKey)
		if err != nil {
			return nil, fmt.Errorf("signature: key %s: public key 不是 base64: %w", k.KeyID, err)
		}
		if len(raw) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("signature: key %s: Ed25519 公钥应为 %d 字节, 收到 %d", k.KeyID, ed25519.PublicKeySize, len(raw))
		}
		if _, dup := l.keys[k.KeyID]; dup {
			return nil, fmt.Errorf("signature: key id %s 重复", k.KeyID)
		}
		l.keys[k.KeyID] = ed25519.PublicKey(raw)
		if k.Source != "" {
			l.sources[k.Source] = true
		}
	}
	return l, nil
}

// Empty 报告白名单是否一把钥匙都没有 —— 空名单等于不给装，调用方应当拒绝。
func (l *AllowList) Empty() bool { return l == nil || len(l.keys) == 0 }

// AllowsSource 报告一个来源是否被允许；白名单没有 source 条目时不做来源限制。
func (l *AllowList) AllowsSource(source string) bool {
	if l == nil || len(l.sources) == 0 {
		return true
	}
	return l.sources[source]
}

// Lookup 取一把公钥。
func (l *AllowList) Lookup(keyID string) (ed25519.PublicKey, bool) {
	if l == nil {
		return nil, false
	}
	k, ok := l.keys[keyID]
	return k, ok
}

// Digest 是 artifact 的规范摘要形式：`sha256:<hex>`。
func Digest(artifact []byte) string {
	sum := sha256.Sum256(artifact)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// Verify 校验一个签名信封是否覆盖这份 artifact。
//
//  1. 算法必须是 ED25519（其余算法本包不实现，明确报不支持而不是放行）；
//  2. artifact 的 sha256 必须等于信封的 artifactDigest；
//  3. keyId 必须在白名单里；
//  4. 签名必须覆盖 digest + payload。
func Verify(allow *AllowList, env Envelope, artifact []byte) error {
	if env.Algorithm != AlgorithmEd25519 {
		return fmt.Errorf("%w: %q", ErrUnsupportedAlgorithm, env.Algorithm)
	}
	if !strings.HasPrefix(env.ArtifactDigest, "sha256:") || len(env.ArtifactDigest) != len("sha256:")+64 {
		return fmt.Errorf("%w: artifactDigest %q 不是 sha256:<64hex>", ErrMalformedEnvelope, env.ArtifactDigest)
	}
	if Digest(artifact) != strings.ToLower(env.ArtifactDigest) {
		return ErrDigestMismatch
	}
	key, ok := allow.Lookup(env.KeyID)
	if !ok {
		return ErrUnknownKey
	}
	payload, err := base64.StdEncoding.DecodeString(env.Payload)
	if err != nil {
		return fmt.Errorf("%w: payload 不是 base64: %v", ErrMalformedEnvelope, err)
	}
	sig, err := base64.StdEncoding.DecodeString(env.Signature)
	if err != nil {
		return fmt.Errorf("%w: signature 不是 base64: %v", ErrMalformedEnvelope, err)
	}
	msg := signedMessage(env.ArtifactDigest, payload)
	if !ed25519.Verify(key, msg, sig) {
		return ErrSignatureInvalid
	}
	return nil
}

// VerifyEnvelope 只验签名本身：签名覆盖 digest + payload。它不重新哈希
// artifact —— 调用方（如市场安装路径）已经用目录里的 sha256 核对过字节。
// 需要字节级保证时用 Verify。
func VerifyEnvelope(allow *AllowList, env Envelope) error {
	if env.Algorithm != AlgorithmEd25519 {
		return fmt.Errorf("%w: %q", ErrUnsupportedAlgorithm, env.Algorithm)
	}
	if !strings.HasPrefix(env.ArtifactDigest, "sha256:") || len(env.ArtifactDigest) != len("sha256:")+64 {
		return fmt.Errorf("%w: artifactDigest %q 不是 sha256:<64hex>", ErrMalformedEnvelope, env.ArtifactDigest)
	}
	key, ok := allow.Lookup(env.KeyID)
	if !ok {
		return ErrUnknownKey
	}
	payload, err := base64.StdEncoding.DecodeString(env.Payload)
	if err != nil {
		return fmt.Errorf("%w: payload 不是 base64: %v", ErrMalformedEnvelope, err)
	}
	sig, err := base64.StdEncoding.DecodeString(env.Signature)
	if err != nil {
		return fmt.Errorf("%w: signature 不是 base64: %v", ErrMalformedEnvelope, err)
	}
	if !ed25519.Verify(key, signedMessage(env.ArtifactDigest, payload), sig) {
		return ErrSignatureInvalid
	}
	return nil
}

// signedMessage 是签名覆盖的字节：digest 与 payload 用 NUL 分隔。
// 用分隔符而不是拼接，避免 "sha256:abc"+"def" 与 "sha256:ab"+"cdef" 撞车。
func signedMessage(digest string, payload []byte) []byte {
	return append([]byte(digest+"\x00"), payload...)
}

// Signer 用一把私钥为 artifact 生成签名信封（发布侧；离线打包时在本机做）。
type Signer struct {
	KeyID   string
	Private ed25519.PrivateKey
}

// NewSigner 从种子派生（测试与离线打包用）；生产由发布者保管私钥。
func NewSigner(keyID string, seed []byte) (*Signer, error) {
	if len(seed) != ed25519.SeedSize {
		return nil, fmt.Errorf("signature: 种子应为 %d 字节", ed25519.SeedSize)
	}
	return &Signer{KeyID: keyID, Private: ed25519.NewKeyFromSeed(seed)}, nil
}

// GenerateKey 生成一对新密钥（离线打包工具用）。
func GenerateKey() (seed []byte, pub ed25519.PublicKey, err error) {
	pubKey, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	return priv.Seed(), pubKey, nil
}

// Sign 为 artifact 生成信封。payload 是原字节（内部 base64 后入信封）。
func (s *Signer) Sign(artifact, payload []byte) Envelope {
	sig := ed25519.Sign(s.Private, signedMessage(Digest(artifact), payload))
	return Envelope{
		PayloadType:    "application/vnd.in-toto+json",
		Payload:        base64.StdEncoding.EncodeToString(payload),
		Signature:      base64.StdEncoding.EncodeToString(sig),
		KeyID:          s.KeyID,
		Algorithm:      AlgorithmEd25519,
		ArtifactDigest: Digest(artifact),
	}
}

// PublicKey 返回 base64 公钥，直接填进白名单条目。
func (s *Signer) PublicKey() string {
	return base64.StdEncoding.EncodeToString(s.Private.Public().(ed25519.PublicKey))
}
