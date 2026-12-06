// Package aidbagent 是 ai-db-agent 的适配器（P4 T4.2）。
//
// 契约清单（workspace-spec 的 ai-db-agent-tool.json）声明 protocol=mcp，
// 因为 agent 是通过 stdio 拉起 mcp-facade 来用内核能力的
// （ai-agent-core/transport/facade-provider.js:56-95）。
//
// 但要坦白：当前可执行的那个形态是 Wails 桌面应用（desktop/），它没有对外
// 协议——MCP 面在 Node 版运行时里（127.0.0.1:3820）。所以这个适配器的探活
// 只能到"进程在不在"，MCP 握手留给 Node 形态的运行时（那时 protocol 才
// 名副其实）。这是契约与现状的差距，不是适配器偷懒。
package aidbagent

import (
	"context"
	"fmt"
	"os/exec"
	"time"

	"github.com/Ben-guanzhi/host-sdk/tools"
	"github.com/Ben-guanzhi/host-sdk/tools/protocol"
)

// ManifestJSON 是 ai-db-agent 的注册清单（与 workspace-spec 的
// schema/fixtures/extension-manifest/valid/ai-db-agent-tool.json 一致）。
const ManifestJSON = `{
  "apiVersion": "extension/v1alpha1",
  "kind": "tool",
  "metadata": {
    "id": "com.bengz.tool.ai-db-agent",
    "name": "AI DB Agent",
    "version": "0.1.0",
    "vendor": "bengz",
    "license": "Apache-2.0"
  },
  "spec": {
    "host": ">=3.2.0",
    "protocol": "mcp",
    "runtime": "process",
    "entrypoints": [
      {"type": "ai-tool-provider", "id": "ai-db-agent", "impl": "process:ai-db-agent/aidbagent-desktop.exe"}
    ],
    "permissions": ["net:mcp"],
    "uninstall": {"dataPolicy": "no-user-data", "requiresNoActiveConnection": false}
  }
}`

// Adapter 描述怎么起一个 ai-db-agent 桌面端。
type Adapter struct {
	// Path 是可执行文件；空则用清单里的相对路径。
	Path string
	// Headless 加 -headless 标志（desktop/README.md:10-13）。
	Headless bool
	// Port 是它监听的端口（Node 形态用 3820）。
	Port int
	// Alive 是"进程在不在"之外的可选探针；桌面形态留空。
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
		bin = "ai-db-agent/aidbagent-desktop.exe"
	}
	args := []string{}
	if a.Headless {
		args = append(args, "-headless")
	}
	if a.Port > 0 {
		args = append(args, "-port", fmt.Sprint(a.Port))
	}
	return exec.Command(bin, args...), nil
}

// Health 实现 tools.Adapter：桌面形态没有协议可探，只能确认进程还活着；
// 给了 Alive 时长就等这么久再看，起不来/秒退直接失败。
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
		return fmt.Errorf("ai-db-agent: 进程在探活期间退出: %w", p.Err())
	}
	if !p.Running() {
		return fmt.Errorf("ai-db-agent: 进程已退出: %w", p.Err())
	}
	return nil
}

// MCP 在 Node 形态的运行时上做一次真正的 MCP 握手（协议回归用）。
func MCP(ctx context.Context, p *tools.Process) (*protocol.MCP, error) {
	c, err := protocol.NewMCP(p)
	if err != nil {
		return nil, err
	}
	if err := c.Initialize(ctx, "tablepro-go"); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}
