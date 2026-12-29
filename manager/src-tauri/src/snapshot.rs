// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//! What the tool knows about the Core on this computer, as the pages get it.

#[cfg(not(windows))]
use std::fs::read as read_file;
use std::io::ErrorKind;
use std::path::{Path, PathBuf};
#[cfg(windows)]
use std::time::Duration;

use serde::de::{DeserializeOwned, Error};
use serde::{Deserialize, Deserializer, Serialize};
use serde_json::{Value, json};
#[cfg(windows)]
use windows::Win32::Foundation::ERROR_SHARING_VIOLATION;

use crate::release::Version;
use crate::settings::Settings;

/// What the Core on this computer does now.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize)]
#[serde(rename_all = "snake_case")]
pub enum Condition {
    Running,
    Starting,
    Stopping,
    /// The updater changes the version of the Core.
    Updating,
    /// The Core is stopped while its data moves to another folder.
    Moving,
    /// An administrator stopped the Core, so only an administrator can start it.
    Held,
    Stopped,
    /// The Core ended without a stop.
    Crashed,
    /// The Core ends each time that it starts.
    Failed,
    /// The system did not answer, or its answer does not match the state of the Core.
    Unknown,
}

/// What a person can ask of the Core: a change, or a copy of its log or a support file.
#[derive(Clone, Debug, Deserialize, PartialEq, Eq, Serialize)]
#[serde(tag = "type", rename_all = "snake_case")]
pub enum Change {
    Start,
    Stop,
    Restart,
    /// Changes settings, with one restart when one of them needs that.
    Set(Settings),
    /// Moves the data to the folder that the person chose.
    Move,
    /// Lets this Core use a copy of the data of an older Core, from the folder at `path`.
    UseData {
        path: String,
        /// Whether to stop an older Core that works with the folder.
        stop: bool,
    },
    /// Gives up a move, or a copy of older data, that copies.
    CancelMove,
    Log,
    SupportFile,
    /// Installs a release now, or once nothing records.
    Update {
        version: Version,
        when_idle: bool,
    },
    /// Installs the file that the person chose.
    UpdateFile {
        when_idle: bool,
    },
    /// Installs the update that waits now.
    ResumeUpdate,
    CancelUpdate,
    /// Lets the Core install the version that failed again.
    RetryUpdate,
    /// Undoes the last update.
    GoBack,
    /// Sets the first password. The password itself is never a part of a change, because
    /// the pages get each change back.
    Setup,
    /// Ends the first setup with the password that the data of an older Core has.
    KeepPassword,
    /// Removes the Core and this tool. Windows does that in its settings.
    #[cfg(target_os = "macos")]
    Uninstall,
}

/// A check for a new release that a person asked for.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize)]
#[serde(rename_all = "snake_case")]
pub enum Check {
    Checking,
    Done,
    Failed,
}

/// What a person asked for last.
#[derive(Clone, Debug, PartialEq, Eq, Serialize)]
pub struct Request {
    pub change: Change,
    /// Why the change failed. None while the system works on it.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub error: Option<String>,
}

#[derive(Clone, Debug, PartialEq, Serialize)]
pub struct Snapshot {
    pub condition: Condition,
    /// What the Core wrote last, as it wrote it. None when that no longer counts.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub state: Option<Value>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub hold: Option<Value>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub request: Option<Request>,
    /// The last update, as the updater wrote it. None when the pages need not show it.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub update: Option<Value>,
    /// The version that the Core refuses until an administrator allows it again, also
    /// once the person dismissed the update that failed.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub refused: Option<Version>,
    /// The newest release, when it is newer than the Core.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub latest: Option<Version>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub check: Option<Check>,
    /// The name of the file for an update that the person chose last.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub file: Option<String>,
    /// The last move of the data, as its process wrote it. None when the pages need not
    /// show it.
    #[serde(rename = "move", skip_serializing_if = "Option::is_none")]
    pub data_move: Option<Value>,
    /// The new folder for the data that the person chose last.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub folder: Option<String>,
    pub icon_hidden: bool,
    /// Whether Windows Firewall has the rules of the Core, which let in other computers.
    /// None on macOS, and when Windows does not tell.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub firewall_open: Option<bool>,
    /// Whether FileVault holds the start of this Mac until a person logs in.
    pub file_vault: bool,
}

