package controller

import (
	researchv1alpha1 "github.com/buljic/research-job-operator/api/v1alpha1"
	"github.com/prometheus/client_golang/prometheus"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

var (
	experimentRunsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "experiment_runs_total",
			Help: "Total ExperimentRuns that reached a terminal phase.",
		},
		[]string{"phase"},
	)
	experimentRunDurationSeconds = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "experiment_run_duration_seconds",
			Help:    "ExperimentRun duration from start to terminal phase.",
			Buckets: prometheus.DefBuckets,
		},
		[]string{"phase"},
	)
	experimentRunFailuresTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "experiment_run_failures_total",
			Help: "Total failed ExperimentRuns by reason.",
		},
		[]string{"reason"},
	)
	experimentRunRetriesTotal = prometheus.NewCounter(
		prometheus.CounterOpts{
			Name: "experiment_run_retries_total",
			Help: "Total ExperimentRun retry Jobs scheduled.",
		},
	)
	experimentRunActiveJobs = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "experiment_run_active_jobs",
			Help: "Active experiment pods by ExperimentRun.",
		},
		[]string{"namespace", "name"},
	)
)

func init() {
	prometheus.MustRegister(
		experimentRunsTotal,
		experimentRunDurationSeconds,
		experimentRunFailuresTotal,
		experimentRunRetriesTotal,
		experimentRunActiveJobs,
	)
}

func recordRetryMetric() {
	experimentRunRetriesTotal.Inc()
}

func recordTerminalMetrics(
	run *researchv1alpha1.ExperimentRun,
	previousPhase researchv1alpha1.ExperimentRunPhase,
	status researchv1alpha1.ExperimentRunStatus,
) {
	if previousPhase == status.Phase {
		return
	}
	phase := string(status.Phase)
	experimentRunsTotal.WithLabelValues(phase).Inc()
	experimentRunActiveJobs.WithLabelValues(run.Namespace, run.Name).Set(0)

	if status.StartedAt != nil && status.FinishedAt != nil {
		experimentRunDurationSeconds.WithLabelValues(phase).Observe(
			durationSeconds(*status.StartedAt, *status.FinishedAt),
		)
	}
	if status.Phase == researchv1alpha1.ExperimentRunPhaseFailed {
		reason := terminalReason(status)
		experimentRunFailuresTotal.WithLabelValues(reason).Inc()
	}
}

func durationSeconds(start, finish metav1.Time) float64 {
	duration := finish.Sub(start.Time)
	if duration < 0 {
		return 0
	}
	return duration.Seconds()
}

func terminalReason(status researchv1alpha1.ExperimentRunStatus) string {
	conditionType := conditionForPhase(status.Phase)
	for _, condition := range status.Conditions {
		if condition.Type == conditionType && condition.Reason != "" {
			return condition.Reason
		}
	}
	return "Unknown"
}
