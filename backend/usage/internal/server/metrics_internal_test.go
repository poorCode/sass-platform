package server

import (
	"testing"

	"github.com/poorCode/sass-platform/backend/internal/metering"
	"github.com/poorCode/sass-platform/backend/internal/metrics"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

// Review A6: the daily reconciliation gauge is set to the ratio from the
// signal (not the raw token diff), so the > 0.001 alert compares percentages.
func TestObserveMeteringMetric_ReconcileDiffUsesRatio(t *testing.T) {
	m := metrics.NewRegistry(prometheus.NewRegistry())
	observeMeteringMetric(m, metering.Signal{Kind: metering.SignalReconcileDiff, Count: 990, Ratio: 0.099})
	if got := testutil.ToFloat64(m.MeteringReconcileDiff); got != 0.099 {
		t.Fatalf("MeteringReconcileDiff = %v, want ratio 0.099", got)
	}
	// A small absolute token difference below 0.1% must not trip the alert.
	observeMeteringMetric(m, metering.Signal{Kind: metering.SignalReconcileDiff, Count: 1, Ratio: 0.0001})
	if got := testutil.ToFloat64(m.MeteringReconcileDiff); got != 0.0001 {
		t.Fatalf("MeteringReconcileDiff = %v, want 0.0001", got)
	}
	// Other signals still map to their metrics.
	observeMeteringMetric(m, metering.Signal{Kind: metering.SignalXAddFailed})
	if got := testutil.ToFloat64(m.MeteringXADDFailures); got != 1 {
		t.Fatalf("MeteringXADDFailures = %v, want 1", got)
	}
}
