package controller

import (
	"context"
	"fmt"
	"reflect"
	"sort"
	"strconv"
	"time"

	researchv1alpha1 "github.com/buljic/research-job-operator/api/v1alpha1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	meta "k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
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
	jobRoleLabel           = "research.imad.dev/job-role"

	experimentJobRole = "experiment"
	artifactJobRole   = "artifact-upload"

	experimentRunFinalizer = "research.imad.dev/experimentrun-finalizer"

	artifactEnvName       = "ARTIFACT_PATH"
	artifactVolumeName    = "artifacts"
	s3EndpointEnvName     = "S3_ENDPOINT"
	s3AccessKeyEnvName    = "AWS_ACCESS_KEY_ID"
	s3SecretKeyEnvName    = "AWS_SECRET_ACCESS_KEY"
	artifactLocalPathEnv  = "ARTIFACT_LOCAL_PATH"
	artifactRemotePathEnv = "ARTIFACT_DESTINATION"
)

// ExperimentRunReconciler reconciles ExperimentRun resources.
type ExperimentRunReconciler struct {
	client.Client
	Scheme   *runtime.Scheme
	Recorder record.EventRecorder
}

// +kubebuilder:rbac:groups=research.imad.dev,resources=experimentruns,verbs=get;list;watch;update;patch
// +kubebuilder:rbac:groups=research.imad.dev,resources=experimentruns/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=batch,resources=jobs,verbs=create;delete;get;list;watch
// +kubebuilder:rbac:groups="",resources=persistentvolumeclaims,verbs=create;delete;get;list;watch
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

	if !run.ObjectMeta.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, r.finalizeExperimentRun(ctx, run)
	}
	if !controllerutil.ContainsFinalizer(run, experimentRunFinalizer) {
		controllerutil.AddFinalizer(run, experimentRunFinalizer)
		if err := r.Update(ctx, run); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{Requeue: true}, nil
	}

	jobs, err := r.jobsForRun(ctx, run)
	if err != nil {
		return ctrl.Result{}, err
	}
	experimentJobs := jobsByRole(jobs, experimentJobRole)
	uploadJobs := jobsByRole(jobs, artifactJobRole)

	if isTerminalPhase(run.Status.Phase) {
		if err := r.cleanupTerminalArtifacts(ctx, run); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{}, nil
	}
	if len(experimentJobs) > 0 {
		if r.hasTimedOut(run) {
			return ctrl.Result{}, r.markTimedOut(ctx, run, jobs, experimentJobs)
		}

		latest := experimentJobs[len(experimentJobs)-1]
		if hasJobCondition(latest, batchv1.JobFailed) {
			return r.reconcileFailedJob(ctx, run, experimentJobs, latest)
		}
		if hasJobCondition(latest, batchv1.JobComplete) {
			return r.reconcileArtifactUpload(ctx, run, jobs, experimentJobs, uploadJobs)
		}
		return r.timeoutRequeue(run), r.updateRunStatus(
			ctx,
			run,
			experimentJobs,
			researchv1alpha1.ExperimentRunPhaseRunning,
			"JobsRunning",
			"Experiment jobs are running.",
		)
	}

	if run.Spec.ArtifactUploadEnabled() {
		if err := r.ensureArtifactPVC(ctx, run); err != nil {
			return ctrl.Result{}, err
		}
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
	return r.timeoutRequeue(run), r.updateRunStatus(
		ctx,
		run,
		[]batchv1.Job{*job},
		researchv1alpha1.ExperimentRunPhaseRunning,
		"JobsRunning",
		"Experiment jobs are running.",
	)
}

