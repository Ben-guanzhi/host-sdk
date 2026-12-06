package tools

// T4.1 / T4.4 的验收测试：启停可观测、日志汇聚、优雅停止、卸载零残留。
//
// 所有测试都用测试进程自己当"工具"（GO_WANT_HELPER_PROCESS 子模式），不依赖
// 任何真实二进制——这正是 T4.2 对适配器的要求，这里也用它来验注册中心自己。

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// helper 是子进程模式：按 TOOL_MODE 行动，然后退出。
func helper(t *testing.T) {
	t.Helper()
	switch os.Getenv("TOOL_MODE") {
	case "":
		return // 父进程
	case "echo":
		fmt.Println("tool says hi")
		fmt.Fprintln(os.Stderr, "tool complains")
		return
	case "sleep":
		time.Sleep(30 * time.Second)
	case "exit1":
		fmt.Fprintln(os.Stderr, "boom")
		os.Exit(1)
	case "stdin-echo":
		buf := make([]byte, 64)
		for {
			n, err := os.Stdin.Read(buf)
			if n > 0 {
				fmt.Printf("pong:%s", buf[:n])
			}
			if err != nil {
				return
			}
		}
	case "stdin-eof":
		buf := make([]byte, 1)
		for {
			if _, err := os.Stdin.Read(buf); err != nil {
				fmt.Println("stdin closed")
				return
			}
		}
	case "listen-http":
		fmt.Println(`{"ok":true}`)
		time.Sleep(30 * time.Second)
	}
}

// fakeAdapter 是测试用的适配器：清单固定，命令按模式拼。
type fakeAdapter struct {
	id     string
	mode   string
	root   string
	health func(context.Context, *Process) error
}

func (a *fakeAdapter) Manifest() *Manifest {
	m, err := LoadManifest([]byte(fmt.Sprintf(`{
  "apiVersion": "extension/v1alpha1",
  "kind": "tool",
  "metadata": {"id": %q, "name": "fake", "version": "1.0.0", "vendor": "bengz", "license": "MIT"},
  "spec": {
    "host": ">=0.0.0",
    "protocol": "http-json",
    "runtime": "process",
    "entrypoints": [{"type": "sql-action", "id": "fake", "impl": "process:fake.exe"}],
    "uninstall": {"dataPolicy": "no-user-data", "requiresNoActiveConnection": false}
  }
}`, a.id)))
	if err != nil {
		panic(err)
	}
	return m
}

func (a *fakeAdapter) Command(_ context.Context, _ string) (*exec.Cmd, error) {
	cmd := exec.Command(os.Args[0], "-test.run=TestManagerHelperProcess")
	cmd.Env = append(os.Environ(), "GO_WANT_HELPER_PROCESS=1", "TOOL_MODE="+a.mode)
	return cmd, nil
}

func (a *fakeAdapter) Health(ctx context.Context, p *Process) error {
	if a.health != nil {
		return a.health(ctx, p)
	}
	// 默认探活：等一行"像样"的输出。两路流可能以任意顺序到达，所以多扫几行，
	// 而不是只取第一行。
	lines, stop := p.Subscribe()
	defer stop()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case l, ok := <-lines:
			if !ok {
				return errors.New("output closed")
			}
			if strings.Contains(l.Text, "tool says hi") || strings.Contains(l.Text, `"ok":true`) {
				return nil
			}
		case <-deadline:
			return errors.New("timed out waiting for output")
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// TestManagerHelperProcess 是子进程的入口，名字必须和 Command 里 -test.run 对上。
func TestManagerHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_HELPER_PROCESS") != "1" {
		t.Skip("helper")
	}
	helper(t)
}

func newTestManager(t *testing.T) *Manager {
	t.Helper()
	store := &MemoryStore{}
	m, err := NewManager(store, t.TempDir(), 500*time.Millisecond)
	if err != nil {
		t.Fatalf("manager: %v", err)
	}
	return m
}

func TestStartStopIsObservable(t *testing.T) {
	m := newTestManager(t)
	a := &fakeAdapter{id: "com.bengz.tool.fake", mode: "echo"}
	if err := m.Start(t.Context(), a); err != nil {
		t.Fatalf("start: %v", err)
	}
	st, err := m.Status("com.bengz.tool.fake")
	if err != nil {
		t.Fatal(err)
	}
	if st.State != StateRunning || !st.Healthy || st.PID == 0 {
		t.Errorf("status = %+v, want running/healthy with a pid", st)
	}
	logs := st.LogLines
	if logs == 0 {
		t.Error("日志汇聚没拿到任何行")
	}
	if err := m.Stop(t.Context(), "com.bengz.tool.fake"); err != nil {
		t.Fatalf("stop: %v", err)
	}
	st, _ = m.Status("com.bengz.tool.fake")
	if st.State != StateStopped {
		t.Errorf("after stop state = %s, want stopped", st.State)
	}
	// 进程真的没了：残留扫描不报进程。
	if res := m.Scan(""); len(res.Procs) != 0 {
		t.Errorf("残留进程 = %v", res.Procs)
	}
}

