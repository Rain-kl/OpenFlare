use openflare_security::{
    AdmissionController, AdmissionRejection, AdmissionScope, BoundedSecurityExecutor,
    ExecutionOutcome, InspectionFailureReason, InspectionStatus, ResourceLimits,
};
use std::future::Future;
use std::pin::Pin;
use std::sync::atomic::{AtomicBool, AtomicUsize, Ordering};
use std::sync::{Arc, Barrier};
use std::task::{Context, RawWaker, RawWakerVTable, Waker};
use std::thread;
use std::time::{Duration, Instant};

fn wait_for_idle(executor: &BoundedSecurityExecutor) {
    let start = Instant::now();
    loop {
        let metrics = executor.admission().metrics();
        if metrics.prod_active == 0 && metrics.shadow_active == 0 {
            return;
        }
        assert!(
            start.elapsed() < Duration::from_secs(2),
            "executor did not become idle in time: {metrics:?}"
        );
        thread::sleep(Duration::from_millis(5));
    }
}

fn test_limits() -> ResourceLimits {
    ResourceLimits {
        max_header_bytes: 4096,
        max_body_bytes: 16 * 1024,
        max_decompressed_bytes: 16 * 1024,
        max_eval_duration: Duration::from_millis(40),
        max_instances_per_group: 16,
        max_findings: 64,
        max_tenant_concurrency: 2,
        max_tenant_buffer_bytes: 8 * 1024,
        max_tenant_queue_len: 3,
        max_node_concurrency: 4,
        max_node_buffer_bytes: 16 * 1024,
        max_node_queue_len: 6,
        worker_threads: 4,
        max_shadow_concurrency: 1,
        max_shadow_buffer_bytes: 2048,
        max_shadow_queue_len: 1,
    }
}

fn noop_waker() -> Waker {
    const VTABLE: RawWakerVTable = RawWakerVTable::new(
        |ptr| RawWaker::new(ptr, &VTABLE),
        |_| {},
        |_| {},
        |_| {},
    );
    // Safety: VTABLE functions are all pure no-ops on null pointer.
    unsafe { Waker::from_raw(RawWaker::new(std::ptr::null(), &VTABLE)) }
}

#[test]
fn buffer_admission_enforces_four_layers_and_drops_cleanly() {
    let controller = AdmissionController::new(test_limits()).expect("valid limits");
    let prod_a = AdmissionScope::production("tenant-a");
    let prod_b = AdmissionScope::production("tenant-b");
    let shadow_a = AdmissionScope::shadow("tenant-a");

    // Request ceiling enforced before any allocation.
    assert_eq!(
        controller.reserve_buffer(&prod_a, 16 * 1024 + 1).unwrap_err(),
        AdmissionRejection::RequestBufferLimitExceeded {
            requested: 16 * 1024 + 1,
            limit: 16 * 1024,
        }
    );

    // Tenant A capped at 8 KiB with incremental grow + shrink.
    let mut res_a = controller.reserve_buffer(&prod_a, 4096).unwrap();
    assert!(matches!(
        res_a.try_grow(4097).unwrap_err(),
        AdmissionRejection::TenantBufferBudgetExceeded { .. }
    ));
    res_a.try_grow(4096).unwrap();
    assert_eq!(res_a.reserved_bytes(), 8192);

    // Tenant B still has node capacity up to remaining 8 KiB.
    let res_b = controller.reserve_buffer(&prod_b, 8192).unwrap();
    let prod_c = AdmissionScope::production("tenant-c");
    assert_eq!(
        controller.reserve_buffer(&prod_c, 1).unwrap_err(),
        AdmissionRejection::NodeBufferBudgetExceeded
    );

    // Shadow uses its own isolated pool even when production buffer pool is 100% full!
    let res_shadow = controller.reserve_buffer(&shadow_a, 2048).unwrap();
    assert_eq!(
        controller.reserve_buffer(&shadow_a, 1).unwrap_err(),
        AdmissionRejection::ShadowBufferBudgetExceeded
    );

    res_a.shrink_to(1024);
    assert_eq!(controller.metrics().prod_buffer_bytes, 1024 + 8192);

    drop((res_a, res_b, res_shadow));
    let m = controller.metrics();
    assert_eq!(m.prod_buffer_bytes, 0);
    assert_eq!(m.shadow_buffer_bytes, 0);
    assert_eq!(m.peak_prod_buffer_bytes, 16 * 1024);
    assert_eq!(m.peak_shadow_buffer_bytes, 2048);
}