func (r *ExperimentRunReconciler) reconcileFailedJob(
	ctx context.Context,
	run *researchv1alpha1.ExperimentRun,
	experimentJobs []batchv1.Job,
	latest batchv1.Job,
) (ctrl.Result, error) {
	r.Recorder.Event(
		run,
		corev1.EventTypeWarning,
		"JobFailed",
		latest.Name,
	)

	attempt := attemptForJob(latest)
	if attempt >= valueOrInt32(run.Spec.Retries, 1) {
		return ctrl.Result{}, r.updateRunStatus(
			ctx,
			run,
			experimentJobs,
			researchv1alpha1.ExperimentRunPhaseFailed,
			"JobFailed",
			"Experiment job failed.",
		)
	}

	nextAttempt := attempt + 1
	job := r.buildJob(run, nextAttempt)
	if err := controllerutil.SetControllerReference(run, job, r.Scheme); err != nil {
		return ctrl.Result{}, err
	}
	if err := r.Create(ctx, job); err != nil {
		if !apierrors.IsAlreadyExists(err) {
			return ctrl.Result{}, err
		}
	}

	r.Recorder.Eventf(
		run,
		corev1.EventTypeNormal,
		"RetryScheduled",
		"Scheduled retry attempt %d.",
		nextAttempt,
	)
	recordRetryMetric()
	experimentJobs = append(experimentJobs, *job)
	return r.timeoutRequeue(run), r.updateRunStatus(
		ctx,
		run,
		experimentJobs,
		researchv1alpha1.ExperimentRunPhaseRunning,
		"JobsRunning",
		"Experiment jobs are running.",
	)
}

func (r *ExperimentRunReconciler) reconcileArtifactUpload(
	ctx context.Context,
	run *researchv1alpha1.ExperimentRun,
	allJobs []batchv1.Job,
	experimentJobs []batchv1.Job,
	uploadJobs []batchv1.Job,
) (ctrl.Result, error) {
	if !run.Spec.ArtifactUploadEnabled() {
		return ctrl.Result{}, r.updateRunStatus(
			ctx,
			run,
			experimentJobs,
			researchv1alpha1.ExperimentRunPhaseCompleted,
			"AllJobsSucceeded",
			"Experiment completed successfully.",
		)
	}

	if len(uploadJobs) == 0 {
		if err := r.ensureArtifactPVC(ctx, run); err != nil {
			return ctrl.Result{}, err
		}
		job := r.buildUploadJob(run)
		if err := controllerutil.SetControllerReference(run, job, r.Scheme); err != nil {
			return ctrl.Result{}, err
		}
		if err := r.Create(ctx, job); err != nil {
			if !apierrors.IsAlreadyExists(err) {
				return ctrl.Result{}, err
			}
		}
		r.Recorder.Event(run, corev1.EventTypeNormal, "ArtifactUploadScheduled", job.Name)
		return r.timeoutRequeue(run), r.updateRunStatus(
			ctx,
			run,
			experimentJobs,
			researchv1alpha1.ExperimentRunPhaseArtifacts,
			"ArtifactUploadRunning",
			"Experiment succeeded and artifacts are being uploaded.",
		)
	}

	latestUpload := uploadJobs[len(uploadJobs)-1]
	if hasJobCondition(latestUpload, batchv1.JobComplete) {
		if err := r.updateRunStatus(
			ctx,
			run,
			experimentJobs,
			researchv1alpha1.ExperimentRunPhaseCompleted,
			"ArtifactsUploaded",
			"Experiment completed and artifacts were uploaded.",
		); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{}, r.cleanupTerminalArtifacts(ctx, run)
	}
	if hasJobCondition(latestUpload, batchv1.JobFailed) {
		return ctrl.Result{}, r.updateRunStatus(
			ctx,
			run,
			experimentJobs,
			researchv1alpha1.ExperimentRunPhaseFailed,
			"ArtifactUploadFailed",
			"Experiment succeeded but artifact upload failed.",
		)
	}

	if r.hasTimedOut(run) {
		return ctrl.Result{}, r.markTimedOut(ctx, run, allJobs, experimentJobs)
	}
	return r.timeoutRequeue(run), r.updateRunStatus(
		ctx,
		run,
		experimentJobs,
		researchv1alpha1.ExperimentRunPhaseArtifacts,
		"ArtifactUploadRunning",
		"Experiment succeeded and artifacts are being uploaded.",
	)
}

