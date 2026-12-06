package tools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"time"
)

// State 是工具的可见状态。
type State string

const (
	StateRegistered State = "registered" // 已登记，进程没起
	StateRunning    State = "running"    // 进程在跑，健康检查通过
	StateStarting   State = "starting"   // 进程起来了，还没确认可用
	StateStopped    State = "stopped"    // 停掉了
	StateFailed     State = "failed"     // 起不来，或健康检查没过
)

// Status 是一个工具的当前快照。
type Status struct {
	ID       string `json:"id"`
	Name     string `json:"name,omitempty"`
	Version  string `json:"version,omitempty"`
	Protocol string `json:"protocol,omitempty"`
	State    State  `json:"state"`
	PID      int    `json:"pid,omitempty"`
	Healthy  bool   `json:"healthy"`
	Err      string `json:"error,omitempty"`
	LogLines int    `json:"logLines"`
}

// Adapter 描述一个外部工具。每个工具的知识（怎么起、怎么探活）都在这里，
// 所以注册中心本身不认识任何具体工具——这正是 D5「只注册不内置」的实现方式。
type Adapter interface {
	// Manifest 是这个工具的注册清单。
	Manifest() *Manifest
	// Command 构造启动命令。root 是清单里 impl 相对路径的基准目录。
	// 命令的 stdout/stderr 必须留空——注册中心要接管它们做日志汇聚。
	Command(ctx context.Context, root string) (*exec.Cmd, error)
	// Health 在进程启动之后确认它可用；返回 nil 即健康。
	Health(ctx context.Context, p *Process) error
}

// Manager 管五个工具的进程生命周期：启停、健康检查、日志、卸载。
type Manager struct {
	mu     sync.Mutex
	root   string
	grace  time.Duration
	reg    *Registry
	procs  map[string]*Process
	health map[string]error
	states map[string]State
}

// NewManager 建一个管理器。root 是工具可执行文件的基准目录；store 为 nil 时
// 注册表只在内存里（测试用）；grace 是优雅停止的等待时间。
func NewManager(store Store, root string, grace time.Duration) (*Manager, error) {
	if grace <= 0 {
		grace = 5 * time.Second
	}
	reg, err := NewRegistry(store)
	if err != nil {
		return nil, err
	}
	return &Manager{
		root: root, grace: grace, reg: reg,
		procs: map[string]*Process{}, health: map[string]error{}, states: map[string]State{},
	}, nil
}

// Registry 暴露注册表（只读用途：列表、查询）。
func (m *Manager) Registry() *Registry { return m.reg }

// Start 注册并启动一个工具，然后探活。
func (m *Manager) Start(ctx context.Context, a Adapter) error {
	man := a.Manifest()
	if man == nil {
		return fmt.Errorf("tools: adapter %T returned a nil manifest", a)
	}
	id := man.ID()

	cmd, err := a.Command(ctx, m.root)
	if err != nil {
		return fmt.Errorf("tools: %s: %w", id, err)
	}
	logs := NewLogBuffer(0)
	p, err := startProcess(id, cmd, logs)
	if err != nil {
		return err
	}

	m.mu.Lock()
	m.procs[id] = p
	m.states[id] = StateStarting
	m.health[id] = nil
	rec, err := m.reg.Get(id)
	if errors.Is(err, ErrUnknown) {
		if rerr := m.reg.Register(Record{ID: id, State: string(StateStarting)}); rerr != nil {
			m.mu.Unlock()
			_ = p.Stop(context.Background(), m.grace)
			return rerr
		}
		rec, _ = m.reg.Get(id)
	}
	rec.Name = man.Name()
	rec.Version = man.Version()
	rec.Protocol = string(man.Protocol())
	rec.State = string(StateStarting)
	rec.Manifest = man.JSON()
	_ = m.reg.Update(rec)
	m.mu.Unlock()

	herr := a.Health(ctx, p)
	m.mu.Lock()
	defer m.mu.Unlock()
	if herr != nil {
		m.health[id] = herr
		m.states[id] = StateFailed
		_, _ = m.updateState(id, StateFailed)
		_ = p.Stop(context.Background(), m.grace)
		delete(m.procs, id)
		return fmt.Errorf("tools: %s: health: %w", id, herr)
	}
	if !p.Running() {
		herr = fmt.Errorf("exited during health check: %w", p.Err())
		m.health[id] = herr
		m.states[id] = StateFailed
		_, _ = m.updateState(id, StateFailed)
		delete(m.procs, id)
		return fmt.Errorf("tools: %s: %w", id, herr)
	}
	m.health[id] = nil
	m.states[id] = StateRunning
	_, _ = m.updateState(id, StateRunning)
	return nil
}

// Stop 停一个工具。进程已经自己退出、或者根本没在跑，都不算错误（幂等）。
func (m *Manager) Stop(ctx context.Context, id string) error {
	m.mu.Lock()
	p, ok := m.procs[id]
	if !ok {
		m.mu.Unlock()
		_, _ = m.updateState(id, StateStopped)
		return nil
	}
	delete(m.procs, id)
	m.states[id] = StateStopped
	_, _ = m.updateState(id, StateStopped)
	m.mu.Unlock()

	if !p.Running() {
		return nil
	}
	stopErr := p.Stop(ctx, m.grace)
	m.mu.Lock()
	if waitErr := p.Err(); waitErr != nil && stopErr == nil {
		m.health[id] = waitErr
	}
	m.mu.Unlock()
	return stopErr
}

