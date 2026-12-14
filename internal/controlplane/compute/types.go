// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package compute owns Compute project definitions, deployments, regional placement, replicas, and Edge attachments.
package compute

import (
	"errors"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/compute/internal/store"
)

const (
	// DrainGraceWindow extends draining replica retention past active invocation grant expiry.
	DrainGraceWindow = 15 * time.Second
	// DefaultListLimit is the default page size for Compute list endpoints.
	DefaultListLimit = 50
	// MaxListLimit caps Compute list queries.
	MaxListLimit = 100
	// MaxProjectNameLen caps UTF-8 rune count for Compute project names.
	MaxProjectNameLen = 128

	// TunnelTransportNoise identifies authenticated Noise attachments between Compute and Edge.
	TunnelTransportNoise = "noise"
	// TunnelAttachmentStateActive identifies active Edge attachment bindings.
	TunnelAttachmentStateActive = "active"
	// ComputeRelayServicePrefix names per-node Compute Edge ingress services.
	ComputeRelayServicePrefix = "compute_node_"
)

var (
	// ErrNotFound indicates the requested Compute resource was not found.
	ErrNotFound = store.ErrNotFound
	// ErrIntentChanged indicates the supplied release revision or target is stale.
	ErrIntentChanged = store.ErrIntentChanged
	// ErrAttemptChanged indicates the executor attempt has been fenced.
	ErrAttemptChanged = store.ErrAttemptChanged
	// ErrReportSuperseded indicates a newer readiness report already arrived.
	ErrReportSuperseded = store.ErrReportSuperseded
	// ErrRuntimeState indicates that the project cannot perform the requested lifecycle action.
	ErrRuntimeState = store.ErrRuntimeState
	// ErrInvalidTargetNodes indicates that at least one selected executor is outside the deployment scope.
	ErrInvalidTargetNodes = errors.New("invalidComputeTargetNodes")
	// ErrProjectInUse indicates a Compute project is still referenced by enabled or configured site routes.
	ErrProjectInUse = errors.New("computeProjectInUse")
	// ErrInvalidName indicates an invalid Compute project name.
	ErrInvalidName = errors.New("invalidComputeProjectName")
	// ErrInvalidPackage indicates a missing, oversized, or invalid Compute deployment artifact.
	ErrInvalidPackage = errors.New("invalidComputePackage")
	// ErrInvalidRelayRequest indicates invalid Compute relay attachment negotiation input.
	ErrInvalidRelayRequest = errors.New("invalidComputeRelayRequest")
	// ErrInvalidNode indicates an invalid or unauthenticated executor context.
	ErrInvalidNode = errors.New("invalidComputeExecutorNode")
	// ErrInvalidSource indicates an invalid deployment source specification or URL.
	ErrInvalidSource = errors.New("invalidComputeSource")
	// ErrSourceFetch indicates a remote deployment artifact download failure.
	ErrSourceFetch = errors.New("computeSourceFetchFailed")
	// ErrSourceAsset indicates the requested GitHub release asset was not found.
	ErrSourceAsset = errors.New("computeSourceAssetNotFound")
)

// ExecutorContext carries authenticated executor attributes across agent and compute boundaries.
type ExecutorContext struct {
	ID                    uint
	NodeID                string
	OwnerUserID           uint64
	NodeType              string
	Engine                string
	AccessToken           string
	HasComputeExecutor    bool
	HasComputeEdgeIngress bool
}

// Project holds application metadata, release revision, and regional targets.
type Project struct {
	ID                uint      `json:"id"`
	OwnerUserID       uint64    `json:"owner_user_id,string" swaggertype:"string"`
	Name              string    `json:"name"`
	IntentRevision    uint64    `json:"intent_revision"`
	Stopped           bool      `json:"stopped"`
	RuntimeGeneration uint64    `json:"-"`
	CreatedAt         time.Time `json:"created_at"`
	UpdatedAt         time.Time `json:"updated_at"`
	Targets           []Target  `json:"targets,omitempty"`
}

// Target is the requested package for one execution region. Zero means the owner's main region.
type Target struct {
	RegionID      uint         `json:"region_id"`
	DeploymentID  uint         `json:"deployment_id"`
	Revision      uint64       `json:"revision"`
	ExecutorNodes []TargetNode `json:"executor_nodes,omitempty"`
}

// TargetNode limits a regional deployment to a specific executor node ID.
type TargetNode struct {
	NodeID uint `json:"node_id"`
}

// Release identifies a published deployment for Edge heartbeat responses.
type Release struct {
	ProjectID       uint   `json:"project_id"`
	DeploymentID    uint   `json:"deployment_id"`
	ReleaseSequence uint64 `json:"release_sequence"`
	RegionID        uint   `json:"region_id,omitempty"`
	Rolling         bool   `json:"rolling,omitempty"`
}

// Deployment identifies an immutable package stored for deployment.
type Deployment struct {
	ID             uint       `json:"id"`
	ProjectID      uint       `json:"project_id"`
	UploadID       uint64     `json:"-"`
	Runtime        string     `json:"runtime"`
	PackageSHA256  string     `json:"package_sha256"`
	PackageSize    int64      `json:"package_size"`
	Source         string     `json:"source"`
	SourceRef      string     `json:"source_ref"`
	CreatedAt      time.Time  `json:"created_at"`
	LastTargetedAt *time.Time `json:"-"`
}

// Replica tracks an executor's assignment, readiness lease, and serving state.
type Replica struct {
	DeploymentID   uint       `json:"deployment_id"`
	ExecutorNodeID uint       `json:"executor_node_id,omitempty"`
	RegionID       uint       `json:"region_id"`
	Revision       uint64     `json:"revision"`
	Attempt        uint64     `json:"attempt"`
	ReadyUntil     *time.Time `json:"ready_until"`
	Serving        bool       `json:"serving,omitempty"`
}

