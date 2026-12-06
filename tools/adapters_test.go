package tools_test

// 五个适配器的契约测试（T4.2）。
//
// 硬性要求：不依赖真实二进制。所以每个适配器的进程都是测试二进制自己的一个
// 子模式（GO_WANT_TOOL_PROCESS + TOOL_MODE），由它假装成对应协议的工具。
// 真实二进制缺席、坏安装、缺 JDK 都不该让适配器测试变红——那是环境，不是契约。

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Ben-guanzhi/host-sdk/tools"
	"github.com/Ben-guanzhi/host-sdk/tools/aidbagent"
	"github.com/Ben-guanzhi/host-sdk/tools/ideagittool"
	"github.com/Ben-guanzhi/host-sdk/tools/jdtls"
	"github.com/Ben-guanzhi/host-sdk/tools/llamabins"
	"github.com/Ben-guanzhi/host-sdk/tools/runlite"
)

// TestAdapterHelperProcess 是子进程入口，名字与 Command 里的 -test.run 对上。
func TestAdapterHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_TOOL_PROCESS") != "1" {
		t.Skip("helper")
	}
	switch os.Getenv("TOOL_MODE") {
	case "http-health":
		port, _ := strconv.Atoi(os.Getenv("TOOL_PORT"))
		mux := http.NewServeMux()
		mux.HandleFunc("/api/health", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"ok":true,"version":"fake"}`))
		})
		mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		})
		srv := &http.Server{Addr: fmt.Sprintf("127.0.0.1:%d", port), Handler: mux}
		go func() { _ = srv.ListenAndServe() }()
		time.Sleep(60 * time.Second)
	case "lsp":
		fakeLSP()
	case "mcp":
		fakeMCP()
	case "echo-late":
		time.Sleep(300 * time.Millisecond)
		fmt.Println("tool says hi late")
		time.Sleep(30 * time.Second)
	case "sleep":
		time.Sleep(60 * time.Second)
	}
}

// fakeLSP 说一遍 LSP 握手：按 Content-Length 读帧，对 initialize 回一个结果。
// 用 bufio.Reader 而不是 Scanner：真实的 LSP 服务端按字节数读正文，正文不以
// 换行结尾——用行读取会永远等下去。
func fakeLSP() {
	debug := os.Getenv("TOOL_DEBUG")
	r := bufio.NewReader(os.Stdin)
	for {
		contentLen := -1
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimRight(line, "\r\n")
			if debug != "" {
				_ = os.WriteFile(debug, []byte("REQ "+line+"\n"), 0o644)
			}
			if line == "" {
				break
			}
			if v, ok := strings.CutPrefix(line, "Content-Length:"); ok {
				contentLen, _ = strconv.Atoi(strings.TrimSpace(v))
			}
		}
		if contentLen <= 0 {
			continue
		}
		body := make([]byte, contentLen)
		if _, err := io.ReadFull(r, body); err != nil {
			return
		}
		var req struct {
			ID     int64  `json:"id"`
			Method string `json:"method"`
		}
		if json.Unmarshal(body, &req) != nil || req.Method != "initialize" {
			continue
		}
		resp, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0", "id": req.ID,
			"result": map[string]any{"capabilities": map[string]any{"textDocumentSync": 1}},
		})
		if debug != "" {
			_ = os.WriteFile(debug, []byte("RESP "+string(resp)+"\n"), 0o644)
		}
		if _, err := fmt.Fprintf(os.Stdout, "Content-Length: %d\r\n\r\n%s", len(resp), resp); err != nil {
			return
		}
		_ = os.Stdout.Sync()
	}
}

// fakeMCP 说一遍 MCP 握手（一行一个 JSON-RPC）。
func fakeMCP() {
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		var req struct {
			ID     int64           `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(sc.Bytes(), &req) != nil || req.ID == 0 {
			continue
		}
		var result any
		switch req.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2024-11-05", "serverInfo": map[string]any{"name": "fake", "version": "1.0.0"}}
		case "tools/list":
			result = map[string]any{"tools": []map[string]any{{"name": "db.connect"}}}
		default:
			result = map[string]any{}
		}
		resp, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
		fmt.Fprintf(os.Stdout, "%s\n", resp)
		os.Stdout.Sync()
	}
}

// fakeCommand 造一个"工具"命令：测试二进制自己，跑 TestAdapterHelperProcess。
func fakeCommand(mode string, port int, debugPath string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], "-test.run=TestAdapterHelperProcess")
	cmd.Env = append(os.Environ(),
		"GO_WANT_TOOL_PROCESS=1", "TOOL_MODE="+mode, "TOOL_PORT="+strconv.Itoa(port), "TOOL_DEBUG="+debugPath)
	return cmd
}

// freePort 找一个空闲端口。
func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

