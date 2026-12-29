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
use std::net::Shutdown;
use std::os::fd::OwnedFd;
use std::os::unix::net::UnixStream;
use std::path::{Path, PathBuf};
use std::process::{Command, Stdio};
use std::thread;
use std::time::Duration;

use security_framework::authorization::{Authorization, AuthorizationItemSetBuilder, Flags};
use security_framework_sys::authorization::errAuthorizationCanceled;

use super::{Answer, Content, FIND, Input, Refusal, older, open_content, read_answer};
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
pub fn change(change: &Change, held: bool, input: Input) -> Answer {
    let line = match way(change, held) {
        Way::Command(command) => return run(Path::new(PROGRAM), command, None),
        Way::Request(line) => line,
    };
    let timeout = answer_timeout(change);
    if *change == Change::Restart || (*change == Change::Start && !held) {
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
    let result = match change {
        Change::UseData { path, stop } => connect(&line, &authorization_form, timeout)
            .and_then(|socket| send_older(socket, Path::new(PROGRAM), path, *stop)),
        _ => request(&line, &authorization_form, content, timeout),
    };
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

fn way(change: &Change, held: bool) -> Way {
    Way::Request(match change {
        Change::Start if held => "start-held".to_owned(),
        Change::Start => "start".to_owned(),
        Change::Stop => "stop".to_owned(),
        Change::Restart => "restart".to_owned(),
        Change::Set(settings) => format!("set {settings}"),
        Change::Move => "move".to_owned(),
        Change::CancelMove => "move-cancel".to_owned(),
        Change::UseData { .. } => "use-data".to_owned(),
        Change::Log => return Way::Command("service log"),
        Change::SupportFile => return Way::Command("service support-file"),
        Change::Update { version, when_idle } => {
            format!("update{} {version}", when_idle_suffix(*when_idle))
        }
        Change::UpdateFile { when_idle } => {
            format!("update-file{}", when_idle_suffix(*when_idle))
        }
        Change::ResumeUpdate => "update-resume".to_owned(),
        Change::CancelUpdate => "update-cancel".to_owned(),
        Change::RetryUpdate => "update-retry".to_owned(),
        Change::GoBack => "undo".to_owned(),
        Change::Setup => "setup".to_owned(),
        Change::KeepPassword => "keep-password".to_owned(),
        Change::Uninstall => "uninstall".to_owned(),
    })
}

fn when_idle_suffix(when_idle: bool) -> &'static str {
    if when_idle { "-when-idle" } else { "" }
}

/// Returns how long the change can take. An update and a copy of older data have no limit:
/// the state folder shows each of their steps, and the connection ends with the process
/// that does them.
fn answer_timeout(change: &Change) -> Option<Duration> {
    match change {
        Change::Start
        | Change::Stop
        | Change::Restart
        | Change::Set(_)
        | Change::Move
        | Change::CancelMove
        | Change::Log
        | Change::SupportFile
        | Change::RetryUpdate
        | Change::Setup
        | Change::KeepPassword
        | Change::Uninstall => Some(ANSWER_TIMEOUT),
        Change::UseData { .. }
        | Change::Update { .. }
        | Change::UpdateFile { .. }
        | Change::ResumeUpdate
        | Change::CancelUpdate
        | Change::GoBack => None,
    }
}

/// Looks for the data of older Cores that a person started by hand, and returns it as
/// JSON. With a folder, it returns only what that folder holds.
pub fn find_data(folder: Option<&Path>) -> Answer {
    run(Path::new(PROGRAM), FIND, folder)
}

/// Does a `synnax` command, and returns the answer that the command sends through its
/// standard input, which is a socket.
fn run(program: &Path, command: &str, folder: Option<&Path>) -> Answer {
    let (mut socket, input) = UnixStream::pair()?;
    let mut process = Command::new(program)
        .args(command.split(' '))
        .args(["--answer", "-"])
        .args(folder)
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

/// Sends the start of a request to the control job, and returns the connection.
fn connect(
    line: &str,
    authorization: &[u8],
    timeout: Option<Duration>,
) -> Result<UnixStream, Refusal> {
    let mut socket = UnixStream::connect(SOCKET)
        .map_err(|e| Refusal::Failed(format!("the Core service does not answer: {e}")))?;
    socket.set_write_timeout(Some(SEND_TIMEOUT))?;
    socket.set_read_timeout(timeout)?;
    socket.write_all(&[line.as_bytes(), b"\n", authorization].concat())?;
    Ok(socket)
}

/// Sends a request to the control job, and returns its answer.
fn request(
    line: &str,
    authorization: &[u8],
    content: Option<Content>,
    timeout: Option<Duration>,
) -> Answer {
    let mut socket = connect(line, authorization, timeout)?;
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

/// Lets `program` write the data of an older Core to the connection with the control job,
/// and returns the answer. The control job can answer before it has all of the data.
fn send_older(mut socket: UnixStream, program: &Path, path: &str, stop: bool) -> Answer {
    // The control job can write to a slow disk, and it ends the connection when it fails.
    socket.set_write_timeout(None)?;
    let connection = socket.try_clone()?;
    let sender = older::start(
        program,
        path,
        stop,
        OwnedFd::from(socket.try_clone()?).into(),
    )?;
    let answer = thread::spawn(move || {
        let mut answer = Vec::new();
        socket.read_to_end(&mut answer).map(|_| answer)
    });
    let sent = older::wait(sender, || answer.is_finished());
    // The control job then removes what it has of the copy, and answers.
    if sent.is_err()
        && let Err(e) = connection.shutdown(Shutdown::Write)
    {
        // It closed the connection first.
        eprintln!("failed to end the data: {e}");
    }
    let answer = answer.join().expect("the thread only reads");
    sent?;
    read_answer(&answer?)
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
    open(&[target])
}

/// Shows the file or the folder at `path` in Finder, selected.
pub fn reveal(path: &Path) -> std::io::Result<()> {
    open(&["-R".as_ref(), path.as_os_str()])
}

/// Shows the config file at `path`. No editor with the rights of this user can open it.
pub fn show_settings(path: &Path) -> Result<(), Refusal> {
    Ok(reveal(path)?)
}

fn open(arguments: &[&OsStr]) -> std::io::Result<()> {
    let status = Command::new("/usr/bin/open").args(arguments).status()?;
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
            .map(|change| way(&change, false))
            .collect();
        ways.insert(1, way(&Change::Start, true));
        let (mut requests, mut commands) = (Vec::new(), Vec::new());
        for way in ways {
            match way {
                Way::Request(line) => requests.push(line),
                Way::Command(command) => commands.push(command),
            }
        }
        commands.extend([FIND, older::SEND]);
        assert_eq!(contract["requests"], serde_json::json!(requests));
        assert_eq!(contract["user_commands"], serde_json::json!(commands));
    }

    /// A `synnax` program that a script does. Its folder goes with it.
    struct Program(PathBuf);

    impl Program {
        fn new(name: &str, script: &str) -> Self {
            use std::os::unix::fs::PermissionsExt;

            let folder = std::env::temp_dir().join(format!("synnax-{name}-{}", std::process::id()));
            std::fs::create_dir_all(&folder).unwrap();
            let program = folder.join("synnax");
            std::fs::write(&program, format!("#!/bin/sh\n{script}\n")).unwrap();
            std::fs::set_permissions(&program, std::fs::Permissions::from_mode(0o700)).unwrap();
            Self(program)
        }
    }

    impl Drop for Program {
        fn drop(&mut self) {
            std::fs::remove_dir_all(self.0.parent().unwrap()).unwrap();
        }
    }

    #[test]
    fn reads_the_answer_of_a_command() {
        // The answer holds the arguments, one on each line.
        let program = Program::new(
            "run",
            "answer=$(printf '%s\\n' \"$@\")\nprintf 'ok %d\\n%s' ${#answer} \"$answer\" >&0",
        );
        let answer = run(&program.0, "service log", None).unwrap();
        assert_eq!(answer, b"service\nlog\n--answer\n-");
        let answer = run(&program.0, FIND, Some(Path::new("/my data"))).unwrap();
        assert_eq!(answer, b"service\nfind-data\n--answer\n-\n/my data");
        let missing = program.0.with_file_name("missing");
        let Err(Refusal::Failed(reason)) = run(&missing, "service log", None) else {
            panic!("a program that is gone does not start");
        };
        assert!(reason.starts_with("failed to start the `synnax` command: "));
    }

    /// Sends what `script` writes to a control job, which reads up to `limit` bytes and
    /// then gives `answer`. Returns what the job read, and what the person gets.
    fn send(name: &str, script: &str, limit: u64, answer: &'static [u8]) -> (Vec<u8>, Answer) {
        let program = Program::new(name, script);
        let (socket, mut job) = UnixStream::pair().unwrap();
        let job = thread::spawn(move || {
            let mut read = Vec::new();
            (&job).take(limit).read_to_end(&mut read).unwrap();
            job.write_all(answer).unwrap();
            read
        });
        let result = send_older(socket, &program.0, "/my data", true);
        (job.join().unwrap(), result)
    }

    #[test]
    fn sends_older_data_and_then_reads_the_answer() {
        // The job knows the end of the data from the data.
        let script = "printf '%s,' \"$@\"\nhead -c 3000000 /dev/zero";
        let want = b"service,send-data,--stop,/my data,";
        let size = want.len() as u64 + 3_000_000;
        let (read, answer) = send("send", script, size, b"ok\n");
        assert_eq!(answer.unwrap(), b"");
        assert_eq!(read.len() as u64, size);
        assert_eq!(&read[..want.len()], want);
    }

    #[test]
    fn says_why_nothing_could_read_the_older_data() {
        let script = "printf part\necho 'no right to open the folder' >&2\nexit 1";
        let (read, answer) = send("unread", script, u64::MAX, b"the data ends early\n");
        // The job sees the end of the data, so it does not wait for more.
        assert_eq!(read, b"part");
        let Err(Refusal::Failed(reason)) = answer else {
            panic!("{answer:?} is a failure");
        };
        assert_eq!(reason, "no right to open the folder");
    }

    #[test]
    fn ends_the_command_when_the_core_refuses_the_older_data() {
        // The command would wait for an older Core that does not stop.
        let started = std::time::Instant::now();
        let (_, answer) = send("refused", "exec sleep 60", 0, b"an update goes on\n");
        assert!(started.elapsed() < Duration::from_secs(30));
        let Err(Refusal::Failed(reason)) = answer else {
            panic!("{answer:?} is a failure");
        };
        assert_eq!(reason, "an update goes on");
        // The command that writes on ends by itself, and says nothing.
        let (_, answer) = send("full", "exec cat /dev/zero 2>&-", 10, b"no room\n");
        let Err(Refusal::Failed(reason)) = answer else {
            panic!("{answer:?} is a failure");
        };
        assert_eq!(reason, "no room");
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
