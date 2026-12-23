package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"
)

// ErrNotRunning 表示对一个已经退出的进程的停止/信号操作。
var ErrNotRunning = errors.New("tools: process is not running")

// Line 是工具输出的一行日志。Stream 取 "stdout" 或 "stderr"：日志汇聚要能
// 分清哪一路，否则排查时看不出是工具自己报的错还是宿主注入的。
type Line struct {
	Time   time.Time `json:"time"`
	Stream string    `json:"stream"`
	Text   string    `json:"text"`
}

// LogBuffer 是固定容量的行缓冲。容量满了从头挤掉：一个跑飞的工具不该能把
// 宿主的内存吃光，而排查要的是"刚才发生了什么"。
type LogBuffer struct {
	mu    sync.Mutex
	lines []Line
	cap   int
}

// DefaultLogCapacity 是每个工具默认保留的日志行数。
const DefaultLogCapacity = 500

// NewLogBuffer 建一个容量为 cap 的缓冲；cap <= 0 用 DefaultLogCapacity。
func NewLogBuffer(cap int) *LogBuffer {
	if cap <= 0 {
		cap = DefaultLogCapacity
	}
	return &LogBuffer{cap: cap}
}

func (b *LogBuffer) Add(stream, text string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.lines) >= b.cap {
		copy(b.lines, b.lines[1:])
		b.lines = b.lines[:len(b.lines)-1]
	}
	b.lines = append(b.lines, Line{Time: time.Now(), Stream: stream, Text: text})
}

// Lines 返回当前缓冲的副本。
func (b *LogBuffer) Lines() []Line {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]Line(nil), b.lines...)
}

// Process 是一个在跑的外部工具进程。
//
// 输出路径是：工具的 stdout/stderr → 日志汇聚（LogBuffer）→ 一份广播给协议
// 客户端的频道。协议客户端（LSP 的 Content-Length 帧、MCP 的逐行 JSON-RPC）
// 因此拿到的是流，而不是和日志抢同一个 reader。
//
// 优雅停止是三步：先关掉它的 stdin（stdio 协议的工具——MCP、LSP——读到 EOF
// 会自己收摊），再等 grace 时间，最后才 Kill。Windows 不支持发信号，Kill 是
// 唯一硬手段，所以"先礼后兵"在这里不是可选的礼貌，而是让 LSP/MCP 有机会保存
// 状态的必要步骤。
type Process struct {
	id    string
	cmd   *exec.Cmd
	logs  *LogBuffer
	stdin io.WriteCloser
	done  chan struct{}

	mu      sync.Mutex
	err     error
	subs    map[chan Line]struct{}
	rawSubs map[chan []byte]struct{}
}

// startProcess 启动一个工具进程，把两路输出汇聚并广播。stdin 默认由本函数
// 建一条管道：调用方（协议客户端）拿到写端，停止时由 Stop 关闭。
func startProcess(id string, cmd *exec.Cmd, logs *LogBuffer) (*Process, error) {
	if cmd.Stdout != nil || cmd.Stderr != nil {
		return nil, fmt.Errorf("tools: %s command already has stdout/stderr; the registry owns them", id)
	}
	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("tools: stdin pipe for %s: %w", id, err)
	}
	cmd.Stdin = stdinR

	p := &Process{
		id: id, cmd: cmd, logs: logs, stdin: stdinW,
		done: make(chan struct{}), subs: map[chan Line]struct{}{}, rawSubs: map[chan []byte]struct{}{},
	}
	for _, stream := range []string{"stdout", "stderr"} {
		pr, pw, err := os.Pipe()
		if err != nil {
			return nil, fmt.Errorf("tools: %s pipe: %w", id, err)
		}
		if stream == "stdout" {
			cmd.Stdout = pw
		} else {
			cmd.Stderr = pw
		}
		go p.drain(stream, pr)
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("tools: start %s: %w", id, err)
	}
	go func() {
		err := cmd.Wait()
		p.mu.Lock()
		p.err = err
		p.mu.Unlock()
		close(p.done)
	}()
	return p, nil
}

// drain 把一路输出读出来，同时喂给两条路：
//
//   - 日志：按行切分进 LogBuffer（行是日志的天然单位）；
//   - 原始字节：广播给协议客户端。
//
// 协议客户端必须拿原始字节而不是行：LSP 的消息正文不以换行结尾，按行广播
// 会让正文一直卡在扫描器里，直到下一条消息的 Content-Length 到来——帧就
// 串了。MCP 是逐行的，但让它自己切，协议差异就留在协议客户端里。
func (p *Process) drain(stream string, r io.Reader) {
	defer func() {
		// 流结束时把两个频道都关掉，客户端的 range 自然退出。
		p.mu.Lock()
		for ch := range p.subs {
			close(ch)
		}
		for ch := range p.rawSubs {
			close(ch)
		}
		p.subs = map[chan Line]struct{}{}
		p.rawSubs = map[chan []byte]struct{}{}
		p.mu.Unlock()
	}()
	buf := make([]byte, 32*1024)
	var pending []byte
	for {
		n, err := r.Read(buf)
		if n > 0 {
			chunk := buf[:n]
			p.broadcastRaw(stream, chunk)
			pending = append(pending, chunk...)
			for {
				i := bytes.IndexByte(pending, '\n')
				if i < 0 {
					break
				}
				p.emitLine(stream, pending[:i])
				pending = pending[i+1:]
			}
		}
		if err != nil {
			if len(pending) > 0 {
				p.emitLine(stream, pending)
			}
			return
		}
	}
}

