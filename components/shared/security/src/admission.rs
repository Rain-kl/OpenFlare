//! Multi-layer resource admission, bounded worker execution, and cancellation guards (§11.3).

use crate::error::SecurityError;
use crate::{InspectionFailureReason, InspectionStatus};
use std::collections::{HashMap, VecDeque};
use std::future::Future;
use std::pin::Pin;
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Condvar, Mutex};
use std::task::{Context, Poll, Waker};
use std::thread;
use std::time::{Duration, Instant};

/// Scope isolating production inspection budgets from best-effort shadow traffic (§11.3).
#[derive(Debug, Clone, PartialEq, Eq, Hash)]
pub enum AdmissionScope {
    Production { tenant_key: String },
    Shadow { tenant_key: String },
}

impl AdmissionScope {
    pub fn production(tenant_key: impl Into<String>) -> Self {
        Self::Production {
            tenant_key: tenant_key.into(),
        }
    }

    pub fn shadow(tenant_key: impl Into<String>) -> Self {
        Self::Shadow {
            tenant_key: tenant_key.into(),
        }
    }

    pub fn tenant_key(&self) -> &str {
        match self {
            Self::Production { tenant_key } | Self::Shadow { tenant_key } => tenant_key,
        }
    }

    pub fn is_shadow(&self) -> bool {
        matches!(self, Self::Shadow { .. })
    }
}

/// Four-layer admission and execution limits (§11.3).
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct ResourceLimits {
    // Request layer
    pub max_header_bytes: usize,
    pub max_body_bytes: usize,
    pub max_decompressed_bytes: usize,
    pub max_eval_duration: Duration,
    pub max_instances_per_group: usize,
    pub max_findings: usize,
    // Tenant layer
    pub max_tenant_concurrency: usize,
    pub max_tenant_buffer_bytes: usize,
    pub max_tenant_queue_len: usize,
    // Node production layer
    pub max_node_concurrency: usize,
    pub max_node_buffer_bytes: usize,
    pub max_node_queue_len: usize,
    pub worker_threads: usize,
    // Isolated shadow layer
    pub max_shadow_concurrency: usize,
    pub max_shadow_buffer_bytes: usize,
    pub max_shadow_queue_len: usize,
}

impl Default for ResourceLimits {
    fn default() -> Self {
        Self {
            max_header_bytes: 32 * 1024,
            max_body_bytes: crate::normalize::MAX_DECOMPRESSED_BODY_BYTES,
            max_decompressed_bytes: crate::normalize::MAX_DECOMPRESSED_BODY_BYTES,
            max_eval_duration: Duration::from_millis(250),
            max_instances_per_group: 16,
            max_findings: 256,
            max_tenant_concurrency: 32,
            max_tenant_buffer_bytes: 16 * 1024 * 1024,
            max_tenant_queue_len: 128,
            max_node_concurrency: 128,
            max_node_buffer_bytes: 128 * 1024 * 1024,
            max_node_queue_len: 512,
            worker_threads: 4,
            max_shadow_concurrency: 8,
            max_shadow_buffer_bytes: 8 * 1024 * 1024,
            max_shadow_queue_len: 64,
        }
    }
}

impl ResourceLimits {
    /// Validates internal limit consistency prior to runtime admission.
    pub fn validate(&self) -> Result<(), SecurityError> {
        let non_zero_checks = [
            ("max_header_bytes", self.max_header_bytes),
            ("max_body_bytes", self.max_body_bytes),
            ("max_decompressed_bytes", self.max_decompressed_bytes),
            ("max_instances_per_group", self.max_instances_per_group),
            ("max_findings", self.max_findings),
            ("max_tenant_concurrency", self.max_tenant_concurrency),
            ("max_tenant_buffer_bytes", self.max_tenant_buffer_bytes),
            ("max_node_concurrency", self.max_node_concurrency),
            ("max_node_buffer_bytes", self.max_node_buffer_bytes),
            ("max_node_queue_len", self.max_node_queue_len),
            ("worker_threads", self.worker_threads),
        ];
        for (field, value) in non_zero_checks {
            if value == 0 {
                return Err(SecurityError::InvalidConfig(format!(
                    "resource limit '{field}' must be > 0"
                )));
            }
        }
        if self.max_eval_duration.is_zero() {
            return Err(SecurityError::InvalidConfig(
                "resource limit 'max_eval_duration' must be > 0".into(),
            ));
        }
        if self.max_tenant_buffer_bytes > self.max_node_buffer_bytes {
            return Err(SecurityError::InvalidConfig(
                "max_tenant_buffer_bytes cannot exceed max_node_buffer_bytes".into(),
            ));
        }
        if self.max_tenant_concurrency > self.max_node_concurrency {
            return Err(SecurityError::InvalidConfig(
                "max_tenant_concurrency cannot exceed max_node_concurrency".into(),
            ));
        }
        if self.max_tenant_queue_len > self.max_node_queue_len {
            return Err(SecurityError::InvalidConfig(
                "max_tenant_queue_len cannot exceed max_node_queue_len".into(),
            ));
        }
        Ok(())
    }

