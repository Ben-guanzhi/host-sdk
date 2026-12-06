package install

// T5.4 的验收：**无外网环境可装**。这里不发一个网络请求，直接把包目录交给
// 安装器；同时把 T5.2 的签名校验接进来，验「离线包 + 签名 + 白名单」整条链。

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Ben-guanzhi/host-sdk/signature"
)

// writeBundle 造一个离线包：artifact + attestation.json（Ed25519 签名）。
func writeBundle(t *testing.T, artifact []byte, payload []byte) (string, signature.Signer, signature.KeyEntry) {
	t.Helper()
	dir := t.TempDir()
	seed, pub, err := signature.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	signer, err := signature.NewSigner("publisher-a", seed)
	if err != nil {
		t.Fatal(err)
	}
	env := signer.Sign(artifact, payload)
	doc := map[string]any{
		"artifactName":    "com.bengz.ext.offline",
		"artifactVersion": "1.0.0",
		"signature": map[string]any{
			"payloadType":    env.PayloadType,
			"payload":        env.Payload,
			"signature":      env.Signature,
			"keyId":          env.KeyID,
			"algorithm":      env.Algorithm,
			"artifactDigest": env.ArtifactDigest,
		},
		"sbom":            map[string]any{"format": "spdx-2.3", "uri": "file:///sbom", "digest": Digest(payload)},
		"provenance":      map[string]any{"builderId": "ci", "sourceRepository": "x", "sourceRef": "main", "buildInvocation": "build"},
		"directoryDigest": Digest(artifact),
		"status":          "VERIFIED",
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ArtifactFile), artifact, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, AttestationFile), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return dir, *signer, signature.KeyEntry{KeyID: "publisher-a", Algorithm: signature.AlgorithmEd25519, PublicKey: base64.StdEncoding.EncodeToString(pub)}
}

func TestOfflineBundleInstallsWithoutNetwork(t *testing.T) {
	dir, signer, key := writeBundle(t, []byte("offline plugin bytes"), []byte(`{"builder":"ci"}`))
	allow, err := signature.NewAllowList([]signature.KeyEntry{key})
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := LoadBundle(dir)
	if err != nil {
		t.Fatal(err)
	}
	i, _ := newInstaller(t)
	err = i.InstallBundle(context.Background(), bundle,
		Artifact{ID: "com.bengz.ext.offline", Version: "1.0.0"},
		func(artifact []byte) error {
			alg, keyID, _, err := bundle.AttestationEnvelope()
			if err != nil {
				return err
			}
			env := signature.Envelope{Algorithm: alg, KeyID: keyID}
			// 信封原文在 attestation.json 里，这里按签名包的结构重取
			var doc struct {
				Signature signature.Envelope `json:"signature"`
			}
			if err := json.Unmarshal(bundle.Attestation, &doc); err != nil {
				return err
			}
			env = doc.Signature
			return signature.Verify(allow, env, artifact)
		})
	if err != nil {
		t.Fatalf("离线包安装失败: %v", err)
	}
	st, err := i.Current("com.bengz.ext.offline")
	if err != nil || st.Version != "1.0.0" {
		t.Fatalf("state = %+v, %v", st, err)
	}
	_ = signer
}

// 验收要求：篡改件被拒。改一个字节，整包就不该装进去。
func TestOfflineBundleRefusesTamperedArtifact(t *testing.T) {
	dir, _, key := writeBundle(t, []byte("offline plugin bytes"), []byte(`{"builder":"ci"}`))
	allow, _ := signature.NewAllowList([]signature.KeyEntry{key})
	bundle, err := LoadBundle(dir)
	if err != nil {
		t.Fatal(err)
	}
	// 直接改包里的产物字节，模拟传输/拷贝过程中被改动。
	tampered := append([]byte(nil), bundle.Artifact...)
	tampered[0] ^= 0x01
	i, _ := newInstaller(t)
	err = i.InstallBundle(context.Background(), &Bundle{Dir: dir, Attestation: bundle.Attestation, Artifact: tampered, ArtifactName: ArtifactFile},
		Artifact{ID: "x", Version: "1.0.0"},
		func(artifact []byte) error {
			var doc struct {
				Signature signature.Envelope `json:"signature"`
			}
			_ = json.Unmarshal(bundle.Attestation, &doc)
			return signature.Verify(allow, doc.Signature, artifact)
		})
	if err == nil {
		t.Fatal("被篡改的离线包装进去了")
	}
	if _, serr := i.Current("x"); serr == nil {
		t.Error("被拒的包却留下了状态")
	}
}

func TestLoadBundleShapeErrors(t *testing.T) {
	if _, err := LoadBundle(""); err == nil {
		t.Error("空目录被接受")
	}
	empty := t.TempDir()
	if _, err := LoadBundle(empty); !errors.Is(err, ErrArtifactMissing) {
		t.Errorf("没有 artifact 的包 = %v", err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ArtifactFile), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, AttestationFile), []byte(`{"signature":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadBundle(dir); err == nil {
		t.Error("没有 artifactDigest 的 attestation 被接受")
	}
}
