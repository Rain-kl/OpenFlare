use super::{
    engine::{Function, Runtime},
    full_body, invoke, package, parse_digest, reject, Reply,
};
use bytes::Bytes;
use http::{header, Method, Request, Response, StatusCode};
use http_body_util::{BodyExt, LengthLimitError, Limited};
use hyper::body::Incoming;
use openflare_compute_call::control::{RUNTIME_GENERATION_HEADER, RUNTIME_LOGS_PATH};
use openflare_compute_call::{
    Verifier, DEPLOYMENT_HEADER, GRANT_HEADER, NODE_HEADER, PROBE_NOT_READY, PROBE_READY,
    PROBE_REPLY_HEADER,
};
use std::collections::HashMap;
use std::path::PathBuf;
use std::sync::Arc;
use std::time::Duration;
use tokio::sync::{Mutex, RwLock, Semaphore};

const DEPLOYMENTS_PATH: &str = "/v1/deployments";
const DEPLOYMENT_PREFIX: &str = "/v1/deployments/";
const PACKAGE_DIGEST_HEADER: &str = "x-openflare-package-sha256";
const CAPACITY_PATH: &str = "/v1/capacity";
const METRICS_PATH: &str = "/v1/metrics";
const PACKAGE_INPUT_TIMEOUT: Duration = Duration::from_secs(2);

pub(crate) struct Managed {
    runtime: Arc<Runtime>,
    deployments: RwLock<HashMap<u64, Deployment>>,
    changing: Arc<Mutex<()>>,
    calls: Arc<Semaphore>,
    metrics: crate::metrics::Metrics,
    runtime_logs: crate::runtime_logs::RuntimeLogs,
    concurrency: usize,
    max_deployments: usize,
    benchmark_report: Option<Arc<PathBuf>>,
}

struct Deployment {
    digest: [u8; 32],
    generation: u64,
    function: Arc<Function>,
}

impl Managed {
    pub(crate) fn new(
        runtime: Arc<Runtime>,
        concurrency: usize,
        max_deployments: usize,
        benchmark_report: Option<Arc<PathBuf>>,
    ) -> Self {
        Self {
            runtime,
            deployments: RwLock::default(),
            changing: Arc::default(),
            calls: Arc::new(Semaphore::new(concurrency)),
            metrics: crate::metrics::Metrics::default(),
            runtime_logs: crate::runtime_logs::RuntimeLogs::default(),
            concurrency,
            max_deployments,
            benchmark_report,
        }
    }

    pub(crate) async fn dispatch(
        &self,
        mut request: Request<Incoming>,
        verifier: Option<&Verifier>,
    ) -> Reply {
        let id = if let Some(verifier) = verifier {
            if let Some(id) = verifier.authorize_probe(&request) {
                if id != 0 && !self.deployments.read().await.contains_key(&id) {
                    return not_ready_response();
                }
                let mut response = reject(StatusCode::NO_CONTENT);
                response.headers_mut().insert(
                    PROBE_REPLY_HEADER,
                    http::HeaderValue::from_static(PROBE_READY),
                );
                return response;
            }
            let Some(id) = verifier.authorize(request.headers()) else {
                return reject(StatusCode::FORBIDDEN);
            };
            request.headers_mut().remove(DEPLOYMENT_HEADER);
            request.headers_mut().remove(GRANT_HEADER);
            request.headers_mut().remove(NODE_HEADER);
            id
        } else {
            if request.headers().contains_key(GRANT_HEADER)
                || request.headers().contains_key(NODE_HEADER)
            {
                return reject(StatusCode::FORBIDDEN);
            }
            let Some(id) = request
                .headers_mut()
                .remove(DEPLOYMENT_HEADER)
                .and_then(|value| parse_id(value.to_str().ok()?))
            else {
                return reject(StatusCode::BAD_REQUEST);
            };
            id
        };
        let function = self
            .deployments
            .read()
            .await
            .get(&id)
            .map(|deployment| deployment.function.clone());
        match function {
            Some(function) => {
                invoke(
                    request,
                    &function,
                    self.calls.clone(),
                    Some((&self.metrics, id)),
                )
                .await
            }
            None => not_ready_response(),
        }
    }