#[test]
fn timeout_holds_permits_until_worker_exits_and_discards_late_result() {
    let executor = BoundedSecurityExecutor::new(test_limits()).expect("executor");
    let prod = AdmissionScope::production("tenant-timeout");
    let buf = executor.admission().reserve_buffer(&prod, 4096).unwrap();

    let release_worker = Arc::new(AtomicBool::new(false));
    let worker_finished = Arc::new(AtomicBool::new(false));
    let late_mutated = Arc::new(AtomicBool::new(false));

    let rel_clone = Arc::clone(&release_worker);
    let fin_clone = Arc::clone(&worker_finished);
    let deadline = Instant::now() + Duration::from_millis(35);

    let handle = executor
        .submit_with_resources(prod, deadline, Some(buf), move |cancel| {
            // Simulate a non-cooperatively-cancellable third-party call holding a buffer.
            while !rel_clone.load(Ordering::Acquire) {
                thread::sleep(Duration::from_millis(5));
            }
            assert!(cancel.is_cancelled());
            fin_clone.store(true, Ordering::Release);
            777_u64
        })
        .expect("enqueue");

    let outcome = handle.wait_blocking();
    assert_eq!(outcome, ExecutionOutcome::TimedOut);
    assert_eq!(
        outcome.failure_status_reason(),
        Some((InspectionStatus::Timeout, InspectionFailureReason::Cancelled))
    );

    // Crucial §11.3 invariant: even AFTER caller timed out, buffer & exec permits STAY held
    // because the blocking worker has NOT exited yet!
    let during_worker = executor.admission().metrics();
    assert_eq!(during_worker.timeouts, 1);
    assert_eq!(during_worker.prod_active, 1);
    assert_eq!(during_worker.prod_buffer_bytes, 4096);
    assert!(!worker_finished.load(Ordering::Acquire));

    // Allow the slow worker to exit; late result must be discarded and permits returned cleanly.
    release_worker.store(true, Ordering::Release);
    wait_for_idle(&executor);

    let after = executor.admission().metrics();
    assert!(worker_finished.load(Ordering::Acquire));
    assert_eq!(after.prod_active, 0);
    assert_eq!(after.prod_buffer_bytes, 0);
    assert_eq!(after.late_results_discarded, 1);
    assert!(!late_mutated.load(Ordering::Acquire));
}

