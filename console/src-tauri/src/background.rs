// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//! Work that a program starts in the background, so its window opens at once.

use std::io;
use std::sync::Arc;

use tokio::sync::watch;

/// The result of work that runs on a thread of its own. Each clone waits for the same
/// work.
#[derive(Clone)]
pub struct Background<T>(watch::Receiver<Option<Result<T, Arc<io::Error>>>>);

impl<T: Clone + Send + Sync + 'static> Background<T> {
    /// Starts the work.
    pub fn run(work: impl FnOnce() -> io::Result<T> + Send + 'static) -> Self {
        let (sender, receiver) = watch::channel(None);
        std::thread::spawn(move || sender.send(Some(work().map_err(Arc::new))));
        Self(receiver)
    }

    /// Starts more work once this work is done. When this work fails, so does the
    /// returned one, with the same error.
    pub fn then<U: Clone + Send + Sync + 'static>(
        &self,
        work: impl FnOnce(T) -> io::Result<U> + Send + 'static,
    ) -> Background<U> {
        let first = self.clone();
        Background::run(move || work(tauri::async_runtime::block_on(first.get())?))
    }

    /// Waits until the work is done and returns its result. An error holds a shared
    /// [`io::Error`], because each call returns the same one.
    pub async fn get(&self) -> io::Result<T> {
        let mut receiver = self.0.clone();
        let done = receiver.wait_for(Option::is_some).await.map_err(|_| {
            io::Error::other(Arc::new(io::Error::other("the work ended with a panic")))
        })?;
        match &*done {
            Some(Ok(value)) => Ok(value.clone()),
            Some(Err(e)) => Err(io::Error::new(e.kind(), e.clone())),
            None => unreachable!("wait_for returns only a result"),
        }
    }
}

#[cfg(test)]
mod tests {
    use std::sync::mpsc;
    use std::time::Duration;

    use super::*;

    #[tokio::test]
    async fn waits_for_the_work() {
        let (finish, finished) = mpsc::channel::<()>();
        let work = Background::run(move || {
            finished.recv().unwrap();
            Ok(1)
        });
        let more = work.then(|n| Ok(n + 1));
        let waiting = tokio::time::timeout(Duration::from_millis(20), more.get());
        assert!(waiting.await.is_err());
        finish.send(()).unwrap();
        assert_eq!(more.get().await.unwrap(), 2);
        assert_eq!(work.get().await.unwrap(), 1);
    }

    #[tokio::test]
    async fn gives_the_error_of_the_first_work_to_the_next() {
        let work = Background::<()>::run(|| {
            Err(io::Error::new(io::ErrorKind::PermissionDenied, "no module"))
        });
        let more = work.then(|()| -> io::Result<()> { panic!("it must not run") });
        for result in [work.get().await, more.get().await] {
            let error = result.unwrap_err();
            assert_eq!(error.to_string(), "no module");
            assert_eq!(error.kind(), io::ErrorKind::PermissionDenied);
        }
    }

    #[tokio::test]
    async fn fails_when_the_work_panics() {
        let work = Background::<()>::run(|| panic!("a spec that panics"));
        let error = work.get().await.unwrap_err();
        assert!(error.to_string().contains("panic"), "{error}");
    }
}