// DeploymentView pairs a deployment with its replica preparation records.
type DeploymentView struct {
	Deployment
	Replicas       []Replica `json:"replicas,omitempty"`
	PackageRetired bool      `json:"package_retired"`
}

// Assignment describes an executor's current target or draining deployment assignment.
type Assignment struct {
	Deployment
	Revision          uint64 `json:"revision"`
	Attempt           uint64 `json:"attempt"`
	RuntimeGeneration uint64 `json:"runtime_generation,omitempty"`
	Active            bool   `json:"active"`
	Target            bool   `json:"-"`
}

// EdgeSession projects an active Compute-to-Edge Noise attachment with derived call key metadata.
type EdgeSession struct {
	ID               uint       `json:"id"`
	ComputeNodeID    uint       `json:"compute_node_id"`
	EdgeNodeID       uint       `json:"edge_node_id"`
	ServiceName      string     `json:"service_name"`
	Transport        string     `json:"transport"`
	SessionToken     string     `json:"-"`
	RTTMs            int64      `json:"rtt_ms"`
	ActiveStreams    int64      `json:"active_streams"`
	ComputeVerified  bool       `json:"compute_verified"`
	RelayVerified    bool       `json:"relay_verified"`
	LastError        string     `json:"last_error,omitempty"`
	LeaseExpiresAt   time.Time  `json:"lease_expires_at"`
	ObservedAt       *time.Time `json:"observed_at,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
	EdgeNodePublicID string     `json:"-"`
	// ComputeCallKey is the derived call key for this Compute node. Only
	// ListEdgeAttachments scoped to one Edge populates it; cross-Edge listings
	// leave it empty because they never verify an attachment proof.
	ComputeCallKey string `json:"-"`
}

// TargetRelease projects an active non-stopped regional target release.
type TargetRelease struct {
	ProjectID    uint
	RegionID     uint
	DeploymentID uint
	Revision     uint64
}

// ServingReplica projects a currently serving ready replica.
type ServingReplica struct {
	ProjectID      uint
	DeploymentID   uint
	ExecutorNodeID uint
	RegionID       uint
	ReadyUntil     time.Time
}

// RoutingSnapshot carries Compute-owned targets and serving replicas for publication routing assembly.
type RoutingSnapshot struct {
	Targets  []TargetRelease
	Replicas []ServingReplica
}

// ProjectListFilter describes project pagination and search options.
type ProjectListFilter struct {
	Before uint
	Limit  int
	Offset int
	Search string
	Status string
	Sort   string
}

// DeployTargetInput specifies a regional deployment target change.
type DeployTargetInput struct {
	DeploymentID    uint
	RegionID        uint
	IntentRevision  uint64
	ExecutorNodeIDs *[]uint
}

// RuntimeInput specifies a project runtime lifecycle action.
type RuntimeInput struct {
	IntentRevision uint64
	Action         string
}

// ObsoletePackageRef identifies a deployment eligible for package storage retirement.
type ObsoletePackageRef struct {
	DeploymentID uint
	ProjectID    uint
}

func projectFromStore(row store.ProjectRow) Project {
	out := Project{
		ID:                row.ID,
		OwnerUserID:       row.OwnerUserID,
		Name:              row.Name,
		IntentRevision:    row.IntentRevision,
		Stopped:           row.Stopped,
		RuntimeGeneration: row.RuntimeGeneration,
		CreatedAt:         row.CreatedAt,
		UpdatedAt:         row.UpdatedAt,
	}
	if len(row.Targets) > 0 {
		out.Targets = make([]Target, 0, len(row.Targets))
		for _, target := range row.Targets {
			out.Targets = append(out.Targets, targetFromStore(target))
		}
	}
	return out
}

func targetFromStore(row store.TargetRow) Target {
	out := Target{
		RegionID:     row.RegionID,
		DeploymentID: row.DeploymentID,
		Revision:     row.Revision,
	}
	if len(row.ExecutorNodes) > 0 {
		out.ExecutorNodes = make([]TargetNode, 0, len(row.ExecutorNodes))
		for _, node := range row.ExecutorNodes {
			out.ExecutorNodes = append(out.ExecutorNodes, TargetNode{NodeID: node.NodeID})
		}
	}
	return out
}

func deploymentFromStore(row store.DeploymentRow) Deployment {
	return Deployment(row)
}

func replicaFromStore(row store.ReplicaRow) Replica {
	return Replica{
		DeploymentID:   row.DeploymentID,
		ExecutorNodeID: row.ExecutorNodeID,
		RegionID:       row.RegionID,
		Revision:       row.Revision,
		Attempt:        row.Attempt,
		ReadyUntil:     row.ReadyUntil,
		Serving:        row.Serving,
	}
}

func deploymentViewFromStore(row store.DeploymentViewRow) DeploymentView {
	out := DeploymentView{
		Deployment:     deploymentFromStore(row.DeploymentRow),
		PackageRetired: row.PackageRetired,
	}
	if len(row.Replicas) > 0 {
		out.Replicas = make([]Replica, 0, len(row.Replicas))
		for _, replica := range row.Replicas {
			out.Replicas = append(out.Replicas, replicaFromStore(replica))
		}
	}
	return out
}

func assignmentFromStore(row store.AssignmentRow) Assignment {
	return Assignment{
		Deployment:        deploymentFromStore(row.DeploymentRow),
		Revision:          row.Revision,
		Attempt:           row.Attempt,
		RuntimeGeneration: row.RuntimeGeneration,
		Active:            row.Active,
		Target:            row.Target,
	}
}