impl Snapshot {
    /// Returns what the tool knows before it reads the state of the Core.
    pub fn new(condition: Condition) -> Self {
        Self {
            condition,
            state: None,
            hold: None,
            request: None,
            update: None,
            refused: None,
            latest: None,
            check: None,
            file: None,
            data_move: None,
            folder: None,
            icon_hidden: false,
            firewall_open: None,
            file_vault: false,
        }
    }

    /// Returns the certificate that other computers must trust, in PEM.
    pub fn certificate(&self) -> Option<&str> {
        self.state.as_ref()?["ca"]["certificate"].as_str()
    }

    /// Returns the data folder of a Core that works but saves nothing, because the disk
    /// of that folder is full. None for each other Core.
    pub fn full_disk(&self) -> Option<&str> {
        let state = self.state.as_ref()?;
        if self.condition != Condition::Running || state["disk_full"] != true {
            return None;
        }
        state["data"].as_str()
    }

    /// Returns the newest release, unless the Core went back from it and refuses it now.
    pub fn offer(&self) -> Option<Version> {
        self.latest.filter(|latest| self.refused != Some(*latest))
    }

    /// Returns whether the data moves to another folder now, or older data gets copied.
    pub fn is_moving(&self) -> bool {
        self.data_move
            .as_ref()
            .is_some_and(|data| data["phase"] != "done" && data["phase"] != "failed")
    }

    /// Returns whether the copy of the data of an older Core is on, and this Core has
    /// nothing to do until its end.
    pub fn awaits_older(&self) -> bool {
        let older = self
            .data_move
            .as_ref()
            .is_some_and(|copy| copy["older"] == true);
        if !older || !self.is_moving() {
            return false;
        }
        let setup = self.state.as_ref().map(|state| &state["setup"]);
        let new = setup.is_some_and(|setup| !setup.is_null() && setup["shared"] != true);
        new || self.condition == Condition::Moving
    }

    /// Returns whether a Core that works still has a password that the setup must settle.
    pub fn is_setup_left(&self) -> bool {
        self.condition == Condition::Running
            && self
                .state
                .as_ref()
                .is_some_and(|state| !state["setup"].is_null())
    }
}

#[derive(Clone, Copy, Debug, Deserialize, PartialEq, Eq)]
#[serde(rename_all = "snake_case")]
pub enum Phase {
    Starting,
    Running,
    Stopping,
    Stopped,
    Failed,
}

#[derive(Clone, Debug, PartialEq, Eq, Deserialize)]
pub struct Address {
    pub host: String,
    pub port: u16,
    pub secure: bool,
    /// Whether a program on this computer can also connect without TLS.
    #[serde(default)]
    pub plain_loopback: bool,
}

/// The parts of `core.json` that the tool itself reads.
#[derive(Clone, Debug, Deserialize)]
pub struct Report {
    #[serde(default)]
    pub version: String,
    pub phase: Phase,
    step: String,
    /// The ID of the process of the Core.
    pub process: u32,
    /// When that process started, in nanoseconds since 1970. Windows itself says which
    /// process is the one of the service.
    #[cfg(target_os = "macos")]
    #[serde(deserialize_with = "read_time")]
    pub started: i64,
    #[serde(default)]
    pub addresses: Vec<Address>,
    #[serde(default)]
    cause: Option<Value>,
}

/// Reads a time, which the Core writes as a string because JavaScript rounds a number of
/// that size.
fn read_time<'de, D: Deserializer<'de>>(value: D) -> Result<i64, D::Error> {
    String::deserialize(value)?
        .parse()
        .map_err(D::Error::custom)
}

impl Report {
    /// Returns what a firewall rule applies to: the process and its addresses.
    pub fn listens(&self) -> (u32, &[Address]) {
        (self.process, &self.addresses)
    }

