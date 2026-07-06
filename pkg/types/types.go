package types

import (
	"context"
	"errors"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

// Sentinel errors returned by driver and runtime implementations.
var (
	// ErrSizeNotInBinaryFormat is returned when a quota quantity cannot be represented as an integer byte count.
	ErrSizeNotInBinaryFormat = errors.New("size not in binary format")
	// ErrQuotaNotSupported is returned when the underlying filesystem does not support project quotas.
	ErrQuotaNotSupported = errors.New("quota not supported")
	// ErrContainerNotFound is returned when a named container cannot be located in a Pod status.
	ErrContainerNotFound = errors.New("container not found")
	// ErrContainerNotCreated is returned when a container's runtime identifier is not yet assigned.
	ErrContainerNotCreated = errors.New("container not created")
)

// QuotaDriver reads and writes rootfs project quotas.
type QuotaDriver interface {
	EnsureQuotaPath(string) error
	GetQuota(string) (*resource.Quantity, error)
	SetQuota(string, *resource.Quantity) error
}

// ContainerRuntime resolves a container's rootfs path from its Pod object.
type ContainerRuntime interface {
	GetContainerRootFSPath(context.Context, *corev1.Pod, string) (string, error)
}
