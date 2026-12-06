// Package jdtls 是 Eclipse JDT Language Server 的适配器（P4 T4.2）。
//
// jdtls 是 JVM 程序，外面套一个 Python 启动器（bin/jdtls.py:82），说 LSP
// over stdio。它没有 HTTP 端口，所以探活只能走协议：initialize 握手
// （启动可能要几十秒，jdtls.py 的默认超时是 90s）。
//
// 注意本机现状：jdtls 目录是一个不完整的安装（缺 equinox launcher 与
// config_win，JDK 21 也不在），所以适配器能起、能握手，但跑不起来——
// 契约测试用 fake process 验的是适配器，不是这个安装。
package jdtls

import (
	"context"
	"os/exec"
	"time"

	"github.com/Ben-guanzhi/host-sdk/tools"
	"github.com/Ben-guanzhi/host-sdk/tools/protocol"
)

// ManifestJSON 是 jdtls 的注册清单。协议是 lsp（schema 允许的五种之一）。
const ManifestJSON = `{
  "apiVersion": "extension/v1alpha1",
  "kind": "tool",
  "metadata": {
    "id": "com.bengz.tool.jdtls",
    "name": "Eclipse JDT Language Server",
    "version": "1.63.0",
    "vendor": "bengz",
    "license": "EPL-2.0"
  },
  "spec": {
    "host": ">=3.2.0",
    "protocol": "lsp",
    "runtime": "process",
    "entrypoints": [
      {"type": "editor-intelligence", "id": "jdtls", "impl": "process:jdtls/bin/jdtls"}
    ],
    "permissions": ["fs:read-config"],
    "uninstall": {"dataPolicy": "no-user-data", "requiresNoActiveConnection": false}
  }
}`

// Adapter 描述怎么起一个 jdtls。
type Adapter struct {
	// Launcher 是启动器（bin/jdtls 或 bin/jdtls.bat）；空则用清单里的相对路径。
	Launcher string
	// Java 是 java 可执行文件路径；空则交给启动器自己找（JAVA_HOME / PATH）。
	Java string
	// DataDir 是 -data 工作区目录；空则不设。
	DataDir string
	// InitTimeout 是握手超时，默认 90s。
	InitTimeout time.Duration
	// Trace 收协议帧（方向 "in"/"out"），给诊断用；不需要就留空。
	Trace func(direction, text string)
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
	bin := a.Launcher
	if bin == "" {
		bin = "jdtls/bin/jdtls"
	}
	args := []string{}
	if a.Java != "" {
		args = append(args, "--java-executable", a.Java)
	}
	if a.DataDir != "" {
		args = append(args, "-data", a.DataDir)
	}
	return exec.Command(bin, args...), nil
}

// Health 实现 tools.Adapter：LSP initialize 握手。
func (a *Adapter) Health(ctx context.Context, p *tools.Process) error {
	timeout := a.InitTimeout
	if timeout <= 0 {
		timeout = 90 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c, err := protocol.NewLSP(p, a.Trace)
	if err != nil {
		return err
	}
	defer c.Close()
	return c.Initialize(ctx, "file:///")
}

// Shutdown 走 LSP 的标准收尾（shutdown → exit）。
func (a *Adapter) Shutdown(p *tools.Process) {
	c, err := protocol.NewLSP(p, nil)
	if err != nil {
		return
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c.Shutdown(ctx)
}