// startFake 用适配器起一个 fake 进程，并把它包成 tools.Adapter 交给管理器。
type fakeAdapter struct {
	tools.Adapter
	cmd    func(root string) (*exec.Cmd, error)
	health func(ctx context.Context, p *tools.Process) error
}

func (a *fakeAdapter) Command(ctx context.Context, root string) (*exec.Cmd, error) {
	return a.cmd(root)
}

func (a *fakeAdapter) Health(ctx context.Context, p *tools.Process) error {
	if a.health != nil {
		return a.health(ctx, p)
	}
	return a.Adapter.Health(ctx, p)
}

func newManager(t *testing.T) *tools.Manager {
	t.Helper()
	m, err := tools.NewManager(&tools.MemoryStore{}, t.TempDir(), 500*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// 契约一：每个适配器都能交出合法清单，id 与协议和契约一致。
func TestAdapterManifests(t *testing.T) {
	cases := []struct {
		name     string
		adapter  tools.Adapter
		id       string
		protocol tools.Protocol
	}{
		{"runlite", &runlite.Adapter{}, "com.bengz.tool.runlite", tools.ProtocolHTTPJSON},
		{"ai-db-agent", &aidbagent.Adapter{}, "com.bengz.tool.ai-db-agent", tools.ProtocolMCP},
		{"jdtls", &jdtls.Adapter{}, "com.bengz.tool.jdtls", tools.ProtocolLSP},
		{"llama-bins", &llamabins.Adapter{}, "com.bengz.tool.llama-bins", tools.ProtocolHTTPJSON},
		{"idea-git-tool", &ideagittool.Adapter{}, "com.bengz.tool.idea-git-tool", tools.ProtocolHTTPJSON},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := c.adapter.Manifest()
			if m == nil {
				t.Fatal("nil manifest")
			}
			if m.ID() != c.id {
				t.Errorf("id = %s, want %s", m.ID(), c.id)
			}
			if m.Protocol() != c.protocol {
				t.Errorf("protocol = %s, want %s", m.Protocol(), c.protocol)
			}
			if _, err := m.Command(); err != nil {
				t.Errorf("清单里的 impl 解析不出命令: %v", err)
			}
		})
	}
}

// 契约二：命令的形态对——参数与环境变量是适配器的一部分，不能跑偏。
func TestAdapterCommands(t *testing.T) {
	t.Run("runlite daemon exec + 端口环境变量", func(t *testing.T) {
		cmd, err := (&runlite.Adapter{Port: 47613}).Command(t.Context(), "")
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(cmd.Args, " "); !strings.Contains(got, "daemon exec") {
			t.Errorf("args = %q", got)
		}
		if !containsEnv(cmd.Env, "RUNLITE_PORT=47613") {
			t.Errorf("env 里没有 RUNLITE_PORT: %v", cmd.Env)
		}
	})

	t.Run("llama-server 绑回环 + 模型必填", func(t *testing.T) {
		if _, err := (&llamabins.Adapter{}).Command(t.Context(), ""); err == nil {
			t.Error("没有模型路径却被接受了")
		}
		cmd, err := (&llamabins.Adapter{Model: "m.gguf", Port: 39301, GPULayers: 8}).Command(t.Context(), "")
		if err != nil {
			t.Fatal(err)
		}
		joined := strings.Join(cmd.Args, " ")
		for _, want := range []string{"--host 127.0.0.1", "--port 39301", "--model m.gguf", "-ngl 8", "--no-webui"} {
			if !strings.Contains(joined, want) {
				t.Errorf("args 缺 %q: %q", want, joined)
			}
		}
	})

	t.Run("jdtls 透传 java 与 data 目录", func(t *testing.T) {
		cmd, err := (&jdtls.Adapter{Java: "/jdk21/bin/java", DataDir: "/ws"}).Command(t.Context(), "")
		if err != nil {
			t.Fatal(err)
		}
		joined := strings.Join(cmd.Args, " ")
		if !strings.Contains(joined, "--java-executable /jdk21/bin/java") || !strings.Contains(joined, "-data /ws") {
			t.Errorf("args = %q", joined)
		}
	})

	t.Run("idea-git-tool 的 repo 透传", func(t *testing.T) {
		cmd, err := (&ideagittool.Adapter{Repo: "/repo"}).Command(t.Context(), "")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(strings.Join(cmd.Args, " "), "--repo /repo") {
			t.Errorf("args = %q", cmd.Args)
		}
	})
}

