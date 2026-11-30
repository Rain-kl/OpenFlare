use super::{engine::Function, invoke, package, parse_digest, reject, Reply, INPUT_TIMEOUT};
use anyhow::Result;
use bytes::Bytes;
use http::{header, Method, Request, Response, StatusCode};
use http_body_util::{BodyExt, Full, LengthLimitError, Limited};
use hyper::body::Incoming;
use openflare_compute_call::{Verifier, DEPLOYMENT_HEADER, GRANT_HEADER, TUNNEL_HEADER};
use std::collections::HashMap;
use std::sync::Arc;
use tokio::sync::{Mutex, RwLock, Semaphore};

const DEPLOYMENTS_PATH: &str = "/v1/deployments";
const DEPLOYMENT_PREFIX: &str = "/v1/deployments/";
const PACKAGE_DIGEST_HEADER: &str = "x-openflare-package-sha256";

pub(crate) struct Managed {
    tunnel_verifier: Option<Verifier>,
    deployments: RwLock<HashMap<u64, Deployment>>,
    changing: Arc<Mutex<()>>,
    calls: Semaphore,
    max_deployments: usize,
}

struct Deployment {
    digest: [u8; 32],
    function: Arc<Function>,
}

impl Managed {
    pub(crate) fn new(
        concurrency: usize,
        max_deployments: usize,
        tunnel_verifier: Option<Verifier>,
    ) -> Self {
        Self {
            tunnel_verifier,
            deployments: RwLock::default(),
            changing: Arc::default(),
            calls: Semaphore::new(concurrency),
            max_deployments,
        }
    }

    pub(crate) async fn dispatch(&self, mut request: Request<Incoming>) -> Reply {
        let id = if let Some(verifier) = &self.tunnel_verifier {
            let Some(id) = verifier.authorize(request.headers()) else {
                return reject(StatusCode::FORBIDDEN);
            };
            request.headers_mut().remove(DEPLOYMENT_HEADER);
            request.headers_mut().remove(GRANT_HEADER);
            request.headers_mut().remove(TUNNEL_HEADER);
            id
        } else {
            if request.headers().contains_key(GRANT_HEADER)
                || request.headers().contains_key(TUNNEL_HEADER)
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
            Some(function) => invoke(request, &function, &self.calls).await,
            None => reject(StatusCode::SERVICE_UNAVAILABLE),
        }
    }

    pub(crate) async fn control(&self, request: Request<Incoming>) -> Reply {
        if request.headers().contains_key(DEPLOYMENT_HEADER) {
            return reject(StatusCode::BAD_REQUEST);
        }
        if request.uri().path() == DEPLOYMENTS_PATH && request.method() == Method::GET {
            return self.inventory().await;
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
                Some(version) => version_response(&version.digest),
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
                self.prepare(id, digest, request.into_body()).await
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
        let body = serde_json::to_vec(&ids).expect("integer deployment IDs serialize to JSON");
        let mut response = Response::new(Full::new(Bytes::from(body)));
        response.headers_mut().insert(
            header::CONTENT_TYPE,
            header::HeaderValue::from_static("application/json"),
        );
        response
    }

    async fn prepare(&self, id: u64, digest: [u8; 32], body: Incoming) -> Reply {
        let Ok(changing) = self.changing.clone().try_lock_owned() else {
            return reject(StatusCode::SERVICE_UNAVAILABLE);
        };
        {
            let deployments = self.deployments.read().await;
            if let Some(version) = deployments.get(&id) {
                return if version.digest == digest {
                    version_response(&version.digest)
                } else {
                    reject(StatusCode::CONFLICT)
                };
            }
            if deployments.len() >= self.max_deployments {
                return reject(StatusCode::SERVICE_UNAVAILABLE);
            }
        }
        let body = match tokio::time::timeout(
            INPUT_TIMEOUT,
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
        let compile = tokio::task::spawn_blocking(move || {
            let result = compile_package(body, &digest);
            (changing, result)
        });
        let (_changing, function) = match compile.await {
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
        if let Err(error) = function.verify_instance().await {
            tracing::warn!(deployment = id, %error, "could not instantiate compute deployment");
            return reject(StatusCode::UNPROCESSABLE_ENTITY);
        }
        self.deployments.write().await.insert(
            id,
            Deployment {
                digest,
                function: Arc::new(function),
            },
        );
        version_response(&digest)
    }
}

fn compile_package(body: Bytes, digest: &[u8; 32]) -> Result<Function> {
    let wasm = package::decode(body.into(), digest)?;
    Function::compile(&wasm)
}

fn parse_id(value: &str) -> Option<u64> {
    let id = value.parse().ok()?;
    (id != 0).then_some(id)
}

fn empty_response(status: StatusCode) -> Reply {
    let mut response = Response::new(Full::new(Bytes::new()));
    *response.status_mut() = status;
    response
}

fn version_response(digest: &[u8; 32]) -> Reply {
    Response::builder()
        .status(StatusCode::NO_CONTENT)
        .header(header::ETAG, format!("\"{}\"", hex::encode(digest)))
        .body(Full::new(Bytes::new()))
        .expect("SHA-256 fits in an ETag")
}