    /// What a Core that starts does. A Core that starts again after a failure keeps the
    /// cause of that failure, so it does not change between the two again and again.
    fn start(&self) -> Condition {
        if self.cause.is_some() {
            Condition::Failed
        } else {
            Condition::Starting
        }
    }

    /// What the Core did, now that its process is gone.
    fn end(&self) -> Condition {
        match (self.phase, &self.cause) {
            (Phase::Stopping | Phase::Stopped, _) => Condition::Stopped,
            (Phase::Running, _) | (Phase::Starting, None) => Condition::Crashed,
            (Phase::Failed, _) if self.step == "serve" => Condition::Crashed,
            (Phase::Starting, Some(_)) | (Phase::Failed, _) => Condition::Failed,
        }
    }
}

#[derive(Clone, Copy, Debug, Deserialize, PartialEq, Eq)]
#[serde(rename_all = "snake_case")]
enum UpdatePhase {
    Waiting,
    Running,
    Done,
    Failed,
}

/// The parts of `update.json` that the tool itself reads.
#[derive(Clone, Debug, Deserialize)]
pub struct Update {
    #[serde(default)]
    to: Option<String>,
    phase: UpdatePhase,
    step: String,
    when_idle: bool,
    /// The ID of the process of the updater.
    process: u32,
    /// When that process started, in nanoseconds since 1970.
    #[serde(deserialize_with = "read_time")]
    started: i64,
    /// When the updater last wrote, in nanoseconds since 1970.
    #[serde(deserialize_with = "read_time")]
    pub updated: i64,
}

impl Update {
    /// Returns the process that makes the update, and when it started. None when the
    /// update waits or has a result.
    pub fn updater(&self) -> Option<(u32, i64)> {
        (self.phase == UpdatePhase::Running).then_some((self.process, self.started))
    }

    /// Returns whether an updater that lives makes the update now. The Core goes on
    /// while the updater downloads an update that then waits.
    fn is_on(&self) -> bool {
        !(self.when_idle && self.step == "download")
    }
}

#[derive(Clone, Copy, Debug, Deserialize, PartialEq, Eq)]
#[serde(rename_all = "snake_case")]
enum MovePhase {
    Waiting,
    Copying,
    Switching,
    Done,
    Failed,
}

/// The parts of `move.json` that the tool itself reads.
#[derive(Clone, Debug, Deserialize)]
pub struct Move {
    /// The folder that held the data before the move.
    from: PathBuf,
    to: String,
    phase: MovePhase,
    /// The ID of the process that moves the data.
    process: u32,
    /// When that process started, in nanoseconds since 1970.
    #[serde(deserialize_with = "read_time")]
    started: i64,
    /// When that process last wrote, in nanoseconds since 1970.
    #[serde(deserialize_with = "read_time")]
    pub updated: i64,
}

impl Move {
    /// Returns the process that moves the data, and when it started. None when the move
    /// has a result.
    pub fn mover(&self) -> Option<(u32, i64)> {
        match self.phase {
            MovePhase::Waiting | MovePhase::Copying | MovePhase::Switching => {
                Some((self.process, self.started))
            }
            MovePhase::Done | MovePhase::Failed => None,
        }
    }
}

/// A file that another process writes while it changes the Core.
#[derive(Clone, Debug)]
pub struct Record<T> {
    /// All of it, as that process wrote it.
    pub value: Value,
    /// The parts that the tool itself reads.
    pub known: T,
}

impl<T: DeserializeOwned> Record<T> {
    /// Reads the file `name` in the folder `dir`. It must never hide the state of the
    /// Core, so this returns None for a file that this version of the tool does not know.
    fn read(dir: &Path, name: &str) -> Option<Self> {
        let result = read(&dir.join(name)).and_then(|value| {
            value
                .map(|value| match T::deserialize(&value) {
                    Ok(known) => Ok(Self { value, known }),
                    Err(e) => Err(format!("{name}: {e}")),
                })
                .transpose()
        });
        result.unwrap_or_else(|e| {
            eprintln!("failed to read the last change of the Core: {e}");
            None
        })
    }
}