// 停一个没在跑的工具是幂等的，不是错误。
func TestStopIsIdempotent(t *testing.T) {
	m := newTestManager(t)
	if err := m.Stop(t.Context(), "nope"); err != nil {
		t.Errorf("stop unknown = %v, want nil", err)
	}
}

// 优雅停止：stdio 工具读到 EOF 会自己退出，不该走到强杀。
func TestGracefulStopClosesStdin(t *testing.T) {
	m := newTestManager(t)
	a := &fakeAdapter{id: "com.bengz.tool.stdin", mode: "stdin-eof", health: func(context.Context, *Process) error { return nil }}
	if err := m.Start(t.Context(), a); err != nil {
		t.Fatalf("start: %v", err)
	}
	lines, stop := func() ([]Line, func()) { return nil, func() {} }()
	_ = lines
	_ = stop
	start := time.Now()
	if err := m.Stop(t.Context(), "com.bengz.tool.stdin"); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Errorf("优雅停止用了 %v，说明没等到 EOF 就强杀了", time.Since(start))
	}
}

// 起不来（健康检查失败）要留下失败状态，且不留进程。
func TestFailedStartLeavesNoProcess(t *testing.T) {
	m := newTestManager(t)
	a := &fakeAdapter{id: "com.bengz.tool.bad", mode: "exit1", health: func(context.Context, *Process) error {
		return errors.New("refused")
	}}
	if err := m.Start(t.Context(), a); err == nil {
		t.Fatal("一个必然失败的启动被接受了")
	}
	st, err := m.Status("com.bengz.tool.bad")
	if err != nil {
		t.Fatal(err)
	}
	if st.State != StateFailed {
		t.Errorf("state = %s, want failed", st.State)
	}
	if res := m.Scan(""); len(res.Procs) != 0 {
		t.Errorf("失败启动留下进程 %v", res.Procs)
	}
}

