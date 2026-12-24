//go:build !unix && !windows

package workspace

import "context"

func sampleOSProcessMetrics(context.Context, int) (ProcessMetricSample, error) {
	return ProcessMetricSample{}, ErrProcessMetricsUnavailable
}
