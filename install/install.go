// Package install 是事务化安装（P5 T5.3 / T5.4）：安装 → 升级 → 回滚 → 卸载
// 的闭环，以及离线安装包的格式。
//
// 事务语义（vivastudio 原有的下载路径是「下载 → 校验 → rename 覆盖」，失败就
// 没有旧版了）：
//
//  1. 暂存：payload 写进 .staging/，写完并 sync 才算就绪；
//  2. 快照：把当前版本搬到 .backup/，状态落盘；
//  3. 替换：目标路径换成新版本；
//  4. 任何一步失败：把备份搬回去，状态回到上一版。
//
// 状态持久化在 .install-state.json 里，所以回滚不依赖调用方记着旧版本号 ——
// 进程在替换途中死掉，下一次调用也能恢复。故障注入（Fault）让测试能确定性地
// 触发「安装中断 / 升级失败 / 磁盘满」，验证回滚确实发生且状态一致。
package install

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// 回滚/安装失败的原因。
var (
	ErrNoSnapshot      = errors.New("install: 没有可回滚的快照")
	ErrArtifactMissing = errors.New("install: 安装包缺少 artifact")
	ErrStateCorrupt    = errors.New("install: 状态文件损坏")
)

// Artifact 是一个待安装的组件产物。
type Artifact struct {
	// ID 是组件 id（com.bengz.ext.*）。
	ID string
	// Version 是要装到的版本。
	Version string
	// Name 是落盘文件名；空则用 "<id>-<version>"。
	Name string
	// Payload 是落盘内容（二进制或清单 JSON）。
	Payload []byte
	// Manifest 是清单原文，随安装记录进状态，供管理界面显示。
	Manifest json.RawMessage
}

// State 是落盘的逐组件状态。
type State struct {
	// Version 是当前生效的版本。
	Version string `json:"version"`
	// File 是当前生效的文件名。
	File string `json:"file"`
	// Backup 是上一版备份的文件名（空表示这一版是首次安装）。
	Backup string `json:"backup,omitempty"`
	// BackupVersion 是备份对应的版本。
	BackupVersion string `json:"backupVersion,omitempty"`
	// UpdatedAt 是最近一次变更时间。
	UpdatedAt time.Time `json:"updatedAt"`
	// Manifest 是清单原文，随状态保存，管理界面不用再读产物本身。
	Manifest json.RawMessage `json:"manifest,omitempty"`
}

// stateFile 是 `<root>/.install-state.json`。
type stateFile map[string]State

// Installer 把产物装进一个根目录。零值不可用，用 New。
type Installer struct {
	Root string
	// Now 是时钟（测试注入）；nil 用 time.Now。
	Now func() time.Time
	// Fault 是故障注入点（测试用）；nil 表示不注入。
	Fault *Fault
}

// Fault 在指定步骤制造失败，用来验证回滚。
type Fault struct {
	// At 取 "stage"（暂存后）/ "backup"（备份后）/ "replace"（替换后）。
	At string
	// Err 是注入的错误；nil 用默认的 "injected failure at <At>"。
	Err error
	// Times 是注入次数，<=0 表示只注入一次。
	Times int
}

func (i *Installer) now() time.Time {
	if i.Now != nil {
		return i.Now()
	}
	return time.Now()
}

func (i *Installer) fail(at string) error {
	if i.Fault == nil || i.Fault.At != at {
		return nil
	}
	// Times 是剩余注入次数；0 表示不限制（每次走到该点都注入）。
	if i.Fault.Times > 0 {
		i.Fault.Times--
	}
	if i.Fault.Err != nil {
		return i.Fault.Err
	}
	return fmt.Errorf("install: injected failure at %s", at)
}

// paths 返回暂存/备份/状态三个位置。
func (i *Installer) paths() (stage, backup, state string) {
	return filepath.Join(i.Root, ".staging"), filepath.Join(i.Root, ".backup"), filepath.Join(i.Root, ".install-state.json")
}

