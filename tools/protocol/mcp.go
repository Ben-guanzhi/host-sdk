package protocol

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Ben-guanzhi/host-sdk/tools"
)

// MCP 协议版本。mcp-facade 与 runlite 的 MCP 面都声明 2024-11-05。
const MCPProtocolVersion = "2024-11-05"

// MCP 是 MCP over stdio 的最小客户端：一行一个 JSON-RPC 2.0 消息。
//
// 与 LSP 一样走进程句柄：写用 Stdin()，读订阅原始字节块再自己切行。
// 响应按 id 对账，通知（没有 id）跳过。
type MCP struct {
	p      *tools.Process
	chunks <-chan []byte
	cancel func()
	buf    []byte
}

// NewMCP 绑定一个进程。
func NewMCP(p *tools.Process) (*MCP, error) {
	chunks, cancel := p.SubscribeRaw()
	return &MCP{p: p, chunks: chunks, cancel: cancel}, nil
}

// Close 退订输出流。
func (c *MCP) Close() { c.cancel() }

// ReadLine 返回下一行非空输出（协议帧或工具自己打的日志）。
func (c *MCP) ReadLine(ctx context.Context) (string, error) {
	for {
		if i := bytes.IndexByte(c.buf, '\n'); i >= 0 {
			line := strings.TrimRight(string(c.buf[:i]), "\r")
			c.buf = c.buf[i+1:]
			if strings.TrimSpace(line) == "" {
				continue
			}
			return line, nil
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case b, ok := <-c.chunks:
			if !ok {
				return "", fmt.Errorf("mcp: output closed")
			}
			c.buf = append(c.buf, b...)
		}
	}
}

// call 发一个请求并等同 id 的响应。
func (c *MCP) call(ctx context.Context, id int64, method string, params any) (json.RawMessage, error) {
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	if err != nil {
		return nil, err
	}
	if _, err := fmt.Fprintf(c.p.Stdin(), "%s\n", body); err != nil {
		return nil, fmt.Errorf("mcp: write: %w", err)
	}
	for {
		line, err := c.ReadLine(ctx)
		if err != nil {
			return nil, err
		}
		var msg struct {
			ID     int64           `json:"id"`
			Error  *map[string]any `json:"error"`
			Result json.RawMessage `json:"result"`
		}
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			continue // 工具自己打的日志行，不是协议帧
		}
		if msg.ID != id {
			continue
		}
		if msg.Error != nil {
			return nil, fmt.Errorf("mcp: %s failed: %v", method, *msg.Error)
		}
		return msg.Result, nil
	}
}

// notify 发一个没有 id 的通知。
func (c *MCP) notify(method string, params any) error {
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(c.p.Stdin(), "%s\n", body)
	return err
}

// Initialize 做 MCP 握手：initialize → initialized 通知。
func (c *MCP) Initialize(ctx context.Context, clientName string) error {
	if clientName == "" {
		clientName = "tablepro-go"
	}
	res, err := c.call(ctx, 1, "initialize", map[string]any{
		"protocolVersion": MCPProtocolVersion,
		"clientInfo":      map[string]any{"name": clientName, "version": "1.0.0"},
		"capabilities":    map[string]any{},
	})
	if err != nil {
		return err
	}
	var info struct {
		ProtocolVersion string `json:"protocolVersion"`
		ServerInfo      struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"serverInfo"`
	}
	if err := json.Unmarshal(res, &info); err != nil {
		return fmt.Errorf("mcp: decode initialize result: %w", err)
	}
	if err := c.notify("notifications/initialized", map[string]any{}); err != nil {
		return err
	}
	return nil
}

// ToolDescriptor 是 tools/list 返回的一项。
type ToolDescriptor struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

// ToolsList 返回工具目录。
func (c *MCP) ToolsList(ctx context.Context) ([]ToolDescriptor, error) {
	res, err := c.call(ctx, 2, "tools/list", map[string]any{})
	if err != nil {
		return nil, err
	}
	var out struct {
		Tools []ToolDescriptor `json:"tools"`
	}
	if err := json.Unmarshal(res, &out); err != nil {
		return nil, fmt.Errorf("mcp: decode tools/list: %w", err)
	}
	return out.Tools, nil
}

// CallTool 调一个工具，返回它的结构化内容。
func (c *MCP) CallTool(ctx context.Context, name string, args map[string]any) (json.RawMessage, error) {
	if args == nil {
		args = map[string]any{}
	}
	return c.call(ctx, 3, "tools/call", map[string]any{"name": name, "arguments": args})
}
