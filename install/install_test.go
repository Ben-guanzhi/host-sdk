package install

// T5.3 的验收：故障注入下安装中断 / 升级失败 / 磁盘满，都要回滚且状态一致。
// 断言口径是「文件内容 + 状态」两者一致 —— 只回滚文件不留状态（或反之）都不算。

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func newInstaller(t *testing.T) (*Installer, string) {
	t.Helper()
	root := t.TempDir()
	return &Installer{Root: root}, root
}

func read(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(raw)
}

// 首次安装把文件与状态都落好。
func TestInstallCreatesFileAndState(t *testing.T) {
	i, root := newInstaller(t)
	if err := i.Install(context.Background(), Artifact{ID: "com.bengz.ext.a", Version: "1.0.0", Payload: []byte("v1")}); err != nil {
		t.Fatal(err)
	}
	st, err := i.Current("com.bengz.ext.a")
	if err != nil {
		t.Fatal(err)
	}
	if st.Version != "1.0.0" || st.Backup != "" {
		t.Errorf("state = %+v", st)
	}
	if got := read(t, filepath.Join(root, st.File)); got != "v1" {
		t.Errorf("file = %q", got)
	}
}

// 升级：旧版进备份，新版生效，回滚能回到旧版。
func TestUpgradeThenRollback(t *testing.T) {
	i, root := newInstaller(t)
	if err := i.Install(context.Background(), Artifact{ID: "a", Version: "1.0.0", Payload: []byte("v1")}); err != nil {
		t.Fatal(err)
	}
	if err := i.Install(context.Background(), Artifact{ID: "a", Version: "1.1.0", Payload: []byte("v2")}); err != nil {
		t.Fatal(err)
	}
	st, _ := i.Current("a")
	if st.Version != "1.1.0" || st.Backup == "" || st.BackupVersion != "1.0.0" {
		t.Fatalf("升级后 state = %+v", st)
	}
	if got := read(t, filepath.Join(root, st.File)); got != "v2" {
		t.Errorf("升级后文件 = %q", got)
	}
	if err := i.Rollback(context.Background(), "a"); err != nil {
		t.Fatal(err)
	}
	st, _ = i.Current("a")
	if st.Version != "1.0.0" {
		t.Errorf("回滚后 version = %s", st.Version)
	}
	if got := read(t, filepath.Join(root, st.File)); got != "v1" {
		t.Errorf("回滚后文件 = %q, want v1", got)
	}
}

// 三个注入点各测一遍：失败必须回滚到升级前的版本，且状态与文件一致。
func TestFaultInjectionRollsBack(t *testing.T) {
	for _, at := range []string{"stage", "backup", "replace"} {
		t.Run(at, func(t *testing.T) {
			i, root := newInstaller(t)
			if err := i.Install(context.Background(), Artifact{ID: "a", Version: "1.0.0", Payload: []byte("v1")}); err != nil {
				t.Fatal(err)
			}
			i.Fault = &Fault{At: at, Err: errors.New("disk full")}
			err := i.Install(context.Background(), Artifact{ID: "a", Version: "2.0.0", Payload: []byte("v2")})
			if err == nil {
				t.Fatalf("注入点 %s 没有失败", at)
			}
			st, serr := i.Current("a")
			if serr != nil {
				t.Fatalf("回滚后状态不可读: %v", serr)
			}
			if st.Version != "1.0.0" {
				t.Errorf("注入点 %s: 状态版本 = %s, want 1.0.0", at, st.Version)
			}
			if got := read(t, filepath.Join(root, st.File)); got != "v1" {
				t.Errorf("注入点 %s: 文件 = %q, want v1", at, got)
			}
			// 暂存与备份目录里不留垃圾（成功路径会清暂存；失败路径也该清）。
			stage, _, _ := i.paths()
			if entries, _ := os.ReadDir(stage); len(entries) != 0 {
				t.Errorf("注入点 %s: 暂存目录残留 %d 项", at, len(entries))
			}
		})
	}
}

// 没有备份就回滚，是明确错误而不是静默成功。
func TestRollbackWithoutBackupIsAnError(t *testing.T) {
	i, _ := newInstaller(t)
	if err := i.Install(context.Background(), Artifact{ID: "a", Version: "1.0.0", Payload: []byte("v1")}); err != nil {
		t.Fatal(err)
	}
	if err := i.Rollback(context.Background(), "a"); !errors.Is(err, ErrNoSnapshot) {
		t.Errorf("首次安装后回滚 = %v, want ErrNoSnapshot", err)
	}
}

// 卸载删文件、删备份、清状态：残留扫描的口径。
func TestUninstallLeavesNoResidue(t *testing.T) {
	i, root := newInstaller(t)
	if err := i.Install(context.Background(), Artifact{ID: "a", Version: "1.0.0", Payload: []byte("v1")}); err != nil {
		t.Fatal(err)
	}
	if err := i.Install(context.Background(), Artifact{ID: "a", Version: "1.1.0", Payload: []byte("v2")}); err != nil {
		t.Fatal(err)
	}
	if err := i.Uninstall(context.Background(), "a"); err != nil {
		t.Fatal(err)
	}
	if _, err := i.Current("a"); err == nil {
		t.Error("卸载后状态还在")
	}
	for _, pattern := range []string{"a-*", ".backup/*", ".staging/*"} {
		matches, _ := filepath.Glob(filepath.Join(root, pattern))
		if len(matches) != 0 {
			t.Errorf("卸载后残留 %v", matches)
		}
	}
}

// 「先验后装」：被篡改的包连暂存目录都不该进。
func TestInstallVerifiedRefusesBeforeStaging(t *testing.T) {
	i, _ := newInstaller(t)
	sentinel := errors.New("tampered")
	err := i.InstallVerified(context.Background(),
		Artifact{ID: "a", Version: "1.0.0", Payload: []byte("payload")},
		func([]byte) error { return sentinel })
	if !errors.Is(err, sentinel) {
		t.Fatalf("校验错误 = %v", err)
	}
	stage, _, _ := i.paths()
	if entries, _ := os.ReadDir(stage); len(entries) != 0 {
		t.Errorf("校验失败的包进了暂存: %v", entries)
	}
	if _, err := i.Current("a"); err == nil {
		t.Error("校验失败的包装进了状态")
	}
}

// 状态文件损坏要说清楚，而不是当成「没装过」继续装 —— 那会掩盖问题。
func TestCorruptStateIsAnError(t *testing.T) {
	i, root := newInstaller(t)
	if err := os.WriteFile(filepath.Join(root, ".install-state.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := i.Install(context.Background(), Artifact{ID: "a", Version: "1.0.0", Payload: []byte("v1")}); !errors.Is(err, ErrStateCorrupt) {
		t.Errorf("损坏的状态 = %v, want ErrStateCorrupt", err)
	}
}