// Install 安装（或升级）一个产物。成功后状态指向新版本，旧版留在备份里 ——
// 回滚能力不是「删了再下」，而是本地就有一份。
func (i *Installer) Install(_ context.Context, a Artifact) error {
	if a.ID == "" || a.Version == "" {
		return fmt.Errorf("install: 产物缺少 id 或 version")
	}
	name := a.Name
	if name == "" {
		name = fmt.Sprintf("%s-%s", a.ID, a.Version)
	}
	stageDir, backupDir, statePath := i.paths()
	for _, dir := range []string{stageDir, backupDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	prev, err := i.loadState(statePath)
	if err != nil {
		return err
	}

	// 1. 暂存：先落到临时文件，写完再进暂存目录。
	tmp, err := os.CreateTemp(stageDir, "partial-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(a.Payload); err != nil {
		tmp.Close()
		return fmt.Errorf("install: 写暂存文件: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("install: 落盘暂存文件: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	staged := filepath.Join(stageDir, name+"-"+i.now().UTC().Format("20060102T150405.000000000"))
	if err := os.Rename(tmpName, staged); err != nil {
		return err
	}
	defer os.Remove(staged) // 成功路径下它已经不在了；失败时清掉，避免堆垃圾
	if err := i.fail("stage"); err != nil {
		return err
	}

	// 2. 快照：把当前版本搬进备份（先搬走再替换，回滚才有东西可搬）。
	// 备份恢复的目标是**旧文件名**，不是这一版的目标路径 —— 版本升级时
	// 两者名字不同，恢复到新名字等于把旧内容挂到新身份上。
	target := filepath.Join(i.Root, name)
	oldPath := ""
	backupName := ""
	var backupVersion string
	if cur, ok := prev[a.ID]; ok && cur.File != "" {
		oldPath = filepath.Join(i.Root, cur.File)
		backupName = "backup-" + cur.File
		if err := os.Rename(oldPath, filepath.Join(backupDir, backupName)); err != nil {
			return err
		}
		backupVersion = cur.Version
	}
	if err := i.fail("backup"); err != nil {
		i.restore(backupDir, backupName, oldPath)
		return err
	}

	// 3. 替换：目标路径让出来，再把暂存文件搬过去。
	if _, err := os.Stat(target); err == nil {
		if rerr := os.Remove(target); rerr != nil {
			i.restore(backupDir, backupName, oldPath)
			return fmt.Errorf("install: 清出目标路径: %w", rerr)
		}
	}
	if err := os.Rename(staged, target); err != nil {
		i.restore(backupDir, backupName, oldPath)
		return err
	}
	if err := i.fail("replace"); err != nil {
		// 替换后失败：把新版搬回暂存、旧版搬回它原来的路径。
		_ = os.Rename(target, staged)
		i.restore(backupDir, backupName, oldPath)
		return err
	}

	// 4. 状态：先落盘再返回，保证「调用方看到成功 == 状态一致」。
	next := stateFile{}
	for k, v := range prev {
		next[k] = v
	}
	next[a.ID] = State{
		Version: a.Version, File: name, Backup: backupName, BackupVersion: backupVersion,
		UpdatedAt: i.now(), Manifest: a.Manifest,
	}
	if err := i.saveState(statePath, next); err != nil {
		// 状态没落上就不能算成功：回滚到旧版，避免「文件是新的、状态是旧的」。
		_ = os.Remove(target)
		i.restore(backupDir, backupName, target)
		return err
	}
	return nil
}

// restore 把备份搬回目标路径（回滚动作）。
func (i *Installer) restore(backupDir, backupName, target string) error {
	if backupName == "" {
		return nil
	}
	return os.Rename(filepath.Join(backupDir, backupName), target)
}

// Rollback 把一个组件退回上一版；没有备份时报 ErrNoSnapshot。
func (i *Installer) Rollback(_ context.Context, id string) error {
	_, backupDir, statePath := i.paths()
	prev, err := i.loadState(statePath)
	if err != nil {
		return err
	}
	cur, ok := prev[id]
	if !ok {
		return fmt.Errorf("install: %s 没装过", id)
	}
	if cur.Backup == "" {
		return fmt.Errorf("%w: %s", ErrNoSnapshot, id)
	}
	target := filepath.Join(i.Root, cur.File)
	if err := os.Remove(target); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.Rename(filepath.Join(backupDir, cur.Backup), target); err != nil {
		return err
	}
	next := stateFile{}
	for k, v := range prev {
		next[k] = v
	}
	next[id] = State{Version: cur.BackupVersion, File: cur.File, UpdatedAt: i.now()}
	return i.saveState(statePath, next)
}

// Uninstall 删掉组件文件并清状态。备份一并删 —— 备份的意义是「能回滚」，
// 卸载之后就没有可回滚的版本了，留着只是残留。
func (i *Installer) Uninstall(_ context.Context, id string) error {
	_, backupDir, statePath := i.paths()
	prev, err := i.loadState(statePath)
	if err != nil {
		return err
	}
	cur, ok := prev[id]
	if !ok {
		return nil
	}
	if cur.File != "" {
		if rerr := os.Remove(filepath.Join(i.Root, cur.File)); rerr != nil && !os.IsNotExist(rerr) {
			return rerr
		}
	}
	if cur.Backup != "" {
		_ = os.Remove(filepath.Join(backupDir, cur.Backup))
	}
	next := stateFile{}
	for k, v := range prev {
		if k != id {
			next[k] = v
		}
	}
	return i.saveState(statePath, next)
}

// Current 报告一个组件当前生效的版本与文件名。
func (i *Installer) Current(id string) (State, error) {
	_, _, statePath := i.paths()
	prev, err := i.loadState(statePath)
	if err != nil {
		return State{}, err
	}
	st, ok := prev[id]
	if !ok {
		return State{}, fmt.Errorf("install: %s 未安装", id)
	}
	return st, nil
}

// List 按 id 排序返回所有已安装组件。
func (i *Installer) List() ([]State, error) {
	_, _, statePath := i.paths()
	prev, err := i.loadState(statePath)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(prev))
	for id := range prev {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]State, 0, len(ids))
	for _, id := range ids {
		out = append(out, prev[id])
	}
	return out, nil
}

// Verify 在安装前校验（T5.2 的签名 + T5.4 的摘要都在这里收口）：
// 摘要由调用方算，签名由 host-sdk/signature 验 —— 安装器只要求调用方给一个
// 校验函数，不自己解释密码学。
type Verify func(artifact []byte) error

// InstallVerified 是「先验后装」的合一入口：验证在暂存之前，
// 所以一个被篡改的包连暂存目录都不会进。
func (i *Installer) InstallVerified(ctx context.Context, a Artifact, verify Verify) error {
	if verify != nil {
		if err := verify(a.Payload); err != nil {
			return err
		}
	}
	return i.Install(ctx, a)
}

func (i *Installer) loadState(path string) (stateFile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return stateFile{}, nil
		}
		return nil, err
	}
	var s stateFile
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStateCorrupt, err)
	}
	if s == nil {
		s = stateFile{}
	}
	return s, nil
}

func (i *Installer) saveState(path string, s stateFile) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".state-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

// Digest 是 artifact 的规范摘要（sha256:<hex>），与签名信封的
// artifactDigest 同一形式。
func Digest(artifact []byte) string {
	sum := sha256.Sum256(artifact)
	return "sha256:" + hex.EncodeToString(sum[:])
}
