package protocol

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/Ben-guanzhi/host-sdk/tools"
)

// LSP 是 LSP over stdio 的最小客户端：Content-Length 帧 + JSON-RPC。
//
// 输入输出都走工具的进程句柄：写请求用 Stdin()，读响应订阅原始字节块
// （消息正文不以换行结尾，按行读会串帧）。jdtls 是 JDK 程序、启动要几十秒，
// 所以 Initialize 的超时由调用方给。
type LSP struct {
	p      *tools.Process
	chunks <-chan []byte
	cancel func()
	buf    []byte
	trace  func(direction, text string)
}

// NewLSP 绑定一个进程。调用方负责先把进程起起来。
func NewLSP(p *tools.Process, trace func(direction, text string)) (*LSP, error) {
	chunks, cancel := p.SubscribeRaw()
	return &LSP{p: p, chunks: chunks, cancel: cancel, trace: trace}, nil
}

// Close 退订输出流。
func (c *LSP) Close() { c.cancel() }

// writeRequest 发一帧并带上显式 id（响应要按 id 对账）。
func (c *LSP) writeRequest(id int64, method string, params any) error {
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	if err != nil {
		return err
	}
	return c.writeRaw(body)
}

// writeRaw 发一帧：Content-Length 头 + 空行 + 正文（正文不带换行结尾）。
func (c *LSP) writeRaw(body []byte) error {
	if _, err := fmt.Fprintf(c.p.Stdin(), "Content-Length: %d\r\n\r\n%s", len(body), body); err != nil {
		return fmt.Errorf("lsp: write: %w", err)
	}
	if c.trace != nil {
		c.trace("out", string(body))
	}
	return nil
}

// readMessage 从字节流里拼出下一帧。
func (c *LSP) readMessage(ctx context.Context) ([]byte, error) {
	for {
		if body, used, ok := splitLSPFrame(c.buf); ok {
			c.buf = c.buf[used:]
			return body, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case b, ok := <-c.chunks:
			if !ok {
				return nil, fmt.Errorf("lsp: output closed")
			}
			if c.trace != nil {
				c.trace("in", string(b))
			}
			c.buf = append(c.buf, b...)
		}
	}
}

// splitLSPFrame 从缓冲里切出一帧：解析头部的 Content-Length，再取那么多字节。
func splitLSPFrame(buf []byte) (body []byte, used int, ok bool) {
	sep := strings.Index(string(buf), "\r\n\r\n")
	if sep < 0 {
		if i := strings.Index(string(buf), "\n\n"); i >= 0 {
			sep = i
		} else {
			return nil, 0, false
		}
	}
	header := string(buf[:sep])
	// 只认 Content-Length；LSP 不要求其它头。
	contentLen := -1
	for _, line := range strings.Split(header, "\n") {
		line = strings.TrimRight(line, "\r")
		if v, found := strings.CutPrefix(line, "Content-Length:"); found {
			if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
				contentLen = n
			}
		}
	}
	if contentLen < 0 {
		// 头里没有长度：这不是合法的 LSP 帧，跳过这个头避免死循环。
		return nil, sep + 4, true
	}
	total := sep + 4 + contentLen
	if len(buf) < total {
		return nil, 0, false
	}
	return buf[sep+4 : total], total, true
}

// Initialize 做 LSP 握手：initialize → 等 id 相同的响应 → initialized 通知。
func (c *LSP) Initialize(ctx context.Context, rootURI string) error {
	const id = 1
	if err := c.writeRequest(id, "initialize", map[string]any{
		"processId":    0,
		"rootUri":      rootURI,
		"capabilities": map[string]any{},
	}); err != nil {
		return err
	}
	for {
		msg, err := c.readMessage(ctx)
		if err != nil {
			return err
		}
		var resp struct {
			ID     int64           `json:"id"`
			Error  *map[string]any `json:"error"`
			Result json.RawMessage `json:"result"`
		}
		if err := json.Unmarshal(msg, &resp); err != nil {
			continue // 不是 JSON（工具自己打的日志），等下一帧
		}
		if resp.ID != id {
			continue // 通知或别的事件
		}
		if resp.Error != nil {
			return fmt.Errorf("lsp: initialize refused: %v", *resp.Error)
		}
		if len(resp.Result) == 0 {
			return fmt.Errorf("lsp: initialize returned no result")
		}
		return nil
	}
}

// Shutdown 走 shutdown → exit 的标准收尾；工具不退也只返回错误，不阻塞调用方。
func (c *LSP) Shutdown(ctx context.Context) {
	_ = c.writeRequest(2, "shutdown", nil)
	_ = c.writeRaw([]byte(`{"jsonrpc":"2.0","method":"exit"}`))
}