func (r *ExperimentRunReconciler) markTimedOut(
	ctx context.Context,
	run *researchv1alpha1.ExperimentRun,
	jobs []batchv1.Job,
	experimentJobs []batchv1.Job,
) error {
	for i := range jobs {
		job := &jobs[i]
		if hasJobCondition(*job, batchv1.JobComplete) ||
			hasJobCondition(*job, batchv1.JobFailed) {
			continue
		}
		if err := r.Delete(ctx, job); err != nil {
			if !apierrors.IsNotFound(err) {
				return err
			}
		}
	}

	next := run.Status.DeepCopy()
	now := metav1.Now()
	next.Phase = researchv1alpha1.ExperimentRunPhaseTimedOut
	next.FinishedAt = &now
	next.ArtifactLocation = run.Spec.EffectiveArtifactDestination()
	next.Active = 0
	next.Succeeded = 0
	next.Failed = 0
	for _, job := range experimentJobs {
		next.Succeeded += job.Status.Succeeded
		next.Failed += job.Status.Failed
	}
	if next.StartedAt == nil {
		next.StartedAt = startedAt(experimentJobs, now)
	}
	next.ArtifactPVC = artifactPVCName(run.Name)
	next.ArtifactUploadJob = uploadJobName(run.Name)

	meta.SetStatusCondition(&next.Conditions, metav1.Condition{
		Type:               researchv1alpha1.ConditionTimedOut,
		Status:             metav1.ConditionTrue,
		ObservedGeneration: run.Generation,
		Reason:             "TimeoutExceeded",
		Message:            "Experiment exceeded timeoutSeconds.",
	})

	updated := run.DeepCopy()
	updated.Status = *next
	if err := r.Status().Update(ctx, updated); err != nil {
		return err
	}
	recordTerminalMetrics(run, run.Status.Phase, *next)

	r.Recorder.Event(
		run,
		corev1.EventTypeWarning,
		"ExperimentRunFailed",
		"Experiment timed out.",
	)
	return r.cleanupTerminalArtifacts(ctx, updated)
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
		leftAttempt := attemptForJob(jobs[i])
		rightAttempt := attemptForJob(jobs[j])
		if leftAttempt != rightAttempt {
			return leftAttempt < rightAttempt
		}
		return jobs[i].CreationTimestamp.Before(&jobs[j].CreationTimestamp)
	})
	return jobs, nil
}

func jobsByRole(jobs []batchv1.Job, role string) []batchv1.Job {
	filtered := make([]batchv1.Job, 0, len(jobs))
	for _, job := range jobs {
		if jobRole(job) == role {
			filtered = append(filtered, job)
		}
	}
	return filtered
}

func jobRole(job batchv1.Job) string {
	if role := job.Labels[jobRoleLabel]; role != "" {
		return role
	}
	return experimentJobRole
}

func (r *ExperimentRunReconciler) ensureArtifactPVC(
	ctx context.Context,
	run *researchv1alpha1.ExperimentRun,
) error {
	pvc, err := r.buildArtifactPVC(run)
	if err != nil {
		return err
	}
	if artifactRetention(run) == researchv1alpha1.ArtifactRetentionDelete {
		if err := controllerutil.SetControllerReference(run, pvc, r.Scheme); err != nil {
			return err
		}
	}
	if err := r.Create(ctx, pvc); err != nil {
		if !apierrors.IsAlreadyExists(err) {
			return err
		}
	}
	return nil
}

func (r *ExperimentRunReconciler) buildArtifactPVC(
	run *researchv1alpha1.ExperimentRun,
) (*corev1.PersistentVolumeClaim, error) {
	quantity, err := resource.ParseQuantity(artifactStorage(run))
	if err != nil {
		return nil, err
	}
	pvc := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:      artifactPVCName(run.Name),
			Namespace: run.Namespace,
			Labels: map[string]string{
				experimentRunNameLabel: run.Name,
				experimentRunUIDLabel:  string(run.UID),
			},
		},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes: []corev1.PersistentVolumeAccessMode{
				corev1.ReadWriteOnce,
			},
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceStorage: quantity,
				},
			},
		},
	}
	if run.Spec.Artifact != nil &&
		run.Spec.Artifact.PVC != nil &&
		run.Spec.Artifact.PVC.StorageClassName != nil {
		pvc.Spec.StorageClassName = run.Spec.Artifact.PVC.StorageClassName
	}
	return pvc, nil
}

func (r *ExperimentRunReconciler) finalizeExperimentRun(
	ctx context.Context,
	run *researchv1alpha1.ExperimentRun,
) error {
	if !controllerutil.ContainsFinalizer(run, experimentRunFinalizer) {
		return nil
	}
	if artifactRetention(run) == researchv1alpha1.ArtifactRetentionDelete {
		if err := r.deleteArtifactPVC(ctx, run); err != nil {
			return err
		}
	}
	controllerutil.RemoveFinalizer(run, experimentRunFinalizer)
	return r.Update(ctx, run)
}

