package controller

import (
	"context"
	"fmt"
	"reflect"
	"sort"

	researchv1alpha1 "github.com/buljic/research-job-operator/api/v1alpha1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	meta "k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"
)

const (
	experimentRunNameLabel = "research.imad.dev/experimentrun"
	experimentRunUIDLabel  = "research.imad.dev/experimentrun-uid"
	jobAttemptLabel        = "research.imad.dev/attempt"

	artifactEnvName = "ARTIFACT_PATH"
)

// ExperimentRunReconciler reconciles ExperimentRun resources.
type ExperimentRunReconciler struct {
	client.Client
	Scheme   *runtime.Scheme
	Recorder record.EventRecorder
}

// +kubebuilder:rbac:groups=research.imad.dev,resources=experimentruns,verbs=get;list;watch
// +kubebuilder:rbac:groups=research.imad.dev,resources=experimentruns/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=batch,resources=jobs,verbs=create;delete;get;list;watch
// +kubebuilder:rbac:groups="",resources=events,verbs=create;patch

func (r *ExperimentRunReconciler) Reconcile(
	ctx context.Context,
	req ctrl.Request,
) (ctrl.Result, error) {
	logger := log.FromContext(ctx)

	run := &researchv1alpha1.ExperimentRun{}
	if err := r.Get(ctx, req.NamespacedName, run); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	jobs, err := r.jobsForRun(ctx, run)
	if err != nil {
		return ctrl.Result{}, err
	}
	if len(jobs) > 0 {
		return ctrl.Result{}, r.updateRunStatus(ctx, run, jobs)
	}

	job := r.buildJob(run, 0)
	if err := controllerutil.SetControllerReference(run, job, r.Scheme); err != nil {
		return ctrl.Result{}, err
	}

	if err := r.Create(ctx, job); err != nil {
		if apierrors.IsAlreadyExists(err) {
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}

	logger.Info("created experiment job", "job", job.Name)
	r.Recorder.Event(run, corev1.EventTypeNormal, "ExperimentRunStarted", run.Name)
	r.Recorder.Event(run, corev1.EventTypeNormal, "JobCreated", job.Name)
	return ctrl.Result{}, r.updateRunStatus(ctx, run, []batchv1.Job{*job})
}

func (r *ExperimentRunReconciler) jobsForRun(
	ctx context.Context,
	run *researchv1alpha1.ExperimentRun,
) ([]batchv1.Job, error) {
	jobList := &batchv1.JobList{}
	err := r.List(
		ctx,
		jobList,
		client.InNamespace(run.Namespace),
		client.MatchingLabels{
			experimentRunNameLabel: run.Name,
			experimentRunUIDLabel:  string(run.UID),
		},
	)
	if err != nil {
		return nil, err
	}

	jobs := jobList.Items
	sort.SliceStable(jobs, func(i, j int) bool {
		return jobs[i].CreationTimestamp.Before(&jobs[j].CreationTimestamp)
	})
	return jobs, nil
}

func (r *ExperimentRunReconciler) buildJob(
	run *researchv1alpha1.ExperimentRun,
	attempt int32,
) *batchv1.Job {
	parallelism := valueOrInt32(run.Spec.Parallelism, 1)
	completions := valueOrInt32(run.Spec.Completions, 1)
	backoffLimit := int32(0)

	labels := map[string]string{
		experimentRunNameLabel: run.Name,
		experimentRunUIDLabel:  string(run.UID),
		jobAttemptLabel:        fmt.Sprintf("%d", attempt),
	}

	return &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      jobName(run.Name, attempt),
			Namespace: run.Namespace,
			Labels:    labels,
		},
		Spec: batchv1.JobSpec{
			BackoffLimit: &backoffLimit,
			Completions: &completions,
			Parallelism: &parallelism,
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec: corev1.PodSpec{
					RestartPolicy: corev1.RestartPolicyNever,
					Containers: []corev1.Container{
						{
							Name:    "experiment",
							Image:   run.Spec.Image,
							Command: run.Spec.Command,
							Env:     envVars(run.Spec.Env, run.Spec.ArtifactPath),
						},
					},
				},
			},
		},
	}
}

