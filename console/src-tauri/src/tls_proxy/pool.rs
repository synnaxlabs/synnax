// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//! The idle connections of the proxy to its targets, which later requests reuse.

use std::collections::VecDeque;
use std::pin::Pin;
use std::sync::{Arc, Mutex, MutexGuard, PoisonError};
use std::task::{Context, Poll};
use std::time::Duration;

use bytes::Bytes;
use http_body_util::BodyExt;
use hyper::Response;
use hyper::body::{Body, Frame, Incoming, SizeHint};
use hyper::client::conn::http1::SendRequest;
use tokio::time::Instant;

use super::Target;

/// The most idle connections of the pool. A webview opens at most six connections to
/// the proxy, so this holds those of a few targets.
const MAX_IDLE: usize = 16;

/// How long a connection stays idle before the pool closes it. It is less than the two
/// minutes after which a Core closes one, and more than the 30 seconds between two
/// connectivity checks.
const IDLE_LIMIT: Duration = Duration::from_secs(60);

/// How long a request waits for the last exchange of a connection to end. Only a Core
/// that answers before it reads the whole request makes it wait.
const READY_LIMIT: Duration = Duration::from_secs(1);

type Sender = SendRequest<Incoming>;

struct Idle {
    target: Target,
    sender: Sender,
    since: Instant,
}

/// The idle connections, the oldest first.
#[derive(Default)]
pub struct Pool(Mutex<VecDeque<Idle>>);

impl Pool {
    /// Takes an open connection to target out of the pool, the last used one first.
    pub async fn take(&self, target: &Target) -> Option<Sender> {
        while let Some(mut sender) = self.pop(target) {
            // A connection that the Core closed is never ready.
            if let Ok(Ok(())) = tokio::time::timeout(READY_LIMIT, sender.ready()).await {
                return Some(sender);
            }
        }
        None
    }

    /// Returns res, the response of target on the connection of sender. The connection
    /// goes into the pool at the end of the body, and closes when the body ends early.
    pub fn respond(
        self: &Arc<Self>,
        target: Target,
        sender: Sender,
        res: Response<Incoming>,
    ) -> Response<super::Body> {
        res.map(|body| {
            Lease {
                body,
                ended: false,
                connection: Some((target, sender)),
                pool: self.clone(),
            }
            .boxed()
        })
    }

    /// Closes each connection that is idle for too long. Never returns.
    pub async fn close_idle(&self) {
        loop {
            tokio::time::sleep(IDLE_LIMIT).await;
            drop(self.idle());
        }
    }

    fn pop(&self, target: &Target) -> Option<Sender> {
        let mut idle = self.idle();
        let index = idle.iter().rposition(|i| i.target == *target)?;
        idle.remove(index).map(|i| i.sender)
    }

    fn put(&self, target: Target, sender: Sender) {
        let mut idle = self.idle();
        if idle.len() == MAX_IDLE {
            idle.pop_front();
        }
        idle.push_back(Idle {
            target,
            sender,
            since: Instant::now(),
        });
    }

    /// Returns the connections after it closes those that are idle for too long.
    fn idle(&self) -> MutexGuard<'_, VecDeque<Idle>> {
        let mut idle = self.0.lock().unwrap_or_else(PoisonError::into_inner);
        while idle
            .front()
            .is_some_and(|i| i.since.elapsed() >= IDLE_LIMIT)
        {
            idle.pop_front();
        }
        idle
    }
}

/// The body of a response, which holds its connection until it ends.
struct Lease {
    body: Incoming,
    ended: bool,
    connection: Option<(Target, Sender)>,
    pool: Arc<Pool>,
}

impl Body for Lease {
    type Data = Bytes;
    type Error = hyper::Error;

    fn poll_frame(
        mut self: Pin<&mut Self>,
        cx: &mut Context<'_>,
    ) -> Poll<Option<Result<Frame<Bytes>, hyper::Error>>> {
        let polled = Pin::new(&mut self.body).poll_frame(cx);
        self.ended |= matches!(polled, Poll::Ready(None));
        polled
    }

    fn is_end_stream(&self) -> bool {
        self.body.is_end_stream()
    }

    fn size_hint(&self) -> SizeHint {
        self.body.size_hint()
    }
}

impl Drop for Lease {
    fn drop(&mut self) {
        // The server drops the body before it sends the end of it, so the next request
        // of the webview finds the connection.
        if (self.ended || self.body.is_end_stream())
            && let Some((target, sender)) = self.connection.take()
        {
            self.pool.put(target, sender);
        }
    }
}

#[cfg(test)]
mod tests {
    use std::convert::Infallible;

    use http_body_util::Full;
    use hyper::service::service_fn;
    use hyper::{Request, Uri};
    use hyper_util::rt::TokioIo;
    use tokio::io::{AsyncReadExt, AsyncWriteExt};

    use super::*;

    fn target(port: u16) -> Target {
        let uri: Uri = format!("/s/cnsa2/core.lan/{port}/").parse().unwrap();
        Target::parse(&uri, "s").unwrap().0
    }

