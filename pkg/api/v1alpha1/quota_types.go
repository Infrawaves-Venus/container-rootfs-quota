package v1alpha1

import (
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// QuotaSpec defines the desired state of Quota
type QuotaSpec struct {
	// +optional
	Pod *string `json:"pod,omitempty"`
	// +optional
	PodSelector     *metav1.LabelSelector         `json:"podSelector,omitempty"`
	SizeByContainer map[string]*resource.Quantity `json:"sizeByContainer"`
}

// ContainerQuotaStatus records the observed quota state for a single container on a node.
// Each node agent writes only entries for containers it owns, using a field manager of
// agent-<nodeName>. The list-map key is the combination of podName and containerName.
type ContainerQuotaStatus struct {
	// PodName is the name of the pod whose container this entry describes.
	// +kubebuilder:validation:Required
	PodName string `json:"podName"`
	// ContainerName is the name of the container within the pod.
	// +kubebuilder:validation:Required
	ContainerName string `json:"containerName"`
	// NodeName is the node on which the container is running.
	// +optional
	NodeName string `json:"nodeName,omitempty"`
	// +optional
	PreviousQuota *resource.Quantity `json:"previousQuota,omitempty"`
	// +optional
	CurrentQuota *resource.Quantity `json:"currentQuota,omitempty"`
	// +optional
	Error *string `json:"error,omitempty"`
	// +optional
	ModifiedAt *metav1.Time `json:"modifiedAt,omitempty"`
}

// QuotaModification records the outcome of a single quota update attempt on a container.
// It is used as an internal intermediate type by the agent and is not part of the Quota status.
type QuotaModification struct {
	// +optional
	PreviousQuota *resource.Quantity `json:"previousQuota,omitempty"`
	// +optional
	CurrentQuota *resource.Quantity `json:"currentQuota,omitempty"`
	// +optional
	Error *string `json:"error,omitempty"`
	// +optional
	ModifiedAt *metav1.Time `json:"modifiedAt,omitempty"`
}

// QuotaStatus defines the observed state of Quota.
// Status is sharded by pod/container: each node agent writes its own entries via
// Server-Side Apply, so concurrent updates from multiple nodes never conflict.
type QuotaStatus struct {
	// Containers contains one entry per pod/container that this quota has been applied to,
	// as observed by the agents running the pods. The list-map keys are podName and containerName.
	// +optional
	// +listType=map
	// +listMapKey=podName
	// +listMapKey=containerName
	Containers []ContainerQuotaStatus `json:"containers,omitempty" patchStrategy:"merge" patchMergeKey:"podName"`
}

// +kubebuilder:object:root=true
// +kubebuilder:resource:scope=Namespaced,shortName=cq
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="Age",type="date",JSONPath=".metadata.creationTimestamp"
// +kubebuilder:printcolumn:name="Pod",type=string,JSONPath=`.spec.pod`,priority=1

// Quota is the Schema for the quotas API
type Quota struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   QuotaSpec   `json:"spec,omitempty"`
	Status QuotaStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// QuotaList contains a list of Quota
type QuotaList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Quota `json:"items"`
}