func (r *ExperimentRunReconciler) cleanupTerminalArtifacts(
	ctx context.Context,
	run *researchv1alpha1.ExperimentRun,
) error {
	if !run.Spec.ArtifactUploadEnabled() {
		return nil
	}
	if artifactRetention(run) != researchv1alpha1.ArtifactRetentionDelete {
		return nil
	}
	return r.deleteArtifactPVC(ctx, run)
}

func (r *ExperimentRunReconciler) deleteArtifactPVC(
	ctx context.Context,
	run *researchv1alpha1.ExperimentRun,
) error {
	pvc := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:      artifactPVCName(run.Name),
			Namespace: run.Namespace,
		},
	}
	if err := r.Delete(ctx, pvc); err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	return nil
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
		jobRoleLabel:           experimentJobRole,
	}
	volumeMounts := []corev1.VolumeMount{}
	volumes := []corev1.Volume{}
	if run.Spec.ArtifactUploadEnabled() {
		volumeMounts = append(volumeMounts, corev1.VolumeMount{
			Name:      artifactVolumeName,
			MountPath: artifactLocalPath(run),
		})
		volumes = append(volumes, corev1.Volume{
			Name: artifactVolumeName,
			VolumeSource: corev1.VolumeSource{
				PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
					ClaimName: artifactPVCName(run.Name),
				},
			},
		})
	}

	return &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      jobName(run.Name, attempt),
			Namespace: run.Namespace,
			Labels:    labels,
		},
		Spec: batchv1.JobSpec{
			BackoffLimit: &backoffLimit,
			Completions:  &completions,
			Parallelism:  &parallelism,
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec: corev1.PodSpec{
					RestartPolicy: corev1.RestartPolicyNever,
					Containers: []corev1.Container{
						{
							Name:         "experiment",
							Image:        run.Spec.Image,
							Command:      run.Spec.Command,
							Env:          envVars(run.Spec.Env, run.Spec.EffectiveArtifactDestination()),
							VolumeMounts: volumeMounts,
						},
					},
					Volumes: volumes,
				},
			},
		},
	}
}

