package controller

import (
	"context"
	"testing"
	"time"

	researchv1alpha1 "github.com/buljic/research-job-operator/api/v1alpha1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestReconcileCreatesJobAndRunningStatus(t *testing.T) {
	ctx := context.Background()
	run := experimentRun("demo-success")
	reconciler := testReconciler(t, run)

	_, err := reconciler.Reconcile(ctx, requestFor(run))
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	job := &batchv1.Job{}
	err = reconciler.Get(ctx, client.ObjectKey{
		Namespace: run.Namespace,
		Name:      "demo-success-attempt-0",
	}, job)
	if err != nil {
		t.Fatalf("get job: %v", err)
	}

	if len(job.OwnerReferences) != 1 {
		t.Fatalf("owner refs = %d, want 1", len(job.OwnerReferences))
	}
	if job.Spec.Parallelism == nil || *job.Spec.Parallelism != 2 {
		t.Fatalf("parallelism = %v, want 2", job.Spec.Parallelism)
	}
	if got := envValue(job.Spec.Template.Spec.Containers[0].Env, artifactEnvName); got == "" {
		t.Fatalf("artifact env was not set")
	}

	updated := &researchv1alpha1.ExperimentRun{}
	if err := reconciler.Get(ctx, requestFor(run).NamespacedName, updated); err != nil {
		t.Fatalf("get run: %v", err)
	}
	if updated.Status.Phase != researchv1alpha1.ExperimentRunPhaseRunning {
		t.Fatalf("phase = %q, want Running", updated.Status.Phase)
	}
}

func TestReconcileRetriesFailedJob(t *testing.T) {
	ctx := context.Background()
	run := experimentRun("demo-failure")
	run.Status.StartedAt = &metav1.Time{Time: time.Now().Add(-time.Minute)}

	failed := jobFor(run, 0)
	failed.Status.Conditions = []batchv1.JobCondition{
		{Type: batchv1.JobFailed, Status: corev1.ConditionTrue},
	}

	reconciler := testReconciler(t, run, failed)
	_, err := reconciler.Reconcile(ctx, requestFor(run))
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	next := &batchv1.Job{}
	err = reconciler.Get(ctx, client.ObjectKey{
		Namespace: run.Namespace,
		Name:      "demo-failure-attempt-1",
	}, next)
	if err != nil {
		t.Fatalf("get retry job: %v", err)
	}

	updated := &researchv1alpha1.ExperimentRun{}
	if err := reconciler.Get(ctx, requestFor(run).NamespacedName, updated); err != nil {
		t.Fatalf("get run: %v", err)
	}
	if updated.Status.Phase != researchv1alpha1.ExperimentRunPhaseRunning {
		t.Fatalf("phase = %q, want Running", updated.Status.Phase)
	}
}

func TestReconcileMarksTimedOut(t *testing.T) {
	ctx := context.Background()
	run := experimentRun("demo-timeout")
	run.Spec.TimeoutSeconds = int64Ptr(30)
	run.Status.StartedAt = &metav1.Time{
		Time: time.Now().Add(-2 * time.Minute),
	}

	active := jobFor(run, 0)
	active.Status.Active = 1

	reconciler := testReconciler(t, run, active)
	_, err := reconciler.Reconcile(ctx, requestFor(run))
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	updated := &researchv1alpha1.ExperimentRun{}
	if err := reconciler.Get(ctx, requestFor(run).NamespacedName, updated); err != nil {
		t.Fatalf("get run: %v", err)
	}
	if updated.Status.Phase != researchv1alpha1.ExperimentRunPhaseTimedOut {
		t.Fatalf("phase = %q, want TimedOut", updated.Status.Phase)
	}
	if updated.Status.FinishedAt == nil {
		t.Fatalf("finishedAt was not set")
	}
}

func TestReconcileCreatesArtifactPVCAndMountedJob(t *testing.T) {
	ctx := context.Background()
	run := artifactExperimentRun("demo-artifacts")
	reconciler := testReconciler(t, run)

	_, err := reconciler.Reconcile(ctx, requestFor(run))
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	pvc := &corev1.PersistentVolumeClaim{}
	if err := reconciler.Get(ctx, client.ObjectKey{
		Namespace: run.Namespace,
		Name:      "demo-artifacts-artifacts",
	}, pvc); err != nil {
		t.Fatalf("get pvc: %v", err)
	}

	job := &batchv1.Job{}
	if err := reconciler.Get(ctx, client.ObjectKey{
		Namespace: run.Namespace,
		Name:      "demo-artifacts-attempt-0",
	}, job); err != nil {
		t.Fatalf("get job: %v", err)
	}
	container := job.Spec.Template.Spec.Containers[0]
	if len(container.VolumeMounts) != 1 {
		t.Fatalf("volume mounts = %d, want 1", len(container.VolumeMounts))
	}
	if container.VolumeMounts[0].MountPath != "/artifacts" {
		t.Fatalf("mount path = %q, want /artifacts", container.VolumeMounts[0].MountPath)
	}
}

