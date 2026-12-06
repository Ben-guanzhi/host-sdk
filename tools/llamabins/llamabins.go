// Package llamabins 是本地推理二进制（llama.cpp）的适配器（P4 T4.2）。
//
// llama-bins 是一堆预编译的 Windows x64 二进制，没有源码：服务入口是
// llama-server.exe（cpu\ 与 vulkan\ 各一份）。它说 OpenAI 兼容的 HTTP，
// 必须显式 --host 127.0.0.1 才只绑回环。探活走 GET /health，成功是
// {"status":"ok"}（见 ai-db-agent/desktop/llamaserver.go:345-368）。
package llamabins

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

// ManifestJSON 是 llama-bins 的注册清单。
const ManifestJSON = `{
  "apiVersion": "extension/v1alpha1",
  "kind": "tool",
  "metadata": {
    "id": "com.bengz.tool.llama-bins",
    "name": "llama.cpp 本地推理",
    "version": "0.0.0-b12547",
    "vendor": "bengz",
    "license": "MIT"
  },
  "spec": {
    "host": ">=3.2.0",
    "protocol": "http-json",
    "runtime": "process",
    "entrypoints": [
      {"type": "ai-tool-provider", "id": "llama-bins", "impl": "process:llama-bins/cpu/llama-server.exe"}
    ],
    "permissions": ["net:general"],
    "uninstall": {"dataPolicy": "no-user-data", "requiresNoActiveConnection": false}
  }
}`

// Adapter 描述怎么起一个 llama-server。
type Adapter struct {
	// BinDir 是二进制目录（cpu 或 vulkan）；空则用清单里的相对路径。
	BinDir string
	// Model 是 .gguf 模型路径，必须给。
	Model string
	// Port 是监听端口；0 让适配器自己找一个空闲的。
	Port int
	// GPULayers 是 -ngl；0 表示纯 CPU。
	GPULayers int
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
	if a.Model == "" {
		return nil, fmt.Errorf("llama-bins: Model 不能为空")
	}
	port := a.Port
	if port == 0 {
		free, err := FreePort()
		if err != nil {
			return nil, err
		}
		port = free
	}
	bin := a.BinDir
	if bin == "" {
		bin = "llama-bins/cpu/llama-server.exe"
	}
	args := []string{
		"--model", a.Model,
		"--host", "127.0.0.1",
		"--port", strconv.Itoa(port),
		"--ctx-size", "4096",
		"--no-webui",
		"--jinja",
	}
	if a.GPULayers > 0 {
		args = append(args, "-ngl", strconv.Itoa(a.GPULayers))
	}
	return exec.Command(bin, args...), nil
}

// Health 实现 tools.Adapter：GET /health。
func (a *Adapter) Health(ctx context.Context, _ *tools.Process) error {
	port := a.Port
	if port == 0 {
		free, err := FreePort()
		if err != nil {
			return err
		}
		port = free
	}
	c := protocol.NewHTTPJSON(fmt.Sprintf("http://127.0.0.1:%d", port), "", "", 10*time.Second)
	raw, err := c.Wait(ctx, "/health", 120*time.Second)
	if err != nil {
		return err
	}
	var res struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return fmt.Errorf("llama-bins: /health 返回不是 JSON: %w", err)
	}
	if res.Status != "ok" {
		return fmt.Errorf("llama-bins: /health 报 status=%q", res.Status)
	}
	return nil
}

// FreePort 找一个空闲的 loopback 端口。
func FreePort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port, nil
}