    /// Projects request-layer budgets to [`crate::engine::InspectionBudget`].
    pub fn to_inspection_budget(&self) -> crate::engine::InspectionBudget {
        crate::engine::InspectionBudget {
            max_body_bytes: self.max_body_bytes,
            max_decompressed_bytes: self.max_decompressed_bytes,
            max_instances_per_group: self.max_instances_per_group,
            max_findings: self.max_findings,
        }
    }
}

/// Structured rejection reason returned before allocation or queueing.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum AdmissionRejection {
    RequestBufferLimitExceeded { requested: usize, limit: usize },
    TenantBufferBudgetExceeded { tenant: String },
    NodeBufferBudgetExceeded,
    ShadowBufferBudgetExceeded,
    TenantQueueFull { tenant: String },
    NodeQueueFull,
    ShadowQueueFull,
    ExecutorClosed,
}

impl AdmissionRejection {
    pub fn to_status_and_reason(&self) -> (InspectionStatus, InspectionFailureReason) {
        match self {
            Self::RequestBufferLimitExceeded { .. } => (
                InspectionStatus::Partial,
                InspectionFailureReason::BodyTruncated,
            ),
            Self::TenantBufferBudgetExceeded { .. }
            | Self::NodeBufferBudgetExceeded
            | Self::ShadowBufferBudgetExceeded => (
                InspectionStatus::Failed,
                InspectionFailureReason::BudgetExceeded,
            ),
            Self::TenantQueueFull { .. } | Self::NodeQueueFull | Self::ShadowQueueFull => (
                InspectionStatus::Failed,
                InspectionFailureReason::QueueRejected,
            ),
            Self::ExecutorClosed => (
                InspectionStatus::Failed,
                InspectionFailureReason::EngineError,
            ),
        }
    }
}

/// Point-in-time snapshot of admission occupancy and lifecycle counters.
#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct AdmissionMetricsSnapshot {
    pub prod_active: usize,
    pub prod_queued: usize,
    pub prod_buffer_bytes: usize,
    pub peak_prod_buffer_bytes: usize,
    pub peak_prod_active: usize,
    pub shadow_active: usize,
    pub shadow_queued: usize,
    pub shadow_buffer_bytes: usize,
    pub peak_shadow_buffer_bytes: usize,
    pub peak_shadow_active: usize,
    pub prod_queue_rejections: u64,
    pub tenant_queue_rejections: u64,
    pub shadow_queue_rejections: u64,
    pub buffer_rejections: u64,
    pub shadow_buffer_rejections: u64,
    pub timeouts: u64,
    pub cancellations: u64,
    pub late_results_discarded: u64,
}

#[derive(Debug, Default, Clone, Copy)]
struct TenantUsage {
    active: usize,
    queued: usize,
    buffer_bytes: usize,
}

impl TenantUsage {
    fn is_idle(&self) -> bool {
        self.active == 0 && self.queued == 0 && self.buffer_bytes == 0
    }
}

#[derive(Debug, Default)]
struct AdmissionState {
    tenants: HashMap<String, TenantUsage>,
    metrics: AdmissionMetricsSnapshot,
}

impl AdmissionState {
    fn prune_tenant(&mut self, tenant: &str) {
        if self.tenants.get(tenant).is_some_and(TenantUsage::is_idle) {
            self.tenants.remove(tenant);
        }
    }
}

#[derive(Debug)]
struct AdmissionInner {
    limits: ResourceLimits,
    state: Mutex<AdmissionState>,
}

/// Shared multi-layer admission controller tracking production, tenant, and shadow budgets.
#[derive(Clone, Debug)]
pub struct AdmissionController {
    inner: Arc<AdmissionInner>,
}

impl AdmissionController {
    pub fn new(limits: ResourceLimits) -> Result<Self, SecurityError> {
        limits.validate()?;
        Ok(Self {
            inner: Arc::new(AdmissionInner {
                limits,
                state: Mutex::new(AdmissionState::default()),
            }),
        })
    }

