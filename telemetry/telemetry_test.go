package telemetry

import (
	"testing"
)

// TestAggregatorObserveByDriver 验证驱动维度优先归类（组内按组名细分）。
func TestAggregatorObserveByDriver(t *testing.T) {
	a := NewAggregator()
	a.Observe("postgres", "s1", "query")
	a.Observe("mysql", "s1", "query")
	a.Observe("postgres", "s1", "query")
	out := a.Snapshot()
	// 两组驱动各一条（值分别为 1 与 2）。
	if len(out) != 2 {
		t.Fatalf("want 2 buckets, got %d: %v", len(out), out)
	}
	total := a.Total()
	if total.Value != 3 {
		t.Fatalf("total = %d, want 3", total.Value)
	}
	sorted := make([]string, 0, len(out))
	for _, m := range out {
		sorted = append(sorted, m.Key)
	}
	for i := 1; i < len(sorted); i++ {
		if sorted[i-1] > sorted[i] {
			t.Fatalf("bucket keys not sorted: %v", sorted)
		}
	}
}

// TestAggregatorSessionGroupBy 验证会话维度按 session + groupBy 细分。
func TestAggregatorSessionGroupBy(t *testing.T) {
	a := NewAggregator()
	a.Observe("", "s1", "query")
	a.Observe("", "s2", "session")
	a.Observe("", "s1", "query")
	out := a.Snapshot()
	if len(out) != 2 {
		t.Fatalf("want 2 buckets, got %d: %v", len(out), out)
	}
	sorted := make([]string, 0, len(out))
	for _, m := range out {
		sorted = append(sorted, m.Key)
	}
	for i := 1; i < len(sorted); i++ {
		if sorted[i-1] > sorted[i] {
			t.Fatalf("bucket keys not sorted: %v", sorted)
		}
	}
	total := a.Total()
	if total.Value != 3 {
		t.Fatalf("total = %d, want 3", total.Value)
	}
}

// TestAggregatorIsEmptyByDefault 验证默认聚合器零值不写入也不返回假数据。
func TestAggregatorIsEmptyByDefault(t *testing.T) {
	a := NewAggregator()
	if len(a.Snapshot()) != 0 {
		t.Fatalf("empty aggregator must have no buckets, got %v", a.Snapshot())
	}
	if a.Total().Value != 0 {
		t.Fatalf("empty total = %d, want 0", a.Total().Value)
	}
}

// TestAggregatorFormDimension 验证 v6 #9 形态维度按 form 细分（冲突：同驱动+会话+
// 组名但不同形态 = 不同桶）。
func TestAggregatorFormDimension(t *testing.T) {
	a := NewAggregator()
	a.ObserveWithForm("postgres", "s1", "query", FormEmbedded)
	a.ObserveWithForm("postgres", "s1", "query", FormSidecar)
	out := a.Snapshot()
	if len(out) != 2 {
		t.Fatalf("want 2 buckets (form-distinct), got %d: %v", len(out), out)
	}
	// 兼容 v3：observe 不带 form 时归到 form="" 桶。
	a2 := NewAggregator()
	a2.Observe("mysql", "s1", "query")
	out2 := a2.Snapshot()
	if len(out2) != 1 {
		t.Fatalf("v3 compatible observe must keep 1 bucket with empty form, got %d: %v", len(out2), out2)
	}
}

// TestFormConstantsCoverDecisionTable 形态枚举覆盖嵌入决策表四形态。
func TestFormConstantsCoverDecisionTable(t *testing.T) {
	got := map[Form]bool{FormInTree: true, FormSidecar: true, FormEmbedded: true, FormWasm: true}
	if len(got) != 4 {
		t.Fatal("expected 4 forms")
	}
}
