// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//! Watches the Core, and tells the icon and the pages about each change.

use std::path::{Path, PathBuf};
use std::sync::mpsc::{Receiver, RecvTimeoutError, SyncSender, sync_channel};
use std::sync::{Mutex, MutexGuard, PoisonError};
use std::thread;
use std::time::{Duration, Instant};

use serde_json::Value;
use tauri::{AppHandle, Emitter, Manager};

use crate::release::{self, Version};
use crate::service::{self, Answer, Input, Refusal};
use crate::snapshot::{
    Address, Change, Check, Condition, Files, Move, Observation, Record, Report, Request, Service,
    Snapshot, Update, judge,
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

/// Returns the part of `path` that this user can see: the file or folder itself, or the
/// closest one around it. Only an administrator can list some folders of the Core.
fn find_visible(path: &Path) -> &Path {
    path.ancestors()
        .find(|path| {
            path.parent()
                .is_none_or(|folder| std::fs::read_dir(folder).is_ok())
                && path.symlink_metadata().is_ok()
        })
        .unwrap_or(path)
}

/// Returns the folder for the data when a person picks `picked`: that folder when it is
/// empty, else a new one in it. The Core takes no whole disk.
fn data_folder(picked: PathBuf) -> PathBuf {
    let disk = picked
        .parent()
        .is_none_or(|folder| folder == Path::new("/Volumes"));
    let empty = std::fs::read_dir(&picked).is_ok_and(|mut entries| {
        // Finder makes this file in each folder that it shows.
        entries.all(|entry| entry.is_ok_and(|entry| entry.file_name() == ".DS_Store"))
    });
    if empty && !disk {
        picked
    } else {
        picked.join("Synnax Core")
    }
}

/// The Core that the tool watches.
struct Source {
    /// The folder with its state.
    dir: PathBuf,
    observe: fn(Option<&Report>) -> Result<Observation, String>,
    change: fn(&Change, bool, Input) -> Answer,
    find_data: fn(Option<&Path>) -> Answer,
    is_firewall_open: fn() -> Option<bool>,
}

impl Source {
    /// Returns the Core of this computer. A pretend Core comes from the folder `pretend`,
    /// and no change of it reaches the system.
    fn new(pretend: Option<PathBuf>) -> Self {
        let change: fn(&Change, bool, Input) -> Answer = if pretend.is_some() {
            |_, _, _| Err(Refusal::Failed("this Core is a pretend one".into()))
        } else {
            service::change
        };
        Self {
            dir: pretend.unwrap_or_else(service::state_dir),
            observe: service::observe,
            change,
            find_data: service::find_data,
            is_firewall_open: service::is_firewall_open,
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
    /// What the Core has to tell now, also when the person dismissed it.
    notices: Notices,
    /// What the person dismissed last.
    dismissed: Notices,
    /// Whether only an administrator can start the Core.
    held: bool,
    /// What the Core did when the last change failed.
    failed_in: Option<Condition>,
}

/// When each notice was written. A person can dismiss it.
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
pub struct Notices {
    /// The failure of the last update.
    pub update: Option<i64>,
    /// The result of the last move of the data.
    pub data_move: Option<i64>,
}

/// What the tool knew when a request began.
#[derive(Debug, PartialEq, Eq)]
struct Before {
    /// Whether only an administrator can start the Core.
    held: bool,
    /// The process that wrote the state of the Core last.
    process: Option<u32>,
    /// The file for an update that the person chose last.
    file: Option<PathBuf>,
    /// The new folder for the data that the person chose last.
    folder: Option<String>,
    notices: Notices,
}

pub struct Watcher {
    inner: Mutex<Inner>,
    source: Source,
    wake: SyncSender<()>,
    /// Wakes the thread that looks for a new release.
    wake_release: SyncSender<()>,
    /// Wakes the thread that looks at the firewall.
    wake_firewall: SyncSender<()>,
}

impl Watcher {
    /// Starts to watch the Core, its releases, and its firewall in new threads.
    /// `dismissed` is what `dismiss_update` and `dismiss_move` returned last.
    pub fn start(app: &AppHandle, icon_hidden: bool, dismissed: Notices) {
        // One wake that waits is enough: the next read sees all that came before it.
        let (wake, woken) = sync_channel(1);
        let (wake_release, release_woken) = sync_channel(1);
        let (wake_firewall, firewall_woken) = sync_channel(1);
        app.manage(Self {
            inner: Mutex::new(Inner {
                snapshot: Snapshot {
                    icon_hidden,
                    file_vault: service::is_file_vault_on(),
                    ..Snapshot::new(Condition::Unknown)
                },
                report: None,
                release: None,
                file: None,
                dismissed,
                notices: Notices::default(),
                held: false,
                failed_in: None,
            }),
            source: Source::new(pretend_dir()),
            wake,
            wake_release,
            wake_firewall,
        });
        let firewall = app.clone();
        thread::spawn(move || firewall.state::<Self>().follow_firewall(&firewall_woken));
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

    /// Looks at the firewall each time that something can have changed it.
    fn follow_firewall(&self, woken: &Receiver<()>) {
        while woken.recv().is_ok() {
            self.read_firewall();
        }
    }

    /// Looks at the firewall now. Windows can take a second to answer.
    fn read_firewall(&self) {
        let open = (self.source.is_firewall_open)();
        self.inner().snapshot.firewall_open = open;
        self.check();
    }

    /// Looks at the firewall soon, in another thread.
    pub fn check_firewall(&self) {
        // A full channel already holds a wake.
        let _ = self.wake_firewall.try_send(());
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
                Condition::Starting
                | Condition::Stopping
                | Condition::Updating
                | Condition::Moving => BUSY_INTERVAL,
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
            let seen = (self.source.observe)(files.report.as_ref())?;
            let updater = files.update.as_ref().and_then(|file| file.known.updater());
            let mover = files.data_move.as_ref().and_then(|file| file.known.mover());
            Ok((seen, is_live(updater)?, is_live(mover)?, files))
        });
        let mut inner = self.inner();
        match result {
            Ok((seen, updater_lives, mover_lives, mut files)) => {
                let held = seen.is_held(&files);
                let (condition, counts) =
                    judge(files.report.as_ref(), seen.live, seen.service, held);
                let runs = seen.live && seen.service == Service::Running;
                let version = files.report.as_ref().map(|report| report.version.as_str());
                let updating =
                    inner.show_update(files.update.take(), updater_lives, version.filter(|_| runs));
                let data = files
                    .state
                    .as_ref()
                    .and_then(|state| state["data"].as_str());
                let moving = inner.show_move(files.data_move.take(), mover_lives, data);
                inner.hand_over();
                inner.snapshot.latest = inner.release.filter(|release| {
                    version.is_some_and(|version| release.is_newer_than(version))
                });
                inner.snapshot.condition = if updating {
                    Condition::Updating
                } else if moving && condition != Condition::Running {
                    Condition::Moving
                } else {
                    condition
                };
                inner.snapshot.state = files.state.filter(|_| counts);
                // An installer, or a change in a terminal, starts a new process.
                if inner.report.as_ref().map(Report::listens)
                    != files.report.as_ref().map(Report::listens)
                {
                    self.check_firewall();
                }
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
        service::show(url.as_ref()).map_err(|e| e.to_string())
    }

    /// Shows the folder with the data of the Core, selected.
    pub fn show_data(&self) -> Result<(), String> {
        let snapshot = self.snapshot();
        let state = snapshot.state.as_ref();
        let data = state
            .and_then(|state| state["data"].as_str())
            .filter(|data| !data.is_empty())
            .ok_or("the Core has no data folder")?;
        service::reveal(find_visible(Path::new(data))).map_err(|e| e.to_string())
    }

    /// Shows the folder that held the data before the last move, selected.
    pub fn show_old_data(&self) -> Result<(), String> {
        let snapshot = self.snapshot();
        let from = snapshot.data_move.as_ref();
        let from = from
            .and_then(|last| last["from"].as_str())
            .ok_or("the data did not move")?;
        service::reveal(find_visible(Path::new(from))).map_err(|e| e.to_string())
    }

    /// Shows the config file of the Core.
    pub fn show_settings(&self) -> Result<(), String> {
        let folder = self.source.dir.parent().ok_or("the Core has no folder")?;
        match service::show_settings(&folder.join("config.yaml")) {
            Ok(()) | Err(Refusal::Declined) => Ok(()),
            Err(Refusal::Failed(reason)) => Err(reason),
        }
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

    /// Keeps the folder for the data that comes from `picked`, the one that the person
    /// picked, and tells the pages its path.
    pub fn set_folder(&self, app: &AppHandle, picked: PathBuf) -> Result<(), String> {
        let folder = data_folder(picked);
        let folder = folder
            .into_os_string()
            .into_string()
            .map_err(|_| "the path of the folder is not valid text")?;
        self.inner().snapshot.folder = Some(folder);
        // What the caller sends next can need the path.
        send(app, &self.read());
        Ok(())
    }

    /// Looks for the data of older Cores that a person started by hand. With a folder, it
    /// returns only what that folder holds.
    pub fn find_data(&self, folder: Option<&Path>) -> Result<Value, String> {
        let data = (self.source.find_data)(folder).map_err(|refusal| match refusal {
            Refusal::Declined => "nobody allowed the search".to_owned(),
            Refusal::Failed(reason) => reason,
        })?;
        serde_json::from_slice(&data).map_err(|e| e.to_string())
    }

    /// Hides the failure of the last update. Returns what `start` must get so that the
    /// failure stays hidden, or None when there is no failure.
    pub fn dismiss_update(&self) -> Option<i64> {
        let mut inner = self.inner();
        let failure = inner.notices.update?;
        inner.dismissed.update = Some(failure);
        drop(inner);
        self.check();
        Some(failure)
    }

    /// Hides the result of the last move of the data. Returns what `start` must get so
    /// that it stays hidden, or None when there is no result.
    pub fn dismiss_move(&self) -> Option<i64> {
        let mut inner = self.inner();
        let moved = inner.notices.data_move?;
        inner.dismissed.data_move = Some(moved);
        drop(inner);
        self.check();
        Some(moved)
    }

    pub fn set_icon_hidden(&self, hidden: bool) {
        self.inner().snapshot.icon_hidden = hidden;
        self.check();
    }

    /// Asks the system for the change, unless it works on another one. `password` is for
    /// a setup, and goes nowhere else. `deliver` gets the data that the Core answers.
    pub fn change(
        &self,
        app: &AppHandle,
        change: Change,
        password: Option<String>,
        deliver: impl FnOnce(&[u8]) -> Result<(), Refusal> + Send + 'static,
    ) {
        let Some(before) = self.begin(change.clone()) else {
            return;
        };
        self.check();
        let app = app.clone();
        let make = self.source.change;
        thread::spawn(move || {
            let input = Input {
                file: before.file,
                folder: before.folder,
                password,
            };
            let result = make(&change, before.held, input).and_then(|data| deliver(&data));
            let watcher = app.state::<Self>();
            let done = result.is_ok();
            match &change {
                Change::Start if done => {
                    watcher.wait_for(|inner| inner.process() != before.process);
                }
                Change::Setup | Change::KeepPassword if done => {
                    watcher.wait_for(|inner| !inner.snapshot.is_setup_left());
                }
                // The files of this tool are gone.
                #[cfg(target_os = "macos")]
                Change::Uninstall if done => return app.exit(0),
                _ => {}
            }
            if matches!(change, Change::Set(_)) {
                watcher.read_firewall();
                // The other thread can hold an answer from before the change.
                watcher.check_firewall();
            }
            let settles = matches!(change, Change::Setup | Change::KeepPassword);
            watcher.finish(change, before.notices, result);
            if done
                && settles
                && let Err(e) = watcher.open_console()
            {
                eprintln!("failed to open the Console: {e}");
            }
        });
    }

    /// Begins a request for the change. Returns None while the system works on another
    /// change.
    fn begin(&self, change: Change) -> Option<Before> {
        let mut inner = self.inner();
        if matches!(&inner.snapshot.request, Some(Request { error: None, .. })) {
            return None;
        }
        inner.failed_in = None;
        inner.snapshot.request = Some(Request {
            change,
            error: None,
        });
        Some(Before {
            held: inner.held,
            process: inner.process(),
            file: inner.file.clone(),
            folder: inner.snapshot.folder.clone(),
            notices: inner.notices,
        })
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

    /// Ends the request for the change. `before` holds the notices from before it.
    fn finish(&self, change: Change, before: Notices, result: Result<(), Refusal>) {
        // The state after the change comes before the end of the request, so no page
        // shows the old state without the request.
        let condition = self.read().condition;
        let mut inner = self.inner();
        let (told, last) = match change {
            Change::Move | Change::CancelMove | Change::UseData { .. } => {
                (inner.notices.data_move, before.data_move)
            }
            _ => (inner.notices.update, before.update),
        };
        let mine = inner
            .snapshot
            .request
            .as_ref()
            .is_some_and(|request| request.change == change);
        let request = match result {
            Ok(()) | Err(Refusal::Declined) => None,
            // The process of the change already wrote why it failed, and that outlives
            // this tool.
            Err(Refusal::Failed(_)) if told.is_some() && told != last => None,
            Err(Refusal::Failed(reason)) => {
                inner.failed_in = Some(condition);
                Some(Request {
                    change,
                    error: Some(reason),
                })
            }
        };
        // The person can have asked for another change since a hand over.
        if mine || request.is_some() {
            inner.snapshot.request = request;
        }
        drop(inner);
        self.check();
    }
}

impl Inner {
    /// Returns the process that wrote the state of the Core last.
    fn process(&self) -> Option<u32> {
        self.report.as_ref().map(|report| report.process)
    }

    /// Puts what the pages show of the last update in the snapshot, and returns whether
    /// the update changes the Core now. `live` tells whether its updater lives, and
    /// `running` is the version of the Core that runs, if one does.
    fn show_update(
        &mut self,
        file: Option<Record<Update>>,
        live: bool,
        running: Option<&str>,
    ) -> bool {
        let updated = file.as_ref().map(|file| file.known.updated);
        let (updating, value) = file.map_or((false, None), |file| file.judge(live, running));
        let failed = value
            .as_ref()
            .is_some_and(|value| value["phase"] == "failed");
        self.notices.update = updated.filter(|_| failed);
        self.snapshot.refused = value
            .as_ref()
            .filter(|value| value["refused"] == true)
            .and_then(|value| value["to"].as_str()?.parse().ok());
        let notice = self.notices.update;
        let dismissed = notice.is_some() && notice == self.dismissed.update;
        self.snapshot.update = value.filter(|_| !dismissed);
        updating
    }

    /// Puts what the pages show of the last move of the data in the snapshot, and returns
    /// whether the move keeps the Core stopped now. `live` tells whether the process of the
    /// move lives, and `data` is the folder that the Core used last.
    fn show_move(&mut self, file: Option<Record<Move>>, live: bool, data: Option<&str>) -> bool {
        let updated = file.as_ref().map(|file| file.known.updated);
        let (moving, value) = file.map_or((false, None), |file| file.judge(live, data));
        let ended = value
            .as_ref()
            .is_some_and(|value| value["phase"] == "done" || value["phase"] == "failed");
        let notice = updated.filter(|_| ended);
        self.notices.data_move = notice;
        let dismissed = notice.is_some() && notice == self.dismissed.data_move;
        self.snapshot.data_move = value.filter(|_| !dismissed);
        moving
    }

    /// Ends the request for the data of an older Core once the record of the copy tells
    /// how far it is. The system answers only at the end, and a person can cancel before.
    fn hand_over(&mut self) {
        let asked = matches!(
            &self.snapshot.request,
            Some(Request {
                change: Change::UseData { .. },
                error: None
            })
        );
        if asked && self.snapshot.is_moving() {
            self.snapshot.request = None;
        }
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

/// Returns whether the process that changes the Core lives. `changer` is its ID, and when
/// it started.
fn is_live(changer: Option<(u32, i64)>) -> Result<bool, String> {
    let Some((process, started)) = changer else {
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
    // The browser trusts no certificate that the Core made, and needs none here.
    if address.plain_loopback {
        return format!("http://localhost:{}", address.port);
    }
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
    use crate::snapshot::Phase;

    fn inner() -> Inner {
        Inner {
            snapshot: Snapshot::new(Condition::Running),
            report: None,
            release: None,
            file: None,
            notices: Notices::default(),
            dismissed: Notices::default(),
            held: false,
            failed_in: None,
        }
    }

    fn update(phase: &str, updated: i64) -> Option<Record<Update>> {
        let value = json!({
            "to": "0.64.0",
            "phase": phase,
            "step": "start",
            "when_idle": false,
            "process": 512,
            "started": "1",
            "updated": updated.to_string(),
        });
        let known = serde_json::from_value(value.clone()).unwrap();
        Some(Record { value, known })
    }

    /// Returns a move from the temporary folder, which exists, to "/new".
    fn data_move(phase: &str, updated: i64) -> Option<Record<Move>> {
        let value = json!({
            "from": std::env::temp_dir(),
            "to": "/new",
            "phase": phase,
            "process": 99_999_999,
            "started": "1",
            "updated": updated.to_string(),
        });
        let known = serde_json::from_value(value.clone()).unwrap();
        Some(Record { value, known })
    }

    fn phase(inner: &Inner) -> Option<&Value> {
        inner
            .snapshot
            .update
            .as_ref()
            .map(|update| &update["phase"])
    }

    #[test]
    fn finds_the_closest_folder_that_this_user_can_see() {
        let top = format!("synnax-visible-{}", std::process::id());
        let top = std::env::temp_dir().join(top);
        let folder = top.join("closed");
        let data = folder.join("data");
        std::fs::create_dir_all(&data).unwrap();
        assert_eq!(find_visible(&data), data);
        assert_eq!(find_visible(&data.join("none").join("cesium")), data);
        #[cfg(unix)]
        {
            use std::fs::{Permissions, set_permissions};
            use std::os::unix::fs::PermissionsExt;

            // This user can still open what the folder holds, but not list it.
            set_permissions(&folder, Permissions::from_mode(0o100)).unwrap();
            assert_eq!(find_visible(&data), folder);
            set_permissions(&folder, Permissions::from_mode(0o700)).unwrap();
        }
        std::fs::remove_dir_all(&top).unwrap();
    }

    /// A Core with only a state folder, which goes away with this value.
    struct Pretend(Watcher, Mutex<Receiver<()>>);

    impl Pretend {
        /// Makes a Core that runs. Each spec needs its own name.
        fn new(name: &str) -> Self {
            let dir = format!("synnax-watch-{name}-{}", std::process::id());
            let dir = std::env::temp_dir().join(dir);
            std::fs::create_dir_all(&dir).unwrap();
            let (wake_firewall, firewall_woken) = sync_channel(1);
            let watcher = Watcher {
                inner: Mutex::new(inner()),
                source: Source {
                    dir,
                    observe: |report| {
                        let live = report.is_some_and(|r| r.phase == Phase::Running);
                        Ok(Observation {
                            service: if live {
                                Service::Running
                            } else {
                                Service::Stopped
                            },
                            live,
                            disabled: None,
                        })
                    },
                    change: |_, _, _| Ok(Vec::new()),
                    find_data: |folder| match folder {
                        Some(folder) => Err(Refusal::Failed(format!(
                            "{} holds no data",
                            folder.display()
                        ))),
                        None => Ok(b"[{ \"path\": \"/data\" }]".to_vec()),
                    },
                    is_firewall_open: || Some(false),
                },
                wake: sync_channel(1).0,
                wake_release: sync_channel(1).0,
                wake_firewall,
            };
            let core = Self(watcher, Mutex::new(firewall_woken));
            core.write("running", 412);
            assert_eq!(core.0.read().condition, Condition::Running);
            core
        }

        fn write(&self, phase: &str, process: u32) {
            self.write_at(phase, process, &json!([]));
        }

        fn write_at(&self, phase: &str, process: u32, addresses: &Value) {
            self.put(
                "core.json",
                &json!({
                    "phase": phase,
                    "step": "serve",
                    "process": process,
                    "started": "1700000000000000000",
                    "addresses": addresses,
                }),
            );
        }

        fn put(&self, name: &str, value: &Value) {
            std::fs::write(self.0.source.dir.join(name), value.to_string()).unwrap();
        }

        /// Writes an update that failed at the time `updated`.
        fn fail_update(&self, updated: i64) {
            self.put("update.json", &update("failed", updated).unwrap().value);
        }

        fn request(&self) -> Option<Request> {
            self.0.read().request
        }

        /// Reads the state, and returns whether the tool now looks at the firewall.
        fn reads_firewall(&self) -> bool {
            self.0.read();
            self.1.lock().unwrap().try_recv().is_ok()
        }
    }

    impl Drop for Pretend {
        fn drop(&mut self) {
            let _ = std::fs::remove_dir_all(&self.0.source.dir);
        }
    }

    fn request(change: Change, error: Option<&str>) -> Option<Request> {
        Some(Request {
            change,
            error: error.map(Into::into),
        })
    }

    /// What a request of a `Pretend` that runs begins with.
    fn before() -> Before {
        Before {
            held: false,
            process: Some(412),
            file: None,
            folder: None,
            notices: Notices::default(),
        }
    }

    #[test]
    fn hides_a_failed_update_that_the_person_dismissed() {
        let mut inner = inner();
        assert!(!inner.show_update(update("failed", 5), false, Some("0.63.0")));
        assert_eq!(phase(&inner), Some(&json!("failed")));
        assert_eq!(inner.notices.update, Some(5));
        assert_eq!(inner.snapshot.refused, None);
        inner.dismissed.update = inner.notices.update;
        inner.show_update(update("failed", 5), false, Some("0.63.0"));
        assert_eq!(phase(&inner), None);
        // The next update fails too.
        inner.show_update(update("failed", 6), false, Some("0.63.0"));
        assert_eq!(phase(&inner), Some(&json!("failed")));
    }

    #[test]
    fn offers_no_refused_version_after_the_person_dismissed_its_failure() {
        // The specs of the Core check this file too.
        let refused = || -> Record<Update> {
            let sample = include_str!("../../../core/testdata/manager/update_refused.json");
            let value: Value = serde_json::from_str(sample).unwrap();
            let known = serde_json::from_value(value.clone()).unwrap();
            Record { value, known }
        };
        let mut inner = inner();
        inner.snapshot.latest = "0.64.0".parse().ok();
        assert_eq!(inner.snapshot.offer(), inner.snapshot.latest);
        for dismissed in [None, Some(refused().known.updated)] {
            inner.dismissed.update = dismissed;
            inner.show_update(Some(refused()), false, Some("0.63.0"));
            assert_eq!(inner.snapshot.update.is_none(), dismissed.is_some());
            assert_eq!(inner.snapshot.refused, inner.snapshot.latest);
            assert_eq!(inner.snapshot.offer(), None);
        }
        // An administrator allows the version again, which removes the file.
        inner.show_update(None, false, Some("0.63.0"));
        assert_eq!(inner.snapshot.offer(), inner.snapshot.latest);
    }

    #[test]
    fn shows_an_update_that_is_on() {
        let mut inner = inner();
        inner.dismissed.update = Some(5);
        assert!(inner.show_update(update("running", 5), true, None));
        assert_eq!(phase(&inner), Some(&json!("running")));
        assert_eq!(inner.notices.update, None);
        assert!(!inner.show_update(None, false, None));
        assert_eq!(phase(&inner), None);
    }

    #[test]
    fn hides_the_result_of_a_move_that_the_person_dismissed() {
        let phase = |inner: &Inner| {
            inner.snapshot.data_move.as_ref()?["phase"]
                .as_str()
                .map(String::from)
        };
        let mut inner = inner();
        assert!(!inner.show_move(data_move("copying", 4), true, None));
        assert_eq!(
            (phase(&inner).as_deref(), inner.notices.data_move),
            (Some("copying"), None)
        );
        for (result, updated) in [("done", 5), ("failed", 6)] {
            assert!(!inner.show_move(data_move(result, updated), false, None));
            assert_eq!(
                (phase(&inner).as_deref(), inner.notices.data_move),
                (Some(result), Some(updated))
            );
            inner.dismissed.data_move = inner.notices.data_move;
            inner.show_move(data_move(result, updated), false, None);
            assert_eq!(phase(&inner), None);
        }
        assert!(!inner.show_move(None, false, None));
        assert_eq!(inner.notices.data_move, None);
    }

    #[test]
    fn puts_the_data_in_an_empty_folder() {
        let top = format!("synnax-folder-{}", std::process::id());
        let top = std::env::temp_dir().join(top);
        std::fs::create_dir_all(&top).unwrap();
        assert_eq!(data_folder(top.clone()), top);
        std::fs::write(top.join(".DS_Store"), "").unwrap();
        assert_eq!(data_folder(top.clone()), top);
        std::fs::write(top.join("notes.txt"), "").unwrap();
        assert_eq!(data_folder(top.clone()), top.join("Synnax Core"));
        std::fs::remove_dir_all(&top).unwrap();
        // The Core tells why it cannot use a folder that this user cannot open.
        assert_eq!(data_folder(top.clone()), top.join("Synnax Core"));
        for disk in ["/", "/Volumes/synnax-no-disk"] {
            assert_eq!(
                data_folder(disk.into()),
                Path::new(disk).join("Synnax Core")
            );
        }
    }

    #[test]
    fn shows_that_the_data_moves_only_while_that_keeps_the_core_stopped() {
        let core = Pretend::new("move");
        let process = std::process::id();
        let started = service::process_start(process).unwrap().unwrap();
        let mut last = data_move("switching", 5).unwrap().value;
        last["process"] = json!(process);
        last["started"] = json!(started.to_string());
        core.put("move.json", &last);
        assert_eq!(core.0.read().condition, Condition::Running);
        core.write("stopped", 412);
        // A person can start a Core that stopped during the copy.
        for phase in ["waiting", "copying"] {
            let mut copying = last.clone();
            copying["phase"] = json!(phase);
            core.put("move.json", &copying);
            let snapshot = core.0.read();
            assert_eq!(snapshot.condition, Condition::Stopped);
            assert_eq!(snapshot.data_move, Some(copying));
        }
        core.put("move.json", &last);
        let snapshot = core.0.read();
        assert_eq!(snapshot.condition, Condition::Moving);
        assert_eq!(snapshot.data_move, Some(last));
        core.put("move.json", &data_move("failed", 6).unwrap().value);
        assert_eq!(core.0.read().condition, Condition::Stopped);
        assert_eq!(core.0.dismiss_move(), Some(6));
        assert_eq!(core.0.read().data_move, None);
        assert_eq!(core.0.dismiss_move(), Some(6));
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
    fn looks_at_the_firewall_again_for_another_core() {
        let core = Pretend::new("firewall");
        assert!(core.reads_firewall());
        assert!(!core.reads_firewall());
        core.write("running", 413);
        assert!(core.reads_firewall());
        // A person can delete the rules of a Core that goes on.
        core.0.check_firewall();
        assert!(core.reads_firewall());
        let address = json!([{ "host": "", "port": 9090, "secure": true }]);
        core.write_at("running", 413, &address);
        assert!(core.reads_firewall());
        // A poll that finds nothing new asks Windows nothing.
        core.write_at("running", 413, &address);
        assert!(!core.reads_firewall());
    }

    #[test]
    fn shows_what_the_firewall_answers() {
        let core = Pretend::new("answer");
        assert_eq!(core.0.snapshot().firewall_open, None);
        core.0.read_firewall();
        assert_eq!(core.0.snapshot().firewall_open, Some(false));
    }

    #[test]
    fn makes_one_change_at_a_time() {
        let core = Pretend::new("one");
        assert_eq!(core.0.begin(Change::Stop), Some(before()));
        assert_eq!(core.0.begin(Change::Restart), None);
        assert_eq!(core.request(), request(Change::Stop, None));
        core.0.finish(Change::Stop, Notices::default(), Ok(()));
        assert_eq!(core.request(), None);
        assert_eq!(core.0.begin(Change::Restart), Some(before()));
    }

    #[test]
    fn tells_a_change_that_only_an_administrator_can_start_the_core() {
        let core = Pretend::new("held");
        core.write("stopped", 412);
        core.put("hold.json", &json!({}));
        assert_eq!(core.0.read().condition, Condition::Held);
        let want = Before {
            held: true,
            ..before()
        };
        assert_eq!(core.0.begin(Change::Start), Some(want));
    }

    #[test]
    fn shows_a_failed_change_until_the_core_does_something_else() {
        let core = Pretend::new("failed");
        core.0.begin(Change::Stop);
        core.0.finish(
            Change::Stop,
            Notices::default(),
            Err(Refusal::Failed("no answer".into())),
        );
        assert_eq!(core.request(), request(Change::Stop, Some("no answer")));
        assert_eq!(core.request(), request(Change::Stop, Some("no answer")));
        core.write("stopped", 412);
        assert_eq!(core.request(), None);
    }

    #[test]
    fn makes_a_change_after_one_that_failed() {
        let core = Pretend::new("again");
        core.0.begin(Change::Stop);
        core.0.finish(
            Change::Stop,
            Notices::default(),
            Err(Refusal::Failed("no answer".into())),
        );
        assert!(core.0.begin(Change::Restart).is_some());
        // The end of the old failure does not end the new request.
        core.write("stopped", 412);
        assert_eq!(core.request(), request(Change::Restart, None));
    }

    #[test]
    fn forgets_a_change_that_the_person_declined() {
        let core = Pretend::new("declined");
        core.0.begin(Change::Stop);
        core.0
            .finish(Change::Stop, Notices::default(), Err(Refusal::Declined));
        assert_eq!(core.request(), None);
    }

    #[test]
    fn waits_for_the_state_of_a_new_core() {
        let core = Pretend::new("start");
        core.write("stopped", 412);
        thread::scope(|scope| {
            scope.spawn(|| {
                thread::sleep(Duration::from_millis(300));
                core.write("running", 413);
            });
            core.0.wait_for(|inner| inner.process() != Some(412));
        });
        assert_eq!(core.0.snapshot().condition, Condition::Running);
        assert_eq!(core.0.inner().process(), Some(413));
    }

    #[test]
    fn gives_a_change_what_the_person_chose_and_the_last_failed_update() {
        let core = Pretend::new("update");
        core.fail_update(5);
        core.0.read();
        core.0.inner().file = Some("synnax.exe".into());
        core.0.inner().snapshot.folder = Some("/new".into());
        let want = Before {
            file: Some("synnax.exe".into()),
            folder: Some("/new".into()),
            notices: Notices {
                update: Some(5),
                ..Notices::default()
            },
            ..before()
        };
        let change = Change::UpdateFile { when_idle: false };
        assert_eq!(core.0.begin(change), Some(want));
    }

    #[test]
    fn leaves_the_reason_of_a_failed_update_to_the_updater() {
        let core = Pretend::new("updater");
        core.fail_update(5);
        core.0.read();
        let fail = || Err(Refusal::Failed("exit code 1".into()));
        let before = core.0.begin(Change::GoBack).unwrap();
        // The updater did not start, so its file tells only the older failure.
        core.0.finish(Change::GoBack, before.notices, fail());
        assert_eq!(core.request(), request(Change::GoBack, Some("exit code 1")));
        let before = core.0.begin(Change::GoBack).unwrap();
        core.fail_update(6);
        core.0.finish(Change::GoBack, before.notices, fail());
        assert_eq!(core.request(), None);
        assert_eq!(phase(&core.0.inner()), Some(&json!("failed")));
    }

    #[test]
    fn leaves_the_reason_of_a_failed_move_to_its_process() {
        let core = Pretend::new("mover");
        let fail = || Err(Refusal::Failed("exit code 1".into()));
        let before = core.0.begin(Change::Move).unwrap();
        // An update that failed since then tells nothing about the move.
        core.fail_update(5);
        core.0.finish(Change::Move, before.notices, fail());
        assert_eq!(core.request(), request(Change::Move, Some("exit code 1")));
        let before = core.0.begin(Change::Move).unwrap();
        core.put("move.json", &data_move("failed", 6).unwrap().value);
        core.0.finish(Change::Move, before.notices, fail());
        assert_eq!(core.request(), None);
        // The process that copies the data of an older Core writes the same file.
        let copy = Change::UseData {
            path: "/data".into(),
            stop: false,
        };
        let before = core.0.begin(copy.clone()).unwrap();
        core.put("move.json", &data_move("failed", 7).unwrap().value);
        core.0.finish(copy, before.notices, fail());
        assert_eq!(core.request(), None);
    }

    #[test]
    fn lets_a_person_cancel_a_copy_of_older_data() {
        let core = Pretend::new("cancel");
        let copy = Change::UseData {
            path: "/data".into(),
            stop: true,
        };
        let before = core.0.begin(copy.clone()).unwrap();
        assert_eq!(core.request(), request(copy.clone(), None));
        // This process copies.
        let process = std::process::id();
        let mut record = data_move("copying", 5).unwrap().value;
        record["process"] = json!(process);
        let started = service::process_start(process).unwrap().unwrap();
        record["started"] = json!(started.to_string());
        core.put("move.json", &record);
        assert_eq!(core.request(), None);

        let cancel = core.0.begin(Change::CancelMove).unwrap();
        core.put("move.json", &data_move("failed", 6).unwrap().value);
        let refusal = Err(Refusal::Failed("an administrator canceled it".into()));
        core.0.finish(copy, before.notices, refusal);
        // The end of the copy is not the end of the other request.
        assert_eq!(core.request(), request(Change::CancelMove, None));
        core.0.finish(Change::CancelMove, cancel.notices, Ok(()));
        assert_eq!(core.request(), None);
    }

    #[test]
    fn gives_the_pages_the_data_that_it_finds() {
        let core = Pretend::new("older");
        let found = core.0.find_data(None);
        assert_eq!(found, Ok(serde_json::json!([{ "path": "/data" }])));
        let refused = core.0.find_data(Some(Path::new("/empty")));
        assert_eq!(refused, Err("/empty holds no data".into()));
    }

    #[test]
    fn opens_the_console_on_this_computer() {
        for (host, secure, plain_loopback, want) in [
            ("", false, false, "http://localhost:9090"),
            ("0.0.0.0", false, false, "http://localhost:9090"),
            ("::", false, false, "http://localhost:9090"),
            ("127.0.0.1", false, false, "http://localhost:9090"),
            ("::1", false, false, "http://localhost:9090"),
            ("fd00::12", false, false, "http://[fd00::12]:9090"),
            (
                "synnax.example.com",
                true,
                false,
                "https://synnax.example.com:9090",
            ),
            ("synnax.example.com", true, true, "http://localhost:9090"),
        ] {
            let address = Address {
                host: host.into(),
                port: 9090,
                secure,
                plain_loopback,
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
                let Err(Refusal::Failed(reason)) = (source.change)(&change, held, Input::default())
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
