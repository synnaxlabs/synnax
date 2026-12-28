// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

use std::ffi::OsStr;
use std::io::{Read, Write};
use std::os::unix::net::UnixStream;
use std::path::PathBuf;
use std::process::Command;
use std::time::Duration;

use security_framework::authorization::{Authorization, AuthorizationItemSetBuilder, Flags};
use security_framework_sys::authorization::errAuthorizationCanceled;

use super::{Answer, Content, Input, Refusal, on_or_off, open_content, read_answer};
use crate::snapshot::{Change, Observation, Phase, Report, Service};

/// The control job of the Core, which does what this tool asks as root.
const SOCKET: &str = "/var/run/com.synnaxlabs.core.control.sock";
/// The right that a person needs for all but the start of a stopped Core.
const RIGHT: &str = "com.synnaxlabs.core.manage";
/// How long the control job can take to read the next part of a request.
const SEND_TIMEOUT: Duration = Duration::from_secs(30);
/// A change can end with a start that updates the data, which takes long.
const ANSWER_TIMEOUT: Duration = Duration::from_secs(60 * 60);

pub fn state_dir() -> PathBuf {
    PathBuf::from("/Library/Application Support/synnax-core/state")
}

/// Returns whether the process that wrote `report` still lives, and what the service does.
/// launchd does not say that to every user, but a Core that lives reports it.
pub fn observe(report: Option<&Report>) -> Result<Observation, String> {
    let live = match report {
        Some(report) => {
            process_start(report.process).map_err(|e| e.to_string())? == Some(report.started)
        }
        None => false,
    };
    let service = match report {
        Some(report) if live => match report.phase {
            Phase::Starting => Service::Starting,
            Phase::Stopping => Service::Stopping,
            Phase::Running | Phase::Stopped | Phase::Failed => Service::Running,
        },
        _ => Service::Stopped,
    };
    Ok(Observation {
        service,
        live,
        disabled: None,
    })
}

/// Returns when the process started, to the millisecond, as the Core writes it. Any user
/// can read that for every process.
pub fn process_start(process: u32) -> std::io::Result<Option<i64>> {
    // A kinfo_proc of the system, which starts with the time that the process started.
    #[repr(C, align(8))]
    struct Info([u8; 648]);
    let mut info = Info([0; 648]);
    let mut size = size_of::<Info>();
    let mut name = [
        libc::CTL_KERN,
        libc::KERN_PROC,
        libc::KERN_PROC_PID,
        process.cast_signed(),
    ];
    // SAFETY: The pointers are to locals with the sizes that go with them.
    let result = unsafe {
        libc::sysctl(
            name.as_mut_ptr(),
            name.len() as libc::c_uint,
            (&raw mut info).cast(),
            &raw mut size,
            std::ptr::null_mut(),
            0,
        )
    };
    if result != 0 {
        return Err(std::io::Error::last_os_error());
    }
    if size == 0 {
        return Ok(None);
    }
    // SAFETY: The system wrote a timeval at the start of info, which is aligned for one.
    let started = unsafe { (&raw const info).cast::<libc::timeval>().read() };
    let milliseconds = started.tv_sec * 1000 + i64::from(started.tv_usec) / 1000;
    Ok(Some(milliseconds * 1_000_000))
}

/// Makes the change, and returns the data that the Core answers. It blocks until the
/// change is done, and asks for an administrator first when the change needs one.
pub fn change(change: Change, held: bool, input: Input) -> Answer {
    let line = line(change, held);
    let timeout = answer_timeout(change);
    if change == Change::Restart || (change == Change::Start && !held) {
        return request(&line, &[], None, timeout);
    }
    let content = open_content(change, input)?;
    let rights = AuthorizationItemSetBuilder::new().add_right(RIGHT)?.build();
    let authorization = Authorization::new(
        Some(rights),
        None,
        Flags::INTERACTION_ALLOWED | Flags::EXTEND_RIGHTS,
    )
    .map_err(|e| {
        if e.code() == errAuthorizationCanceled {
            Refusal::Declined
        } else {
            e.into()
        }
    })?;
    let form = authorization.make_external_form()?;
    let authorization_form = form.bytes.map(i8::cast_unsigned);
    let result = request(&line, &authorization_form, content, timeout);
    authorization.destroy_rights();
    result
}