    pub fn limits(&self) -> &ResourceLimits {
        &self.inner.limits
    }

    pub fn metrics(&self) -> AdmissionMetricsSnapshot {
        self.inner
            .state
            .lock()
            .expect("admission mutex poisoned")
            .metrics
            .clone()
    }

    /// Reserves `bytes` of body/decompression memory BEFORE allocating buffers (§11.3).
    pub fn reserve_buffer(
        &self,
        scope: &AdmissionScope,
        bytes: usize,
    ) -> Result<BufferReservation, AdmissionRejection> {
        if bytes > self.inner.limits.max_body_bytes {
            let mut guard = self.inner.state.lock().expect("admission mutex poisoned");
            if scope.is_shadow() {
                guard.metrics.shadow_buffer_rejections += 1;
            } else {
                guard.metrics.buffer_rejections += 1;
            }
            return Err(AdmissionRejection::RequestBufferLimitExceeded {
                requested: bytes,
                limit: self.inner.limits.max_body_bytes,
            });
        }

        let mut guard = self.inner.state.lock().expect("admission mutex poisoned");
        match scope {
            AdmissionScope::Production { tenant_key } => {
                let current_tenant_buf = guard
                    .tenants
                    .get(tenant_key)
                    .map_or(0, |usage| usage.buffer_bytes);
                if current_tenant_buf.saturating_add(bytes)
                    > self.inner.limits.max_tenant_buffer_bytes
                {
                    guard.metrics.buffer_rejections += 1;
                    return Err(AdmissionRejection::TenantBufferBudgetExceeded {
                        tenant: tenant_key.clone(),
                    });
                }
                if guard.metrics.prod_buffer_bytes.saturating_add(bytes)
                    > self.inner.limits.max_node_buffer_bytes
                {
                    guard.metrics.buffer_rejections += 1;
                    return Err(AdmissionRejection::NodeBufferBudgetExceeded);
                }
                guard.metrics.prod_buffer_bytes += bytes;
                guard.metrics.peak_prod_buffer_bytes = guard
                    .metrics
                    .peak_prod_buffer_bytes
                    .max(guard.metrics.prod_buffer_bytes);
                let usage = guard.tenants.entry(tenant_key.clone()).or_default();
                usage.buffer_bytes += bytes;
            }
            AdmissionScope::Shadow { .. } => {
                if guard.metrics.shadow_buffer_bytes.saturating_add(bytes)
                    > self.inner.limits.max_shadow_buffer_bytes
                {
                    guard.metrics.shadow_buffer_rejections += 1;
                    return Err(AdmissionRejection::ShadowBufferBudgetExceeded);
                }
                guard.metrics.shadow_buffer_bytes += bytes;
                guard.metrics.peak_shadow_buffer_bytes = guard
                    .metrics
                    .peak_shadow_buffer_bytes
                    .max(guard.metrics.shadow_buffer_bytes);
            }
        }

        Ok(BufferReservation {
            controller: self.clone(),
            scope: scope.clone(),
            bytes,
        })
    }

    /// Acquires a bounded queue slot PRIOR to enqueueing CPU work.
    pub fn try_acquire_queue(
        &self,
        scope: &AdmissionScope,
    ) -> Result<QueuePermit, AdmissionRejection> {
        let mut guard = self.inner.state.lock().expect("admission mutex poisoned");
        match scope {
            AdmissionScope::Production { tenant_key } => {
                let tenant_queued = guard.tenants.get(tenant_key).map_or(0, |u| u.queued);
                if tenant_queued >= self.inner.limits.max_tenant_queue_len {
                    guard.metrics.tenant_queue_rejections += 1;
                    guard.metrics.prod_queue_rejections += 1;
                    return Err(AdmissionRejection::TenantQueueFull {
                        tenant: tenant_key.clone(),
                    });
                }
                if guard.metrics.prod_queued >= self.inner.limits.max_node_queue_len {
                    guard.metrics.prod_queue_rejections += 1;
                    return Err(AdmissionRejection::NodeQueueFull);
                }
                guard.metrics.prod_queued += 1;
                guard.tenants.entry(tenant_key.clone()).or_default().queued += 1;
            }
            AdmissionScope::Shadow { .. } => {
                if guard.metrics.shadow_queued >= self.inner.limits.max_shadow_queue_len {
                    guard.metrics.shadow_queue_rejections += 1;
                    return Err(AdmissionRejection::ShadowQueueFull);
                }
                guard.metrics.shadow_queued += 1;
            }
        }
        Ok(QueuePermit {
            controller: self.clone(),
            scope: scope.clone(),
            active: true,
        })
    }