impl Record<Update> {
    /// Returns whether the update changes the Core now, and what the pages show of it.
    ///
    /// `live` tells whether the updater lives. `running` is the version of the Core that
    /// runs, if one does.
    pub fn judge(self, live: bool, running: Option<&str>) -> (bool, Option<Value>) {
        let Self {
            mut value,
            known: update,
        } = self;
        let installed = running.is_some() && running == update.to.as_deref();
        match update.phase {
            UpdatePhase::Running if live => return (update.is_on(), Some(value)),
            UpdatePhase::Waiting => return (false, Some(value)),
            UpdatePhase::Running if !installed => {
                value["phase"] = json!("failed");
                value["error"] = json!("the updater stopped before the end of the update");
            }
            UpdatePhase::Failed if !installed => {}
            UpdatePhase::Running | UpdatePhase::Failed | UpdatePhase::Done => {
                return (false, None);
            }
        }
        (false, Some(value))
    }
}

impl Record<Move> {
    /// Returns whether the move keeps the Core stopped now, and what the pages show of
    /// it. The Core goes on while its data is copied.
    ///
    /// `live` tells whether the process of the move lives. `data` is the folder that the
    /// Core used last.
    pub fn judge(self, live: bool, data: Option<&str>) -> (bool, Option<Value>) {
        let Self {
            mut value,
            known: last,
        } = self;
        match last.phase {
            MovePhase::Failed => {}
            // A person who deleted the old folder has nothing left to do.
            MovePhase::Done if matches!(last.from.try_exists(), Ok(false)) => {
                return (false, None);
            }
            MovePhase::Done => {}
            phase if live => return (phase == MovePhase::Switching, Some(value)),
            _ if data == Some(&last.to) => value["phase"] = json!("done"),
            _ => {
                value["phase"] = json!("failed");
                value["error"] = json!("the move stopped before its end");
            }
        }
        (false, Some(value))
    }
}

/// The files in the state folder.
#[derive(Default)]
pub struct Files {
    pub state: Option<Value>,
    pub report: Option<Report>,
    pub hold: Option<Value>,
    pub update: Option<Record<Update>>,
    pub data_move: Option<Record<Move>>,
}

impl Files {
    /// Reads the state folder `dir`. It returns an error for a file that the tool cannot
    /// read, and None for each file that does not exist.
    pub fn read(dir: &Path) -> Result<Self, String> {
        let state = read(&dir.join("core.json"))?;
        let report = match &state {
            Some(state) => Some(Report::deserialize(state).map_err(|e| format!("core.json: {e}"))?),
            None => None,
        };
        Ok(Self {
            state,
            report,
            hold: read(&dir.join("hold.json"))?,
            update: Record::read(dir, "update.json"),
            data_move: Record::read(dir, "move.json"),
        })
    }
}

/// Returns the content of the file at `path`. Windows lets no program open a file while
/// the Core replaces it, so this waits for the end of that write.
#[cfg(windows)]
fn read_file(path: &Path) -> std::io::Result<Vec<u8>> {
    const IN_USE: i32 = ERROR_SHARING_VIOLATION.0 as i32;
    for _ in 0..9 {
        match std::fs::read(path) {
            Err(e) if e.raw_os_error() == Some(IN_USE) => {
                std::thread::sleep(Duration::from_millis(20));
            }
            result => return result,
        }
    }
    std::fs::read(path)
}

fn read(path: &Path) -> Result<Option<Value>, String> {
    match read_file(path) {
        Ok(data) => serde_json::from_slice(&data)
            .map(Some)
            .map_err(|e| format!("{}: {e}", path.display())),
        Err(e) if e.kind() == ErrorKind::NotFound => Ok(None),
        Err(e) => Err(format!("{}: {e}", path.display())),
    }
}

/// What the service of the Core does.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Service {
    Stopped,
    Starting,
    Running,
    Stopping,
}

/// What the system says about the Core.
#[derive(Clone, Copy, Debug)]
pub struct Observation {
    pub service: Service,
    /// Whether the process that wrote the report is the one of the service.
    pub live: bool,
    /// Whether the service is disabled, as Windows says it. None on macOS.
    pub disabled: Option<bool>,
}

