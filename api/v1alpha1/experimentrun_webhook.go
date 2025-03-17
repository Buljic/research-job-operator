package v1alpha1

import (
	"context"
	"fmt"
	"path"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/validation/field"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

const (
	defaultParallelism        int32 = 1
	defaultCompletions        int32 = 1
	defaultRetries            int32 = 1
	defaultTimeoutSeconds     int64 = 600
	defaultArtifactLocalPath        = "/artifacts"
	defaultArtifactStorage          = "1Gi"
	defaultUploaderImage            = "minio/mc:RELEASE.2024-11-21T17-21-54Z"
	defaultUploadBackoffLimit int32 = 1

	defaultEndpointKey        = "endpoint"
	defaultAccessKeyIDKey     = "accessKeyID"
	defaultSecretAccessKeyKey = "secretAccessKey"
)

// +kubebuilder:webhook:path=/mutate-research-imad-dev-v1alpha1-experimentrun,mutating=true,failurePolicy=fail,sideEffects=None,groups=research.imad.dev,resources=experimentruns,verbs=create;update,versions=v1alpha1,name=mexperimentrun.kb.io,admissionReviewVersions=v1
// +kubebuilder:webhook:path=/validate-research-imad-dev-v1alpha1-experimentrun,mutating=false,failurePolicy=fail,sideEffects=None,groups=research.imad.dev,resources=experimentruns,verbs=create;update,versions=v1alpha1,name=vexperimentrun.kb.io,admissionReviewVersions=v1

// SetupExperimentRunWebhookWithManager registers ExperimentRun webhooks.
func SetupExperimentRunWebhookWithManager(mgr ctrl.Manager) error {
	return ctrl.NewWebhookManagedBy(mgr).
		For(&ExperimentRun{}).
		WithDefaulter(&ExperimentRunDefaulter{}).
		WithValidator(&ExperimentRunValidator{}).
		Complete()
}

// ExperimentRunDefaulter applies ExperimentRun defaults.
type ExperimentRunDefaulter struct{}

// Default sets defaults for ExperimentRun resources.
func (d *ExperimentRunDefaulter) Default(
	_ context.Context,
	obj runtime.Object,
) error {
	run, ok := obj.(*ExperimentRun)
	if !ok {
		return fmt.Errorf("expected ExperimentRun, got %T", obj)
	}

	if run.Spec.Parallelism == nil {
		run.Spec.Parallelism = int32Ptr(defaultParallelism)
	}
	if run.Spec.Completions == nil {
		run.Spec.Completions = int32Ptr(defaultCompletions)
	}
	if run.Spec.Retries == nil {
		run.Spec.Retries = int32Ptr(defaultRetries)
	}
	if run.Spec.TimeoutSeconds == nil {
		run.Spec.TimeoutSeconds = int64Ptr(defaultTimeoutSeconds)
	}

	artifact := run.Spec.Artifact
	if artifact == nil {
		return nil
	}
	if artifact.LocalPath == "" {
		artifact.LocalPath = defaultArtifactLocalPath
	}
	if artifact.Retention == "" {
		artifact.Retention = ArtifactRetentionRetain
	}
	if artifact.PVC == nil {
		artifact.PVC = &ExperimentRunArtifactPVCSpec{}
	}
	if artifact.PVC.Storage == "" {
		artifact.PVC.Storage = defaultArtifactStorage
	}

	upload := artifact.Upload
	if upload == nil {
		return nil
	}
	if upload.Enabled == nil {
		upload.Enabled = boolPtr(false)
	}
	if upload.Image == "" {
		upload.Image = defaultUploaderImage
	}
	if upload.BackoffLimit == nil {
		upload.BackoffLimit = int32Ptr(defaultUploadBackoffLimit)
	}
	if upload.EndpointSecretRef != nil {
		defaultSecretKeys(upload.EndpointSecretRef)
	}
	return nil
}

// ExperimentRunValidator validates ExperimentRun resources.
type ExperimentRunValidator struct{}

// ValidateCreate validates a new ExperimentRun.
func (v *ExperimentRunValidator) ValidateCreate(
	_ context.Context,
	obj runtime.Object,
) (admission.Warnings, error) {
	run, ok := obj.(*ExperimentRun)
	if !ok {
		return nil, fmt.Errorf("expected ExperimentRun, got %T", obj)
	}
	return nil, validateExperimentRun(run)
}

// ValidateUpdate validates an updated ExperimentRun.
func (v *ExperimentRunValidator) ValidateUpdate(
	_ context.Context,
	_, newObj runtime.Object,
) (admission.Warnings, error) {
	run, ok := newObj.(*ExperimentRun)
	if !ok {
		return nil, fmt.Errorf("expected ExperimentRun, got %T", newObj)
	}
	return nil, validateExperimentRun(run)
}

// ValidateDelete allows ExperimentRun deletion.
func (v *ExperimentRunValidator) ValidateDelete(
	_ context.Context,
	_ runtime.Object,
) (admission.Warnings, error) {
	return nil, nil
}

func validateExperimentRun(run *ExperimentRun) error {
	var allErrs field.ErrorList
	specPath := field.NewPath("spec")

	if strings.TrimSpace(run.Spec.Image) == "" {
		allErrs = append(allErrs, field.Required(specPath.Child("image"), "image is required"))
	}
	if run.Spec.Parallelism != nil && *run.Spec.Parallelism < 1 {
		allErrs = append(allErrs, field.Invalid(specPath.Child("parallelism"), *run.Spec.Parallelism, "must be at least 1"))
	}
	if run.Spec.Completions != nil && *run.Spec.Completions < 1 {
		allErrs = append(allErrs, field.Invalid(specPath.Child("completions"), *run.Spec.Completions, "must be at least 1"))
	}
	if run.Spec.Retries != nil && *run.Spec.Retries < 0 {
		allErrs = append(allErrs, field.Invalid(specPath.Child("retries"), *run.Spec.Retries, "must be at least 0"))
	}
	if run.Spec.TimeoutSeconds != nil && *run.Spec.TimeoutSeconds < 30 {
		allErrs = append(allErrs, field.Invalid(specPath.Child("timeoutSeconds"), *run.Spec.TimeoutSeconds, "must be at least 30"))
	}

	allErrs = append(allErrs, validateArtifact(run, specPath.Child("artifact"))...)
	if len(allErrs) == 0 {
		return nil
	}
	return apierrors.NewInvalid(
		GroupVersion.WithKind("ExperimentRun").GroupKind(),
		run.Name,
		allErrs,
	)
}

func validateArtifact(run *ExperimentRun, artifactPath *field.Path) field.ErrorList {
	var allErrs field.ErrorList
	artifact := run.Spec.Artifact
	if artifact == nil {
		return allErrs
	}

	if artifact.LocalPath != "" && !path.IsAbs(artifact.LocalPath) {
		allErrs = append(allErrs, field.Invalid(artifactPath.Child("localPath"), artifact.LocalPath, "must be an absolute path"))
	}
	if artifact.Retention != "" &&
		artifact.Retention != ArtifactRetentionRetain &&
		artifact.Retention != ArtifactRetentionDelete {
		allErrs = append(allErrs, field.NotSupported(
			artifactPath.Child("retention"),
			artifact.Retention,
			[]string{string(ArtifactRetentionRetain), string(ArtifactRetentionDelete)},
		))
	}
	if artifact.PVC != nil && artifact.PVC.Storage != "" {
		if _, err := resource.ParseQuantity(artifact.PVC.Storage); err != nil {
			allErrs = append(allErrs, field.Invalid(
				artifactPath.Child("pvc").Child("storage"),
				artifact.PVC.Storage,
				"must be a valid Kubernetes resource quantity",
			))
		}
	}

	upload := artifact.Upload
	if upload == nil || upload.Enabled == nil || !*upload.Enabled {
		return allErrs
	}

	destination := run.Spec.EffectiveArtifactDestination()
	if !strings.HasPrefix(destination, "s3://") {
		allErrs = append(allErrs, field.Invalid(
			artifactPath.Child("destination"),
			destination,
			"upload requires an s3:// destination or legacy artifactPath",
		))
	}
	if upload.BackoffLimit != nil && *upload.BackoffLimit < 0 {
		allErrs = append(allErrs, field.Invalid(artifactPath.Child("upload").Child("backoffLimit"), *upload.BackoffLimit, "must be at least 0"))
	}
	if upload.EndpointSecretRef == nil || upload.EndpointSecretRef.Name == "" {
		allErrs = append(allErrs, field.Required(
			artifactPath.Child("upload").Child("endpointSecretRef").Child("name"),
			"upload requires an endpoint secret",
		))
	}
	return allErrs
}

func defaultSecretKeys(ref *ArtifactEndpointSecretRef) {
	if ref.EndpointKey == "" {
		ref.EndpointKey = defaultEndpointKey
	}
	if ref.AccessKeyIDKey == "" {
		ref.AccessKeyIDKey = defaultAccessKeyIDKey
	}
	if ref.SecretAccessKeyKey == "" {
		ref.SecretAccessKeyKey = defaultSecretAccessKeyKey
	}
}

func boolPtr(value bool) *bool {
	return &value
}

func int32Ptr(value int32) *int32 {
	return &value
}

func int64Ptr(value int64) *int64 {
	return &value
}
