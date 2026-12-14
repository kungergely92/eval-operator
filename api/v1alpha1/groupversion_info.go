// Package v1alpha1 contains API Schema definitions for the evals v1alpha1 API group.
// +kubebuilder:object:generate=true
// +groupName=evals.kungergely92.dev
package v1alpha1

import (
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/scheme"
)

var (
	// GroupVersion is the group version used to register these objects.
	// Keep it in sync with the +groupName marker above: controller-gen reads the
	// marker to generate the CRD, the Go client uses this value at runtime.
	GroupVersion = schema.GroupVersion{Group: "evals.kungergely92.dev", Version: "v1alpha1"}

	// SchemeBuilder is used to add go types to the GroupVersionKind scheme.
	SchemeBuilder = &scheme.Builder{GroupVersion: GroupVersion}

	// AddToScheme adds the types in this group-version to the given scheme.
	AddToScheme = SchemeBuilder.AddToScheme
)
