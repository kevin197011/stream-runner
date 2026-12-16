// Copyright (c) 2026 kk
//
// This software is released under the MIT License.
// https://opensource.org/licenses/MIT

package runner

import (
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

const defaultMetricsAddr = ":9108"

var (
	metricsReg = prometheus.NewRegistry()

	streamUp = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "stream_runner_stream_up",
		Help: "1 if the relay is running for the stream, else 0",
	}, []string{"stream_id"})

	relayRestarts = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "stream_runner_relay_restarts_total",
		Help: "Times the relay exited and the worker scheduled a retry",
	}, []string{"stream_id"})

	behindSeconds = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "stream_runner_behind_seconds",
		Help: "How far media time lags wall time for the live pull (seconds)",
	}, []string{"stream_id"})

	bitstreamFaults = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "stream_runner_bitstream_faults_total",
		Help: "Times the relay exited because outbound video NALUs looked corrupt",
	}, []string{"stream_id"})

	publishDrops = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "stream_runner_publish_drops_total",
		Help: "Packets not queued because the publish side fell behind",
	}, []string{"stream_id"})
)

func init() {
	metricsReg.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
		streamUp,
		relayRestarts,
		behindSeconds,
		bitstreamFaults,
		publishDrops,
	)
}

// MetricsAddrFromEnv returns the listen address.
// Unset → :9108. Empty string → metrics disabled.
func MetricsAddrFromEnv() string {
	v, ok := os.LookupEnv("METRICS_ADDR")
	if !ok {
		return defaultMetricsAddr
	}
	return v
}

// StartMetricsServer serves /metrics. Empty addr is a no-op.
func StartMetricsServer(addr string) {
	if addr == "" {
		slog.Info("metrics disabled (METRICS_ADDR empty)")
		return
	}
	mux := http.NewServeMux()
	mux.Handle("/metrics", promhttp.HandlerFor(metricsReg, promhttp.HandlerOpts{}))
	srv := &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		slog.Info("metrics listening", "addr", addr, "path", "/metrics")
		if err := srv.ListenAndServe(); err != nil {
			slog.Error("metrics server stopped", "error", err)
		}
	}()
}

func setStreamUp(streamID string, up bool) {
	v := 0.0
	if up {
		v = 1
	}
	streamUp.WithLabelValues(streamID).Set(v)
}

func incRelayRestarts(streamID string) {
	relayRestarts.WithLabelValues(streamID).Inc()
}

func setBehindSeconds(streamID string, seconds float64) {
	behindSeconds.WithLabelValues(streamID).Set(seconds)
}

func incBitstreamFaults(streamID string) {
	bitstreamFaults.WithLabelValues(streamID).Inc()
}

func incPublishDrops(streamID string) {
	publishDrops.WithLabelValues(streamID).Inc()
}

// deleteStreamMetrics drops per-stream series so removed ids do not leak labels.
func deleteStreamMetrics(streamID string) {
	streamUp.DeleteLabelValues(streamID)
	relayRestarts.DeleteLabelValues(streamID)
	behindSeconds.DeleteLabelValues(streamID)
	bitstreamFaults.DeleteLabelValues(streamID)
	publishDrops.DeleteLabelValues(streamID)
}