    fn try_promote_to_execution(
        &self,
        mut queue_permit: QueuePermit,
    ) -> Result<ExecutionPermit, QueuePermit> {
        let mut guard = self.inner.state.lock().expect("admission mutex poisoned");
        let can_run = match &queue_permit.scope {
            AdmissionScope::Production { tenant_key } => {
                let tenant_active = guard.tenants.get(tenant_key).map_or(0, |u| u.active);
                tenant_active < self.inner.limits.max_tenant_concurrency
                    && guard.metrics.prod_active < self.inner.limits.max_node_concurrency
            }
            AdmissionScope::Shadow { .. } => {
                guard.metrics.shadow_active < self.inner.limits.max_shadow_concurrency
            }
        };
        if !can_run {
            drop(guard);
            return Err(queue_permit);
        }

        queue_permit.active = false;
        let scope = queue_permit.scope.clone();
        match &scope {
            AdmissionScope::Production { tenant_key } => {
                guard.metrics.prod_queued = guard.metrics.prod_queued.saturating_sub(1);
                guard.metrics.prod_active += 1;
                guard.metrics.peak_prod_active =
                    guard.metrics.peak_prod_active.max(guard.metrics.prod_active);
                let usage = guard.tenants.entry(tenant_key.clone()).or_default();
                usage.queued = usage.queued.saturating_sub(1);
                usage.active += 1;
            }
            AdmissionScope::Shadow { .. } => {
                guard.metrics.shadow_queued = guard.metrics.shadow_queued.saturating_sub(1);
                guard.metrics.shadow_active += 1;
                guard.metrics.peak_shadow_active = guard
                    .metrics
                    .peak_shadow_active
                    .max(guard.metrics.shadow_active);
            }
        }
        Ok(ExecutionPermit {
            controller: self.clone(),
            scope,
        })
    }

    fn release_buffer(&self, scope: &AdmissionScope, bytes: usize) {
        if bytes == 0 {
            return;
        }
        let mut guard = self.inner.state.lock().expect("admission mutex poisoned");
        match scope {
            AdmissionScope::Production { tenant_key } => {
                guard.metrics.prod_buffer_bytes =
                    guard.metrics.prod_buffer_bytes.saturating_sub(bytes);
                if let Some(usage) = guard.tenants.get_mut(tenant_key) {
                    usage.buffer_bytes = usage.buffer_bytes.saturating_sub(bytes);
                }
                guard.prune_tenant(tenant_key);
            }
            AdmissionScope::Shadow { .. } => {
                guard.metrics.shadow_buffer_bytes =
                    guard.metrics.shadow_buffer_bytes.saturating_sub(bytes);
            }
        }
    }

    fn record_timeout(&self) {
        self.inner
            .state
            .lock()
            .expect("admission mutex poisoned")
            .metrics
            .timeouts += 1;
    }

    fn record_cancellation(&self) {
        self.inner
            .state
            .lock()
            .expect("admission mutex poisoned")
            .metrics
            .cancellations += 1;
    }

    fn record_late_discard(&self) {
        self.inner
            .state
            .lock()
            .expect("admission mutex poisoned")
            .metrics
            .late_results_discarded += 1;
    }
}

/// RAII reservation of request buffer memory released ONLY when the guard drops.
#[derive(Debug)]
pub struct BufferReservation {
    controller: AdmissionController,
    scope: AdmissionScope,
    bytes: usize,
}

impl BufferReservation {
    pub fn reserved_bytes(&self) -> usize {
        self.bytes
    }

    /// Incrementally increases the reservation (e.g. while streaming body chunks into memory).
    pub fn try_grow(&mut self, additional: usize) -> Result<(), AdmissionRejection> {
        if additional == 0 {
            return Ok(());
        }
        let next_total = self.bytes.saturating_add(additional);
        if next_total > self.controller.limits().max_body_bytes {
            let mut guard = self
                .controller
                .inner
                .state
                .lock()
                .expect("admission mutex poisoned");
            if self.scope.is_shadow() {
                guard.metrics.shadow_buffer_rejections += 1;
            } else {
                guard.metrics.buffer_rejections += 1;
            }
            return Err(AdmissionRejection::RequestBufferLimitExceeded {
                requested: next_total,
                limit: self.controller.limits().max_body_bytes,
            });
        }
        let mut delta = self.controller.reserve_buffer(&self.scope, additional)?;
        delta.bytes = 0; // merged into `self`
        self.bytes = next_total;
        Ok(())
    }