impl Observation {
    /// Returns whether an administrator holds the Core. On Windows, `hold.json` can stay
    /// after its hold, because another program keeps it open. And a disabled service has
    /// no such file when someone disabled it in the Services program.
    pub fn is_held(&self, files: &Files) -> bool {
        self.disabled != Some(false) && files.hold.is_some()
    }
}

/// Returns what the Core does, and whether `report` still counts.
///
/// `live` tells whether the process that wrote `report` is the one of the service.
pub fn judge(
    report: Option<&Report>,
    live: bool,
    service: Service,
    held: bool,
) -> (Condition, bool) {
    if live && let Some(report) = report {
        match report.phase {
            Phase::Starting => return (report.start(), true),
            Phase::Running => return (Condition::Running, true),
            Phase::Stopping => return (Condition::Stopping, true),
            // The process ends in a moment.
            Phase::Stopped | Phase::Failed => {}
        }
    }
    match service {
        // A new process did not write yet.
        Service::Starting => {
            let condition = report.map_or(Condition::Starting, Report::start);
            return (condition, condition == Condition::Failed);
        }
        Service::Stopping => return (Condition::Stopping, true),
        Service::Running if !live => return (Condition::Unknown, false),
        Service::Running | Service::Stopped => {}
    }
    if held {
        return (Condition::Held, true);
    }
    (report.map_or(Condition::Stopped, Report::end), true)
}

#[cfg(test)]
mod tests {
    use serde_json::json;

    use super::*;

    /// Reads a file that the specs of the Core check too.
    macro_rules! sample {
        ($name:literal) => {
            serde_json::from_str::<Value>(include_str!(concat!(
                "../../../core/testdata/manager/",
                $name
            )))
            .unwrap()
        };
    }

    fn report(phase: &str, step: &str, cause: Option<&str>) -> Report {
        Report::deserialize(json!({
            "phase": phase,
            "step": step,
            "process": 412,
            "started": "1700000000000000000",
            "cause": cause.map(|kind| json!({ "type": kind, "message": "" })),
        }))
        .unwrap()
    }

    #[test]
    fn judges_a_core_that_lives() {
        for (phase, cause, want) in [
            ("starting", None, Condition::Starting),
            ("starting", Some("port_in_use"), Condition::Failed),
            ("running", None, Condition::Running),
            ("stopping", None, Condition::Stopping),
        ] {
            let report = report(phase, "port", cause);
            for service in [Service::Running, Service::Starting] {
                assert_eq!(judge(Some(&report), true, service, false), (want, true));
            }
        }
    }

    #[test]
    fn judges_a_core_that_is_gone() {
        for (phase, step, cause, want) in [
            ("starting", "data", None, Condition::Crashed),
            ("starting", "port", Some("port_in_use"), Condition::Failed),
            ("running", "serve", None, Condition::Crashed),
            ("stopping", "serve", None, Condition::Stopped),
            ("stopped", "serve", None, Condition::Stopped),
            ("failed", "port", Some("port_in_use"), Condition::Failed),
            // A Driver that does not start in time.
            ("failed", "driver", Some("other"), Condition::Failed),
            ("failed", "serve", Some("disk_full"), Condition::Crashed),
        ] {
            let report = report(phase, step, cause);
            for (held, want) in [(false, want), (true, Condition::Held)] {
                assert_eq!(
                    judge(Some(&report), false, Service::Stopped, held),
                    (want, true)
                );
            }
        }
    }

    #[test]
    fn judges_a_core_that_never_wrote() {
        for (service, held, want) in [
            (Service::Stopped, false, Condition::Stopped),
            (Service::Stopped, true, Condition::Held),
        ] {
            assert_eq!(judge(None, false, service, held), (want, true));
        }
        assert_eq!(
            judge(None, false, Service::Running, false),
            (Condition::Unknown, false)
        );
    }