func (r *ExperimentRunReconciler) updateRunStatus(
	ctx context.Context,
	run *researchv1alpha1.ExperimentRun,
	jobs []batchv1.Job,
) error {
	next := run.Status.DeepCopy()
	next.ArtifactLocation = run.Spec.ArtifactPath
	next.Active = 0
	next.Succeeded = 0
	next.Failed = 0

	for _, job := range jobs {
		next.Active += job.Status.Active
		next.Succeeded += job.Status.Succeeded
		next.Failed += job.Status.Failed
	}

	now := metav1.Now()
	if next.StartedAt == nil {
		next.StartedAt = startedAt(jobs, now)
	}

	phase := researchv1alpha1.ExperimentRunPhaseRunning
	reason := "JobsRunning"
	message := "Experiment jobs are running."

	if anyJobComplete(jobs) {
		phase = researchv1alpha1.ExperimentRunPhaseCompleted
		reason = "AllJobsSucceeded"
		message = "Experiment completed successfully."
	} else if anyJobFailed(jobs) {
		phase = researchv1alpha1.ExperimentRunPhaseFailed
		reason = "JobFailed"
		message = "Experiment job failed."
	}

	next.Phase = phase
	if isTerminalPhase(phase) && next.FinishedAt == nil {
		next.FinishedAt = &now
	}

	conditionType := conditionForPhase(phase)
	meta.SetStatusCondition(&next.Conditions, metav1.Condition{
		Type:               conditionType,
		Status:             metav1.ConditionTrue,
		ObservedGeneration: run.Generation,
		Reason:             reason,
		Message:            message,
	})

	if reflect.DeepEqual(run.Status, *next) {
		return nil
	}

	updated := run.DeepCopy()
	updated.Status = *next
	if err := r.Status().Update(ctx, updated); err != nil {
		return err
	}

	switch phase {
	case researchv1alpha1.ExperimentRunPhaseCompleted:
		r.Recorder.Event(
			run,
			corev1.EventTypeNormal,
			"ExperimentRunCompleted",
			"Experiment completed successfully.",
		)
	case researchv1alpha1.ExperimentRunPhaseFailed:
		r.Recorder.Event(
			run,
			corev1.EventTypeWarning,
			"ExperimentRunFailed",
			"Experiment job failed.",
		)
	}
	return nil
}

func startedAt(jobs []batchv1.Job, fallback metav1.Time) *metav1.Time {
	if len(jobs) == 0 {
		return &fallback
	}
	start := jobs[0].CreationTimestamp
	if start.IsZero() {
		start = fallback
	}
	return &start
}

func anyJobComplete(jobs []batchv1.Job) bool {
	for _, job := range jobs {
		if hasJobCondition(job, batchv1.JobComplete) {
			return true
		}
	}
	return false
}

func anyJobFailed(jobs []batchv1.Job) bool {
	for _, job := range jobs {
		if hasJobCondition(job, batchv1.JobFailed) {
			return true
		}
	}
	return false
}

func hasJobCondition(job batchv1.Job, conditionType batchv1.JobConditionType) bool {
	for _, condition := range job.Status.Conditions {
		if condition.Type == conditionType &&
			condition.Status == corev1.ConditionTrue {
			return true
		}
	}
	return false
}

func isTerminalPhase(phase researchv1alpha1.ExperimentRunPhase) bool {
	return phase == researchv1alpha1.ExperimentRunPhaseCompleted ||
		phase == researchv1alpha1.ExperimentRunPhaseFailed ||
		phase == researchv1alpha1.ExperimentRunPhaseTimedOut
}

func conditionForPhase(phase researchv1alpha1.ExperimentRunPhase) string {
	switch phase {
	case researchv1alpha1.ExperimentRunPhaseCompleted:
		return researchv1alpha1.ConditionCompleted
	case researchv1alpha1.ExperimentRunPhaseFailed:
		return researchv1alpha1.ConditionFailed
	case researchv1alpha1.ExperimentRunPhaseTimedOut:
		return researchv1alpha1.ConditionTimedOut
	default:
		return researchv1alpha1.ConditionRunning
	}
}

func jobName(runName string, attempt int32) string {
	return fmt.Sprintf("%s-attempt-%d", runName, attempt)
}

func envVars(values map[string]string, artifactPath string) []corev1.EnvVar {
	env := make([]corev1.EnvVar, 0, len(values)+1)
	for name, value := range values {
		env = append(env, corev1.EnvVar{Name: name, Value: value})
	}
	if artifactPath != "" {
		env = append(env, corev1.EnvVar{
			Name:  artifactEnvName,
			Value: artifactPath,
		})
	}
	sort.SliceStable(env, func(i, j int) bool {
		return env[i].Name < env[j].Name
	})
	return env
}

func valueOrInt32(value *int32, fallback int32) int32 {
	if value == nil || *value == 0 {
		return fallback
	}
	return *value
}

func (r *ExperimentRunReconciler) SetupWithManager(
	mgr ctrl.Manager,
) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&researchv1alpha1.ExperimentRun{}).
		Owns(&batchv1.Job{}).
		Complete(r)
}
