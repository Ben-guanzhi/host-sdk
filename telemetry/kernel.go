package telemetry

import (
	"github.com/Ben-guanzhi/dbcore/telemetry"
)

// KernelSink 将 dbcore/telemetry 的能力计数桥接到 host-sdk 聚合层。
//
// 隐私红线与 dbcore 保持一致：只接收能力名与形态，不接收参数/内容/时间。
// 聚合中 capability 作为 groupBy，driver/session 留空表示全局维度，
// 因此周期报告可回答“哪些能力/形态被使用”。
type KernelSink struct {
	agg *Aggregator
}

// NewKernelSink 构造一个 dbcore 计数 Sink 适配器。
func NewKernelSink(agg *Aggregator) telemetry.Sink {
	return &KernelSink{agg: agg}
}

// Observe 实现 telemetry.Sink。
func (s *KernelSink) Observe(capability string, form telemetry.Form) {
	if s == nil || s.agg == nil {
		return
	}
	s.agg.ObserveWithForm("", "", capability, mapForm(form))
}

func mapForm(f telemetry.Form) Form {
	switch f {
	case telemetry.FormInTree:
		return FormInTree
	case telemetry.FormSidecar:
		return FormSidecar
	case telemetry.FormEmbedded:
		return FormEmbedded
	case telemetry.FormWasm:
		return FormWasm
	default:
		return Form(f)
	}
}
