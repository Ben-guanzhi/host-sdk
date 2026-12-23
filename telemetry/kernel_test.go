package telemetry

import (
	"strings"
	"testing"

	"github.com/Ben-guanzhi/dbcore/telemetry"
)

func TestKernelSinkBridgesCapabilitiesAndForms(t *testing.T) {
	agg := NewAggregator()
	sink := NewKernelSink(agg)
	sink.Observe("sqlrisk", telemetry.FormEmbedded)
	sink.Observe("sqlformat", telemetry.FormInTree)

	snap := agg.Snapshot()
	if len(snap) != 2 {
		t.Fatalf("snapshot len = %d, want 2", len(snap))
	}
	if got := agg.Total().Value; got != 2 {
		t.Fatalf("total = %d, want 2", got)
	}
}

func TestKernelSinkNilAggregatorIsNoop(t *testing.T) {
	var sink *KernelSink
	sink.Observe("sqlrisk", telemetry.FormSidecar)
}

func TestReportAggregatesByCapabilityAndForm(t *testing.T) {
	agg := NewAggregator()
	sink := NewKernelSink(agg)
	sink.Observe("sqlrisk", telemetry.FormEmbedded)
	sink.Observe("sqlformat", telemetry.FormInTree)
	sink.Observe("sqlrisk", telemetry.FormEmbedded)

	rep := agg.Report()
	if rep.Total != 3 {
		t.Fatalf("total = %d, want 3", rep.Total)
	}
	rendered := rep.Render()
	if !strings.Contains(rendered, "total=3") {
		t.Fatalf("render = %q, want total=3", rendered)
	}
	if !strings.Contains(rendered, "sqlrisk") || !strings.Contains(rendered, "sqlformat") {
		t.Fatalf("render missing capability: %q", rendered)
	}
}