    #[test]
    fn drops_the_report_of_an_older_process() {
        let old = report("running", "serve", None);
        assert_eq!(
            judge(Some(&old), false, Service::Starting, false),
            (Condition::Starting, false)
        );
        assert_eq!(
            judge(Some(&old), false, Service::Running, false),
            (Condition::Unknown, false)
        );
        let failed = report("failed", "port", Some("port_in_use"));
        assert_eq!(
            judge(Some(&failed), false, Service::Starting, false),
            (Condition::Failed, true)
        );
    }

    #[test]
    fn counts_a_hold_on_windows_only_with_its_file_and_a_disabled_service() {
        let recorded = || Files {
            hold: Some(json!({ "user": "ana" })),
            ..Files::default()
        };
        for (files, disabled, want) in [
            (recorded(), Some(true), true),
            (recorded(), Some(false), false),
            (Files::default(), Some(true), false),
            (Files::default(), Some(false), false),
            (recorded(), None, true),
            (Files::default(), None, false),
        ] {
            let observation = Observation {
                service: Service::Stopped,
                live: false,
                disabled,
            };
            assert_eq!(observation.is_held(&files), want);
        }
    }

    fn update(phase: &str, step: &str) -> Record<Update> {
        let value = json!({
            "from": "0.63.0",
            "to": "0.64.0",
            "phase": phase,
            "step": step,
            "when_idle": step == "download",
            "undo": false,
            "process": 512,
            "started": "1700000000000000000",
            "updated": "1700000001000000000",
        });
        let known = Update::deserialize(&value).unwrap();
        Record { value, known }
    }

    #[test]
    fn shows_an_update_that_is_on_or_waits() {
        for (phase, step, on) in [
            ("running", "stop", true),
            ("running", "restore", true),
            // The Core goes on during the download of an update that then waits.
            ("running", "download", false),
            ("waiting", "download", false),
        ] {
            let file = update(phase, step);
            let value = file.value.clone();
            assert_eq!(file.judge(true, Some("0.63.0")), (on, Some(value)));
        }
        let mut now = update("running", "download");
        now.known.when_idle = false;
        assert!(now.judge(true, Some("0.63.0")).0);
    }

    #[test]
    fn shows_an_update_that_waits_with_no_updater() {
        let file = update("waiting", "download");
        assert_eq!(file.known.updater(), None);
        let value = file.value.clone();
        assert_eq!(file.judge(false, None), (false, Some(value)));
    }

    #[test]
    fn shows_a_failed_update_until_the_core_has_the_version() {
        let value = update("failed", "start").value;
        for running in [None, Some("0.63.0")] {
            assert_eq!(
                update("failed", "start").judge(false, running),
                (false, Some(value.clone()))
            );
        }
        for phase in ["failed", "done", "running"] {
            assert_eq!(
                update(phase, "start").judge(false, Some("0.64.0")),
                (false, None)
            );
        }
        assert_eq!(
            update("done", "start").judge(false, Some("0.63.0")),
            (false, None)
        );
    }

    #[test]
    fn says_that_an_updater_stopped() {
        let file = update("running", "install");
        assert_eq!(file.known.updater(), Some((512, 1_700_000_000_000_000_000)));
        let (on, value) = file.judge(false, None);
        let value = value.unwrap();
        assert!(!on);
        assert_eq!(value["phase"], "failed");
        assert_eq!(
            value["error"],
            "the updater stopped before the end of the update"
        );
    }

    #[test]
    fn shows_the_same_updates_as_the_core() {
        let sample = sample!("updates_shown.json");
        let cases = sample["cases"].as_array().unwrap();
        assert!(!cases.is_empty());
        for case in cases {
            let mut value = update("running", "stop").value;
            for key in ["to", "phase", "error"] {
                value[key] = case[key].clone();
            }
            let known = Update::deserialize(&value).unwrap();
            let live = case["live"].as_bool().unwrap();
            let (_, shown) = Record { value, known }.judge(live, sample["core"].as_str());
            let shown = shown.unwrap_or_default();
            for key in ["phase", "error"] {
                assert_eq!(shown[key], case["shown"][key], "{}", case["name"]);
            }
        }
    }

