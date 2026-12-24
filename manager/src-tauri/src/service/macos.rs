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

use super::{Refusal, read_answer};
use crate::snapshot::{Change, Observation, Phase, Report, Service};

/// The control job of the Core, which does what this tool asks as root.
const SOCKET: &str = "/var/run/com.synnaxlabs.core.control.sock";
/// The right that a person needs for all but the start of a stopped Core.
const RIGHT: &str = "com.synnaxlabs.core.manage";
const SEND_TIMEOUT: Duration = Duration::from_secs(5);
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
fn process_start(process: u32) -> std::io::Result<Option<i64>> {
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
pub fn change(change: Change, held: bool) -> Result<Vec<u8>, Refusal> {
    let line = line(change, held);
    if change == Change::Start && !held {
        return request(&line, &[]);
    }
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
    let result = request(&line, &form.bytes.map(i8::cast_unsigned));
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
        Change::Log => "log".to_owned(),
        Change::SupportFile => "support-file".to_owned(),
    }
}

/// Sends a request to the control job, and returns its answer.
fn request(line: &str, authorization: &[u8]) -> Result<Vec<u8>, Refusal> {
    let mut socket = UnixStream::connect(SOCKET)
        .map_err(|e| Refusal::Failed(format!("the Core service does not answer: {e}")))?;
    socket.set_write_timeout(Some(SEND_TIMEOUT))?;
    socket.set_read_timeout(Some(ANSWER_TIMEOUT))?;
    socket.write_all(&[line.as_bytes(), b"\n", authorization].concat())?;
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
    use super::super::tests::contract;
    use super::*;

    #[test]
    fn asks_for_what_the_core_knows() {
        let contract = &contract()["macos"];
        assert_eq!(contract["socket"], SOCKET);
        assert_eq!(contract["right"], RIGHT);
        let port = Change::SetPort { port: 9091 };
        let lines = [
            line(Change::Start, false),
            line(Change::Start, true),
            line(Change::Stop, false),
            line(Change::Restart, false),
            line(port, false),
            line(Change::Log, false),
            line(Change::SupportFile, false),
        ];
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
