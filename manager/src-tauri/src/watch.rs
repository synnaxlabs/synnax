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
use crate::snapshot::{Address, Change, Condition, Files, Report, Request, Snapshot, judge};
use crate::{copy, tray};

/// The event that carries each new snapshot, and the command that returns the last one.
const EVENT: &str = "core";
const INTERVAL: Duration = Duration::from_secs(1);
/// The time between two reads while the Core starts or stops.
const BUSY_INTERVAL: Duration = Duration::from_millis(400);
/// How long the Core can take to write its first state after the system started it.
const START_TIMEOUT: Duration = Duration::from_secs(10);

/// Returns the folder with the state of a pretend Core, which a developer can give a
/// debug build.
fn pretend_dir() -> Option<PathBuf> {
    if !cfg!(debug_assertions) {
        return None;
    }
    std::env::var_os("SYNNAX_MANAGER_STATE").map(PathBuf::from)
}

/// The Core that the tool watches.
struct Source {
    /// The folder with its state.
    dir: PathBuf,
    change: fn(Change, bool) -> Result<Vec<u8>, Refusal>,
}

impl Source {
    /// Returns the Core of this computer. A pretend Core comes from the folder `pretend`,
    /// and no change of it reaches the system.
    fn new(pretend: Option<PathBuf>) -> Self {
        match pretend {
            Some(dir) => Self {
                dir,
                change: |_, _| Err(Refusal::Failed("this Core is a pretend one".into())),
            },
            None => Self {
                dir: service::state_dir(),
                change: service::change,
            },
        }
    }
}

struct Inner {
    snapshot: Snapshot,
    report: Option<Report>,
    /// Whether only an administrator can start the Core.
    held: bool,
    /// What the Core did when the last change failed.
    failed_in: Option<Condition>,
}

pub struct Watcher {
    inner: Mutex<Inner>,
    source: Source,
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
                held: false,
                failed_in: None,
            }),
            source: Source::new(pretend_dir()),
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
        let result = Files::read(&self.source.dir)
            .and_then(|files| Ok((service::observe(files.report.as_ref())?, files)));
        let mut inner = self.inner();
        match result {
            Ok((seen, files)) => {
                let held = seen.is_held(&files);
                let (condition, counts) =
                    judge(files.report.as_ref(), seen.live, seen.service, held);
                inner.snapshot.condition = condition;
                inner.snapshot.state = files.state.filter(|_| counts);
                inner.snapshot.hold = files.hold.filter(|_| held);
                inner.report = files.report;
                inner.held = held;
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
        inner.report.as_ref()?.addresses.first().map(console_url)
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

    /// Asks the system for the change, unless it works on another one. `deliver` gets the
    /// data that the Core answers.
    pub fn change(
        &self,
        app: &AppHandle,
        change: Change,
        deliver: impl FnOnce(&[u8]) -> Result<(), Refusal> + Send + 'static,
    ) {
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
                inner.held,
                inner.report.as_ref().map(|report| report.process),
            )
        };
        self.check();
        let app = app.clone();
        let make = self.source.change;
        thread::spawn(move || {
            let result = make(change, held).and_then(|data| deliver(&data));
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

/// Returns the URL of the Console at an address that the Core listens on, as this
/// computer reaches it.
fn console_url(address: &Address) -> String {
    let scheme = if address.secure { "https" } else { "http" };
    let host = match address.host.as_str() {
        "" | "0.0.0.0" | "::" | "127.0.0.1" | "::1" => "localhost".to_owned(),
        host if host.contains(':') => format!("[{host}]"),
        host => host.to_owned(),
    };
    format!("{scheme}://{host}:{}", address.port)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn opens_the_console_on_this_computer() {
        for (host, secure, want) in [
            ("", false, "http://localhost:9090"),
            ("0.0.0.0", false, "http://localhost:9090"),
            ("::", false, "http://localhost:9090"),
            ("127.0.0.1", false, "http://localhost:9090"),
            ("::1", false, "http://localhost:9090"),
            ("fd00::12", false, "http://[fd00::12]:9090"),
            (
                "synnax.example.com",
                true,
                "https://synnax.example.com:9090",
            ),
        ] {
            let address = Address {
                host: host.into(),
                port: 9090,
                secure,
            };
            assert_eq!(console_url(&address), want);
        }
    }

    #[test]
    fn never_changes_the_system_for_a_pretend_core() {
        let source = Source::new(Some("pretend".into()));
        assert_eq!(source.dir, PathBuf::from("pretend"));
        for change in [
            Change::Start,
            Change::Stop,
            Change::Restart,
            Change::SetPort { port: 9091 },
            Change::Log,
            Change::SupportFile,
        ] {
            for held in [false, true] {
                let Err(Refusal::Failed(reason)) = (source.change)(change, held) else {
                    panic!("{change:?} is refused");
                };
                assert_eq!(reason, "this Core is a pretend one");
            }
        }
    }

    #[test]
    fn watches_the_core_of_this_computer() {
        assert_eq!(Source::new(None).dir, service::state_dir());
    }
}
