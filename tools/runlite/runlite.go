// Package runlite 是 runlite 的适配器（P4 T4.2）。
//
// runlite 是一个 Go 编写的 Spring Boot 守护进程：HTTP/JSON API 绑在
// 127.0.0.1（internal/api/api.go:216），除 /api/health 之外都要
// X-Runlite-Token 头（api.go:168-180）。它自带一个 internal 的 HTTP 客户端，
// 但 internal 包只能被 runlite 模块自己 import，所以这里只带协议客户端，
// 不复制它的代码——D5 要求工具的知识在适配器里，不是在宿主体里。
package runlite

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os/exec"
	"strconv"
	"time"

	"github.com/Ben-guanzhi/host-sdk/tools"
	"github.com/Ben-guanzhi/host-sdk/tools/protocol"
)

// DefaultPort 是 runlite 的默认端口（internal/daemon/daemon.go:22）。
const DefaultPort = 47613

// ManifestJSON 是 runlite 的注册清单（与 workspace-spec 的
// schema/fixtures/extension-manifest/valid/runlite-tool.json 一致）。
const ManifestJSON = `{
  "apiVersion": "extension/v1alpha1",
  "kind": "tool",
  "metadata": {
    "id": "com.bengz.tool.runlite",
    "name": "Runlite",
    "version": "1.4.2",
    "vendor": "bengz",
    "license": "Apache-2.0"
  },
  "spec": {
    "host": ">=3.2.0 <5.0.0",
    "protocol": "http-json",
    "runtime": "process",
    "entrypoints": [
      {"type": "sql-action", "id": "runlite", "impl": "process:runlite/runlite.exe"}
    ],
    "uninstall": {"dataPolicy": "no-user-data", "requiresNoActiveConnection": false}
  }
}`

// Adapter 描述怎么起一个 runlite。
type Adapter struct {
	// Path 是可执行文件路径；空则用清单里的相对路径（相对 root）。
	Path string
	// Port 是守护进程端口；0 用 DefaultPort。
	Port int
	// Token 是 API token；健康检查不需要它，其它调用需要。
	Token string
}

// Manifest 实现 tools.Adapter。
func (a *Adapter) Manifest() *tools.Manifest {
	m, err := tools.LoadManifest([]byte(ManifestJSON))
	if err != nil {
		panic(err) // 清单是常量，编译期就该是对的
	}
	return m
}

// Command 实现 tools.Adapter：`runlite daemon exec`（cmd/runlite/daemon.go:56）。
func (a *Adapter) Command(_ context.Context, root string) (*exec.Cmd, error) {
	bin := a.Path
	if bin == "" {
		bin = "runlite/runlite.exe"
	}
	port := a.Port
	if port == 0 {
		port = DefaultPort
	}
	cmd := exec.Command(bin, "daemon", "exec")
	cmd.Env = append(cmd.Environ(), "RUNLITE_PORT="+strconv.Itoa(port))
	if a.Token != "" {
		cmd.Env = append(cmd.Environ(), "RUNLITE_TOKEN="+a.Token)
	}
	return cmd, nil
}

// Health 实现 tools.Adapter：GET /api/health（api.go:267，不需要 token）。
func (a *Adapter) Health(ctx context.Context, _ *tools.Process) error {
	port := a.Port
	if port == 0 {
		port = DefaultPort
	}
	c := protocol.NewHTTPJSON(fmt.Sprintf("http://127.0.0.1:%d", port), "", "", 10*time.Second)
	raw, err := c.Wait(ctx, "/api/health", 30*time.Second)
	if err != nil {
		return err
	}
	var res struct {
		OK bool `json:"ok"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return fmt.Errorf("runlite: /api/health 返回不是 JSON: %w", err)
	}
	if !res.OK {
		return fmt.Errorf("runlite: /api/health 报 ok=false")
	}
	return nil
}

// FreePort 找一个空闲的 loopback 端口。多个工具各自要端口时用它，避免写死
// 端口撞上。
func FreePort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port, nil
}