#[test]
fn tenant_fairness_and_shadow_isolation_under_contention() {
    struct ReleaseOnDrop(Vec<Arc<AtomicBool>>);
    impl Drop for ReleaseOnDrop {
        fn drop(&mut self) {
            for flag in &self.0 {
                flag.store(false, Ordering::Release);
            }
        }
    }

    let executor = BoundedSecurityExecutor::new(test_limits()).expect("executor");
    let hold_a = Arc::new(AtomicBool::new(true));
    let hold_shadow = Arc::new(AtomicBool::new(true));
    let _release_guard = ReleaseOnDrop(vec![Arc::clone(&hold_a), Arc::clone(&hold_shadow)]);
    let entered_a = Arc::new(Barrier::new(3)); // 2 active workers for tenant-a + test thread

    // Step 1: Occupy both concurrency slots of tenant-a first.
    let mut handles_a = Vec::new();
    for i in 0..2 {
        let scope = AdmissionScope::production("tenant-a");
        let hold = Arc::clone(&hold_a);
        let barrier = Arc::clone(&entered_a);
        let handle = executor
            .submit_with_resources(
                scope,
                Instant::now() + Duration::from_secs(2),
                None,
                move |_| {
                    barrier.wait();
                    while hold.load(Ordering::Acquire) {
                        thread::sleep(Duration::from_millis(5));
                    }
                    i
                },
            )
            .expect("within tenant-a concurrency");
        handles_a.push(handle);
    }
    entered_a.wait();

    // Step 2: Fill all 3 queue slots of tenant-a while its 2 active slots are busy.
    for i in 2..5 {
        let scope = AdmissionScope::production("tenant-a");
        let hold = Arc::clone(&hold_a);
        let handle = executor
            .submit_with_resources(
                scope,
                Instant::now() + Duration::from_secs(2),
                None,
                move |_| {
                    while hold.load(Ordering::Acquire) {
                        thread::sleep(Duration::from_millis(5));
                    }
                    i
                },
            )
            .expect("within tenant-a queue bound");
        handles_a.push(handle);
    }

    // 6th concurrent/queued job from tenant-a must immediately reject with TenantQueueFull.
    let overflow_a = executor.submit_with_resources(
        AdmissionScope::production("tenant-a"),
        Instant::now() + Duration::from_secs(1),
        None,
        |_| 0_usize,
    );
    assert!(matches!(
        overflow_a,
        Err((AdmissionRejection::TenantQueueFull { .. }, None))
    ));

    // Occupy isolated shadow concurrency (1 active + 1 queued), overflowing 3rd with ShadowQueueFull.
    let entered_shadow = Arc::new(Barrier::new(2));
    let h_s1 = executor
        .submit_with_resources(
            AdmissionScope::shadow("shadow-x"),
            Instant::now() + Duration::from_secs(2),
            None,
            {
                let hs = Arc::clone(&hold_shadow);
                let es = Arc::clone(&entered_shadow);
                move |_| {
                    es.wait();
                    while hs.load(Ordering::Acquire) {
                        thread::sleep(Duration::from_millis(5));
                    }
                    1_usize
                }
            },
        )
        .unwrap();
    entered_shadow.wait();
    let h_s2 = executor
        .submit_with_resources(
            AdmissionScope::shadow("shadow-y"),
            Instant::now() + Duration::from_secs(2),
            None,
            |_| 2_usize,
        )
        .unwrap();
    let overflow_shadow = executor.submit_with_resources(
        AdmissionScope::shadow("shadow-z"),
        Instant::now() + Duration::from_secs(1),
        None,
        |_| 3_usize,
    );
    assert!(matches!(
        overflow_shadow,
        Err((AdmissionRejection::ShadowQueueFull, None))
    ));

    // Tenant B MUST execute immediately past Tenant A's queued items AND Shadow saturation!
    let h_b = executor
        .submit_with_resources(
            AdmissionScope::production("tenant-b"),
            Instant::now() + Duration::from_millis(500),
            None,
            |_| "tenant-b-ok",
        )
        .expect("tenant-b admitted independently");
    assert_eq!(
        h_b.wait_blocking(),
        ExecutionOutcome::Completed("tenant-b-ok")
    );

    hold_a.store(false, Ordering::Release);
    hold_shadow.store(false, Ordering::Release);
    for (idx, h) in handles_a.into_iter().enumerate() {
        assert_eq!(h.wait_blocking(), ExecutionOutcome::Completed(idx));
    }
    assert_eq!(h_s1.wait_blocking(), ExecutionOutcome::Completed(1));
    assert_eq!(h_s2.wait_blocking(), ExecutionOutcome::Completed(2));
    wait_for_idle(&executor);

    let m = executor.admission().metrics();
    assert!(m.tenant_queue_rejections >= 1);
    assert!(m.shadow_queue_rejections >= 1);
    assert_eq!(m.prod_active, 0);
    assert_eq!(m.prod_queued, 0);
    assert_eq!(m.shadow_active, 0);
    assert_eq!(m.shadow_queued, 0);
}