/// Returns the line that asks the control job for the change.
fn line(change: Change, held: bool) -> String {
    match change {
        Change::Start if held => "start-held".to_owned(),
        Change::Start => "start".to_owned(),
        Change::Stop => "stop".to_owned(),
        Change::Restart => "restart".to_owned(),
        Change::SetPort { port } => format!("set port {port}"),
        Change::SetEncryption { on } => format!("set encryption {}", on_or_off(on)),
        Change::SetOtherComputers { on } => {
            format!("set other-computers {}", on_or_off(on))
        }
        Change::SetConsoleUpdates { on } => {
            format!("set console-updates {}", on_or_off(on))
        }
        Change::Log => "log".to_owned(),
        Change::SupportFile => "support-file".to_owned(),
        Change::Update { version, when_idle } => {
            format!("update{} {version}", when_idle_suffix(when_idle))
        }
        Change::UpdateFile { when_idle } => {
            format!("update-file{}", when_idle_suffix(when_idle))
        }
        Change::ResumeUpdate => "update-resume".to_owned(),
        Change::CancelUpdate => "update-cancel".to_owned(),
        Change::RetryUpdate => "update-retry".to_owned(),
        Change::GoBack => "undo".to_owned(),
        Change::Setup => "setup".to_owned(),
        Change::Uninstall => "uninstall".to_owned(),
    }
}

fn when_idle_suffix(when_idle: bool) -> &'static str {
    if when_idle { "-when-idle" } else { "" }
}

/// Returns how long the change can take. An update has no limit: the state folder shows
/// each of its steps, and its connection ends with the updater.
fn answer_timeout(change: Change) -> Option<Duration> {
    match change {
        Change::Start
        | Change::Stop
        | Change::Restart
        | Change::SetPort { .. }
        | Change::SetEncryption { .. }
        | Change::SetOtherComputers { .. }
        | Change::SetConsoleUpdates { .. }
        | Change::Log
        | Change::SupportFile
        | Change::RetryUpdate
        | Change::Setup
        | Change::Uninstall => Some(ANSWER_TIMEOUT),
        Change::Update { .. }
        | Change::UpdateFile { .. }
        | Change::ResumeUpdate
        | Change::CancelUpdate
        | Change::GoBack => None,
    }
}

/// Sends a request to the control job, and returns its answer.
fn request(
    line: &str,
    authorization: &[u8],
    content: Option<Content>,
    timeout: Option<Duration>,
) -> Answer {
    let mut socket = UnixStream::connect(SOCKET)
        .map_err(|e| Refusal::Failed(format!("the Core service does not answer: {e}")))?;
    socket.set_write_timeout(Some(SEND_TIMEOUT))?;
    socket.set_read_timeout(timeout)?;
    socket.write_all(&[line.as_bytes(), b"\n", authorization].concat())?;
    if let Some(content) = content {
        let size = content.size;
        // The control job can refuse before it reads the content, and its answer says why.
        if let Err(e) = socket
            .write_all(&size)
            .and_then(|()| content.send(&mut socket))
        {
            eprintln!("failed to send the content: {e}");
        }
    }
    let mut answer = Vec::new();
    socket.read_to_end(&mut answer)?;
    read_answer(&answer)
}

/// Returns the name of this computer as its user knows it.
pub fn host() -> String {
    let output = Command::new("/usr/sbin/scutil")
        .args(["--get", "ComputerName"])
        .output();
    match output {
        Ok(output) if output.status.success() => {
            String::from_utf8_lossy(&output.stdout).trim().to_owned()
        }
        _ => "This Mac".to_owned(),
    }
}

pub fn is_file_vault_on() -> bool {
    Command::new("/usr/bin/fdesetup")
        .arg("isactive")
        .output()
        .is_ok_and(|output| output.status.success())
}

/// The firewall of macOS needs no rule for a signed program.
pub fn is_firewall_open() -> Option<bool> {
    None
}

/// Opens an address or a file in the program that the user has for it.
pub fn show(target: &OsStr) -> std::io::Result<()> {
    let status = Command::new("/usr/bin/open").arg(target).status()?;
    if status.success() {
        Ok(())
    } else {
        Err(std::io::Error::other("no program can open it"))
    }
}

#[cfg(test)]
mod tests {
    use super::super::testutil::{changes, contract};
    use super::*;

    #[test]
    fn asks_for_what_the_core_knows() {
        let contract = &contract()["macos"];
        assert_eq!(contract["state_folder"], state_dir().to_str().unwrap());
        assert_eq!(contract["socket"], SOCKET);
        assert_eq!(contract["right"], RIGHT);
        let mut lines: Vec<_> = changes()
            .into_iter()
            .map(|change| line(change, false))
            .collect();
        lines.insert(1, line(Change::Start, true));
        assert_eq!(contract["requests"], serde_json::json!(lines));
    }

    #[test]
    fn reads_when_a_process_started() {
        let started = process_start(std::process::id()).unwrap().unwrap();
        let now = std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .unwrap()
            .as_nanos() as i64;
        assert!(started > 0 && started <= now && started % 1_000_000 == 0);
        // launchd belongs to root.
        assert!(process_start(1).unwrap().is_some());
        assert_eq!(process_start(99_999_999).unwrap(), None);
    }
}