// 卸载：停进程 → 清注册 → 导出 → 清配置，最后三处残留都是 0。
func TestUninstallLeavesNoResidue(t *testing.T) {
	cfgRoot := t.TempDir()
	configDir := filepath.Join(cfgRoot, "com.bengz.tool.fake")
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(configDir, "settings.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}

	m := newTestManager(t)
	a := &fakeAdapter{id: "com.bengz.tool.fake", mode: "echo"}
	if err := m.Start(t.Context(), a); err != nil {
		t.Fatalf("start: %v", err)
	}
	var exported string
	ref, err := m.Uninstall(t.Context(), "com.bengz.tool.fake",
		func(context.Context, string) (string, error) { exported = "catalog/fake"; return exported, nil },
		func(_ context.Context, id string) error {
			// 宿主的清理按 id 找目录。
			return os.RemoveAll(filepath.Join(cfgRoot, id))
		})
	if err != nil {
		t.Fatalf("uninstall: %v", err)
	}
	if ref != exported {
		t.Errorf("导出引用 = %q, want %q", ref, exported)
	}
	if _, err := os.Stat(configDir); !os.IsNotExist(err) {
		t.Errorf("配置目录还在: %v", err)
	}
	res := m.Scan(cfgRoot)
	if len(res.Records) != 0 || len(res.Procs) != 0 || len(res.Configs) != 0 {
		t.Errorf("卸载后残留 = %+v，want 全空", res)
	}
}

// 注册表要跨重启存活（FileStore），重启后状态仍是"已登记"。
func TestRegistrySurvivesRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tools.json")
	m1, err := NewManager(&FileStore{Path: path}, "", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if err := m1.Start(t.Context(), &fakeAdapter{id: "com.bengz.tool.fake", mode: "echo"}); err != nil {
		t.Fatalf("start: %v", err)
	}
	if err := m1.Stop(t.Context(), "com.bengz.tool.fake"); err != nil {
		t.Fatal(err)
	}
	rec, err := m1.Registry().Get("com.bengz.tool.fake")
	if err != nil {
		t.Fatal(err)
	}
	if rec.State != string(StateStopped) {
		t.Errorf("stopped 状态没落盘: %s", rec.State)
	}

	m2, err := NewManager(&FileStore{Path: path}, "", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	rec2, err := m2.Registry().Get("com.bengz.tool.fake")
	if err != nil {
		t.Fatalf("重启后注册项丢了: %v", err)
	}
	if rec2.ID != rec.ID || rec2.Name != rec.Name || rec2.Protocol != rec.Protocol {
		t.Errorf("重启后的注册项 = %+v, want %+v", rec2, rec)
	}
}

// 清单加载：kind 与 runtime 两条约束。
func TestLoadManifestEnforcesToolKind(t *testing.T) {
	if _, err := LoadManifest([]byte(`{
	  "apiVersion": "extension/v1alpha1", "kind": "extension",
	  "metadata": {"id": "com.bengz.ext.x", "name": "x", "version": "1.0.0", "vendor": "bengz", "license": "MIT"},
	  "spec": {"host": ">=0.0.0", "runtime": "inproc", "entrypoints": [{"type": "sql-action", "id": "x", "impl": "inproc:p#New"}]}
	}`)); err == nil {
		t.Error("extension 清单被当成 tool 接受了")
	}
	if _, err := LoadManifest([]byte(`{
	  "apiVersion": "extension/v1alpha1", "kind": "tool",
	  "metadata": {"id": "com.bengz.tool.x", "name": "x", "version": "1.0.0", "vendor": "bengz", "license": "MIT"},
	  "spec": {"host": ">=0.0.0", "protocol": "http-json", "runtime": "inproc", "entrypoints": [{"type": "sql-action", "id": "x", "impl": "inproc:p#New"}]}
	}`)); err == nil {
		t.Error("runtime=inproc 的 tool 被接受了")
	}
	m, err := LoadManifest([]byte(`{
	  "apiVersion": "extension/v1alpha1", "kind": "tool",
	  "metadata": {"id": "com.bengz.tool.x", "name": "x", "version": "1.0.0", "vendor": "bengz", "license": "MIT"},
	  "spec": {"host": ">=0.0.0", "protocol": "lsp", "runtime": "process", "entrypoints": [{"type": "sql-action", "id": "x", "impl": "process:bin/x.exe"}], "uninstall": {"dataPolicy": "no-user-data", "requiresNoActiveConnection": false}}
	}`))
	if err != nil {
		t.Fatalf("合法 tool 清单: %v", err)
	}
	if m.Protocol() != ProtocolLSP {
		t.Errorf("protocol = %s, want lsp", m.Protocol())
	}
	bin, err := m.Command()
	if err != nil || bin != "bin/x.exe" {
		t.Errorf("command = %q, %v", bin, err)
	}
}

// 日志缓冲有容量上限：跑飞的工具不能吃光宿主内存。
func TestLogBufferIsBounded(t *testing.T) {
	b := NewLogBuffer(3)
	for i := 0; i < 10; i++ {
		b.Add("stdout", fmt.Sprint(i))
	}
	lines := b.Lines()
	if len(lines) != 3 || lines[0].Text != "7" || lines[2].Text != "9" {
		t.Errorf("缓冲 = %v", lines)
	}
}

// 订阅要能拿到进程的每一行输出：协议客户端（LSP/MCP）依赖它，而日志不依赖它。
func TestSubscriptionReceivesLines(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=TestManagerHelperProcess")
	cmd.Env = append(os.Environ(), "GO_WANT_HELPER_PROCESS=1", "TOOL_MODE=echo")
	p, err := startProcess("sub", cmd, NewLogBuffer(0))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Stop(t.Context(), time.Second) }()
	lines, stop := p.Subscribe()
	defer stop()
	got := ""
	deadline := time.After(5 * time.Second)
	for !strings.Contains(got, "tool says hi") {
		select {
		case l, ok := <-lines:
			if !ok {
				t.Fatalf("频道提前关闭，只收到 %q", got)
			}
			got += l.Text + "|"
		case <-deadline:
			t.Fatalf("没收到工具输出，只收到 %q", got)
		}
	}
}

// 协议进程：写请求 → 收响应。用测试进程自己扮演一个 stdio 工具。
func TestProcessRoundTrip(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=TestManagerHelperProcess")
	cmd.Env = append(os.Environ(), "GO_WANT_HELPER_PROCESS=1", "TOOL_MODE=stdin-echo")
	p, err := startProcess("rt", cmd, NewLogBuffer(0))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Stop(t.Context(), time.Second) }()
	if _, err := fmt.Fprintf(p.Stdin(), "ping\n"); err != nil {
		t.Fatalf("write: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		for _, l := range p.Logs().Lines() {
			if strings.Contains(l.Text, "pong") {
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Errorf("没收到响应，日志 = %+v", p.Logs().Lines())
}