func TestReconcileSchedulesArtifactUploadAfterSuccess(t *testing.T) {
	ctx := context.Background()
	run := artifactExperimentRun("demo-upload")
	run.Status.StartedAt = &metav1.Time{Time: time.Now().Add(-time.Minute)}

	succeeded := jobFor(run, 0)
	succeeded.Status.Conditions = []batchv1.JobCondition{
		{Type: batchv1.JobComplete, Status: corev1.ConditionTrue},
	}

	reconciler := testReconciler(t, run, succeeded)
	_, err := reconciler.Reconcile(ctx, requestFor(run))
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	upload := &batchv1.Job{}
	if err := reconciler.Get(ctx, client.ObjectKey{
		Namespace: run.Namespace,
		Name:      "demo-upload-upload-artifacts",
	}, upload); err != nil {
		t.Fatalf("get upload job: %v", err)
	}
	if role := upload.Labels[jobRoleLabel]; role != artifactJobRole {
		t.Fatalf("upload role = %q, want %q", role, artifactJobRole)
	}

	updated := &researchv1alpha1.ExperimentRun{}
	if err := reconciler.Get(ctx, requestFor(run).NamespacedName, updated); err != nil {
		t.Fatalf("get run: %v", err)
	}
	if updated.Status.Phase != researchv1alpha1.ExperimentRunPhaseArtifacts {
		t.Fatalf("phase = %q, want CollectingArtifacts", updated.Status.Phase)
	}
}

func TestReconcileCompletesAfterArtifactUpload(t *testing.T) {
	ctx := context.Background()
	run := artifactExperimentRun("demo-upload-complete")
	run.Status.StartedAt = &metav1.Time{Time: time.Now().Add(-time.Minute)}

	succeeded := jobFor(run, 0)
	succeeded.Status.Conditions = []batchv1.JobCondition{
		{Type: batchv1.JobComplete, Status: corev1.ConditionTrue},
	}
	upload := uploadJobFor(run)
	upload.Status.Conditions = []batchv1.JobCondition{
		{Type: batchv1.JobComplete, Status: corev1.ConditionTrue},
	}

	reconciler := testReconciler(t, run, succeeded, upload)
	_, err := reconciler.Reconcile(ctx, requestFor(run))
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	updated := &researchv1alpha1.ExperimentRun{}
	if err := reconciler.Get(ctx, requestFor(run).NamespacedName, updated); err != nil {
		t.Fatalf("get run: %v", err)
	}
	if updated.Status.Phase != researchv1alpha1.ExperimentRunPhaseCompleted {
		t.Fatalf("phase = %q, want Completed", updated.Status.Phase)
	}
}

func testReconciler(
	t *testing.T,
	objects ...client.Object,
) *ExperimentRunReconciler {
	t.Helper()

	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatalf("add client-go scheme: %v", err)
	}
	if err := researchv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("add research scheme: %v", err)
	}

	client := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(objects...).
		WithStatusSubresource(&researchv1alpha1.ExperimentRun{}).
		Build()

	return &ExperimentRunReconciler{
		Client:   client,
		Scheme:   scheme,
		Recorder: record.NewFakeRecorder(32),
	}
}

func experimentRun(name string) *researchv1alpha1.ExperimentRun {
	return &researchv1alpha1.ExperimentRun{
		TypeMeta: metav1.TypeMeta{
			APIVersion: "research.imad.dev/v1alpha1",
			Kind:       "ExperimentRun",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:       name,
			Namespace:  "default",
			UID:        types.UID(name + "-uid"),
			Finalizers: []string{experimentRunFinalizer},
		},
		Spec: researchv1alpha1.ExperimentRunSpec{
			Image:          "busybox:1.36",
			Command:        []string{"sh", "-c", "echo done"},
			Parallelism:    int32Ptr(2),
			Completions:    int32Ptr(2),
			Retries:        int32Ptr(2),
			TimeoutSeconds: int64Ptr(120),
			ArtifactPath:   "s3://research-results/" + name,
			Env: map[string]string{
				"DATASET_SIZE": "small",
			},
		},
	}
}

func artifactExperimentRun(name string) *researchv1alpha1.ExperimentRun {
	run := experimentRun(name)
	enabled := true
	backoffLimit := int32(1)
	run.Spec.Artifact = &researchv1alpha1.ExperimentRunArtifactSpec{
		LocalPath:   "/artifacts",
		Destination: "s3://research-results/" + name,
		Retention:   researchv1alpha1.ArtifactRetentionRetain,
		PVC: &researchv1alpha1.ExperimentRunArtifactPVCSpec{
			Storage: "1Gi",
		},
		Upload: &researchv1alpha1.ExperimentRunArtifactUploadSpec{
			Enabled:      &enabled,
			Image:        "minio/mc:RELEASE.2024-11-21T17-21-54Z",
			BackoffLimit: &backoffLimit,
			EndpointSecretRef: &researchv1alpha1.ArtifactEndpointSecretRef{
				Name:               "artifact-s3",
				EndpointKey:        "endpoint",
				AccessKeyIDKey:     "accessKeyID",
				SecretAccessKeyKey: "secretAccessKey",
			},
		},
	}
	return run
}

func jobFor(run *researchv1alpha1.ExperimentRun, attempt int32) *batchv1.Job {
	reconciler := &ExperimentRunReconciler{Scheme: runtime.NewScheme()}
	job := reconciler.buildJob(run, attempt)
	job.CreationTimestamp = metav1.Now()
	return job
}

func uploadJobFor(run *researchv1alpha1.ExperimentRun) *batchv1.Job {
	reconciler := &ExperimentRunReconciler{Scheme: runtime.NewScheme()}
	job := reconciler.buildUploadJob(run)
	job.CreationTimestamp = metav1.Now()
	return job
}

func requestFor(run *researchv1alpha1.ExperimentRun) ctrl.Request {
	return ctrl.Request{
		NamespacedName: types.NamespacedName{
			Namespace: run.Namespace,
			Name:      run.Name,
		},
	}
}

func envValue(env []corev1.EnvVar, name string) string {
	for _, item := range env {
		if item.Name == name {
			return item.Value
		}
	}
	return ""
}

func int32Ptr(value int32) *int32 {
	return &value
}

func int64Ptr(value int64) *int64 {
	return &value
}
