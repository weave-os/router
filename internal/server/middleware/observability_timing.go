package middleware

import (
	"time"

	"weave-os/router/internal/timing"

	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

const criticalPathPrefix = "router.critical_path."

const criticalPathVersion = 1

func WithTimingEntry() gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx, t := timing.WithTiming(c.Request.Context())
		t.StampEntry()
		if span := trace.SpanFromContext(ctx); span.IsRecording() {
			var path *timing.CriticalPath
			ctx, path = timing.WithCriticalPath(ctx, time.Now)
			defer func() { span.SetAttributes(criticalPathAttributes(path.Summary())...) }()
		}
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	}
}

func criticalPathAttributes(summary timing.CriticalPathSummary) []attribute.KeyValue {
	attrs := []attribute.KeyValue{
		attribute.Int(criticalPathPrefix+"version", criticalPathVersion),
		attribute.Bool(criticalPathPrefix+"dispatched", summary.Dispatched),
		attribute.Bool(criticalPathPrefix+"first_output_observed", summary.HasOutput),
		attribute.Int(criticalPathPrefix+"dropped_intervals", summary.DroppedIntervals),
	}
	if summary.HasOutput {
		attrs = append(attrs, nanoseconds("first_output_ns", summary.FirstOutput))
	}
	attrs = appendWindow(attrs, "total", summary, summary.Request)
	return appendWindow(attrs, "pre_dispatch", summary, summary.PreDispatch)
}

func appendWindow(attrs []attribute.KeyValue, name string, summary timing.CriticalPathSummary, window timing.Window) []attribute.KeyValue {
	attrs = append(attrs,
		nanoseconds(name+"_ns", window.Total),
		nanoseconds(name+"_unattributed_ns", window.Unattributed),
		nanoseconds(name+"_coarse_ns", window.Coarse),
	)
	for i, elapsed := range window.Stages {
		if stage := timing.Stage(i); summary.Observed(stage) {
			attrs = append(attrs, nanoseconds(name+".stage."+stage.String()+"_ns", elapsed))
		}
	}
	return attrs
}

func nanoseconds(name string, elapsed time.Duration) attribute.KeyValue {
	return attribute.Int64(criticalPathPrefix+name, elapsed.Nanoseconds())
}
