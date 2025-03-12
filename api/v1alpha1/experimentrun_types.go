package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

const (
	ExperimentRunPhasePending   ExperimentRunPhase = "Pending"
	ExperimentRunPhaseRunning   ExperimentRunPhase = "Running"
	ExperimentRunPhaseCompleted ExperimentRunPhase = "Completed"
	ExperimentRunPhaseFailed    ExperimentRunPhase = "Failed"
	ExperimentRunPhaseTimedOut  ExperimentRunPhase = "TimedOut"

	ConditionRunning   = "Running"
	ConditionCompleted = "Completed"
	ConditionFailed    = "Failed"
	ConditionTimedOut  = "TimedOut"
)

// ExperimentRunPhase is the coarse lifecycle phase of an ExperimentRun.
type ExperimentRunPhase string

// ExperimentRunSpec defines the desired state of an experiment workload.
type ExperimentRunSpec struct {
	// Image is the container image used by experiment pods.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	Image string `json:"image"`

	// Command overrides the image entrypoint.
	// +optional
	Command []string `json:"command,omitempty"`

	// Parallelism is the maximum number of pods to run at once.
	// +kubebuilder:validation:Minimum=1
	// +optional
	Parallelism *int32 `json:"parallelism,omitempty"`

	// Completions is the number of successful pods required.
	// +kubebuilder:validation:Minimum=1
	// +optional
	Completions *int32 `json:"completions,omitempty"`

	// Retries is the number of failed Job attempts to retry.
	// +kubebuilder:validation:Minimum=0
	// +optional
	Retries *int32 `json:"retries,omitempty"`

	// TimeoutSeconds is the maximum runtime before the run times out.
	// +kubebuilder:validation:Minimum=30
	// +optional
	TimeoutSeconds *int64 `json:"timeoutSeconds,omitempty"`

	// ArtifactPath is the location where experiment output is expected.
	// +optional
	ArtifactPath string `json:"artifactPath,omitempty"`

	// Env is copied into the experiment container environment.
	// +optional
	Env map[string]string `json:"env,omitempty"`
}

// ExperimentRunStatus defines the observed state of an experiment workload.
type ExperimentRunStatus struct {
	// Phase is the current lifecycle phase.
	// +optional
	Phase ExperimentRunPhase `json:"phase,omitempty"`

	// Succeeded is the number of successful pods seen by the current Job.
	// +optional
	Succeeded int32 `json:"succeeded,omitempty"`

	// Failed is the number of failed pods seen across attempts.
	// +optional
	Failed int32 `json:"failed,omitempty"`

	// Active is the number of currently active pods.
	// +optional
	Active int32 `json:"active,omitempty"`

	// StartedAt records when reconciliation first started the workload.
	// +optional
	StartedAt *metav1.Time `json:"startedAt,omitempty"`

	// FinishedAt records when the workload reached a terminal phase.
	// +optional
	FinishedAt *metav1.Time `json:"finishedAt,omitempty"`

	// ArtifactLocation echoes the resolved artifact location.
	// +optional
	ArtifactLocation string `json:"artifactLocation,omitempty"`

	// Conditions describe important lifecycle transitions.
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=exprun
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=".status.phase"
// +kubebuilder:printcolumn:name="Succeeded",type=integer,JSONPath=".status.succeeded"
// +kubebuilder:printcolumn:name="Failed",type=integer,JSONPath=".status.failed"
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=".metadata.creationTimestamp"

// ExperimentRun is the Schema for reproducible experiment jobs.
type ExperimentRun struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ExperimentRunSpec   `json:"spec,omitempty"`
	Status ExperimentRunStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// ExperimentRunList contains a list of ExperimentRun objects.
type ExperimentRunList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ExperimentRun `json:"items"`
}

func addKnownTypes(scheme *runtime.Scheme) error {
	scheme.AddKnownTypes(
		GroupVersion,
		&ExperimentRun{},
		&ExperimentRunList{},
	)
	metav1.AddToGroupVersion(scheme, GroupVersion)
	return nil
}