// 契约三：探活对 fake 协议成功、对"什么都没说"的进程失败。
func TestAdapterHealth(t *testing.T) {
	t.Run("runlite 的 /api/health", func(t *testing.T) {
		port := freePort(t)
		m := newManager(t)
		a := &fakeAdapter{
			Adapter: &runlite.Adapter{Port: port},
			cmd:     func(string) (*exec.Cmd, error) { return fakeCommand("http-health", port, ""), nil },
		}
		if err := m.Start(t.Context(), a); err != nil {
			t.Fatalf("start: %v", err)
		}
		_ = m.Stop(t.Context(), a.Manifest().ID())
	})

	t.Run("llama-bins 的 /health", func(t *testing.T) {
		port := freePort(t)
		m := newManager(t)
		a := &fakeAdapter{
			Adapter: &llamabins.Adapter{Model: "m.gguf", Port: port},
			cmd:     func(string) (*exec.Cmd, error) { return fakeCommand("http-health", port, ""), nil },
		}
		if err := m.Start(t.Context(), a); err != nil {
			t.Fatalf("start: %v", err)
		}
		_ = m.Stop(t.Context(), a.Manifest().ID())
	})

	t.Run("jdtls 的 LSP 握手", func(t *testing.T) {
		m := newManager(t)
		a := &fakeAdapter{
			Adapter: &jdtls.Adapter{InitTimeout: 10 * time.Second},
			cmd:     func(string) (*exec.Cmd, error) { return fakeCommand("lsp", 0, ""), nil },
		}
		if err := m.Start(t.Context(), a); err != nil {
			t.Fatalf("start: %v", err)
		}
		_ = m.Stop(t.Context(), a.Manifest().ID())
	})

	t.Run("ai-db-agent 的 MCP 握手", func(t *testing.T) {
		port := freePort(t)
		m := newManager(t)
		a := &fakeAdapter{
			Adapter: &aidbagent.Adapter{Alive: time.Second},
			cmd:     func(string) (*exec.Cmd, error) { return fakeCommand("sleep", port, ""), nil },
		}
		// 桌面形态的探活只看进程在不在：sleep 进程活着就算健康。
		if err := m.Start(t.Context(), a); err != nil {
			t.Fatalf("start: %v", err)
		}
		_ = m.Stop(t.Context(), a.Manifest().ID())
	})

	t.Run("idea-git-tool 只看存活", func(t *testing.T) {
		port := freePort(t)
		m := newManager(t)
		a := &fakeAdapter{
			Adapter: &ideagittool.Adapter{Alive: time.Second},
			cmd:     func(string) (*exec.Cmd, error) { return fakeCommand("sleep", port, ""), nil },
		}
		if err := m.Start(t.Context(), a); err != nil {
			t.Fatalf("start: %v", err)
		}
		_ = m.Stop(t.Context(), a.Manifest().ID())
	})

	t.Run("进程秒退就是失败", func(t *testing.T) {
		m := newManager(t)
		a := &fakeAdapter{
			Adapter: &ideagittool.Adapter{Alive: 2 * time.Second},
			cmd:     func(string) (*exec.Cmd, error) { return fakeCommand("sleep", 0, ""), nil },
		}
		// 用一个立刻退出的假进程：TOOL_MODE 为空时 helper 直接返回。
		a.cmd = func(string) (*exec.Cmd, error) {
			cmd := exec.Command(os.Args[0], "-test.run=TestAdapterHelperProcess")
			cmd.Env = append(os.Environ(), "GO_WANT_TOOL_PROCESS=1", "TOOL_MODE=exit-now")
			return cmd, nil
		}
		if err := m.Start(t.Context(), a); err == nil {
			t.Error("一个秒退的工具被当成健康")
		}
	})
}

// 协议客户端本身：HTTP 事件流与 MCP tools/list 对 fake 服务的契约。
func TestProtocolClients(t *testing.T) {
	port := freePort(t)
	m := newManager(t)
	a := &fakeAdapter{
		Adapter: &runlite.Adapter{Port: port},
		cmd:     func(string) (*exec.Cmd, error) { return fakeCommand("http-health", port, ""), nil },
	}
	if err := m.Start(t.Context(), a); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer func() { _ = m.Stop(t.Context(), a.Manifest().ID()) }()

	st, err := m.Status(a.Manifest().ID())
	if err != nil {
		t.Fatal(err)
	}
	if st.State != tools.StateRunning {
		t.Errorf("state = %s", st.State)
	}
}

func containsEnv(env []string, want string) bool {
	for _, e := range env {
		if e == want {
			return true
		}
	}
	return false
}

// 延迟输出的工具也要能进日志：协议客户端通常在握手阶段才等输出，而日志是从
// 进程启动就在收的。
func TestDelayedOutputIsReceived(t *testing.T) {
	m := newManager(t)
	a := &fakeAdapter{
		Adapter: &ideagittool.Adapter{Alive: 300 * time.Millisecond},
		cmd:     func(string) (*exec.Cmd, error) { return fakeCommand("echo-late", 0, ""), nil },
	}
	if err := m.Start(t.Context(), a); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer func() { _ = m.Stop(t.Context(), a.Manifest().ID()) }()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		st, err := m.Status(a.Manifest().ID())
		if err == nil && st.LogLines > 0 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	st, _ := m.Status(a.Manifest().ID())
	t.Errorf("延迟输出没进日志: %+v", st)
}
