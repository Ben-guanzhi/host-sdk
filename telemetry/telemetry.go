// Package telemetry 提供 host-sdk 侧的聚合层：按驱动 / 会话 / 查询维度汇总
// 运行时指标（v3 #8，张力 5）。
//
// 设计原则（v3 硬约束）：
//   - **内核只出接口，不强制依赖**：本包定义可选的 MetricsSink 接口；
//     宿主是否接入内核的 metrics 完全由宿主决定，接入与否都不增加宿主构建成本
//     （不强制 import、不插入强制调用点）。这是「内核保持纯内核」的延续——
//     聚合逻辑是宿主侧的运维需求，不应成为内核的硬契约。
//   - **聚合只在 L2（host-sdk）**，内核不直接持有指标计数：聚合是诊断需要，
//     内核的生产路径零副作用。
//   - 计数口径固定：这些是「进程启动以来的累计值」，与 connector 生命周期无关，
//     调用方如需增量必须自行采样两次相减（与 #6 db.stats 工具语义一致）。
//
// 当前实现为内存累加聚合（零外部依赖），接口后续可接任何聚合后端（远程上报、
// 本地文件等），聚合逻辑不变。
package telemetry

import (
	"fmt"
	"sort"
	"sync"
)

// Metric 是单条指标计数（一个维度上的累计值）。
type Metric struct {
	Key   string
	Value uint64
}

// Add 累加到 Value（返回自身，便于链式/直接赋值）。
func (m Metric) Add(n uint64) Metric {
	m.Value += n
	return m
}

// 聚合维度的键（驱动 / 会话 / 查询）。v6 #9 增加形态维度（in-tree / sidecar /
// embedded / wasm），使「形态使用」周期报告可出（张力 2）。
//
// Form 为 "" 表示未指定（继承 driver 优先口径），与 v3 行为兼容。
type BucketKey struct {
	Driver  string
	Session string
	GroupBy string
	Form    Form
}

// String returns a stable dimension key used for reporting and diffing.
func (bk BucketKey) String() string {
	if bk.Driver != "" {
		return fmt.Sprintf("driver=%s group=%s form=%s", bk.Driver, bk.GroupBy, bk.Form)
	}
	return fmt.Sprintf("session=%s group=%s form=%s", bk.Session, bk.GroupBy, bk.Form)
}

// Form 是能力调用的形态路径（对应 dbcore/embedded 决策表：树内 / sidecar /
// 嵌入库 / wasm）。这是 v6 #9 新增的聚合维度——形态收敛评估（#7）的实证落点。
type Form string

const (
	FormInTree   Form = "in-tree"
	FormSidecar  Form = "sidecar"
	FormEmbedded Form = "embedded"
	FormWasm     Form = "wasm"
)

// Aggregator 是可选的指标聚合器。零值 NewAggregator 即一个空的聚合状态。
type Aggregator struct {
	mu      sync.Mutex
	metrics map[BucketKey]Metric
	// total 是全部维度合计（诊断汇总用）。
	total Metric
}

// NewAggregator 构造空聚合器。
func NewAggregator() *Aggregator {
	return &Aggregator{metrics: map[BucketKey]Metric{}}
}

// Observe 累加一条指标到指定维度。driver 非空时按驱动归类，否则归到
// session（组内按 session 再细分）；groupBy 非空时按组名细分。
//
// 零开销：无 metrics 接入的宿主不调用本方法，聚合器永远不会被写，计数器为空。
func (a *Aggregator) Observe(driver, session, groupBy string) {
	a.ObserveWithForm(driver, session, groupBy, Form(""))
}

// ObserveWithForm 同 Observe，额外指定能力调用的形态路径（v6 #9）。
// form 传 "" 等价于 Observe（兼容 v3 调用）。
// 形态维度是形态收敛评估（#7）的实证落点：聚合同一形态路径上的调用次数，
// 为「哪些形态真被用、哪些场景选错」提供数据。
func (a *Aggregator) ObserveWithForm(driver, session, groupBy string, form Form) {
	if driver != "" {
		bk := BucketKey{Driver: driver, GroupBy: groupBy, Form: form}
		a.mu.Lock()
		a.metrics[bk] = a.metrics[bk].Add(1)
		a.total = a.total.Add(1)
		a.mu.Unlock()
		return
	}
	bk := BucketKey{Session: session, GroupBy: groupBy, Form: form}
	a.mu.Lock()
	a.metrics[bk] = a.metrics[bk].Add(1)
	a.total = a.total.Add(1)
	a.mu.Unlock()
}

// Snapshot 返回当前全部维度的计数（按维度名排序，稳定输出便于 diff）。
func (a *Aggregator) Snapshot() []Metric {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]Metric, 0, len(a.metrics))
	for bk, m := range a.metrics {
		m.Key = bk.String()
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Key != out[j].Key {
			return out[i].Key < out[j].Key
		}
		return out[i].Value < out[j].Value
	})
	return out
}

// Total 返回全部维度合计（不含维度名，纯数值汇总）。
func (a *Aggregator) Total() Metric {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.total
}
