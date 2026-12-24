// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//! Watches the Core, and tells the icon and the pages about each change.

use std::path::PathBuf;
use std::sync::mpsc::{Receiver, RecvTimeoutError, SyncSender, sync_channel};
use std::sync::{Mutex, MutexGuard, PoisonError};
use std::thread;
use std::time::{Duration, Instant};

use tauri::{AppHandle, Emitter, Manager};

use crate::service::{self, Refusal};
use crate::snapshot::{Change, Condition, Files, Report, Request, Snapshot, judge};
use crate::{copy, tray};

/// The event that carries each new snapshot, and the command that returns the last one.
const EVENT: &str = "core";
const INTERVAL: Duration = Duration::from_secs(1);
/// The time between two reads while the Core starts or stops.
const BUSY_INTERVAL: Duration = Duration::from_millis(400);
/// How long the Core can take to write its first state after the system started it.
const START_TIMEOUT: Duration = Duration::from_secs(10);

/// Returns the folder with the state of the Core. A developer can give a debug build
/// another one, with a pretend Core.
fn state_dir() -> PathBuf {
    if cfg!(debug_assertions)
        && let Some(dir) = std::env::var_os("SYNNAX_MANAGER_STATE")
    {
        return dir.into();
    }
    service::state_dir()
}

struct Inner {
    snapshot: Snapshot,
    report: Option<Report>,
    /// What the Core did when the last change failed.
    failed_in: Option<Condition>,
}

pub struct Watcher {
    inner: Mutex<Inner>,
    dir: PathBuf,
    wake: SyncSender<()>,
}

impl Watcher {
    /// Starts to watch the Core in a new thread.
    pub fn start(app: &AppHandle, icon_hidden: bool) {
        // One wake that waits is enough: the next read sees all that came before it.
        let (wake, woken) = sync_channel(1);
        app.manage(Self {
            inner: Mutex::new(Inner {
                snapshot: Snapshot {
                    host: service::host(),
                    condition: Condition::Unknown,
                    state: None,
                    hold: None,
                    request: None,
                    icon_hidden,
                    file_vault: service::is_file_vault_on(),
                },
                report: None,
                failed_in: None,
            }),
            dir: state_dir(),
            wake,
        });
        let app = app.clone();
        thread::spawn(move || app.state::<Self>().follow(&app, &woken));
    }

    fn follow(&self, app: &AppHandle, woken: &Receiver<()>) {
        let mut copy = copy::Watch::new();
        let mut icon = tray::Icon::default();
        let mut last = None;
        loop {
            let snapshot = self.read();
            icon.show(app, &snapshot);
            let interval = match snapshot.condition {
                Condition::Starting | Condition::Stopping => BUSY_INTERVAL,
                _ => INTERVAL,
            };
            if last.as_ref() != Some(&snapshot) {
                if let Err(e) = app.emit(EVENT, &snapshot) {
                    eprintln!("failed to send the state of the Core: {e}");
                }
                last = Some(snapshot);
            }
            copy.check(app);
            if woken.recv_timeout(interval) == Err(RecvTimeoutError::Disconnected) {
                return;
            }
        }
    }

    fn inner(&self) -> MutexGuard<'_, Inner> {
        self.inner.lock().unwrap_or_else(PoisonError::into_inner)
    }

    /// Reads the state of the Core.
    fn read(&self) -> Snapshot {
        let result = Files::read(&self.dir).and_then(|files| {
            let (service, live) = service::observe(files.report.as_ref())?;
            Ok((files, service, live))
        });
        let mut inner = self.inner();
        match result {
            Ok((files, service, live)) => {
                let (condition, counts) =
                    judge(files.report.as_ref(), live, service, files.hold.is_some());
                inner.snapshot.condition = condition;
                inner.snapshot.state = files.state.filter(|_| counts);
                inner.snapshot.hold = files.hold;
                inner.report = files.report;
            }
            Err(e) => {
                if inner.snapshot.condition != Condition::Unknown {
                    eprintln!("failed to read the state of the Core: {e}");
                }
                inner.snapshot.condition = Condition::Unknown;
            }
        }
        // A change that failed is old news once the Core does something else.
        if inner
            .failed_in
            .is_some_and(|c| c != inner.snapshot.condition)
        {
            inner.failed_in = None;
            inner.snapshot.request = None;
        }
        inner.snapshot.clone()
    }

    pub fn snapshot(&self) -> Snapshot {
        self.inner().snapshot.clone()
    }

    /// Returns the address of the Console that the Core serves, for this computer.
    pub fn console(&self) -> Option<String> {
        let inner = self.inner();
        let address = inner.report.as_ref()?.addresses.first()?;
        let scheme = if address.secure { "https" } else { "http" };
        Some(format!("{scheme}://{}", reachable(&address.host)))
    }

    /// Reads the state of the Core now.
    pub fn check(&self) {
        // A full channel already holds a wake.
        let _ = self.wake.try_send(());
    }

    pub fn set_icon_hidden(&self, hidden: bool) {
        self.inner().snapshot.icon_hidden = hidden;
        self.check();
    }

    /// Asks the system for the change, unless it works on another one.
    pub fn change(&self, app: &AppHandle, change: Change) {
        let (held, process) = {
            let mut inner = self.inner();
            if matches!(&inner.snapshot.request, Some(Request { error: None, .. })) {
                return;
            }
            inner.failed_in = None;
            inner.snapshot.request = Some(Request {
                change,
                error: None,
            });
            (
                inner.snapshot.hold.is_some(),
                inner.report.as_ref().map(|report| report.process),
            )
        };
        self.check();
        let app = app.clone();
        thread::spawn(move || {
            let result = service::change(change, held);
            let watcher = app.state::<Self>();
            if result.is_ok() && change == Change::Start {
                watcher.wait_for_start(process);
            }
            watcher.finish(change, result);
        });
    }

    /// Waits until a process other than `before` writes the state of the Core. The
    /// system answers at the launch of the Core, before that.
    fn wait_for_start(&self, before: Option<u32>) {
        let deadline = Instant::now() + START_TIMEOUT;
        while Instant::now() < deadline {
            thread::sleep(Duration::from_millis(100));
            self.read();
            if self.inner().report.as_ref().map(|report| report.process) != before {
                return;
            }
        }
    }

    fn finish(&self, change: Change, result: Result<(), Refusal>) {
        // The state after the change comes before the end of the request, so no page
        // shows the old state without the request.
        let condition = self.read().condition;
        let mut inner = self.inner();
        inner.snapshot.request = match result {
            Ok(()) | Err(Refusal::Declined) => None,
            Err(Refusal::Failed(reason)) => {
                inner.failed_in = Some(condition);
                Some(Request {
                    change,
                    error: Some(reason),
                })
            }
        };
        drop(inner);
        self.check();
    }
}

/// Returns `address`, a host and a port that the Core listens on, as this computer
/// reaches it.
fn reachable(address: &str) -> String {
    match address.rsplit_once(':') {
        Some(("" | "0.0.0.0" | "[::]" | "127.0.0.1" | "[::1]", port)) => {
            format!("localhost:{port}")
        }
        _ => address.to_owned(),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn reaches_the_core_on_this_computer() {
        for (address, want) in [
            (":9090", "localhost:9090"),
            ("0.0.0.0:9090", "localhost:9090"),
            ("[::]:9090", "localhost:9090"),
            ("127.0.0.1:9091", "localhost:9091"),
            ("synnax.example.com:9090", "synnax.example.com:9090"),
        ] {
            assert_eq!(reachable(address), want);
        }
    }
}