    /// Releases excess capacity if actual buffered size is smaller than reserved.
    pub fn shrink_to(&mut self, target_bytes: usize) {
        if target_bytes < self.bytes {
            let delta = self.bytes - target_bytes;
            self.bytes = target_bytes;
            self.controller.release_buffer(&self.scope, delta);
        }
    }
}

impl Drop for BufferReservation {
    fn drop(&mut self) {
        let bytes = self.bytes;
        self.bytes = 0;
        self.controller.release_buffer(&self.scope, bytes);
    }
}

/// RAII permit representing an item waiting in the bounded queue.
#[derive(Debug)]
pub struct QueuePermit {
    controller: AdmissionController,
    scope: AdmissionScope,
    active: bool,
}

impl Drop for QueuePermit {
    fn drop(&mut self) {
        if !self.active {
            return;
        }
        self.active = false;
        let mut guard = self
            .controller
            .inner
            .state
            .lock()
            .expect("admission mutex poisoned");
        match &self.scope {
            AdmissionScope::Production { tenant_key } => {
                guard.metrics.prod_queued = guard.metrics.prod_queued.saturating_sub(1);
                if let Some(usage) = guard.tenants.get_mut(tenant_key) {
                    usage.queued = usage.queued.saturating_sub(1);
                }
                guard.prune_tenant(tenant_key);
            }
            AdmissionScope::Shadow { .. } => {
                guard.metrics.shadow_queued = guard.metrics.shadow_queued.saturating_sub(1);
            }
        }
    }
}

/// RAII permit representing active worker execution; stays held until work exits and buffers free.
#[derive(Debug)]
pub struct ExecutionPermit {
    controller: AdmissionController,
    scope: AdmissionScope,
}

impl Drop for ExecutionPermit {
    fn drop(&mut self) {
        let mut guard = self
            .controller
            .inner
            .state
            .lock()
            .expect("admission mutex poisoned");
        match &self.scope {
            AdmissionScope::Production { tenant_key } => {
                guard.metrics.prod_active = guard.metrics.prod_active.saturating_sub(1);
                if let Some(usage) = guard.tenants.get_mut(tenant_key) {
                    usage.active = usage.active.saturating_sub(1);
                }
                guard.prune_tenant(tenant_key);
            }
            AdmissionScope::Shadow { .. } => {
                guard.metrics.shadow_active = guard.metrics.shadow_active.saturating_sub(1);
            }
        }
    }
}

/// Cooperative cancellation token paired with a monotonic execution deadline.
#[derive(Debug, Clone)]
pub struct CancelToken {
    cancelled: Arc<AtomicBool>,
    deadline: Instant,
}

impl CancelToken {
    pub fn new(deadline: Instant) -> Self {
        Self {
            cancelled: Arc::new(AtomicBool::new(false)),
            deadline,
        }
    }

    pub fn cancel(&self) {
        self.cancelled.store(true, Ordering::Release);
    }

    pub fn is_cancelled(&self) -> bool {
        self.cancelled.load(Ordering::Acquire) || Instant::now() >= self.deadline
    }

    pub fn deadline(&self) -> Instant {
        self.deadline
    }

    pub fn remaining(&self) -> Duration {
        self.deadline.saturating_duration_since(Instant::now())
    }
}

/// Outcome returned by [`BoundedSecurityExecutor`] without masking failures as 0-score passes.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum ExecutionOutcome<T> {
    Completed(T),
    TimedOut,
    Cancelled,
    Rejected(AdmissionRejection),
}

impl<T> ExecutionOutcome<T> {
    pub fn failure_status_reason(&self) -> Option<(InspectionStatus, InspectionFailureReason)> {
        match self {
            Self::Completed(_) => None,
            Self::TimedOut => Some((
                InspectionStatus::Timeout,
                InspectionFailureReason::Cancelled,
            )),
            Self::Cancelled => Some((
                InspectionStatus::Failed,
                InspectionFailureReason::Cancelled,
            )),
            Self::Rejected(rejection) => Some(rejection.to_status_and_reason()),
        }
    }
}

enum SlotState<T> {
    Pending {
        wakers: Vec<Waker>,
    },
    Ready(ExecutionOutcome<T>),
    FrozenTimeout,
    FrozenCancelled,
}

struct SharedSlot<T> {
    controller: AdmissionController,
    cancel: CancelToken,
    state: Mutex<SlotState<T>>,
    cv: Condvar,
}

