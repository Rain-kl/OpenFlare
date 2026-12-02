use bytes::Bytes;
use http::{header, HeaderMap};
use http_body::{Body, Frame, SizeHint};
use http_body_util::Limited;
use std::error::Error;
use std::future::Future;
use std::pin::Pin;
use std::task::{Context, Poll};
use tokio::time::{Instant, Sleep};

pub type BodyError = Box<dyn Error + Send + Sync>;

pub fn declared_body_too_large(headers: &HeaderMap, max_bytes: usize) -> bool {
    headers
        .get(header::CONTENT_LENGTH)
        .and_then(|value| value.to_str().ok()?.parse::<u64>().ok())
        .is_some_and(|length| length > max_bytes as u64)
}

/// A byte-limited body with a deadline and resources held for the life of the stream.
pub struct Stream<B, G> {
    inner: Pin<Box<Limited<B>>>,
    deadline: Pin<Box<Sleep>>,
    guard: Option<G>,
}

impl<B, G> Stream<B, G> {
    pub fn new(body: B, max_bytes: usize, deadline: Instant, guard: G) -> Self {
        Self {
            inner: Box::pin(Limited::new(body, max_bytes)),
            deadline: Box::pin(tokio::time::sleep_until(deadline)),
            guard: Some(guard),
        }
    }
}

impl<B, G> Body for Stream<B, G>
where
    B: Body<Data = Bytes>,
    B::Error: Into<BodyError>,
    G: Unpin,
{
    type Data = Bytes;
    type Error = BodyError;

    fn poll_frame(
        mut self: Pin<&mut Self>,
        cx: &mut Context<'_>,
    ) -> Poll<Option<Result<Frame<Bytes>, BodyError>>> {
        if self.guard.is_none() {
            return Poll::Ready(None);
        }
        if self.deadline.as_mut().poll(cx).is_ready() {
            self.guard.take();
            return Poll::Ready(Some(Err(std::io::Error::from(
                std::io::ErrorKind::TimedOut,
            )
            .into())));
        }
        let result = self.inner.as_mut().poll_frame(cx);
        if matches!(result, Poll::Ready(None | Some(Err(_)))) {
            self.guard.take();
        }
        result
    }

    fn is_end_stream(&self) -> bool {
        self.guard.is_none() || self.inner.is_end_stream()
    }

    fn size_hint(&self) -> SizeHint {
        self.inner.size_hint()
    }
}
