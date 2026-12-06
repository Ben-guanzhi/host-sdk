// Package protocol 是外部工具的三种线上协议的通用客户端：HTTP/JSON、LSP、MCP。
//
// 它们只依赖 net/http、io 与 encoding/json——不认识任何具体工具。工具特有的
// 知识（端口、路径、token、启动参数）在 tools 下的各自适配器里。
package protocol

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// HTTPJSON 是一个 loopback HTTP/JSON 客户端。
type HTTPJSON struct {
	BaseURL string
	Token   string // 每个请求附带的 token 头（空则不带）
	Header  string // token 头的名字
	Timeout time.Duration
}

// NewHTTPJSON 建一个客户端。header 为空时用常见的 X-Tool-Token。
func NewHTTPJSON(baseURL, token, header string, timeout time.Duration) *HTTPJSON {
	if header == "" {
		header = "X-Tool-Token"
	}
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	return &HTTPJSON{BaseURL: strings.TrimRight(baseURL, "/"), Token: token, Header: header, Timeout: timeout}
}

func (c *HTTPJSON) do(ctx context.Context, method, path string, body any) (*http.Response, error) {
	var rdr io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rdr = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, rdr)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.Token != "" {
		req.Header.Set(c.Header, c.Token)
	}
	return http.DefaultClient.Do(req)
}

// Get 发一个 GET，并把响应体读出来。
func (c *HTTPJSON) Get(ctx context.Context, path string) ([]byte, error) {
	res, err := c.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode >= 400 {
		return nil, fmt.Errorf("http %d", res.StatusCode)
	}
	return io.ReadAll(io.LimitReader(res.Body, 4<<20))
}

// Wait 轮询一个端点直到它返回 2xx 或超时。
//
// 工具起来要时间：JVM 的 jdtls 几十秒，llama-server 加载模型更久。一次性的
// 探活必然在"正在启动"和"起不来"之间误判，所以探活必须轮询。
func (c *HTTPJSON) Wait(ctx context.Context, path string, timeout time.Duration) ([]byte, error) {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	deadline := time.Now().Add(timeout)
	var lastErr error
	for {
		raw, err := c.Get(ctx, path)
		if err == nil {
			return raw, nil
		}
		lastErr = err
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("等待 %s 超时（%v）: %w", path, timeout, lastErr)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// Post 发一个 POST（JSON 请求体），返回响应体。
func (c *HTTPJSON) Post(ctx context.Context, path string, body, out any) error {
	res, err := c.do(ctx, http.MethodPost, path, body)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return err
	}
	if res.StatusCode >= 400 {
		return fmt.Errorf("http %d: %s", res.StatusCode, strings.TrimSpace(string(raw)))
	}
	if out != nil {
		return json.Unmarshal(raw, out)
	}
	return nil
}

// Event 是一条 server-sent event 的一行数据。
type Event struct {
	Event string
	Data  string
}

// Events 读一个 SSE 流，把每条事件的 Data 送给 fn，直到 ctx 取消或流断开。
// 事件流是 runlite 那类守护进程推送状态变化的通道。
func (c *HTTPJSON) Events(ctx context.Context, path string, fn func(Event)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "text/event-stream")
	if c.Token != "" {
		req.Header.Set(c.Header, c.Token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode >= 400 {
		return fmt.Errorf("http %d", res.StatusCode)
	}
	sc := bufio.NewScanner(res.Body)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	ev := Event{}
	for sc.Scan() {
		line := sc.Text()
		switch {
		case line == "":
			if ev.Data != "" || ev.Event != "" {
				fn(ev)
			}
			ev = Event{}
		case strings.HasPrefix(line, "event:"):
			ev.Event = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "data:"):
			ev.Data = strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		}
	}
	return sc.Err()
}