impl<T> SharedSlot<T> {
    fn new(controller: AdmissionController, cancel: CancelToken) -> Self {
        Self {
            controller,
            cancel,
            state: Mutex::new(SlotState::Pending { wakers: Vec::new() }),
            cv: Condvar::new(),
        }
    }

    fn freeze_timeout(&self) -> ExecutionOutcome<T> {
        self.cancel.cancel();
        let mut guard = self.state.lock().expect("slot mutex poisoned");
        match std::mem::replace(&mut *guard, SlotState::FrozenTimeout) {
            SlotState::Ready(outcome) => outcome,
            SlotState::FrozenTimeout => ExecutionOutcome::TimedOut,
            SlotState::FrozenCancelled => ExecutionOutcome::Cancelled,
            SlotState::Pending { wakers } => {
                self.controller.record_timeout();
                for waker in wakers {
                    waker.wake();
                }
                self.cv.notify_all();
                ExecutionOutcome::TimedOut
            }
        }
    }

    fn freeze_cancelled(&self) -> ExecutionOutcome<T> {
        self.cancel.cancel();
        let mut guard = self.state.lock().expect("slot mutex poisoned");
        match std::mem::replace(&mut *guard, SlotState::FrozenCancelled) {
            SlotState::Ready(out) => out,
            SlotState::FrozenTimeout => {
                *guard = SlotState::FrozenTimeout;
                ExecutionOutcome::TimedOut
            }
            SlotState::FrozenCancelled => ExecutionOutcome::Cancelled,
            SlotState::Pending { wakers } => {
                self.controller.record_cancellation();
                for waker in wakers {
                    waker.wake();
                }
                self.cv.notify_all();
                ExecutionOutcome::Cancelled
            }
        }
    }

    fn publish_worker_result(&self, outcome: ExecutionOutcome<T>) {
        let mut guard = self.state.lock().expect("slot mutex poisoned");
        match &mut *guard {
            SlotState::Pending { .. } => {
                if self.cancel.is_cancelled() {
                    let is_timeout = Instant::now() >= self.cancel.deadline();
                    let next = if is_timeout {
                        self.controller.record_timeout();
                        SlotState::FrozenTimeout
                    } else {
                        self.controller.record_cancellation();
                        SlotState::FrozenCancelled
                    };
                    if let SlotState::Pending { wakers } = std::mem::replace(&mut *guard, next) {
                        for waker in wakers {
                            waker.wake();
                        }
                    }
                    self.controller.record_late_discard();
                } else if let SlotState::Pending { wakers } =
                    std::mem::replace(&mut *guard, SlotState::Ready(outcome))
                {
                    for waker in wakers {
                        waker.wake();
                    }
                }
                self.cv.notify_all();
            }
            SlotState::FrozenTimeout | SlotState::FrozenCancelled | SlotState::Ready(_) => {
                // Decision already frozen; discard late worker result.
                self.controller.record_late_discard();
            }
        }
    }
}

/// Handle to a submitted task supporting synchronous blocking waits and cancellation-safe async awaits.
pub struct ExecutionHandle<T> {
    slot: Option<Arc<SharedSlot<T>>>,
}

impl<T> ExecutionHandle<T> {
    /// Cancels execution immediately (if not yet completed) and freezes the state.
    pub fn cancel(&mut self) {
        if let Some(slot) = self.slot.as_ref() {
            let _ = slot.freeze_cancelled();
        }
    }

    /// Blocks the caller up to the submission deadline, discarding late results on timeout.
    pub fn wait_blocking(mut self) -> ExecutionOutcome<T> {
        let Some(slot) = self.slot.take() else {
            return ExecutionOutcome::Cancelled;
        };
        let mut guard = slot.state.lock().expect("slot mutex poisoned");
        loop {
            match &*guard {
                SlotState::Pending { .. } => {
                    let remaining = slot.cancel.remaining();
                    if remaining.is_zero() {
                        drop(guard);
                        return slot.freeze_timeout();
                    }
                    let (next_guard, wait_res) = slot
                        .cv
                        .wait_timeout(guard, remaining)
                        .expect("slot mutex poisoned");
                    guard = next_guard;
                    if wait_res.timed_out() && matches!(&*guard, SlotState::Pending { .. }) {
                        drop(guard);
                        return slot.freeze_timeout();
                    }
                }
                SlotState::Ready(_) => {
                    return match std::mem::replace(&mut *guard, SlotState::FrozenCancelled) {
                        SlotState::Ready(outcome) => outcome,
                        _ => unreachable!(),
                    };
                }
                SlotState::FrozenTimeout => return ExecutionOutcome::TimedOut,
                SlotState::FrozenCancelled => return ExecutionOutcome::Cancelled,
            }
        }
    }
}