#[test]
fn dropping_future_handle_cancels_and_retains_permits_until_worker_exits() {
    let executor = BoundedSecurityExecutor::new(test_limits()).expect("executor");
    let gate = Arc::new(AtomicBool::new(true));
    let started = Arc::new(AtomicBool::new(false));
    let saw_cancel = Arc::new(AtomicUsize::new(0));

    let scope = AdmissionScope::production("tenant-future");
    let buf = executor.admission().reserve_buffer(&scope, 2048).unwrap();
    let mut handle = executor
        .submit_with_resources(scope, Instant::now() + Duration::from_secs(2), Some(buf), {
            let g = Arc::clone(&gate);
            let started = Arc::clone(&started);
            let sc = Arc::clone(&saw_cancel);
            move |cancel| {
                started.store(true, Ordering::Release);
                while g.load(Ordering::Acquire) {
                    thread::sleep(Duration::from_millis(5));
                }
                if cancel.is_cancelled() {
                    sc.fetch_add(1, Ordering::AcqRel);
                }
                99_u32
            }
        })
        .unwrap();

    // Wait until the worker actually enters the closure: promotion to active alone
    // can race with cancellation releasing permits before the closure starts.
    let wait_start = Instant::now();
    while !started.load(Ordering::Acquire) {
        assert!(
            wait_start.elapsed() < Duration::from_secs(2),
            "worker did not start in time"
        );
        thread::sleep(Duration::from_millis(2));
    }
    // Poll Pending once, then drop Future (simulating client disconnect).
    let waker = noop_waker();
    let mut cx = Context::from_waker(&waker);
    assert!(Pin::new(&mut handle).poll(&mut cx).is_pending());
    drop(handle);

    // Permits remain held until worker exits!
    assert_eq!(executor.admission().metrics().prod_buffer_bytes, 2048);
    assert_eq!(executor.admission().metrics().prod_active, 1);

    gate.store(false, Ordering::Release);
    wait_for_idle(&executor);

    let m = executor.admission().metrics();
    assert_eq!(saw_cancel.load(Ordering::Acquire), 1);
    assert_eq!(m.cancellations, 1);
    assert_eq!(m.late_results_discarded, 1);
    assert_eq!(m.prod_buffer_bytes, 0);
}

#[test]
fn expired_queue_items_worker_panic_and_concurrent_clones_behave_cleanly() {
    let mut limits = test_limits();
    limits.worker_threads = 2;
    limits.max_tenant_concurrency = 1;
    limits.max_tenant_queue_len = 4;
    limits.max_node_queue_len = 8;
    let executor = BoundedSecurityExecutor::new(limits).expect("executor");

    // 1. Panic inside worker job must freeze caller to Cancelled, free buffer/permits, and keep worker alive.
    let buf = executor
        .admission()
        .reserve_buffer(&AdmissionScope::production("panic-tenant"), 1024)
        .unwrap();
    let panicking = executor
        .submit_with_resources(
            AdmissionScope::production("panic-tenant"),
            Instant::now() + Duration::from_secs(1),
            Some(buf),
            |_| -> u32 { panic!("simulated detector panic") },
        )
        .unwrap();
    assert_eq!(panicking.wait_blocking(), ExecutionOutcome::Cancelled);

    let after_panic = executor
        .submit_with_resources(
            AdmissionScope::production("panic-tenant"),
            Instant::now() + Duration::from_secs(1),
            None,
            |_| 42_u32,
        )
        .unwrap();
    assert_eq!(
        after_panic.wait_blocking(),
        ExecutionOutcome::Completed(42)
    );
    wait_for_idle(&executor);
    assert_eq!(executor.admission().metrics().prod_buffer_bytes, 0);

    // 2. Expired jobs mixed with non-expired jobs in same tenant queue must all drain without skipping.
    let hold = Arc::new(AtomicBool::new(true));
    let entered = Arc::new(Barrier::new(2));
    let blocker = executor
        .submit_with_resources(
            AdmissionScope::production("mixed-tenant"),
            Instant::now() + Duration::from_secs(2),
            None,
            {
                let h = Arc::clone(&hold);
                let e = Arc::clone(&entered);
                move |_| {
                    e.wait();
                    while h.load(Ordering::Acquire) {
                        thread::sleep(Duration::from_millis(5));
                    }
                    0_u32
                }
            },
        )
        .unwrap();
    entered.wait();

    let h_expired_1 = executor
        .submit_with_resources(
            AdmissionScope::production("mixed-tenant"),
            Instant::now() + Duration::from_millis(10),
            None,
            |_| 1_u32,
        )
        .unwrap();
    let h_live = executor
        .submit_with_resources(
            AdmissionScope::production("mixed-tenant"),
            Instant::now() + Duration::from_secs(2),
            None,
            |_| 2_u32,
        )
        .unwrap();
    let h_expired_2 = executor
        .submit_with_resources(
            AdmissionScope::production("mixed-tenant"),
            Instant::now() + Duration::from_millis(10),
            None,
            |_| 3_u32,
        )
        .unwrap();

    thread::sleep(Duration::from_millis(35));
    hold.store(false, Ordering::Release);
    assert_eq!(blocker.wait_blocking(), ExecutionOutcome::Completed(0));
    assert_eq!(h_expired_1.wait_blocking(), ExecutionOutcome::TimedOut);
    assert_eq!(h_live.wait_blocking(), ExecutionOutcome::Completed(2));
    assert_eq!(h_expired_2.wait_blocking(), ExecutionOutcome::TimedOut);

    // 3. Concurrent drops across clones cleanly invoke WorkerPool::drop once.
    let barrier = Arc::new(Barrier::new(4));
    let mut threads = Vec::new();
    for _ in 0..4 {
        let ex = executor.clone();
        let b = Arc::clone(&barrier);
        threads.push(thread::spawn(move || {
            b.wait();
            drop(ex);
        }));
    }
    drop(executor);
    for t in threads {
        t.join().unwrap();
    }
}

