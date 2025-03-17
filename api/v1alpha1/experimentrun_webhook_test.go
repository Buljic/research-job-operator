package v1alpha1

import (
	"context"
	"testing"
)

func TestExperimentRunDefaulting(t *testing.T) {
	enabled := true
	run := &ExperimentRun{
		Spec: ExperimentRunSpec{
			Image: "busybox:1.36",
			Artifact: &ExperimentRunArtifactSpec{
				Destination: "s3://research-results/defaulted",
				Upload: &ExperimentRunArtifactUploadSpec{
					Enabled: &enabled,
					EndpointSecretRef: &ArtifactEndpointSecretRef{
						Name: "artifact-s3",
					},
				},
			},
		},
	}

	if err := (&ExperimentRunDefaulter{}).Default(context.Background(), run); err != nil {
		t.Fatalf("default: %v", err)
	}

	if run.Spec.Parallelism == nil || *run.Spec.Parallelism != 1 {
		t.Fatalf("parallelism default = %v, want 1", run.Spec.Parallelism)
	}
	if run.Spec.TimeoutSeconds == nil || *run.Spec.TimeoutSeconds != 600 {
		t.Fatalf("timeout default = %v, want 600", run.Spec.TimeoutSeconds)
	}
	if run.Spec.Artifact.LocalPath != "/artifacts" {
		t.Fatalf("localPath = %q, want /artifacts", run.Spec.Artifact.LocalPath)
	}
	if run.Spec.Artifact.Upload.Image != "minio/mc:RELEASE.2024-11-21T17-21-54Z" {
		t.Fatalf("uploader image = %q, want pinned minio/mc release", run.Spec.Artifact.Upload.Image)
	}
	if run.Spec.Artifact.Upload.EndpointSecretRef.EndpointKey != "endpoint" {
		t.Fatalf("endpoint key was not defaulted")
	}
}

func TestExperimentRunValidationRejectsInvalidUpload(t *testing.T) {
	enabled := true
	run := &ExperimentRun{
		Spec: ExperimentRunSpec{
			Image: "busybox:1.36",
			Artifact: &ExperimentRunArtifactSpec{
				LocalPath:   "relative",
				Destination: "file:///tmp/artifacts",
				Upload: &ExperimentRunArtifactUploadSpec{
					Enabled: &enabled,
				},
			},
		},
	}

	_, err := (&ExperimentRunValidator{}).ValidateCreate(context.Background(), run)
	if err == nil {
		t.Fatalf("expected validation error")
	}
}

func TestEffectiveArtifactDestinationUsesStructuredField(t *testing.T) {
	spec := ExperimentRunSpec{
		ArtifactPath: "s3://legacy/path",
		Artifact: &ExperimentRunArtifactSpec{
			Destination: "s3://structured/path",
		},
	}

	if got := spec.EffectiveArtifactDestination(); got != "s3://structured/path" {
		t.Fatalf("destination = %q, want structured path", got)
	}
}