// emitLine 把一整行同时送进日志缓冲和行订阅者。日志是主体，行订阅是给
// "看看它刚才说了什么"的调用方——协议客户端走原始字节。
func (p *Process) emitLine(stream string, raw []byte) {
	text := trimCR(raw)
	p.logs.Add(stream, text)
	p.mu.Lock()
	for ch := range p.subs {
		select {
		case ch <- Line{Time: time.Now(), Stream: stream, Text: text}:
		default: // 慢客户端丢一行，不拖累工具
		}
	}
	p.mu.Unlock()
}

// broadcastRaw 把一段原始输出送给协议客户端。频道有缓冲，慢客户端丢数据
// 不拖累工具——协议客户端自己会因超时报错，比把工具卡住好。
func (p *Process) broadcastRaw(stream string, chunk []byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for ch := range p.rawSubs {
		// 每个订阅者拿到自己的副本：频道是共享的，底层数组不能复用。
		cp := append([]byte(nil), chunk...)
		select {
		case ch <- cp:
		default:
		}
	}
}

// ID 返回注册 id。
func (p *Process) ID() string { return p.id }

// Logs 返回日志缓冲。
func (p *Process) Logs() *LogBuffer { return p.logs }

// Stdin 返回工具的输入端 —— stdio 协议（MCP、LSP）用它写请求。
func (p *Process) Stdin() io.Writer { return p.stdin }

// Pid 是进程号；未启动时为 0。
func (p *Process) Pid() int {
	if p.cmd.Process == nil {
		return 0
	}
	return p.cmd.Process.Pid
}

// Running 报告进程是否还在。
func (p *Process) Running() bool {
	select {
	case <-p.done:
		return false
	default:
		return true
	}
}

// Err 等进程退出并返回退出错误；还在跑时阻塞。
func (p *Process) Err() error {
	<-p.done
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.err
}

// Wait 等到进程退出。
func (p *Process) Wait() { <-p.done }

// Done 返回进程退出时关闭的频道——探活要能说"它在我等待期间自己没了"。
func (p *Process) Done() <-chan struct{} { return p.done }

// Subscribe 订阅工具输出的行（日志视角，给"看看它刚才说了什么"用）。
// 协议客户端要用 SubscribeRaw —— 消息正文不以换行结尾。
func (p *Process) Subscribe() (<-chan Line, func()) {
	ch := make(chan Line, 256)
	p.mu.Lock()
	p.subs[ch] = struct{}{}
	p.mu.Unlock()
	var once sync.Once
	return ch, func() {
		once.Do(func() {
			p.mu.Lock()
			if _, ok := p.subs[ch]; ok {
				delete(p.subs, ch)
				close(ch)
			}
			p.mu.Unlock()
		})
	}
}

// SubscribeRaw 订阅工具输出的原始字节块，给协议客户端（LSP 的
// Content-Length 帧、MCP 的逐行 JSON-RPC）自己组装消息。
func (p *Process) SubscribeRaw() (<-chan []byte, func()) {
	ch := make(chan []byte, 64)
	p.mu.Lock()
	p.rawSubs[ch] = struct{}{}
	p.mu.Unlock()
	var once sync.Once
	return ch, func() {
		once.Do(func() {
			p.mu.Lock()
			if _, ok := p.rawSubs[ch]; ok {
				delete(p.rawSubs, ch)
				close(ch)
			}
			p.mu.Unlock()
		})
	}
}

// Stop 优雅停止：关 stdin → 等 grace → Kill。ctx 只约束等待，超时会强杀。
func (p *Process) Stop(ctx context.Context, grace time.Duration) error {
	if !p.Running() {
		return ErrNotRunning
	}
	if p.stdin != nil {
		_ = p.stdin.Close()
	}
	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case <-p.done:
		return nil
	case <-ctx.Done():
	case <-timer.C:
	}
	if err := p.cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		// 进程可能已在 Kill 前自行退出：done 可能尚未关闭，但 Windows 上
		// 对已退出进程 Kill 会报 "Access is denied"，这不应作为停止错误。
		select {
		case <-p.done:
			return nil
		case <-time.After(50 * time.Millisecond):
		}
		if p.cmd.ProcessState != nil {
			return nil
		}
		return fmt.Errorf("tools: kill %s: %w", p.id, err)
	}
	<-p.done
	return nil
}

// trimCR 去掉一行末尾可能残留的 \r（Windows 工具常输出 CRLF）。
func trimCR(b []byte) string {
	return string(bytes.TrimSuffix(b, []byte("\r")))
}