// Restart 先停后起。适配器由调用方给——重启需要重新构造命令（端口可能变了）。
func (m *Manager) Restart(ctx context.Context, a Adapter) error {
	if err := m.Stop(ctx, a.Manifest().ID()); err != nil {
		return err
	}
	return m.Start(ctx, a)
}

// Status 返回一个工具的快照。
func (m *Manager) Status(id string) (Status, error) {
	rec, err := m.reg.Get(id)
	if err != nil {
		return Status{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.statusLocked(rec), nil
}

// Statuses 返回所有注册项的快照，按 id 排序。
func (m *Manager) Statuses() []Status {
	out := []Status{}
	for _, rec := range m.reg.List() {
		m.mu.Lock()
		out = append(out, m.statusLocked(rec))
		m.mu.Unlock()
	}
	return out
}

func (m *Manager) statusLocked(rec Record) Status {
	s := Status{
		ID: rec.ID, Name: rec.Name, Version: rec.Version, Protocol: rec.Protocol,
		State: State(rec.State), LogLines: 0,
	}
	if s.State == "" {
		s.State = StateRegistered
	}
	if p, ok := m.procs[rec.ID]; ok {
		s.PID = p.Pid()
		if !p.Running() {
			s.State = StateStopped
		}
		s.LogLines = len(p.Logs().Lines())
	}
	if err, ok := m.health[rec.ID]; ok && err != nil {
		s.Err = err.Error()
		if s.State == StateRunning {
			s.State = StateFailed
		}
	}
	if s.State == StateRunning {
		s.Healthy = true
	}
	return s
}

// Logs 返回一个工具的日志行。
func (m *Manager) Logs(id string) ([]Line, error) {
	m.mu.Lock()
	p, ok := m.procs[id]
	m.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("%w: %s (not running)", ErrUnknown, id)
	}
	return p.Logs().Lines(), nil
}

// ExportHook 由宿主实现：卸载前把工具的用户数据导出到宿主 catalog，返回一个
// 引用（路径或 id）。返回空串表示没有数据可导。
type ExportHook func(ctx context.Context, id string) (ref string, err error)

// ConfigCleaner 由宿主实现：清掉工具留下的配置目录。
type ConfigCleaner func(ctx context.Context, id string) error

// Uninstall 是 D5 的卸载语义：停进程 → 清注册 → （导出用户数据）→ 清配置。
// 顺序是刻意的：进程还在就跑数据导出，可能拿到半写状态；先停再导，导出的是
// 一个安静的快照。
func (m *Manager) Uninstall(ctx context.Context, id string, export ExportHook, clean ConfigCleaner) (string, error) {
	if _, err := m.reg.Get(id); err != nil {
		return "", err
	}
	if err := m.Stop(ctx, id); err != nil {
		return "", err
	}
	ref := ""
	if export != nil {
		r, err := export(ctx, id)
		if err != nil {
			return "", fmt.Errorf("tools: export %s: %w", id, err)
		}
		ref = r
	}
	if err := m.reg.Unregister(id); err != nil {
		return "", err
	}
	if clean != nil {
		if err := clean(ctx, id); err != nil {
			return "", fmt.Errorf("tools: clean %s: %w", id, err)
		}
	}
	return ref, nil
}

// 残留扫描：注册表、进程、配置三处都查一遍。验收要求「残留 = 0」，所以它
// 必须可执行，而不是靠人眼看。
type Residue struct {
	Records []string `json:"records"` // 还在注册表里的 id
	Procs   []string `json:"procs"`   // 还在跑的进程 id
	Configs []string `json:"configs"` // 还存在的配置目录
}

// Scan 报告三处残留；全都为空即卸载干净。
func (m *Manager) Scan(configRoot string) Residue {
	var out Residue
	for _, rec := range m.reg.List() {
		out.Records = append(out.Records, rec.ID)
	}
	m.mu.Lock()
	for id, p := range m.procs {
		if p.Running() {
			out.Procs = append(out.Procs, id)
		}
	}
	m.mu.Unlock()
	if configRoot != "" {
		entries, err := os.ReadDir(configRoot)
		if err == nil {
			for _, e := range entries {
				if e.IsDir() {
					out.Configs = append(out.Configs, e.Name())
				}
			}
		}
	}
	return out
}

func (m *Manager) updateState(id string, s State) (Record, error) {
	rec, err := m.reg.Get(id)
	if err != nil {
		return rec, err
	}
	rec.State = string(s)
	return rec, m.reg.Update(rec)
}

// CommandFor 是「按注册 id 拼命令」的便捷方法，给只用 stdio/HTTP 而不想写
// 完整 Adapter 的调用方——清单里的 impl 就是可执行文件路径。
func CommandFor(man *Manifest, root string, args ...string) (*exec.Cmd, error) {
	bin, err := man.Command()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(bin, args...)
	if root != "" {
		cmd.Dir = root
	}
	return cmd, nil
}
