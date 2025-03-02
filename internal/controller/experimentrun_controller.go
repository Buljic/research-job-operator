package controller

import (
	"context"
	"fmt"
	"sort"

	researchv1alpha1 "github.com/buljic/research-job-operator/api/v1alpha1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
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
		return ctrl.Result{}, nil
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
	r.Recorder.Event(run, corev1.EventTypeNormal, "JobCreated", job.Name)
	return ctrl.Result{}, nil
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
