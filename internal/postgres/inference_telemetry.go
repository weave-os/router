package postgres

import (
	"weave-os/router/internal/inference"
	"weave-os/router/internal/telemetry/turnrecord"
)

func inferenceSummaryString(summary *inference.OperationSummary, field func(inference.OperationSummary) string) *string {
	if summary == nil {
		return nil
	}
	return stringPtrOrNil(field(*summary))
}

func turnAccountingOutcome(p turnrecord.InsertTelemetryParams) *string {
	if p.AccountingOutcome != "" {
		return stringPtrOrNil(string(p.AccountingOutcome))
	}
	return inferenceSummaryString(p.Inference, func(s inference.OperationSummary) string { return string(s.AccountingOutcome) })
}

func inferenceUsageKnown(summary *inference.OperationSummary) *bool {
	if summary == nil {
		return nil
	}
	known := summary.Usage.Known
	return &known
}
