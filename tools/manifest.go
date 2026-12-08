// Package tools 是外部工具注册中心（ADR-001 D5、路线图 P4 T4.1）。
//
// D5 的裁定是「外部工具只注册不内置」：runlite / ai-db-agent / jdtls /
// llama-bins / idea-git-tool 永远是独立进程，宿主只持有 manifest 与生命周期
// 管理，不内置它们的功能代码。因此本包只做三件事：
//
//  1. 读取并校验 kind=tool 的清单（复用 workspace-spec 的 manifest 契约）；
//  2. 管这些进程的生命周期（启停、健康检查、日志汇聚、优雅停止）；
//  3. 按清单声明的协议（mcp / lsp / http-json）与它们对话。
//
// 它不认识任何一个具体的工具——每个工具的知识（怎么起、怎么探活、日志怎么读）
// 由自己的 Adapter 提供（tools 包的子包）。宿主产品不得 import 本包：
// 这是「只注册不内置」的另一半（见 tools_claims_test.go）。
package tools

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Ben-guanzhi/host-sdk/internal/manifest"
	"github.com/Ben-guanzhi/workspace-spec/gen/go/spec"
)

// Protocol 是工具线上协议的归一形式，取值与 manifest 的 spec.protocol 一致。
type Protocol string

const (
	ProtocolHTTPJSON Protocol = "http-json"
	ProtocolMCP      Protocol = "mcp"
	ProtocolLSP      Protocol = "lsp"
	ProtocolPluginV2 Protocol = "plugin/v2"
	ProtocolPluginV3 Protocol = "plugin/v3"
)

// Manifest 是一个 kind=tool 的可选件清单。
type Manifest struct {
	raw *spec.ExtensionManifest
}

// LoadManifest 校验并解析一份工具清单。复用中性清单层（internal/manifest）做
// 契约校验（同一份 schema、同一套枚举表），再补上本包自己的两条约束：
// kind 必须是 tool，runtime 必须是 process——扩展与插件不是外部工具。
func LoadManifest(data []byte) (*Manifest, error) {
	m, err := manifest.LoadManifest(data)
	if err != nil {
		return nil, err
	}
	if m.Kind != spec.EXTENSION_KIND_TOOL {
		return nil, fmt.Errorf("tools: manifest %s is kind %s, want tool", m.Metadata.Id, spec.ExtensionKind_name[int32(m.Kind)])
	}
	if m.Spec.Runtime != spec.EXTENSION_RUNTIME_PROCESS {
		return nil, fmt.Errorf("tools: manifest %s is runtime %s, want process", m.Metadata.Id, spec.ExtensionRuntime_name[int32(m.Spec.Runtime)])
	}
	return &Manifest{raw: m}, nil
}

// Raw 返回生成的清单类型，供需要完整字段的调用方使用。
func (m *Manifest) Raw() *spec.ExtensionManifest { return m.raw }

func (m *Manifest) ID() string      { return m.raw.Metadata.Id }
func (m *Manifest) Name() string    { return m.raw.Metadata.Name }
func (m *Manifest) Version() string { return m.raw.Metadata.Version }

// Protocol 返回清单声明的线上协议。
func (m *Manifest) Protocol() Protocol {
	switch m.raw.Spec.Host.Protocol {
	case spec.EXTENSION_PROTOCOL_MCP:
		return ProtocolMCP
	case spec.EXTENSION_PROTOCOL_LSP:
		return ProtocolLSP
	case spec.EXTENSION_PROTOCOL_HTTP_JSON:
		return ProtocolHTTPJSON
	case spec.EXTENSION_PROTOCOL_PLUGIN_V2:
		return ProtocolPluginV2
	case spec.EXTENSION_PROTOCOL_PLUGIN_V3:
		return ProtocolPluginV3
	default:
		return Protocol("")
	}
}

// Entrypoint 返回第一个 entrypoint：工具清单只有一个，它的 impl 是
// "process:<可执行文件，相对包根>"。
func (m *Manifest) Entrypoint() (id, impl string, err error) {
	if len(m.raw.Spec.Entrypoints) == 0 {
		return "", "", fmt.Errorf("tools: manifest %s has no entrypoint", m.ID())
	}
	e := m.raw.Spec.Entrypoints[0]
	return e.Id, e.Impl, nil
}

// Command 是 impl 里 "process:" 之后的部分——可执行文件的相对路径。
func (m *Manifest) Command() (string, error) {
	_, impl, err := m.Entrypoint()
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(impl, "process:") {
		return "", fmt.Errorf("tools: manifest %s entrypoint impl %q is not a process", m.ID(), impl)
	}
	return strings.TrimPrefix(impl, "process:"), nil
}

// JSON 返回清单原文，供注册表持久化（注册中心不解释它，只存它）。
func (m *Manifest) JSON() json.RawMessage {
	raw, _ := json.Marshal(m.raw)
	return raw
}
