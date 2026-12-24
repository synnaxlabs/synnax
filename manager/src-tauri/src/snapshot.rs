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
use std::path::Path;
#[cfg(windows)]
use std::time::Duration;

use serde::{Deserialize, Serialize};
#[cfg(target_os = "macos")]
use serde::{Deserializer, de::Error};
use serde_json::Value;
#[cfg(windows)]
use windows::Win32::Foundation::ERROR_SHARING_VIOLATION;

/// What the Core on this computer does now.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize)]
#[serde(rename_all = "snake_case")]
pub enum Condition {
    Running,
    Starting,
    Stopping,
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
#[derive(Clone, Copy, Debug, Deserialize, PartialEq, Eq, Serialize)]
#[serde(tag = "type", rename_all = "snake_case")]
pub enum Change {
    Start,
    Stop,
    Restart,
    SetPort { port: u16 },
    Log,
    SupportFile,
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
    /// The name of this computer.
    pub host: String,
    pub condition: Condition,
    /// What the Core wrote last, as it wrote it. None when that no longer counts.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub state: Option<Value>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub hold: Option<Value>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub request: Option<Request>,
    pub icon_hidden: bool,
    /// Whether FileVault holds the start of this Mac until a person logs in.
    pub file_vault: bool,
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

#[derive(Clone, Debug, Deserialize)]
struct Cause {
    #[serde(rename = "type")]
    kind: String,
}

#[derive(Clone, Debug, Deserialize)]
pub struct Address {
    pub host: String,
    pub port: u16,
    pub secure: bool,
}

/// The parts of `core.json` that the tool itself reads.
#[derive(Clone, Debug, Deserialize)]
pub struct Report {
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
    cause: Option<Cause>,
}

/// Reads a time, which the Core writes as a string because JavaScript rounds a number of
/// that size.
#[cfg(target_os = "macos")]
fn read_time<'de, D: Deserializer<'de>>(value: D) -> Result<i64, D::Error> {
    String::deserialize(value)?
        .parse()
        .map_err(D::Error::custom)
}

impl Report {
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
            (Phase::Starting, Some(_)) => Condition::Failed,
            // The last step of a start is the one of the Driver, so this Core served.
            (Phase::Failed, Some(cause))
                if self.step == "driver" && cause.kind != "driver_unavailable" =>
            {
                Condition::Crashed
            }
            (Phase::Failed, _) => Condition::Failed,
        }
    }
}

/// The files in the state folder.
#[derive(Default)]
pub struct Files {
    pub state: Option<Value>,
    pub report: Option<Report>,
    pub hold: Option<Value>,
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
            ("running", "driver", None, Condition::Crashed),
            ("stopping", "driver", None, Condition::Stopped),
            ("stopped", "driver", None, Condition::Stopped),
            ("failed", "port", Some("port_in_use"), Condition::Failed),
            (
                "failed",
                "driver",
                Some("driver_unavailable"),
                Condition::Failed,
            ),
            ("failed", "driver", Some("disk_full"), Condition::Crashed),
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
        let old = report("running", "driver", None);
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

    /// The specs of the Core check that it writes this file.
    #[test]
    fn reads_what_the_core_writes() {
        let state: Value =
            serde_json::from_str(include_str!("../../../core/testdata/manager/state.json"))
                .unwrap();
        let report = Report::deserialize(&state).unwrap();
        assert_eq!(report.phase, Phase::Running);
        assert_eq!(report.process, 412);
        #[cfg(target_os = "macos")]
        assert_eq!(report.started, 1_766_500_000_123_000_000);
        assert_eq!(report.addresses[0].host, "test-cell-2");
        assert_eq!(report.addresses[0].port, 9090);
        assert!(!report.addresses[0].secure);
    }

    #[test]
    fn reads_the_state_folder() {
        let dir = std::env::temp_dir().join(format!("synnax-manager-{}", std::process::id()));
        std::fs::create_dir_all(&dir).unwrap();
        let files = Files::read(&dir).unwrap();
        assert!(files.state.is_none() && files.report.is_none() && files.hold.is_none());
        std::fs::write(dir.join("hold.json"), r#"{"user":"ana"}"#).unwrap();
        assert_eq!(
            Files::read(&dir).unwrap().hold,
            Some(json!({ "user": "ana" }))
        );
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
            serde_json::from_value::<Change>(json!({ "type": "set_port", "port": 9091 })).unwrap(),
            Change::SetPort { port: 9091 }
        );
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