    pub(crate) async fn control(&self, request: Request<Incoming>) -> Reply {
        if request.headers().contains_key(DEPLOYMENT_HEADER) {
            return reject(StatusCode::BAD_REQUEST);
        }
        if request.uri().path() == DEPLOYMENTS_PATH && request.method() == Method::GET {
            return self.inventory().await;
        }
        if request.uri().path() == METRICS_PATH && request.method() == Method::POST {
            return json_response(&self.metrics.take());
        }
        if request.uri().path() == RUNTIME_LOGS_PATH && request.method() == Method::POST {
            let entries = self.runtime_logs.take();
            return if entries.is_empty() {
                empty_response(StatusCode::NO_CONTENT)
            } else {
                json_response(&entries)
            };
        }
        if request.uri().path() == CAPACITY_PATH && request.method() == Method::GET {
            let invocations = (self.concurrency, self.calls.available_permits());
            let loaded = self.deployments.read().await.len();
            let deployments = (
                self.max_deployments,
                self.max_deployments.saturating_sub(loaded),
            );
            let report = self.benchmark_report.clone();
            return match tokio::task::spawn_blocking(move || {
                let report = report.as_deref().map(PathBuf::as_path);
                super::resources::Capacity::sample(invocations, deployments, report)
            })
            .await
            {
                Ok(Ok(capacity)) => json_response(&capacity),
                Ok(Err(error)) => {
                    tracing::debug!(%error, "could not sample executor capacity");
                    empty_response(StatusCode::NO_CONTENT)
                }
                Err(error) => {
                    tracing::warn!(%error, "executor capacity sampler stopped");
                    empty_response(StatusCode::SERVICE_UNAVAILABLE)
                }
            };
        }
        let Some(id) = request
            .uri()
            .path()
            .strip_prefix(DEPLOYMENT_PREFIX)
            .and_then(parse_id)
        else {
            return reject(StatusCode::NOT_FOUND);
        };
        match *request.method() {
            Method::GET => match self.deployments.read().await.get(&id) {
                Some(version) => version_response(&version.digest, version.generation),
                None => reject(StatusCode::NOT_FOUND),
            },
            Method::PUT => {
                let Some(digest) = request
                    .headers()
                    .get(PACKAGE_DIGEST_HEADER)
                    .and_then(|value| parse_digest(value.to_str().ok()?).ok())
                else {
                    return reject(StatusCode::BAD_REQUEST);
                };
                let generation = match request.headers().get(RUNTIME_GENERATION_HEADER) {
                    Some(value) => match value.to_str().ok().and_then(|text| text.parse().ok()) {
                        Some(generation) => generation,
                        None => return reject(StatusCode::BAD_REQUEST),
                    },
                    None => 0,
                };
                self.prepare(id, digest, generation, request.into_body())
                    .await
            }
            Method::DELETE => {
                let Ok(_changing) = self.changing.try_lock() else {
                    return reject(StatusCode::SERVICE_UNAVAILABLE);
                };
                self.deployments.write().await.remove(&id);
                empty_response(StatusCode::NO_CONTENT)
            }
            _ => reject(StatusCode::METHOD_NOT_ALLOWED),
        }
    }

    async fn inventory(&self) -> Reply {
        let mut ids: Vec<_> = self.deployments.read().await.keys().copied().collect();
        ids.sort_unstable();
        json_response(&ids)
    }

    async fn prepare(&self, id: u64, digest: [u8; 32], generation: u64, body: Incoming) -> Reply {
        let Ok(changing) = self.changing.clone().try_lock_owned() else {
            return reject(StatusCode::SERVICE_UNAVAILABLE);
        };
        {
            let deployments = self.deployments.read().await;
            if let Some(version) = deployments.get(&id) {
                if version.digest != digest || version.generation > generation {
                    return reject(StatusCode::CONFLICT);
                }
                if version.generation == generation {
                    return version_response(&digest, generation);
                }
            } else if deployments.len() >= self.max_deployments {
                return reject(StatusCode::SERVICE_UNAVAILABLE);
            }
        }
        let body = match tokio::time::timeout(
            PACKAGE_INPUT_TIMEOUT,
            Limited::new(body, package::MAX_PACKAGE_BYTES).collect(),
        )
        .await
        {
            Ok(Ok(body)) => body.to_bytes(),
            Ok(Err(error)) if error.is::<LengthLimitError>() => {
                return reject(StatusCode::PAYLOAD_TOO_LARGE)
            }
            Ok(Err(_)) => return reject(StatusCode::BAD_REQUEST),
            Err(_) => return reject(StatusCode::REQUEST_TIMEOUT),
        };

        // The compile gate must remain held if the caller disconnects during a blocking compile.
        let runtime = self.runtime.clone();
        let compile = tokio::task::spawn_blocking(move || {
            let result =
                package::decode(body.into(), &digest).and_then(|wasm| runtime.compile(&wasm));
            (changing, result)
        });
        let (_changing, mut function) = match compile.await {
            Ok((changing, Ok(function))) => (changing, function),
            Ok((_, Err(error))) => {
                tracing::warn!(deployment = id, %error, "could not prepare compute deployment");
                return reject(StatusCode::UNPROCESSABLE_ENTITY);
            }
            Err(error) => {
                tracing::error!(deployment = id, %error, "compute compiler stopped");
                return reject(StatusCode::INTERNAL_SERVER_ERROR);
            }
        };
        function.capture_runtime_logs(id, self.runtime_logs.clone());
        if let Err(error) = function.verify_instance().await {
            tracing::warn!(deployment = id, %error, "could not instantiate compute deployment");
            return reject(StatusCode::UNPROCESSABLE_ENTITY);
        }
        self.deployments.write().await.insert(
            id,
            Deployment {
                digest,
                generation,
                function: Arc::new(function),
            },
        );
        version_response(&digest, generation)
    }
}