func (r *ExperimentRunReconciler) buildUploadJob(
	run *researchv1alpha1.ExperimentRun,
) *batchv1.Job {
	backoffLimit := valueOrInt32(run.Spec.Artifact.Upload.BackoffLimit, 1)
	labels := map[string]string{
		experimentRunNameLabel: run.Name,
		experimentRunUIDLabel:  string(run.UID),
		jobAttemptLabel:        "0",
		jobRoleLabel:           artifactJobRole,
	}
	secretRef := run.Spec.Artifact.Upload.EndpointSecretRef

	return &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      uploadJobName(run.Name),
			Namespace: run.Namespace,
			Labels:    labels,
		},
		Spec: batchv1.JobSpec{
			BackoffLimit: &backoffLimit,
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec: corev1.PodSpec{
					RestartPolicy: corev1.RestartPolicyNever,
					Containers: []corev1.Container{
						{
							Name:    "artifact-uploader",
							Image:   run.Spec.Artifact.Upload.Image,
							Command: []string{"/bin/sh", "-c"},
							Args: []string{
								"set -eu\n" +
									"target=\"${ARTIFACT_DESTINATION#s3://}\"\n" +
									"bucket=\"${target%%/*}\"\n" +
									"mc alias set artifact \"$S3_ENDPOINT\" \"$AWS_ACCESS_KEY_ID\" \"$AWS_SECRET_ACCESS_KEY\"\n" +
									"mc mb --ignore-existing \"artifact/$bucket\"\n" +
									"mc cp --recursive \"$ARTIFACT_LOCAL_PATH\" \"artifact/$target\"\n",
							},
							Env: []corev1.EnvVar{
								{Name: artifactLocalPathEnv, Value: artifactLocalPath(run)},
								{Name: artifactRemotePathEnv, Value: run.Spec.EffectiveArtifactDestination()},
								secretEnvVar(s3EndpointEnvName, secretRef.Name, secretRef.EndpointKey),
								secretEnvVar(s3AccessKeyEnvName, secretRef.Name, secretRef.AccessKeyIDKey),
								secretEnvVar(s3SecretKeyEnvName, secretRef.Name, secretRef.SecretAccessKeyKey),
							},
							VolumeMounts: []corev1.VolumeMount{
								{
									Name:      artifactVolumeName,
									MountPath: artifactLocalPath(run),
								},
							},
						},
					},
					Volumes: []corev1.Volume{
						{
							Name: artifactVolumeName,
							VolumeSource: corev1.VolumeSource{
								PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
									ClaimName: artifactPVCName(run.Name),
								},
							},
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
	phase researchv1alpha1.ExperimentRunPhase,
	reason string,
	message string,
) error {
	next := run.Status.DeepCopy()
	next.ArtifactLocation = run.Spec.EffectiveArtifactDestination()
	if run.Spec.ArtifactUploadEnabled() {
		next.ArtifactPVC = artifactPVCName(run.Name)
		next.ArtifactUploadJob = uploadJobName(run.Name)
	}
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
	experimentRunActiveJobs.WithLabelValues(run.Namespace, run.Name).Set(float64(next.Active))

	switch phase {
	case researchv1alpha1.ExperimentRunPhaseCompleted:
		recordTerminalMetrics(run, run.Status.Phase, *next)
		r.Recorder.Event(
			run,
			corev1.EventTypeNormal,
			"ExperimentRunCompleted",
			"Experiment completed successfully.",
		)
	case researchv1alpha1.ExperimentRunPhaseFailed:
		recordTerminalMetrics(run, run.Status.Phase, *next)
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
	case researchv1alpha1.ExperimentRunPhaseArtifacts:
		return researchv1alpha1.ConditionCollectingArtifacts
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

func uploadJobName(runName string) string {
	return fmt.Sprintf("%s-upload-artifacts", runName)
}

func artifactPVCName(runName string) string {
	return fmt.Sprintf("%s-artifacts", runName)
}

func artifactLocalPath(run *researchv1alpha1.ExperimentRun) string {
	if run.Spec.Artifact != nil && run.Spec.Artifact.LocalPath != "" {
		return run.Spec.Artifact.LocalPath
	}
	return "/artifacts"
}

func artifactStorage(run *researchv1alpha1.ExperimentRun) string {
	if run.Spec.Artifact != nil &&
		run.Spec.Artifact.PVC != nil &&
		run.Spec.Artifact.PVC.Storage != "" {
		return run.Spec.Artifact.PVC.Storage
	}
	return "1Gi"
}

func artifactRetention(run *researchv1alpha1.ExperimentRun) researchv1alpha1.ArtifactRetentionPolicy {
	if run.Spec.Artifact != nil && run.Spec.Artifact.Retention != "" {
		return run.Spec.Artifact.Retention
	}
	return researchv1alpha1.ArtifactRetentionRetain
}

func secretEnvVar(name, secretName, key string) corev1.EnvVar {
	return corev1.EnvVar{
		Name: name,
		ValueFrom: &corev1.EnvVarSource{
			SecretKeyRef: &corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: secretName},
				Key:                  key,
			},
		},
	}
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

func valueOrInt64(value *int64, fallback int64) int64 {
	if value == nil || *value == 0 {
		return fallback
	}
	return *value
}

func (r *ExperimentRunReconciler) hasTimedOut(
	run *researchv1alpha1.ExperimentRun,
) bool {
	if run.Status.StartedAt == nil {
		return false
	}
	timeout := valueOrInt64(run.Spec.TimeoutSeconds, 600)
	deadline := run.Status.StartedAt.Add(time.Duration(timeout) * time.Second)
	return time.Now().After(deadline)
}

func (r *ExperimentRunReconciler) timeoutRequeue(
	run *researchv1alpha1.ExperimentRun,
) ctrl.Result {
	if run.Status.StartedAt == nil || isTerminalPhase(run.Status.Phase) {
		if isTerminalPhase(run.Status.Phase) {
			return ctrl.Result{}
		}
		timeout := valueOrInt64(run.Spec.TimeoutSeconds, 600)
		return ctrl.Result{RequeueAfter: time.Duration(timeout) * time.Second}
	}
	timeout := valueOrInt64(run.Spec.TimeoutSeconds, 600)
	deadline := run.Status.StartedAt.Add(time.Duration(timeout) * time.Second)
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return ctrl.Result{Requeue: true}
	}
	return ctrl.Result{RequeueAfter: remaining}
}

func attemptForJob(job batchv1.Job) int32 {
	value := job.Labels[jobAttemptLabel]
	attempt, err := strconv.Atoi(value)
	if err != nil {
		return 0
	}
	return int32(attempt)
}

func (r *ExperimentRunReconciler) SetupWithManager(
	mgr ctrl.Manager,
) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&researchv1alpha1.ExperimentRun{}).
		Owns(&batchv1.Job{}).
		Complete(r)
}