impl<T> Drop for ExecutionHandle<T> {
    fn drop(&mut self) {
        if let Some(slot) = self.slot.take() {
            // Dropping an awaited handle freezes and cancels so late worker completion is discarded,
            // while worker permits/buffers remain held until the worker returns.
            let _ = slot.freeze_cancelled();
        }
    }
}

impl<T> Future for ExecutionHandle<T> {
    type Output = ExecutionOutcome<T>;

    fn poll(mut self: Pin<&mut Self>, cx: &mut Context<'_>) -> Poll<Self::Output> {
        let Some(slot) = self.slot.as_ref() else {
            return Poll::Ready(ExecutionOutcome::Cancelled);
        };
        let mut guard = slot.state.lock().expect("slot mutex poisoned");
        match &mut *guard {
            SlotState::Pending { wakers } => {
                if slot.cancel.is_cancelled() {
                    drop(guard);
                    let outcome = slot.freeze_timeout();
                    self.slot = None;
                    return Poll::Ready(outcome);
                }
                if !wakers.iter().any(|existing| existing.will_wake(cx.waker())) {
                    wakers.push(cx.waker().clone());
                }
                Poll::Pending
            }
            SlotState::Ready(_) => {
                let outcome = match std::mem::replace(&mut *guard, SlotState::FrozenCancelled) {
                    SlotState::Ready(outcome) => outcome,
                    _ => unreachable!(),
                };
                drop(guard);
                self.slot = None;
                Poll::Ready(outcome)
            }
            SlotState::FrozenTimeout => {
                drop(guard);
                self.slot = None;
                Poll::Ready(ExecutionOutcome::TimedOut)
            }
            SlotState::FrozenCancelled => {
                drop(guard);
                self.slot = None;
                Poll::Ready(ExecutionOutcome::Cancelled)
            }
        }
    }
}

type WorkClosure = Box<dyn FnOnce(&CancelToken) + Send + 'static>;

struct QueuedJob {
    queue_permit: QueuePermit,
    buffer: Option<BufferReservation>,
    cancel: CancelToken,
    on_expired: Box<dyn FnOnce() + Send + 'static>,
    run: WorkClosure,
}

#[derive(Default)]
struct WorkerQueues {
    prod: VecDeque<QueuedJob>,
    shadow: VecDeque<QueuedJob>,
    closed: bool,
}

struct ExecutorInner {
    controller: AdmissionController,
    queues: Mutex<WorkerQueues>,
    wake: Condvar,
}

/// Bounded worker-pool executor isolating production vs. shadow workloads and enforcing RAII permits.
#[derive(Clone)]
pub struct BoundedSecurityExecutor {
    inner: Arc<ExecutorInner>,
    threads: Arc<Mutex<Vec<thread::JoinHandle<()>>>>,
}

impl BoundedSecurityExecutor {
    pub fn new(limits: ResourceLimits) -> Result<Self, SecurityError> {
        let controller = AdmissionController::new(limits)?;
        Self::with_admission(controller)
    }

    pub fn with_admission(controller: AdmissionController) -> Result<Self, SecurityError> {
        let worker_count = controller.limits().worker_threads;
        let inner = Arc::new(ExecutorInner {
            controller,
            queues: Mutex::new(WorkerQueues::default()),
            wake: Condvar::new(),
        });
        let mut threads = Vec::with_capacity(worker_count);
        for idx in 0..worker_count {
            let shared = Arc::clone(&inner);
            let handle = thread::Builder::new()
                .name(format!("of-sec-worker-{idx}"))
                .spawn(move || worker_loop(shared))
                .map_err(|err| SecurityError::InvalidConfig(err.to_string()))?;
            threads.push(handle);
        }
        Ok(Self {
            inner,
            threads: Arc::new(Mutex::new(threads)),
        })
    }

    pub fn admission(&self) -> &AdmissionController {
        &self.inner.controller
    }

