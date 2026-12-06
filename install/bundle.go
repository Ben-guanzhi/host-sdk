package install

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// 离线安装包的布局（T5.4）：
//
//	<bundle>/
//	  artifact          # 组件产物（二进制或清单），单文件
//	  attestation.json  # L0 supply-chain-attestation.schema.json 的 AttestationBundle
//
// 这个格式是刻意的朴素：一个目录、两个文件、一个约定。内网用共享盘/U 盘/helm
// 随便什么方式搬进来，安装器不需要网络、不需要仓库、不需要额外的索引服务。
const (
	// ArtifactFile 是包里产物的固定文件名。
	ArtifactFile = "artifact"
	// AttestationFile 是包里 attestation 的固定文件名。
	AttestationFile = "attestation.json"
)

// Bundle 是一个离线安装包。
type Bundle struct {
	// Dir 是包目录。
	Dir string
	// Attestation 是 attestation.json 的原文（L0 AttestationBundle）。
	Attestation json.RawMessage
	// Artifact 是产物字节。
	Artifact []byte
	// ArtifactName 是产物在包里的文件名（当前固定 artifact）。
	ArtifactName string
}

// LoadBundle 读一个离线包并校验它的形状：产物必须在，摘要字段必须能解析。
// 它不做密码学校验 —— 那是 Verify 的事，由调用方按自己的白名单注入。
func LoadBundle(dir string) (*Bundle, error) {
	if dir == "" {
		return nil, fmt.Errorf("install: 离线包目录为空")
	}
	artifact, err := os.ReadFile(filepath.Join(dir, ArtifactFile))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("%w: %s", ErrArtifactMissing, filepath.Join(dir, ArtifactFile))
		}
		return nil, err
	}
	raw, err := os.ReadFile(filepath.Join(dir, AttestationFile))
	if err != nil {
		return nil, fmt.Errorf("install: 读 %s: %w", AttestationFile, err)
	}
	var doc struct {
		Signature struct {
			Algorithm      string `json:"algorithm"`
			ArtifactDigest string `json:"artifactDigest"`
		} `json:"signature"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("install: %s 不是合法 JSON: %w", AttestationFile, err)
	}
	if doc.Signature.ArtifactDigest == "" {
		return nil, fmt.Errorf("install: %s 没有 signature.artifactDigest", AttestationFile)
	}
	return &Bundle{Dir: dir, Attestation: raw, Artifact: artifact, ArtifactName: ArtifactFile}, nil
}

// AttestationEnvelope 返回 attestation 里的签名信封字段（给签名校验用）。
func (b *Bundle) AttestationEnvelope() (algorithm, keyID, digest string, err error) {
	var doc struct {
		Signature struct {
			Algorithm      string `json:"algorithm"`
			KeyID          string `json:"keyId"`
			ArtifactDigest string `json:"artifactDigest"`
		} `json:"signature"`
	}
	if err := json.Unmarshal(b.Attestation, &doc); err != nil {
		return "", "", "", err
	}
	return doc.Signature.Algorithm, doc.Signature.KeyID, doc.Signature.ArtifactDigest, nil
}

// InstallBundle 是离线安装的入口：先验（签名 + 摘要），再事务化安装。
// 校验由调用方给 —— 通常是 host-sdk/signature 的 Ed25519 校验加来源白名单。
func (i *Installer) InstallBundle(ctx context.Context, b *Bundle, a Artifact, verify Verify) error {
	if b == nil || len(b.Artifact) == 0 {
		return ErrArtifactMissing
	}
	if verify != nil {
		if err := verify(b.Artifact); err != nil {
			return err
		}
	}
	payload := a
	payload.Payload = b.Artifact
	return i.Install(ctx, payload)
}
