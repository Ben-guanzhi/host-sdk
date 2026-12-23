package telemetry

import (
	"fmt"
	"strings"
)

// Report 是遥测周期报告的稳定文本/数据视图。
type Report struct {
	Total   uint64   `json:"total"`
	Metrics []Metric `json:"metrics"`
}

// Report 生成当前聚合状态的快照。
func (a *Aggregator) Report() Report {
	if a == nil {
		return Report{}
	}
	return Report{Total: a.Total().Value, Metrics: a.Snapshot()}
}

// Render 输出稳定文本，便于日志/CI/周期报告对比。
func (r Report) Render() string {
	if len(r.Metrics) == 0 {
		return "telemetry: 0 events"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "telemetry: total=%d\n", r.Total)
	for _, m := range r.Metrics {
		fmt.Fprintf(&b, "  %s\t%d\n", m.Key, m.Value)
	}
	return b.String()
}