    fn data_move(phase: &str, from: &Path) -> Record<Move> {
        let mut value = sample!("move.json");
        value["phase"] = json!(phase);
        value["from"] = json!(from);
        let known = Move::deserialize(&value).unwrap();
        Record { value, known }
    }

    #[test]
    fn shows_a_move_that_is_on_or_failed() {
        for (phase, live, stops) in [
            ("waiting", true, false),
            ("copying", true, false),
            ("switching", true, true),
            ("failed", false, false),
        ] {
            let file = data_move(phase, Path::new("/none"));
            let value = file.value.clone();
            assert_eq!(file.known.mover().is_some(), live);
            assert_eq!(file.judge(live, None), (stops, Some(value)));
        }
    }

    #[test]
    fn shows_a_move_that_is_done_until_the_old_folder_is_gone() {
        let folder = std::env::temp_dir();
        let file = data_move("done", &folder);
        assert_eq!(file.known.mover(), None);
        let value = file.value.clone();
        assert_eq!(file.judge(false, None), (false, Some(value)));
        let gone = data_move("done", &folder.join("synnax-none"));
        assert_eq!(gone.judge(false, None), (false, None));
    }

    #[test]
    fn says_how_a_move_ended_whose_process_stopped() {
        for phase in ["waiting", "copying", "switching"] {
            let file = || data_move(phase, &std::env::temp_dir());
            let to = file().known.to;
            let (moves, value) = file().judge(false, Some(&to));
            assert!(!moves);
            assert_eq!(value.unwrap()["phase"], "done");
            for data in [None, Some("/old")] {
                let (moves, value) = file().judge(false, data);
                let value = value.unwrap();
                assert!(!moves);
                assert_eq!(value["phase"], "failed");
                assert_eq!(value["error"], "the move stopped before its end");
            }
        }
    }

    #[test]
    fn reads_what_the_core_writes() {
        let state = sample!("state.json");
        let report = Report::deserialize(&state).unwrap();
        assert_eq!(report.phase, Phase::Running);
        assert_eq!(report.process, 412);
        #[cfg(target_os = "macos")]
        assert_eq!(report.started, 1_766_500_000_123_000_000);
        assert_eq!(report.addresses[0].host, "localhost");
        assert_eq!(report.addresses[0].port, 9090);
        assert!(report.addresses[0].secure);
        assert!(report.addresses[0].plain_loopback);
        let mut snapshot = Snapshot::new(Condition::Running);
        assert_eq!(snapshot.certificate(), None);
        let certificate = state["ca"]["certificate"].as_str().unwrap();
        assert!(certificate.starts_with("-----BEGIN CERTIFICATE-----\n"));
        snapshot.state = Some(state.clone());
        assert_eq!(snapshot.certificate(), Some(certificate));
        assert_eq!(
            snapshot.full_disk(),
            Some("/Library/Application Support/synnax-core/data")
        );

        let update = Update::deserialize(&sample!("update.json")).unwrap();
        assert_eq!(update.updater(), Some((512, 1_766_500_000_123_000_000)));
        assert_eq!(update.updated, 1_766_500_360_000_000_000);
        assert_eq!(update.to.as_deref(), Some("0.64.0"));
        assert!(update.is_on());

        let last = Move::deserialize(&sample!("move.json")).unwrap();
        assert_eq!(last.mover(), Some((512, 1_766_500_000_123_000_000)));
        assert_eq!(last.updated, 1_766_500_360_000_000_000);
        assert_eq!(last.to, "/Volumes/Data/Synnax Core");
    }

    #[test]
    fn reads_why_a_core_failed_and_what_its_setup_needs() {
        let state = sample!("state_failed.json");
        let report = Report::deserialize(&state).unwrap();
        // A start that has a cause is one after a failure.
        assert_eq!(report.start(), Condition::Failed);
        assert_eq!(report.end(), Condition::Failed);
        let mut snapshot = Snapshot::new(Condition::Running);
        assert!(!snapshot.is_setup_left());
        snapshot.state = Some(state);
        assert!(snapshot.is_setup_left());
    }

