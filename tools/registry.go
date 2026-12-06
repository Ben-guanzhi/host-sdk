package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
)

// ErrStore 包裹每一次持久化失败。
var ErrStore = errors.New("tools: store failure")

// ErrUnknown 表示按 id 找不到注册项。
var ErrUnknown = errors.New("tools: unknown tool")

// Record 是注册项的持久化形式。清单原文照存——注册中心不解释它，只负责
// 存下来给管理界面显示（与 extension.Record 同一取舍）。
type Record struct {
	ID       string          `json:"id"`
	Name     string          `json:"name,omitempty"`
	Version  string          `json:"version,omitempty"`
	Protocol string          `json:"protocol,omitempty"`
	State    string          `json:"state"`
	Manifest json.RawMessage `json:"manifest,omitempty"`
}

// Store 让注册表跨宿主重启存活。
type Store interface {
	Load(context.Context) ([]Record, error)
	Save(context.Context, []Record) error
}

// MemoryStore 把记录放在进程内存里，零值可用。
type MemoryStore struct {
	mu      sync.Mutex
	records []Record
}

func (s *MemoryStore) Load(context.Context) ([]Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Record(nil), s.records...), nil
}

func (s *MemoryStore) Save(_ context.Context, records []Record) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.records = append([]Record(nil), records...)
	return nil
}

// FileStore 把记录存成磁盘上一个 JSON 文档。写入走同目录临时文件再 rename，
// 崩溃不会留下半个注册表。
type FileStore struct {
	Path string
}

func (s *FileStore) Load(ctx context.Context) ([]Record, error) {
	data, err := os.ReadFile(s.Path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("%w: %s: %v", ErrStore, s.Path, err)
	}
	var records []Record
	if err := json.Unmarshal(data, &records); err != nil {
		return nil, fmt.Errorf("%w: %s: %v", ErrStore, s.Path, err)
	}
	return records, nil
}

func (s *FileStore) Save(ctx context.Context, records []Record) error {
	data, err := json.MarshalIndent(records, "", "  ")
	if err != nil {
		return fmt.Errorf("%w: %v", ErrStore, err)
	}
	dir := filepath.Dir(s.Path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("%w: %v", ErrStore, err)
	}
	tmp, err := os.CreateTemp(dir, "tools-*.json")
	if err != nil {
		return fmt.Errorf("%w: %v", ErrStore, err)
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("%w: %v", ErrStore, err)
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return fmt.Errorf("%w: %v", ErrStore, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("%w: %v", ErrStore, err)
	}
	if err := os.Rename(tmp.Name(), s.Path); err != nil {
		return fmt.Errorf("%w: %v", ErrStore, err)
	}
	return nil
}

// Registry 是工具注册表：manifest 的存放处，重启后还在。
//
// 它只管"有哪些工具、什么状态"，不碰进程——进程是 Manager 的事。
type Registry struct {
	mu      sync.Mutex
	store   Store
	records map[string]Record
}

// NewRegistry 从 store 读出已有注册项。
func NewRegistry(store Store) (*Registry, error) {
	r := &Registry{store: store, records: map[string]Record{}}
	if store == nil {
		return r, nil
	}
	records, err := store.Load(context.Background())
	if err != nil {
		return nil, err
	}
	for _, rec := range records {
		r.records[rec.ID] = rec
	}
	return r, nil
}

// Register 登记一个工具。已存在同 id 时返回 ErrExists——重复注册多半是
// 清单写重了，静默覆盖会让人以为改的是另一个工具。
var ErrExists = errors.New("tools: already registered")

// Register 加入一个注册项（幂等条件：id 不同）。
func (r *Registry) Register(rec Record) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.records[rec.ID]; ok {
		return fmt.Errorf("%w: %s", ErrExists, rec.ID)
	}
	r.records[rec.ID] = rec
	return r.saveLocked()
}

// Unregister 删除一个注册项。
func (r *Registry) Unregister(id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.records[id]; !ok {
		return fmt.Errorf("%w: %s", ErrUnknown, id)
	}
	delete(r.records, id)
	return r.saveLocked()
}

// Update 更新一个已存在的注册项（状态变化走这里）。
func (r *Registry) Update(rec Record) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.records[rec.ID]; !ok {
		return fmt.Errorf("%w: %s", ErrUnknown, rec.ID)
	}
	r.records[rec.ID] = rec
	return r.saveLocked()
}

// Get 返回一个注册项。
func (r *Registry) Get(id string) (Record, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, ok := r.records[id]
	if !ok {
		return Record{}, fmt.Errorf("%w: %s", ErrUnknown, id)
	}
	return rec, nil
}

// List 按 id 排序返回所有注册项——顺序稳定，界面才不会有抖动。
func (r *Registry) List() []Record {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Record, 0, len(r.records))
	for _, rec := range r.records {
		out = append(out, rec)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (r *Registry) saveLocked() error {
	if r.store == nil {
		return nil
	}
	records := make([]Record, 0, len(r.records))
	for _, rec := range r.records {
		records = append(records, rec)
	}
	sort.Slice(records, func(i, j int) bool { return records[i].ID < records[j].ID })
	return r.store.Save(context.Background(), records)
}
