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
use std::os::fd::OwnedFd;
use std::os::unix::net::UnixStream;
use std::path::{Path, PathBuf};
use std::process::{Command, Stdio};
use std::time::Duration;

use security_framework::authorization::{Authorization, AuthorizationItemSetBuilder, Flags};
use security_framework_sys::authorization::errAuthorizationCanceled;

use super::{Answer, Content, Input, Refusal, on_or_off, open_content, read_answer};
use crate::snapshot::{Change, Observation, Phase, Report, Service};

/// The program of the Core service, which only root can change.
const PROGRAM: &str = "/Library/Application Support/synnax-core/synnax";
/// The control job of the Core, which does what this tool asks as root.
const SOCKET: &str = "/var/run/com.synnaxlabs.core.control.sock";
/// The right that a person needs for a request that only an administrator may make.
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
    let line = match way(change, held) {
        Way::Command(command) => return run(Path::new(PROGRAM), command),
        Way::Request(line) => line,
    };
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

/// How this tool makes a change.
enum Way {
    /// It sends the line to the control job.
    Request(String),
    /// It does the `synnax` command with the rights of this user.
    Command(&'static str),
}

fn way(change: Change, held: bool) -> Way {
    Way::Request(match change {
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
        Change::Log => return Way::Command("service log"),
        Change::SupportFile => return Way::Command("service support-file"),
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
    })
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

/// Does a `synnax` command, and returns the answer that the command sends through its
/// standard input, which is a socket.
fn run(program: &Path, command: &str) -> Answer {
    let (mut socket, input) = UnixStream::pair()?;
    let mut process = Command::new(program)
        .args(command.split(' '))
        .args(["--answer", "-"])
        .stdin(OwnedFd::from(input))
        .stdout(Stdio::null())
        .stderr(Stdio::null())
        .spawn()
        .map_err(|e| Refusal::Failed(format!("failed to start the `synnax` command: {e}")))?;
    let mut answer = Vec::new();
    socket.read_to_end(&mut answer)?;
    process.wait()?;
    read_answer(&answer)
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
        let mut ways: Vec<_> = changes()
            .into_iter()
            .map(|change| way(change, false))
            .collect();
        ways.insert(1, way(Change::Start, true));
        let (mut requests, mut commands) = (Vec::new(), Vec::new());
        for way in ways {
            match way {
                Way::Request(line) => requests.push(line),
                Way::Command(command) => commands.push(command),
            }
        }
        assert_eq!(contract["requests"], serde_json::json!(requests));
        assert_eq!(contract["user_commands"], serde_json::json!(commands));
    }

    #[test]
    fn reads_the_answer_of_a_command() {
        use std::os::unix::fs::PermissionsExt;

        let folder = std::env::temp_dir().join(format!("synnax-run-{}", std::process::id()));
        std::fs::create_dir_all(&folder).unwrap();
        let program = folder.join("synnax");
        // The answer holds the arguments, which have 23 bytes with the line end.
        std::fs::write(&program, "#!/bin/sh\nprintf 'ok 23\\n%s\\n' \"$*\" >&0\n").unwrap();
        std::fs::set_permissions(&program, std::fs::Permissions::from_mode(0o700)).unwrap();
        let answer = run(&program, "service log").unwrap();
        assert_eq!(answer, b"service log --answer -\n");
        std::fs::remove_dir_all(&folder).unwrap();
        let Err(Refusal::Failed(reason)) = run(&program, "service log") else {
            panic!("a program that is gone does not start");
        };
        assert!(reason.starts_with("failed to start the `synnax` command: "));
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