#[test]
fn shadow_traffic_leaves_a_worker_for_production() {
    let mut limits = test_limits();
    limits.worker_threads = 2;
    limits.max_shadow_concurrency = 8;
    limits.max_shadow_queue_len = 4;
    let executor = BoundedSecurityExecutor::new(limits).unwrap();
    let deadline = Instant::now() + Duration::from_secs(10);
    // Each shadow closure holds a receiver. Dropping its sender always releases
    // the worker, including when an assertion unwinds the test.
    let mut release = Vec::new();
    let mut shadow = Vec::new();
    for _ in 0..2 {
        let (tx, rx) = std::sync::mpsc::channel::<()>();
        release.push(tx);
        shadow.push(
            executor
                .submit_with_resources(AdmissionScope::shadow("site"), deadline, None, move |_| {
                    let _ = rx.recv_timeout(Duration::from_secs(5));
                })
                .unwrap(),
        );
    }
    // Wait for at least one shadow to start before enqueuing production. Its
    // sibling stays queued; admission must not give it the other physical slot.
    let wait = Instant::now() + Duration::from_secs(2);
    while executor.admission().metrics().shadow_active == 0 {
        assert!(Instant::now() < wait);
        thread::yield_now();
    }
    let production = executor
        .submit_with_resources(
            AdmissionScope::production("site"),
            Instant::now() + Duration::from_secs(2),
            None,
            |_| 42,
        )
        .unwrap();
    assert_eq!(production.wait_blocking(), ExecutionOutcome::Completed(42));
    drop(release);
    for handle in shadow {
        assert_eq!(handle.wait_blocking(), ExecutionOutcome::Completed(()));
    }
    assert_eq!(executor.admission().metrics().peak_shadow_active, 1);

    let mut single = test_limits();
    single.worker_threads = 1;
    let executor = BoundedSecurityExecutor::new(single).unwrap();
    assert!(matches!(
        executor.submit_with_resources(AdmissionScope::shadow("site"), deadline, None, |_| ()),
        Err((AdmissionRejection::ShadowQueueFull, None))
    ));
    assert_eq!(executor.admission().metrics().shadow_queued, 0);
}
