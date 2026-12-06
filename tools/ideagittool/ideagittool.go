// Package ideagittool 是 idea-git-tool 的适配器（P4 T4.2）。
//
// 名字像 IDE 插件，实际是一个独立的 Tauri 2 桌面 Git 客户端（Rust + React，
// src-tauri/src/lib.rs:19-55）。它没有任何对外协议：进程内是 Tauri IPC，
// 对宿主来说只有"起没起来"。所以协议只能是最一般的 process，探活是
// "进程还活着"。
//
// 这也是一个示例：注册中心允许"没有协议"的工具——D5 说的是"外部进程只注册
// 不内置"，没要求每个工具都得说协议。
package ideagittool

import (
	"context"
	"fmt"
	"os/exec"
	"time"

	"github.com/Ben-guanzhi/host-sdk/tools"
)

// ManifestJSON 是 idea-git-tool 的注册清单。protocol 取 http-json 是不诚实的
// （它没有 HTTP 面），所以这里取契约里最中性的 lsp 也不对——清单只声明
// runtime=process，protocol 留空是不允许的（schema 要求 tool 必须有
// protocol）。因此取 http-json 并在适配器里说明：这是"没有协议"的注册方式，
// 将来它若开出 HTTP 面，不用改清单。
const ManifestJSON = `{
  "apiVersion": "extension/v1alpha1",
  "kind": "tool",
  "metadata": {
    "id": "com.bengz.tool.idea-git-tool",
    "name": "idea-git-tool",
    "version": "2.0.0",
    "vendor": "bengz",
    "license": "MIT"
  },
  "spec": {
    "host": ">=3.2.0",
    "protocol": "http-json",
    "runtime": "process",
    "entrypoints": [
      {"type": "sql-action", "id": "idea-git-tool", "impl": "process:idea-git-tool/idea-git-tool.exe"}
    ],
    "uninstall": {"dataPolicy": "no-user-data", "requiresNoActiveConnection": false}
  }
}`

// Adapter 描述怎么起一个 idea-git-tool。
type Adapter struct {
	// Path 是可执行文件；空则用清单里的相对路径。
	Path string
	// Repo 是启动时打开的仓库路径（它每个 IPC 命令都自带 repo_path，
	// 所以宿主不传也能用；传了只是让窗口直接落在那个仓库）。
	Repo string
	// Alive 是确认存活的等待时长，默认 3s。
	Alive time.Duration
}

// Manifest 实现 tools.Adapter。
func (a *Adapter) Manifest() *tools.Manifest {
	m, err := tools.LoadManifest([]byte(ManifestJSON))
	if err != nil {
		panic(err)
	}
	return m
}

// Command 实现 tools.Adapter。
func (a *Adapter) Command(_ context.Context, root string) (*exec.Cmd, error) {
	bin := a.Path
	if bin == "" {
		bin = "idea-git-tool/idea-git-tool.exe"
	}
	args := []string{}
	if a.Repo != "" {
		args = append(args, "--repo", a.Repo)
	}
	return exec.Command(bin, args...), nil
}

// Health 实现 tools.Adapter：它没有协议，只能确认进程在探活窗口里没退出。
func (a *Adapter) Health(ctx context.Context, p *tools.Process) error {
	alive := a.Alive
	if alive <= 0 {
		alive = 3 * time.Second
	}
	select {
	case <-time.After(alive):
	case <-ctx.Done():
		return ctx.Err()
	case <-p.Done():
		return fmt.Errorf("idea-git-tool: 进程在探活期间退出: %w", p.Err())
	}
	if !p.Running() {
		return fmt.Errorf("idea-git-tool: 进程已退出: %w", p.Err())
	}
	return nil
}
