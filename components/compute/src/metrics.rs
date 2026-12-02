use rustix::time::{clock_gettime, ClockId};
use serde::Serialize;
use std::collections::BTreeMap;
use std::future::{poll_fn, Future};
use std::pin::pin;
use std::sync::{Arc, Mutex};
use std::time::Instant;

const MAX_REPORTED_DEPLOYMENTS: usize = 64;

#[derive(Clone, Default)]
pub(crate) struct Metrics(Arc<Mutex<BTreeMap<u64, Sample>>>);

#[derive(Default, Serialize)]
pub(crate) struct Sample {
    deployment_id: u64,
    executions: u64,
    failures: u64,
    cancelled: u64,
    cpu_micros: u64,
    elapsed_micros: u64,
}

impl Metrics {
    pub(crate) fn start(&self, deployment_id: u64) -> Execution {
        Execution {
            metrics: self.clone(),
            deployment_id,
            started_at: Instant::now(),
            cpu_nanos: 0,
            success: None,
        }
    }

    pub(crate) fn take(&self) -> Vec<Sample> {
        std::mem::take(&mut *self.0.lock().expect("compute metrics lock"))
            .into_values()
            .collect()
    }
}

pub(crate) struct Execution {
    metrics: Metrics,
    deployment_id: u64,
    started_at: Instant,
    cpu_nanos: u128,
    success: Option<bool>,
}

impl Execution {
    pub(crate) async fn measure<T, E>(
        &mut self,
        future: impl Future<Output = Result<T, E>>,
    ) -> Result<T, E> {
        let mut future = pin!(future);
        let result = poll_fn(|cx| {
            let started = thread_cpu_nanos();
            let next = future.as_mut().poll(cx);
            self.cpu_nanos += thread_cpu_nanos().saturating_sub(started);
            next
        })
        .await;
        self.success = Some(result.is_ok());
        result
    }
}

impl Drop for Execution {
    fn drop(&mut self) {
        let mut pending = self.metrics.0.lock().expect("compute metrics lock");
        if pending.len() >= MAX_REPORTED_DEPLOYMENTS && !pending.contains_key(&self.deployment_id) {
            return;
        }
        let sample = pending.entry(self.deployment_id).or_insert_with(|| Sample {
            deployment_id: self.deployment_id,
            ..Sample::default()
        });
        sample.executions += 1;
        sample.failures += u64::from(self.success == Some(false));
        sample.cancelled += u64::from(self.success.is_none());
        sample.cpu_micros += (self.cpu_nanos / 1000) as u64;
        sample.elapsed_micros += self.started_at.elapsed().as_micros() as u64;
    }
}

fn thread_cpu_nanos() -> u128 {
    let time = clock_gettime(ClockId::ThreadCPUTime);
    time.tv_sec as u128 * 1_000_000_000 + time.tv_nsec as u128
}