    /// Opens a connection in memory to a Core that answers with "hello".
    async fn open<B>() -> SendRequest<B>
    where
        B: Body<Data = Bytes, Error: std::error::Error + Send + Sync> + Send + 'static,
    {
        let (near, far) = tokio::io::duplex(1024);
        let service = service_fn(async |_: Request<Incoming>| {
            Ok::<_, Infallible>(Response::new(Full::new(Bytes::from("hello"))))
        });
        tokio::spawn(
            hyper::server::conn::http1::Builder::new().serve_connection(TokioIo::new(far), service),
        );
        let (sender, conn) = hyper::client::conn::http1::handshake(TokioIo::new(near))
            .await
            .unwrap();
        tokio::spawn(conn);
        sender
    }

    /// Returns the body of an HTTP message, which a spec cannot make itself.
    async fn incoming() -> Incoming {
        let req = Request::new(Full::new(Bytes::new()));
        let res = open().await.send_request(req).await.unwrap();
        res.into_body()
    }

    /// Sends a request on a new connection and returns its response from the pool.
    async fn response(pool: &Arc<Pool>, target: Target) -> Response<super::super::Body> {
        let mut sender = open().await;
        let res = sender
            .send_request(Request::new(incoming().await))
            .await
            .unwrap();
        pool.respond(target, sender, res)
    }

    #[tokio::test(start_paused = true)]
    async fn gives_a_connection_to_one_request_at_a_time() {
        let pool = Arc::new(Pool::default());
        let res = response(&pool, target(1)).await;
        assert!(pool.take(&target(1)).await.is_none());
        res.into_body().collect().await.unwrap();
        assert!(pool.take(&target(2)).await.is_none());
        assert!(pool.take(&target(1)).await.is_some());
        assert!(pool.take(&target(1)).await.is_none());
    }

    #[tokio::test(start_paused = true)]
    async fn closes_a_connection_whose_response_ends_early() {
        let pool = Arc::new(Pool::default());
        drop(response(&pool, target(1)).await);
        assert!(pool.take(&target(1)).await.is_none());
    }

    /// A body that never ends.
    struct Endless;

    impl Body for Endless {
        type Data = Bytes;
        type Error = Infallible;

        fn poll_frame(
            self: Pin<&mut Self>,
            _: &mut Context<'_>,
        ) -> Poll<Option<Result<Frame<Bytes>, Infallible>>> {
            Poll::Pending
        }
    }

    #[tokio::test(start_paused = true)]
    async fn drops_a_connection_that_still_sends_its_last_request() {
        // The request forwards the body of a response that never ends.
        let (near, far) = tokio::io::duplex(1024);
        let service =
            service_fn(async |_: Request<Incoming>| Ok::<_, Infallible>(Response::new(Endless)));
        tokio::spawn(
            hyper::server::conn::http1::Builder::new().serve_connection(TokioIo::new(far), service),
        );
        let (mut source, conn) = hyper::client::conn::http1::handshake(TokioIo::new(near))
            .await
            .unwrap();
        tokio::spawn(conn);
        let req = Request::new(Full::new(Bytes::new()));
        let endless = source.send_request(req).await.unwrap().into_body();
        // The Core answers at once and keeps the connection open.
        let (near, mut core) = tokio::io::duplex(1024);
        let (mut sender, conn) = hyper::client::conn::http1::handshake(TokioIo::new(near))
            .await
            .unwrap();
        tokio::spawn(conn);
        let answer = async {
            core.read_u8().await.unwrap();
            let answer = b"HTTP/1.1 200 OK\r\ncontent-length: 5\r\n\r\nhello";
            core.write_all(answer).await.unwrap();
        };
        let req = Request::post("/").body(endless).unwrap();
        let (res, ()) = tokio::join!(sender.send_request(req), answer);
        let pool = Arc::new(Pool::default());
        let res = pool.respond(target(1), sender, res.unwrap());
        assert_eq!(res.into_body().collect().await.unwrap().to_bytes(), "hello");
        assert_eq!(pool.0.lock().unwrap().len(), 1);
        let start = Instant::now();
        assert!(pool.take(&target(1)).await.is_none());
        assert!(start.elapsed() >= READY_LIMIT);
        assert!(pool.0.lock().unwrap().is_empty());
    }

    #[tokio::test(start_paused = true)]
    async fn closes_a_connection_after_the_idle_limit() {
        let pool = Arc::new(Pool::default());
        let closer = pool.clone();
        tokio::spawn(async move { closer.close_idle().await });
        pool.put(target(1), open().await);
        tokio::time::sleep(IDLE_LIMIT - Duration::from_secs(1)).await;
        let sender = pool.take(&target(1)).await.unwrap();
        pool.put(target(1), sender);
        tokio::time::sleep(IDLE_LIMIT).await;
        assert!(pool.take(&target(1)).await.is_none());
        pool.put(target(1), open().await);
        tokio::time::sleep(2 * IDLE_LIMIT).await;
        assert!(pool.0.lock().unwrap().is_empty());
    }

    #[tokio::test(start_paused = true)]
    async fn closes_the_oldest_connection_when_it_is_full() {
        let pool = Arc::new(Pool::default());
        for port in 1..=MAX_IDLE as u16 + 1 {
            pool.put(target(port), open().await);
        }
        assert!(pool.take(&target(1)).await.is_none());
        assert!(pool.take(&target(2)).await.is_some());
        assert!(pool.take(&target(MAX_IDLE as u16 + 1)).await.is_some());
    }
}
