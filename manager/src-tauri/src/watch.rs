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

use crate::release::{self, Version};
use crate::service::{self, Input, Refusal};
use crate::snapshot::{
    Address, Change, Check, Condition, Files, Report, Request, Service, Snapshot, UpdateFile, judge,
};
use crate::{copy, tray};

/// The event that carries each new snapshot, and the command that returns the last one.
const EVENT: &str = "core";
const INTERVAL: Duration = Duration::from_secs(1);
/// The time between two reads while the Core starts or stops.
const BUSY_INTERVAL: Duration = Duration::from_millis(400);
/// The time between two looks for a new release.
const RELEASE_INTERVAL: Duration = Duration::from_secs(24 * 60 * 60);
/// The time between two looks after one with no answer. A computer can have no internet.
const RELEASE_RETRY: Duration = Duration::from_secs(60 * 60);
/// How long the Core can take to write its state after a change.
const WRITE_TIMEOUT: Duration = Duration::from_secs(10);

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
    change: fn(Change, bool, Input) -> Result<(), Refusal>,
}

impl Source {
    /// Returns the Core of this computer. A pretend Core comes from the folder `pretend`,
    /// and no change of it reaches the system.
    fn new(pretend: Option<PathBuf>) -> Self {
        match pretend {
            Some(dir) => Self {
                dir,
                change: |_, _, _| Err(Refusal::Failed("this Core is a pretend one".into())),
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
    /// The newest release, as the internet gave it last.
    release: Option<Version>,
    /// The file for an update that the person chose last.
    file: Option<PathBuf>,
    /// When the updater wrote the failure that the person dismissed last.
    dismissed: Option<i64>,
    /// When the updater wrote the failure in the snapshot, if there is one.
    failure: Option<i64>,
    /// Whether only an administrator can start the Core.
    held: bool,
    /// What the Core did when the last change failed.
    failed_in: Option<Condition>,
}

pub struct Watcher {
    inner: Mutex<Inner>,
    source: Source,
    wake: SyncSender<()>,
    /// Wakes the thread that looks for a new release.
    wake_release: SyncSender<()>,
}

impl Watcher {
    /// Starts to watch the Core and its releases in new threads. `dismissed` is what
    /// `dismiss_update` returned last.
    pub fn start(app: &AppHandle, icon_hidden: bool, dismissed: Option<i64>) {
        // One wake that waits is enough: the next read sees all that came before it.
        let (wake, woken) = sync_channel(1);
        let (wake_release, release_woken) = sync_channel(1);
        app.manage(Self {
            inner: Mutex::new(Inner {
                snapshot: Snapshot {
                    host: service::host(),
                    icon_hidden,
                    file_vault: service::is_file_vault_on(),
                    ..Snapshot::new(Condition::Unknown)
                },
                report: None,
                release: None,
                file: None,
                dismissed,
                failure: None,
                held: false,
                failed_in: None,
            }),
            source: Source::new(pretend_dir()),
            wake,
            wake_release,
        });
        let releases = app.clone();
        thread::spawn(move || releases.state::<Self>().follow_releases(&release_woken));
        let app = app.clone();
        thread::spawn(move || app.state::<Self>().follow(&app, &woken));
    }

    /// Looks for a new release once a day, and each time that a person asks.
    fn follow_releases(&self, woken: &Receiver<()>) {
        loop {
            let result = release::read_latest();
            let interval = match &result {
                Ok(_) => RELEASE_INTERVAL,
                Err(e) => {
                    eprintln!("failed to look for a new release: {e}");
                    RELEASE_RETRY
                }
            };
            self.inner().finish_check(result.ok(), woken);
            self.check();
            if woken.recv_timeout(interval) == Err(RecvTimeoutError::Disconnected) {
                return;
            }
        }
    }

    /// Looks for a new release now.
    pub fn check_release(&self) {
        let mut inner = self.inner();
        inner.snapshot.check = Some(Check::Checking);
        // A full channel already holds a wake.
        let _ = self.wake_release.try_send(());
        drop(inner);
        self.check();
    }

    fn follow(&self, app: &AppHandle, woken: &Receiver<()>) {
        let mut copy = copy::Watch::new();
        let mut icon = tray::Icon::default();
        let mut last = None;
        loop {
            let snapshot = self.read();
            icon.show(app, &snapshot);
            let interval = match snapshot.condition {
                Condition::Starting | Condition::Stopping | Condition::Updating => BUSY_INTERVAL,
                _ => INTERVAL,
            };
            if last.as_ref() != Some(&snapshot) {
                send(app, &snapshot);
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
        let result = Files::read(&self.source.dir).and_then(|files| {
            let seen = service::observe(files.report.as_ref())?;
            let updater = files.update.as_ref().and_then(|file| file.update.updater());
            Ok((seen, is_live(updater)?, files))
        });
        let mut inner = self.inner();
        match result {
            Ok((seen, updater_lives, mut files)) => {
                let held = seen.is_held(&files);
                let (condition, counts) =
                    judge(files.report.as_ref(), seen.live, seen.service, held);
                let runs = seen.live && seen.service == Service::Running;
                let version = files.report.as_ref().map(|report| report.version.as_str());
                let updating =
                    inner.show_update(files.update.take(), updater_lives, version.filter(|_| runs));
                inner.snapshot.latest = inner.release.filter(|release| {
                    version.is_some_and(|version| release.is_newer_than(version))
                });
                inner.snapshot.condition = if updating {
                    Condition::Updating
                } else {
                    condition
                };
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

    /// Opens the Console that the Core serves in the browser of the user.
    pub fn open_console(&self) -> Result<(), String> {
        let url = self
            .inner()
            .report
            .as_ref()
            .and_then(|report| report.addresses.first())
            .map(console_url)
            .ok_or("the Core serves no address")?;
        service::open_url(&url).map_err(|e| e.to_string())
    }

    /// Reads the state of the Core now.
    pub fn check(&self) {
        // A full channel already holds a wake.
        let _ = self.wake.try_send(());
    }

    /// Keeps the file that the person chose for an update, and tells the pages its name.
    pub fn set_file(&self, app: &AppHandle, file: PathBuf) {
        let mut inner = self.inner();
        let name = file.file_name().unwrap_or(file.as_os_str());
        inner.snapshot.file = Some(name.to_string_lossy().into_owned());
        inner.file = Some(file);
        drop(inner);
        // What the caller sends next can need the name.
        send(app, &self.read());
    }

    /// Hides the failure of the last update. Returns what `start` must get so that the
    /// failure stays hidden, or None when there is no failure.
    pub fn dismiss_update(&self) -> Option<i64> {
        let mut inner = self.inner();
        let failure = inner.failure?;
        inner.dismissed = Some(failure);
        drop(inner);
        self.check();
        Some(failure)
    }

    pub fn set_icon_hidden(&self, hidden: bool) {
        self.inner().snapshot.icon_hidden = hidden;
        self.check();
    }

    /// Asks the system for the change, unless it works on another one. `password` is for
    /// a setup, and goes nowhere else.
    pub fn change(&self, app: &AppHandle, change: Change, password: Option<String>) {
        let (held, process, file, failure) = {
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
                inner.file.clone(),
                inner.failure,
            )
        };
        self.check();
        let app = app.clone();
        let make = self.source.change;
        thread::spawn(move || {
            let result = make(change, held, Input { file, password });
            let watcher = app.state::<Self>();
            let done = result.is_ok();
            match change {
                Change::Start if done => watcher.wait_for(|inner| {
                    inner.report.as_ref().map(|report| report.process) != process
                }),
                Change::Setup if done => {
                    watcher.wait_for(|inner| !inner.snapshot.is_setup_left());
                }
                // The files of this tool are gone.
                #[cfg(target_os = "macos")]
                Change::Uninstall if done => return app.exit(0),
                _ => {}
            }
            watcher.finish(change, failure, result);
            if done
                && change == Change::Setup
                && let Err(e) = watcher.open_console()
            {
                eprintln!("failed to open the Console: {e}");
            }
        });
    }

    /// Waits until the Core writes a state that shows the change, as `shows` tells. The
    /// system answers before that.
    fn wait_for(&self, shows: impl Fn(&Inner) -> bool) {
        let deadline = Instant::now() + WRITE_TIMEOUT;
        while Instant::now() < deadline {
            thread::sleep(Duration::from_millis(100));
            self.read();
            if shows(&self.inner()) {
                return;
            }
        }
    }

    /// Ends the request for the change. `failure` is the failed update from before it.
    fn finish(&self, change: Change, failure: Option<i64>, result: Result<(), Refusal>) {
        // The state after the change comes before the end of the request, so no page
        // shows the old state without the request.
        let condition = self.read().condition;
        let mut inner = self.inner();
        inner.snapshot.request = match result {
            Ok(()) | Err(Refusal::Declined) => None,
            // The updater already wrote why it failed, and that outlives this tool.
            Err(Refusal::Failed(_)) if inner.failure.is_some() && inner.failure != failure => None,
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

impl Inner {
    /// Puts what the pages show of the last update in the snapshot, and returns whether
    /// the update changes the Core now. `live` tells whether its updater lives, and
    /// `running` is the version of the Core that runs, if one does.
    fn show_update(&mut self, file: Option<UpdateFile>, live: bool, running: Option<&str>) -> bool {
        let updated = file.as_ref().map(|file| file.update.updated);
        let (updating, value) = file.map_or((false, None), |file| file.judge(live, running));
        let failed = value
            .as_ref()
            .is_some_and(|value| value["phase"] == "failed");
        self.failure = updated.filter(|_| failed);
        let dismissed = self.failure.is_some() && self.failure == self.dismissed;
        self.snapshot.update = value.filter(|_| !dismissed);
        updating
    }

    /// Keeps the answer of a look for a new release: the release, or None for no answer.
    /// `woken` gets no wake while the caller holds this value.
    fn finish_check(&mut self, release: Option<Version>, woken: &Receiver<()>) {
        // This answer is also the one for a person who asked since the look began.
        let _ = woken.try_recv();
        let asked = self.snapshot.check == Some(Check::Checking);
        self.snapshot.check = match release {
            _ if !asked => None,
            Some(_) => Some(Check::Done),
            None => Some(Check::Failed),
        };
        self.release = release.or(self.release);
    }
}

/// Returns whether the process of an updater lives.
fn is_live(updater: Option<(u32, i64)>) -> Result<bool, String> {
    let Some((process, started)) = updater else {
        return Ok(false);
    };
    let now = service::process_start(process).map_err(|e| e.to_string())?;
    Ok(now == Some(started))
}

fn send(app: &AppHandle, snapshot: &Snapshot) {
    if let Err(e) = app.emit(EVENT, snapshot) {
        eprintln!("failed to send the state of the Core: {e}");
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
    use serde_json::{Value, json};

    use super::*;
    use crate::service::testutil::changes;

    fn inner() -> Inner {
        Inner {
            snapshot: Snapshot::new(Condition::Running),
            report: None,
            release: None,
            file: None,
            dismissed: None,
            failure: None,
            held: false,
            failed_in: None,
        }
    }

    fn update(phase: &str, updated: i64) -> Option<UpdateFile> {
        let value = json!({
            "to": "0.64.0",
            "phase": phase,
            "step": "start",
            "when_idle": false,
            "process": 512,
            "started": "1",
            "updated": updated.to_string(),
        });
        let update = serde_json::from_value(value.clone()).unwrap();
        Some(UpdateFile { value, update })
    }

    fn phase(inner: &Inner) -> Option<&Value> {
        inner
            .snapshot
            .update
            .as_ref()
            .map(|update| &update["phase"])
    }

    #[test]
    fn hides_a_failed_update_that_the_person_dismissed() {
        let mut inner = inner();
        assert!(!inner.show_update(update("failed", 5), false, Some("0.63.0")));
        assert_eq!(phase(&inner), Some(&json!("failed")));
        assert_eq!(inner.failure, Some(5));
        inner.dismissed = inner.failure;
        inner.show_update(update("failed", 5), false, Some("0.63.0"));
        assert_eq!(phase(&inner), None);
        // The next update fails too.
        inner.show_update(update("failed", 6), false, Some("0.63.0"));
        assert_eq!(phase(&inner), Some(&json!("failed")));
    }

    #[test]
    fn shows_an_update_that_is_on() {
        let mut inner = inner();
        inner.dismissed = Some(5);
        assert!(inner.show_update(update("running", 5), true, None));
        assert_eq!(phase(&inner), Some(&json!("running")));
        assert_eq!(inner.failure, None);
        assert!(!inner.show_update(None, false, None));
        assert_eq!(phase(&inner), None);
    }

    #[test]
    fn answers_only_a_person_who_asked_for_a_release() {
        let release: Option<Version> = "0.64.0".parse().ok();
        let (wake, woken) = sync_channel(1);
        let mut inner = inner();
        inner.finish_check(None, &woken);
        assert_eq!(inner.snapshot.check, None);
        for (answer, want) in [(None, Check::Failed), (release, Check::Done)] {
            inner.snapshot.check = Some(Check::Checking);
            wake.try_send(()).unwrap();
            inner.finish_check(answer, &woken);
            assert_eq!(inner.snapshot.check, Some(want));
            assert_eq!(woken.try_recv(), Err(std::sync::mpsc::TryRecvError::Empty));
        }
        // A look with no answer keeps the release that an older one found.
        inner.finish_check(None, &woken);
        assert_eq!(inner.snapshot.check, None);
        assert_eq!(inner.release, release);
    }

    #[test]
    fn follows_the_process_of_an_updater() {
        let process = std::process::id();
        let started = service::process_start(process).unwrap().unwrap();
        for (updater, want) in [
            (None, false),
            (Some((process, started)), true),
            // The system gave the ID to another process.
            (Some((process, started - 1_000_000_000)), false),
            (Some((99_999_999, started)), false),
        ] {
            assert_eq!(is_live(updater), Ok(want));
        }
    }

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
        for change in changes() {
            for held in [false, true] {
                let Err(Refusal::Failed(reason)) = (source.change)(change, held, Input::default())
                else {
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