fn parse_id(value: &str) -> Option<u64> {
    let id = value.parse().ok()?;
    (id != 0).then_some(id)
}

fn empty_response(status: StatusCode) -> Reply {
    let mut response = Response::new(full_body(Bytes::new()));
    *response.status_mut() = status;
    response
}

fn json_response(value: &impl serde::Serialize) -> Reply {
    let body = serde_json::to_vec(value).expect("capacity and deployment fields serialize to JSON");
    Response::builder()
        .header(header::CONTENT_TYPE, "application/json")
        .body(full_body(Bytes::from(body)))
        .expect("static capacity response headers are valid")
}

fn not_ready_response() -> Reply {
    let mut response = reject(StatusCode::SERVICE_UNAVAILABLE);
    response.headers_mut().insert(
        PROBE_REPLY_HEADER,
        http::HeaderValue::from_static(PROBE_NOT_READY),
    );
    response
}

fn version_response(digest: &[u8; 32], generation: u64) -> Reply {
    Response::builder()
        .status(StatusCode::NO_CONTENT)
        .header(header::ETAG, format!("\"{}\"", hex::encode(digest)))
        .header(RUNTIME_GENERATION_HEADER, generation)
        .body(full_body(Bytes::new()))
        .expect("SHA-256 fits in an ETag")
}

#[cfg(test)]
mod tests {
    use super::*;
    use openflare_compute_call::{
        Verifier, DEPLOYMENT_HEADER, GRANT_HEADER, NODE_HEADER, PROBE_PATH,
    };

    #[test]
    fn not_ready_response_marks_service_unavailable_with_probe_header() {
        let reply = not_ready_response();
        assert_eq!(reply.status(), StatusCode::SERVICE_UNAVAILABLE);
        assert_eq!(
            reply
                .headers()
                .get(PROBE_REPLY_HEADER)
                .and_then(|v| v.to_str().ok()),
            Some(PROBE_NOT_READY)
        );
    }

    #[test]
    fn self_probe_grant_verifies_for_node_and_distinguishes_deployments() {
        let pub_key = Verifier::public_key_b64("agent-secret-token").expect("public key");
        let verifier = Verifier::for_node(42, &pub_key).expect("verifier for node");
        let expiry = std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .unwrap()
            .as_secs()
            + 60;

        let grant_zero = Verifier::sign_self_probe_grant("agent-secret-token", 42, expiry)
            .expect("sign self probe grant 0");
        let req_zero = Request::builder()
            .method(Method::HEAD)
            .uri(PROBE_PATH)
            .header(NODE_HEADER, "42")
            .header(DEPLOYMENT_HEADER, "0")
            .header(GRANT_HEADER, &grant_zero)
            .body(())
            .unwrap();
        assert_eq!(verifier.authorize_probe(&req_zero), Some(0));

        let req_wrong_node = Request::builder()
            .method(Method::HEAD)
            .uri(PROBE_PATH)
            .header(NODE_HEADER, "43")
            .header(DEPLOYMENT_HEADER, "0")
            .header(GRANT_HEADER, &grant_zero)
            .body(())
            .unwrap();
        assert_eq!(verifier.authorize_probe(&req_wrong_node), None);
    }
}