    #[test]
    fn knows_a_full_disk_only_while_the_core_runs() {
        for (condition, state, disk) in [
            (
                Condition::Running,
                json!({ "data": "/data", "disk_full": true }),
                Some("/data"),
            ),
            (
                Condition::Running,
                json!({ "data": "/data", "disk_full": false }),
                None,
            ),
            // A Core from before the field.
            (Condition::Running, json!({ "data": "/data" }), None),
            (
                Condition::Crashed,
                json!({ "data": "/data", "disk_full": true }),
                None,
            ),
        ] {
            let mut snapshot = Snapshot::new(condition);
            assert_eq!(snapshot.full_disk(), None);
            snapshot.state = Some(state);
            assert_eq!(snapshot.full_disk(), disk);
        }
    }

    #[test]
    fn reads_the_state_folder() {
        let dir = std::env::temp_dir().join(format!("synnax-manager-{}", std::process::id()));
        std::fs::create_dir_all(&dir).unwrap();
        let files = Files::read(&dir).unwrap();
        assert!(files.state.is_none() && files.report.is_none() && files.hold.is_none());
        assert!(files.update.is_none() && files.data_move.is_none());
        std::fs::write(dir.join("hold.json"), r#"{"user":"ana"}"#).unwrap();
        assert_eq!(
            Files::read(&dir).unwrap().hold,
            Some(json!({ "user": "ana" }))
        );
        let path = dir.join("update.json");
        std::fs::write(&path, update("waiting", "download").value.to_string()).unwrap();
        assert!(Files::read(&dir).unwrap().update.is_some());
        // The Core shows its state also beside an update from a later version.
        std::fs::write(&path, r#"{"phase":"later"}"#).unwrap();
        assert!(Files::read(&dir).unwrap().update.is_none());
        let path = dir.join("move.json");
        std::fs::write(&path, sample!("move.json").to_string()).unwrap();
        assert!(Files::read(&dir).unwrap().data_move.is_some());
        std::fs::write(&path, r#"{"phase":"later"}"#).unwrap();
        assert!(Files::read(&dir).unwrap().data_move.is_none());
        std::fs::write(dir.join("core.json"), r#"{"phase":"later"}"#).unwrap();
        assert!(Files::read(&dir).is_err());
        std::fs::remove_dir_all(&dir).unwrap();
    }

    #[cfg(windows)]
    #[test]
    fn reads_a_file_after_the_write_that_replaces_it() {
        use std::os::windows::fs::OpenOptionsExt;
        let path = std::env::temp_dir().join(format!("synnax-hold-{}.json", std::process::id()));
        std::fs::write(&path, r#"{"user":"ana"}"#).unwrap();
        // A rename opens the file that it replaces in the same way: for itself alone.
        let alone = std::fs::OpenOptions::new()
            .read(true)
            .share_mode(0)
            .open(&path)
            .unwrap();
        let write = std::thread::spawn(move || {
            std::thread::sleep(Duration::from_millis(50));
            drop(alone);
        });
        assert_eq!(read(&path), Ok(Some(json!({ "user": "ana" }))));
        write.join().unwrap();
        std::fs::remove_file(&path).unwrap();
    }

    #[test]
    fn speaks_the_language_of_the_pages() {
        assert_eq!(
            serde_json::from_value::<Change>(json!({ "type": "set", "port": 9091 })).unwrap(),
            Change::Set(Settings {
                port: Some(9091),
                ..Settings::default()
            })
        );
        let update = json!({ "type": "update", "version": "0.64.0", "when_idle": true });
        assert_eq!(
            serde_json::to_value(serde_json::from_value::<Change>(update.clone()).unwrap())
                .unwrap(),
            update
        );
        // A version ends up in a command, so nothing else may.
        let hostile = json!({ "type": "update", "version": "0.64.0 -x", "when_idle": true });
        assert!(serde_json::from_value::<Change>(hostile).is_err());
        assert_eq!(
            serde_json::to_value(Condition::Held).unwrap(),
            json!("held")
        );
        let request = Request {
            change: Change::Stop,
            error: None,
        };
        assert_eq!(
            serde_json::to_value(request).unwrap(),
            json!({ "change": { "type": "stop" } })
        );
    }
}
