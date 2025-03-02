// Package v1alpha1 contains API schema definitions for research jobs.
// +kubebuilder:object:generate=true
// +groupName=research.imad.dev
package v1alpha1

import (
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

var (
	// GroupVersion is the group and version used to register these objects.
	GroupVersion = schema.GroupVersion{
		Group:   "research.imad.dev",
		Version: "v1alpha1",
	}

	// SchemeBuilder registers this API group with a runtime scheme.
	SchemeBuilder = runtime.NewSchemeBuilder(addKnownTypes)

	// AddToScheme adds this API group to a runtime scheme.
	AddToScheme = SchemeBuilder.AddToScheme
)