    /// Submits `work` into the bounded queue while holding `buffer` inside the worker until exit.
    pub fn submit_with_resources<T, F>(
        &self,
        scope: AdmissionScope,
        deadline: Instant,
        buffer: Option<BufferReservation>,
        work: F,
    ) -> Result<ExecutionHandle<T>, (AdmissionRejection, Option<BufferReservation>)>
    where
        T: Send + 'static,
        F: FnOnce(&CancelToken) -> T + Send + 'static,
    {
        let mut guard = self.inner.queues.lock().expect("queues mutex poisoned");
        if guard.closed {
            return Err((AdmissionRejection::ExecutorClosed, buffer));
        }
        let queue_permit = match self.inner.controller.try_acquire_queue(&scope) {
            Ok(permit) => permit,
            Err(rejection) => return Err((rejection, buffer)),
        };

        let cancel = CancelToken::new(deadline);
        let slot = Arc::new(SharedSlot::new(self.inner.controller.clone(), cancel.clone()));
        let slot_for_worker = Arc::clone(&slot);
        let slot_for_expiry = Arc::clone(&slot);
        let boxed: WorkClosure = Box::new(move |token: &CancelToken| {
            let value = work(token);
            slot_for_worker.publish_worker_result(ExecutionOutcome::Completed(value));
        });
        let on_expired: Box<dyn FnOnce() + Send + 'static> = Box::new(move || {
            let _ = slot_for_expiry.freeze_timeout();
        });

        let job = QueuedJob {
            queue_permit,
            buffer,
            cancel,
            on_expired,
            run: boxed,
        };
        if scope.is_shadow() {
            guard.shadow.push_back(job);
        } else {
            guard.prod.push_back(job);
        }
        self.inner.wake.notify_all();
        Ok(ExecutionHandle { slot: Some(slot) })
    }

    /// Gracefully stops accepting new jobs and joins worker threads.
    pub fn shutdown(&self) {
        {
            let mut guard = self.inner.queues.lock().expect("queues mutex poisoned");
            guard.closed = true;
            self.inner.wake.notify_all();
        }
        let mut threads = self.threads.lock().expect("threads mutex poisoned");
        for handle in threads.drain(..) {
            let _ = handle.join();
        }
    }
}

impl Drop for BoundedSecurityExecutor {
    fn drop(&mut self) {
        if Arc::strong_count(&self.threads) == 1 {
            self.shutdown();
        }
    }
}

fn dequeue_eligible(
    queue: &mut VecDeque<QueuedJob>,
    controller: &AdmissionController,
) -> Option<(QueuedJob, ExecutionPermit)> {
    let len = queue.len();
    for idx in 0..len {
        let job = queue.remove(idx)?;
        if job.cancel.is_cancelled() {
            // Wake any waiter cleanly while releasing queue permit and buffers BEFORE execution.
            (job.on_expired)();
            continue;
        }
        match controller.try_promote_to_execution(job.queue_permit) {
            Ok(exec_permit) => {
                let runnable = QueuedJob {
                    queue_permit: QueuePermit {
                        controller: controller.clone(),
                        scope: AdmissionScope::production(""),
                        active: false,
                    },
                    buffer: job.buffer,
                    cancel: job.cancel,
                    on_expired: job.on_expired,
                    run: job.run,
                };
                return Some((runnable, exec_permit));
            }
            Err(permit_back) => {
                queue.insert(
                    idx,
                    QueuedJob {
                        queue_permit: permit_back,
                        buffer: job.buffer,
                        cancel: job.cancel,
                        on_expired: job.on_expired,
                        run: job.run,
                    },
                );
            }
        }
    }
    None
}

fn worker_loop(inner: Arc<ExecutorInner>) {
    loop {
        let next_job = {
            let mut queues = inner.queues.lock().expect("queues mutex poisoned");
            loop {
                // Production requests ALWAYS take strict priority over shadow jobs.
                if let Some(found) = dequeue_eligible(&mut queues.prod, &inner.controller) {
                    break Some(found);
                }
                if let Some(found) = dequeue_eligible(&mut queues.shadow, &inner.controller) {
                    break Some(found);
                }
                if queues.closed && queues.prod.is_empty() && queues.shadow.is_empty() {
                    break None;
                }
                // Wake on queue arrival, job completion, or a short poll for blocked-tenant slots.
                let (next_queues, _) = inner
                    .wake
                    .wait_timeout(queues, Duration::from_millis(5))
                    .expect("queues mutex poisoned");
                queues = next_queues;
            }
        };

        let Some((mut job, exec_permit)) = next_job else {
            return;
        };

        // Hold execution permit and buffer reservation strictly AFTER `run` returns and buffers drop.
        {
            let _exec_guard = exec_permit;
            let _buffer_guard = job.buffer.take();
            if !job.cancel.is_cancelled() {
                (job.run)(&job.cancel);
            }
            // `_buffer_guard` and `_exec_guard` drop here ONLY after work exits and buffers free.
        }
        inner.wake.notify_all();
    }
}
