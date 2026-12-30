// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

use std::ffi::OsStr;
use std::fs::File;
use std::io::{Read, Write};
use std::os::windows::io::{AsRawHandle, FromRawHandle, OwnedHandle};
use std::os::windows::process::CommandExt;
use std::path::{Path, PathBuf};
use std::process::{Command, Stdio};

use windows::Wdk::System::SystemInformation::{NtQuerySystemInformation, SystemProcessInformation};
use windows::Win32::Foundation::{
    CloseHandle, ERROR_CANCELLED, ERROR_PIPE_LISTENING, ERROR_SERVICE_ALREADY_RUNNING,
    ERROR_SERVICE_DISABLED, HANDLE, HLOCAL, LocalFree, STATUS_INFO_LENGTH_MISMATCH, WAIT_TIMEOUT,
};
use windows::Win32::Security::Authorization::{
    ConvertSidToStringSidW, ConvertStringSecurityDescriptorToSecurityDescriptorW, SDDL_REVISION_1,
};
use windows::Win32::Security::{
    GetTokenInformation, PSECURITY_DESCRIPTOR, SECURITY_ATTRIBUTES, TOKEN_QUERY, TOKEN_USER,
    TokenUser,
};
use windows::Win32::Storage::FileSystem::{
    FILE_FLAG_FIRST_PIPE_INSTANCE, PIPE_ACCESS_DUPLEX, PIPE_ACCESS_INBOUND,
};
use windows::Win32::System::Pipes::{CreateNamedPipeW, PIPE_REJECT_REMOTE_CLIENTS, PIPE_TYPE_BYTE};
use windows::Win32::System::Services::{
    CloseServiceHandle, OpenSCManagerW, OpenServiceW, QUERY_SERVICE_CONFIGW, QueryServiceConfigW,
    QueryServiceStatusEx, SC_HANDLE, SC_MANAGER_CONNECT, SC_STATUS_PROCESS_INFO, SERVICE_DISABLED,
    SERVICE_QUERY_CONFIG, SERVICE_QUERY_STATUS, SERVICE_RUNNING, SERVICE_START,
    SERVICE_START_PENDING, SERVICE_STATUS_PROCESS, SERVICE_STOP_PENDING, StartServiceW,
};
use windows::Win32::System::SystemInformation::GetSystemDirectoryW;
use windows::Win32::System::Threading::{
    CREATE_NO_WINDOW, GetCurrentProcess, INFINITE, OpenProcessToken, WaitForSingleObject,
};
use windows::Win32::System::WindowsProgramming::SYSTEM_PROCESS_INFORMATION;
use windows::Win32::UI::Shell::{
    FOLDERID_ProgramData, KF_FLAG_DEFAULT, SEE_MASK_NOCLOSEPROCESS, SHELLEXECUTEINFOW,
    SHGetKnownFolderPath, ShellExecuteExW, ShellExecuteW,
};
use windows::Win32::UI::WindowsAndMessaging::{SHOW_WINDOW_CMD, SW_HIDE, SW_SHOWNORMAL};
use windows::core::{HSTRING, PCWSTR, PWSTR, w};
use windows_registry::CURRENT_USER;

use super::{Answer, Content, FIND, Input, Refusal, older, open_content, read_answer};
use crate::snapshot::{Change, Observation, Report, Service};

const NAME: PCWSTR = w!("SynnaxCore");
/// The name of each pipe for an answer, before its ID.
const PIPE: &str = r"\\.\pipe\synnax-core-";
const ANSWER_SIZE: u32 = 4096;
/// How much of the content waits in a pipe for the command.
const CONTENT_SIZE: u32 = 1 << 20;
/// The time between two looks for a command that opens the pipe, in milliseconds.
const OPEN_INTERVAL: u32 = 50;

/// Returns the text at `text`, which Windows made for the caller, and frees it.
///
/// # Safety
///
/// `text` must be a text that ends with a zero, from the local heap.
unsafe fn take_text(text: PWSTR) -> Result<String, Refusal> {
    let result = unsafe { text.to_string() };
    unsafe { LocalFree(Some(HLOCAL(text.0.cast()))) };
    Ok(result?)
}

pub fn state_dir() -> PathBuf {
    // SAFETY: Windows gives a new text, which this leaks once.
    let folder = unsafe {
        SHGetKnownFolderPath(&FOLDERID_ProgramData, KF_FLAG_DEFAULT, None)
            .ok()
            .and_then(|path| path.to_string().ok())
    };
    Path::new(folder.as_deref().unwrap_or(r"C:\ProgramData")).join(r"Synnax\state")
}

struct Handle(SC_HANDLE);

impl Drop for Handle {
    fn drop(&mut self) {
        // SAFETY: The handle is open, and nothing uses it after this.
        if let Err(e) = unsafe { CloseServiceHandle(self.0) } {
            eprintln!("failed to close a service handle: {e}");
        }
    }
}

fn open(name: PCWSTR, access: u32) -> windows::core::Result<Handle> {
    // SAFETY: Each name is a constant, and each handle closes with its owner.
    unsafe {
        let manager = Handle(OpenSCManagerW(None, None, SC_MANAGER_CONNECT)?);
        OpenServiceW(manager.0, name, access).map(Handle)
    }
}

/// Returns what Windows says about the service, and whether its process wrote `report`.
pub fn observe(report: Option<&Report>) -> Result<Observation, String> {
    let (status, disabled) = open(NAME, SERVICE_QUERY_STATUS | SERVICE_QUERY_CONFIG)
        .and_then(|service| Ok((status(&service)?, is_disabled(&service)?)))
        .map_err(|e| e.to_string())?;
    let service = match status.dwCurrentState {
        SERVICE_RUNNING => Service::Running,
        SERVICE_START_PENDING => Service::Starting,
        SERVICE_STOP_PENDING => Service::Stopping,
        _ => Service::Stopped,
    };
    let live = status.dwProcessId != 0
        && report.is_some_and(|report| report.process == status.dwProcessId);
    Ok(Observation {
        service,
        live,
        disabled: Some(disabled),
    })
}

fn status(service: &Handle) -> windows::core::Result<SERVICE_STATUS_PROCESS> {
    let mut buffer = [0; size_of::<SERVICE_STATUS_PROCESS>()];
    let mut needed = 0;
    // SAFETY: The buffer has the size of the status, which is plain numbers.
    unsafe {
        QueryServiceStatusEx(
            service.0,
            SC_STATUS_PROCESS_INFO,
            Some(&mut buffer),
            &raw mut needed,
        )?;
        Ok(buffer
            .as_ptr()
            .cast::<SERVICE_STATUS_PROCESS>()
            .read_unaligned())
    }
}

/// Returns when the process started, as the Core writes it, or None when it is gone. It
/// reads the list of all processes, because only an administrator can open the process of
/// an updater.
pub fn process_start(process: u32) -> windows::core::Result<Option<i64>> {
    // Each entry has the alignment of a pointer.
    let mut buffer = vec![0_u64; 1 << 16];
    loop {
        let mut size = size_of_val(buffer.as_slice()) as u32;
        // SAFETY: The buffer has the size that goes with it.
        let status = unsafe {
            NtQuerySystemInformation(
                SystemProcessInformation,
                buffer.as_mut_ptr().cast(),
                size,
                &raw mut size,
            )
        };
        if status != STATUS_INFO_LENGTH_MISMATCH {
            status.ok()?;
            break;
        }
        buffer = vec![0; 2 * buffer.len()];
    }
    let mut at = 0;
    loop {
        // SAFETY: Windows wrote an entry at each offset that it gives.
        let entry = unsafe {
            &*buffer
                .as_ptr()
                .byte_add(at)
                .cast::<SYSTEM_PROCESS_INFORMATION>()
        };
        if entry.UniqueProcessId.0 as usize == process as usize {
            return Ok(Some(started(&entry.Reserved1)));
        }
        if entry.NextEntryOffset == 0 {
            return Ok(None);
        }
        at += entry.NextEntryOffset as usize;
    }
}

/// Returns when a process started, in nanoseconds since 1970, from the part of its entry
/// that the documentation of Windows leaves out. The Core reads the same field.
fn started(entry: &[u8; 48]) -> i64 {
    /// 1970 as Windows counts it, in units of 100 ns since 1601.
    const EPOCH: i64 = 116_444_736_000_000_000;
    let mut created = [0; 8];
    created.copy_from_slice(&entry[24..32]);
    (i64::from_le_bytes(created) - EPOCH) * 100
}

/// Gives `read` the configuration of the service, which only an administrator can change.
fn config<T>(
    service: &Handle,
    read: impl FnOnce(&QUERY_SERVICE_CONFIGW) -> T,
) -> windows::core::Result<T> {
    // The largest answer that Windows gives, with the alignment of the pointers in it.
    let mut buffer = [0_u64; 1024];
    let config = buffer.as_mut_ptr().cast::<QUERY_SERVICE_CONFIGW>();
    let mut needed = 0;
    // SAFETY: The buffer has the alignment and the size for the answer.
    unsafe {
        QueryServiceConfigW(
            service.0,
            Some(config),
            size_of_val(&buffer) as u32,
            &raw mut needed,
        )?;
        Ok(read(&*config))
    }
}

fn is_disabled(service: &Handle) -> windows::core::Result<bool> {
    config(service, |config| config.dwStartType == SERVICE_DISABLED)
}

/// Returns the path of the program that the service starts.
fn program(service: &Handle) -> Result<String, Refusal> {
    // SAFETY: Windows wrote the text, which lives as long as the configuration.
    let command = config(service, |config| unsafe {
        config.lpBinaryPathName.to_string()
    })??;
    Ok(program_of(&command).to_owned())
}

/// Returns the program in the command of a service, which quotes a path with spaces.
fn program_of(command: &str) -> &str {
    let (rest, end) = match command.strip_prefix('"') {
        Some(rest) => (rest, '"'),
        None => (command, ' '),
    };
    rest.split_once(end).map_or(rest, |(program, _)| program)
}

/// Makes the change, and returns the data that the Core answers. It blocks until the
/// change is done, and asks for an administrator first when the change needs one.
pub fn change(change: &Change, held: bool, input: Input) -> Answer {
    if *change == Change::Start && !held {
        // SAFETY: The service has the right to start, and gets no arguments.
        return read_start(unsafe { StartServiceW(open(NAME, SERVICE_START)?.0, None) })
            .map(|()| Vec::new());
    }
    if let Change::UseData { path, stop } = change {
        return use_data(&command(change), path, *stop);
    }
    let start = if needs_administrator(change) {
        // The Core is a console program, and its result comes through the pipe.
        |program: &str, arguments: &str| elevate(program, arguments, SW_HIDE)
    } else {
        |program: &str, arguments: &str| start(program, arguments, None)
    };
    run(start, &command(change), open_content(change, input)?)
}

/// Returns whether Windows asks for an administrator before the change.
fn needs_administrator(change: &Change) -> bool {
    !matches!(change, Change::Restart | Change::Log | Change::SupportFile)
}

/// Returns the `synnax` command that makes the change.
fn command(change: &Change) -> String {
    match change {
        Change::Start => "service start".to_owned(),
        Change::Stop => "service stop --hold".to_owned(),
        Change::Restart => "service restart".to_owned(),
        Change::Set(settings) => format!("service set {settings}"),
        Change::Move => "service move".to_owned(),
        Change::CancelMove => "service move --cancel".to_owned(),
        Change::UseData { .. } => "service use-data".to_owned(),
        Change::Log => "service log".to_owned(),
        Change::SupportFile => "service support-file".to_owned(),
        Change::Update { version, when_idle } => {
            format!("update {version}{}", when_idle_flag(*when_idle))
        }
        // The pipe of the answer also carries the file, the folder of a move, and the
        // password of a setup.
        Change::UpdateFile { when_idle } => {
            format!("update --file -{}", when_idle_flag(*when_idle))
        }
        Change::ResumeUpdate => "update resume".to_owned(),
        Change::CancelUpdate => "update cancel".to_owned(),
        Change::RetryUpdate => "update retry".to_owned(),
        // The window asked what the command would ask.
        Change::GoBack => "update undo --yes".to_owned(),
        Change::Setup => "service setup".to_owned(),
        Change::KeepPassword => "service keep-password".to_owned(),
    }
}

fn when_idle_flag(when_idle: bool) -> &'static str {
    if when_idle { " --when-idle" } else { "" }
}

/// Returns what the answer of Windows to a start means. After an error, Windows can start
/// the service before the user does, and then refuses the second start.
fn read_start(answer: windows::core::Result<()>) -> Result<(), Refusal> {
    match answer {
        Err(e) if e.code() == ERROR_SERVICE_ALREADY_RUNNING.to_hresult() => Ok(()),
        // A hold also disables the service, but then the tool does not ask Windows.
        Err(e) if e.code() == ERROR_SERVICE_DISABLED.to_hresult() => Err(Refusal::Failed(
            "the Core is turned off in Windows Services, where an administrator can turn it on"
                .into(),
        )),
        answer => Ok(answer?),
    }
}

/// Looks for the data of older Cores that a person started by hand, and returns it as
/// JSON. With a folder, it returns only what that folder holds.
pub fn find_data(folder: Option<&Path>) -> Answer {
    run(
        |program, arguments| start(program, arguments, folder),
        FIND,
        None,
    )
}

/// Lets the Core use the data of an older one: a command as an administrator reads what
/// another one sends with the rights of this user.
fn use_data(command: &str, path: &str, stop: bool) -> Answer {
    let program = program(&open(NAME, SERVICE_QUERY_CONFIG)?)?;
    let id = format!("{:032x}", random()?);
    let pipe = open_pipe(&id, true)?;
    let process = elevate(&program, &format!("{command} --answer {id}"), SW_HIDE)?;
    send_older(pipe, &process, Path::new(&program), path, stop)
}

/// Lets `program` write the data of an older Core to the pipe, once `receiver` opened it,
/// and returns the answer. The receiver can answer before it has all of the data.
fn send_older(
    mut pipe: File,
    receiver: &OwnedHandle,
    program: &Path,
    path: &str,
    stop: bool,
) -> Answer {
    let receiver = HANDLE(receiver.as_raw_handle());
    if waits_for_open(&mut pipe, receiver) {
        let sender = older::start(program, path, stop, pipe.try_clone()?.into())?;
        if let Err(refusal) = older::wait(sender, || ends_within(receiver, 0)) {
            // The receiver sees the end of the pipe, and removes what it has of the copy.
            drop(pipe);
            ends_within(receiver, INFINITE);
            return Err(refusal);
        }
    }
    read_result(&mut pipe, receiver)
}

/// Waits until the process opens the pipe. Returns false when the process closed it again
/// or ended by then. The pipe can still hold its answer.
fn waits_for_open(pipe: &mut File, process: HANDLE) -> bool {
    // A write of nothing fails while no process has the pipe open.
    while let Err(e) = pipe.write(&[]) {
        if !is_listening(&e) || ends_within(process, OPEN_INTERVAL) {
            return false;
        }
    }
    true
}

/// Does a `synnax` command, whose process comes from `start`, and returns the answer that
/// the command sends through a pipe. The same pipe gives it the content.
fn run(
    start: impl FnOnce(&str, &str) -> Result<OwnedHandle, Refusal>,
    command: &str,
    content: Option<Content>,
) -> Answer {
    // The program of the Core has the name that its installer or its user gave it.
    let program = program(&open(NAME, SERVICE_QUERY_CONFIG)?)?;
    let id = format!("{:032x}", random()?);
    let mut pipe = open_pipe(&id, content.is_some())?;
    let process = start(&program, &format!("{command} --answer {id}"))?;
    let handle = HANDLE(process.as_raw_handle());
    // The command can refuse before it reads the content, and its answer says why.
    if let Some(content) = content
        && let Err(e) = send(&mut pipe, handle, content)
    {
        eprintln!("failed to send the content: {e}");
    }
    read_result(&mut pipe, handle)
}

/// Reads the answer that the process writes to the pipe, and waits for its end.
fn read_result(pipe: &mut File, process: HANDLE) -> Answer {
    let answer = read_pipe(pipe, || ends_within(process, OPEN_INTERVAL)).unwrap_or_else(|e| {
        eprintln!("failed to read the answer: {e}");
        Vec::new()
    });
    ends_within(process, INFINITE);
    read_answer(&answer)
}

/// Starts a program with the rights of this user. `folder` is its last argument.
fn start(program: &str, arguments: &str, folder: Option<&Path>) -> Result<OwnedHandle, Refusal> {
    let process = Command::new(program)
        .raw_arg(arguments)
        .args(folder)
        .stdin(Stdio::null())
        .stdout(Stdio::null())
        .stderr(Stdio::null())
        // The Core is a console program, and its result comes through the pipe.
        .creation_flags(CREATE_NO_WINDOW.0)
        .spawn()
        .map_err(|e| Refusal::Failed(format!("failed to start {program}: {e}")))?;
    Ok(process.into())
}

/// Starts a program as an administrator, which Windows asks for. `show` tells how its
/// window opens.
fn elevate(program: &str, arguments: &str, show: SHOW_WINDOW_CMD) -> Result<OwnedHandle, Refusal> {
    let program = HSTRING::from(program);
    let arguments = HSTRING::from(arguments);
    let mut info = SHELLEXECUTEINFOW {
        cbSize: size_of::<SHELLEXECUTEINFOW>() as u32,
        fMask: SEE_MASK_NOCLOSEPROCESS,
        lpVerb: w!("runas"),
        lpFile: PCWSTR(program.as_ptr()),
        lpParameters: PCWSTR(arguments.as_ptr()),
        nShow: show.0,
        ..Default::default()
    };
    // SAFETY: The texts live until after the call.
    unsafe { ShellExecuteExW(&raw mut info) }.map_err(|e| {
        if e.code() == ERROR_CANCELLED.to_hresult() {
            Refusal::Declined
        } else {
            e.into()
        }
    })?;
    // SAFETY: Windows gave the handle to this function, which gives it to its caller.
    Ok(unsafe { OwnedHandle::from_raw_handle(info.hProcess.0) })
}

/// Waits for the end of the process, and returns whether it came in time.
fn ends_within(process: HANDLE, milliseconds: u32) -> bool {
    // SAFETY: The caller closes the handle after this.
    unsafe { WaitForSingleObject(process, milliseconds) != WAIT_TIMEOUT }
}

/// Reads all that a process writes to the pipe. `ended` waits a moment for the end of the
/// process, and returns whether it came. The process waits while the pipe is full, so
/// the read must start before the process ends.
fn read_pipe(pipe: &mut File, ended: impl Fn() -> bool) -> std::io::Result<Vec<u8>> {
    let mut data = Vec::new();
    loop {
        let last = ended();
        match pipe.read_to_end(&mut data) {
            // The process did not open the pipe yet.
            Err(e) if !last && is_listening(&e) => {}
            result => return result.map(|_| data),
        }
    }
}

/// Returns whether the error says that no process opened the pipe yet.
fn is_listening(error: &std::io::Error) -> bool {
    error.raw_os_error() == Some(ERROR_PIPE_LISTENING.0.cast_signed())
}

/// Sends the content once the command opens the pipe, unless the command ends first.
fn send(pipe: &mut File, command: HANDLE, content: Content) -> std::io::Result<()> {
    while let Err(e) = pipe.write_all(&content.size) {
        if !is_listening(&e) {
            return Err(e);
        }
        if ends_within(command, OPEN_INTERVAL) {
            return Ok(());
        }
    }
    content.send(pipe)
}

fn random() -> Result<u128, Refusal> {
    Ok(windows::core::GUID::new()?.to_u128())
}

/// Makes the pipe with the given ID. Only this user, SYSTEM, and administrators can open
/// it, and only on this computer. This tool can write to it only when it `sends` a content.
fn open_pipe(id: &str, sends: bool) -> Result<File, Refusal> {
    let (access_mode, size) = if sends {
        (PIPE_ACCESS_DUPLEX, CONTENT_SIZE)
    } else {
        (PIPE_ACCESS_INBOUND, 0)
    };
    let access = HSTRING::from(format!("D:P(A;;GA;;;{})(A;;GA;;;SY)(A;;GA;;;BA)", user()?));
    let name = HSTRING::from(format!("{PIPE}{id}"));
    let mut descriptor = PSECURITY_DESCRIPTOR::default();
    // SAFETY: The texts and the descriptor live until after the calls, and the file owns
    // the handle.
    unsafe {
        ConvertStringSecurityDescriptorToSecurityDescriptorW(
            &access,
            SDDL_REVISION_1,
            &raw mut descriptor,
            None,
        )?;
        let attributes = SECURITY_ATTRIBUTES {
            nLength: size_of::<SECURITY_ATTRIBUTES>() as u32,
            lpSecurityDescriptor: descriptor.0,
            bInheritHandle: false.into(),
        };
        let pipe = CreateNamedPipeW(
            &name,
            access_mode | FILE_FLAG_FIRST_PIPE_INSTANCE,
            PIPE_TYPE_BYTE | PIPE_REJECT_REMOTE_CLIENTS,
            1,
            size,
            ANSWER_SIZE,
            0,
            Some(&raw const attributes),
        );
        let error = windows::core::Error::from_thread();
        LocalFree(Some(HLOCAL(descriptor.0)));
        if pipe.is_invalid() {
            return Err(error.into());
        }
        Ok(OwnedHandle::from_raw_handle(pipe.0).into())
    }
}

/// Returns the security ID of the user of this process, as text.
fn user() -> Result<String, Refusal> {
    let mut token = HANDLE::default();
    // Holds a TOKEN_USER and its security ID, which has at most 68 bytes.
    let mut buffer = [0_u64; 16];
    let mut size = 0;
    let mut text = PWSTR::null();
    // SAFETY: The buffer has the alignment and the size for the answer, and the ID in it
    // lives as long as the buffer.
    unsafe {
        OpenProcessToken(GetCurrentProcess(), TOKEN_QUERY, &raw mut token)?;
        let result = GetTokenInformation(
            token,
            TokenUser,
            Some(buffer.as_mut_ptr().cast()),
            size_of_val(&buffer) as u32,
            &raw mut size,
        );
        CloseHandle(token)?;
        result?;
        let user = &*buffer.as_ptr().cast::<TOKEN_USER>();
        ConvertSidToStringSidW(user.User.Sid, &raw mut text)?;
        take_text(text)
    }
}

/// FileVault is a part of macOS.
pub fn is_file_vault_on() -> bool {
    false
}

/// The rules that let other computers reach the Core, as `synnax service set` names them.
const FIREWALL_RULES: [&str; 2] = [
    "Synnax Core (private and domain networks)",
    "Synnax Core (public networks, same subnet)",
];

/// Returns whether Windows Firewall has each rule of the Core.
pub fn is_firewall_open() -> Option<bool> {
    let mut open = true;
    for name in FIREWALL_RULES {
        open &= has_firewall_rule(name)
            .inspect_err(|e| eprintln!("failed to look for a firewall rule: {e}"))
            .ok()?;
    }
    Some(open)
}

/// Returns whether Windows Firewall has a rule for incoming connections with the name.
/// Windows answers in the language of the user, and only the exit code tells.
fn has_firewall_rule(name: &str) -> std::io::Result<bool> {
    let status = Command::new(system_program("netsh.exe"))
        .args(["advfirewall", "firewall", "show", "rule"])
        .arg(format!("name={name}"))
        .arg("dir=in")
        .stdout(Stdio::null())
        .stderr(Stdio::null())
        .creation_flags(CREATE_NO_WINDOW.0)
        .status()?;
    Ok(status.success())
}

/// Returns the path of a program of Windows. Windows gives the folder, so no other
/// program with the name can start instead.
fn system_program(name: &str) -> PathBuf {
    let mut folder = [0; 260];
    // SAFETY: Windows writes no more than the length of the buffer.
    let length = unsafe { GetSystemDirectoryW(Some(&mut folder)) } as usize;
    let folder = String::from_utf16_lossy(folder.get(..length).unwrap_or_default());
    Path::new(&folder).join(name)
}

/// Returns whether the user has a light taskbar.
pub fn is_taskbar_light() -> bool {
    CURRENT_USER
        .open(r"Software\Microsoft\Windows\CurrentVersion\Themes\Personalize")
        .and_then(|key| key.get_u32("SystemUsesLightTheme"))
        .is_ok_and(|value| value == 1)
}

/// Opens an address or a file in the program that the user has for it.
pub fn show(target: &OsStr) -> std::io::Result<()> {
    let target = HSTRING::from(target);
    // SAFETY: The text lives until after the call. The result is an error up to 32.
    let result = unsafe { ShellExecuteW(None, w!("open"), &target, None, None, SW_SHOWNORMAL) };
    if result.0 as usize > 32 {
        Ok(())
    } else {
        Err(std::io::Error::last_os_error())
    }
}

/// Shows the file or the folder at `path` in File Explorer, selected.
pub fn reveal(path: &Path) -> std::io::Result<()> {
    // File Explorer is one folder above the other programs. It takes the quotes only
    // after the comma, and its exit code tells nothing.
    Command::new(system_program(r"..\explorer.exe"))
        .raw_arg(format!("/select,\"{}\"", path.display()))
        .spawn()?;
    Ok(())
}

/// Opens the config file at `path` in Notepad as an administrator, because its folder
/// is closed to each other user.
pub fn show_settings(path: &Path) -> Result<(), Refusal> {
    let notepad = system_program("notepad.exe");
    let file = format!("\"{}\"", path.display());
    elevate(&notepad.to_string_lossy(), &file, SW_SHOWNORMAL)?;
    Ok(())
}

#[cfg(test)]
mod tests {
    use std::time::Duration;

    use super::super::testutil::{changes, contract};
    use super::*;

    #[test]
    fn asks_for_what_the_core_knows() {
        let contract = &contract()["windows"];
        assert_eq!(contract["state_folder"], state_dir().to_str().unwrap());
        assert_eq!(contract["pipe"], PIPE);
        let reads = [FIND.to_owned(), older::SEND.to_owned()];
        let commands: Vec<_> = changes().iter().map(command).chain(reads.clone()).collect();
        assert_eq!(contract["commands"], serde_json::json!(commands));
        let user_commands: Vec<_> = changes()
            .iter()
            // Windows starts the service for this tool with no command.
            .filter(|change| **change != Change::Start && !needs_administrator(change))
            .map(command)
            .chain(reads)
            .collect();
        assert_eq!(contract["user_commands"], serde_json::json!(user_commands));
    }

    #[test]
    fn starts_a_program_with_the_rights_of_the_user() {
        let id = format!("{:032x}", random().unwrap());
        let mut pipe = open_pipe(&id, false).unwrap();
        let program = std::env::var("ComSpec").unwrap();
        let process = start(&program, &format!("/c echo ok>{PIPE}{id}"), None).unwrap();
        let handle = HANDLE(process.as_raw_handle());
        let answer = read_pipe(&mut pipe, || ends_within(handle, OPEN_INTERVAL)).unwrap();
        assert_eq!(answer, b"ok\r\n");
        assert!(ends_within(handle, INFINITE));
        let Err(Refusal::Failed(reason)) = start(r"C:\missing\synnax.exe", "", None) else {
            panic!("a program that is not there does not start");
        };
        assert!(reason.starts_with(r"failed to start C:\missing\synnax.exe: "));
    }

    #[test]
    fn says_that_the_service_is_turned_off() {
        let answer = read_start(Err(ERROR_SERVICE_DISABLED.to_hresult().into()));
        let Err(Refusal::Failed(reason)) = answer else {
            panic!("{answer:?} is a failure");
        };
        assert_eq!(
            reason,
            "the Core is turned off in Windows Services, where an administrator can turn it on"
        );
    }

    #[test]
    fn looks_for_the_firewall_rules_that_the_core_makes() {
        let rules = &contract()["windows"]["firewall_rules"];
        assert_eq!(*rules, serde_json::json!(FIREWALL_RULES));
        let name = format!("Synnax spec {:032x}", random().unwrap());
        assert!(!has_firewall_rule(&name).unwrap());
        // Each Windows computer has a rule. The word "all" stands for any.
        assert!(has_firewall_rule("all").unwrap());
        assert!(is_firewall_open().is_some());
    }

    #[test]
    fn accepts_a_service_that_already_starts() {
        let answer = read_start(Err(ERROR_SERVICE_ALREADY_RUNNING.to_hresult().into()));
        assert!(answer.is_ok(), "{answer:?} is a success");
    }

    #[test]
    fn finds_the_program_in_the_command_of_a_service() {
        for (command, want) in [
            (
                r#""C:\Program Files\Synnax\synnax-server.exe""#,
                r"C:\Program Files\Synnax\synnax-server.exe",
            ),
            (
                r#""C:\My Tools\synnax-v0.63.0-windows.exe" service run"#,
                r"C:\My Tools\synnax-v0.63.0-windows.exe",
            ),
            (
                r"C:\synnax\synnax-v0.63.0-windows.exe",
                r"C:\synnax\synnax-v0.63.0-windows.exe",
            ),
            (r"C:\synnax\core.exe service run", r"C:\synnax\core.exe"),
        ] {
            assert_eq!(program_of(command), want);
        }
    }

    #[test]
    fn asks_windows_for_the_program_of_a_service() {
        // Each Windows computer has this service, whose command has arguments.
        let service = open(w!("EventLog"), SERVICE_QUERY_CONFIG).unwrap();
        let program = program(&service).unwrap().to_lowercase();
        assert!(program.ends_with(r"\system32\svchost.exe"), "{program}");
    }

    #[test]
    fn reads_an_answer_that_came_before() {
        let id = format!("{:032x}", random().unwrap());
        let mut pipe = open_pipe(&id, false).unwrap();
        let name = format!("{PIPE}{id}");
        let mut command = std::fs::OpenOptions::new().write(true).open(&name).unwrap();
        command.write_all(b"no license\n").unwrap();
        drop(command);
        assert_eq!(read_pipe(&mut pipe, || true).unwrap(), b"no license\n");
        // A command cannot read from a tool that sends nothing.
        let id = format!("{:032x}", random().unwrap());
        let _pipe = open_pipe(&id, false).unwrap();
        assert!(File::open(format!("{PIPE}{id}")).is_err());
    }

    fn content(data: &[u8]) -> Content {
        Content::new(std::io::Cursor::new(data.to_vec()), data.len() as u64)
    }

    #[test]
    fn sends_a_file_and_then_reads_the_answer() {
        let id = format!("{:032x}", random().unwrap());
        let mut pipe = open_pipe(&id, true).unwrap();
        let data: Vec<u8> = (0..3 << 20).map(|i: u32| (i % 251) as u8).collect();
        let want = data.clone();
        let command = std::thread::spawn(move || {
            // The command opens the pipe a while after its start.
            std::thread::sleep(Duration::from_millis(200));
            let mut pipe = std::fs::OpenOptions::new()
                .read(true)
                .write(true)
                .open(format!("{PIPE}{id}"))
                .unwrap();
            let mut size = [0; 8];
            pipe.read_exact(&mut size).unwrap();
            let mut read = vec![0; usize::try_from(u64::from_be_bytes(size)).unwrap()];
            pipe.read_exact(&mut read).unwrap();
            pipe.write_all(b"ok\n").unwrap();
            read
        });
        // SAFETY: This process does not end while it tests.
        let process = unsafe { GetCurrentProcess() };
        send(&mut pipe, process, content(&data)).unwrap();
        assert!(command.join().unwrap() == want);
        assert_eq!(read_pipe(&mut pipe, || true).unwrap(), b"ok\n");
    }

    /// A folder with a `synnax` program that a batch file does.
    struct Program(PathBuf);

    impl Program {
        fn new(script: &str) -> Self {
            let folder = std::env::temp_dir().join(format!("synnax-{:032x}", random().unwrap()));
            std::fs::create_dir(&folder).unwrap();
            let script = script.replace('\n', "\r\n");
            std::fs::write(
                folder.join("synnax.bat"),
                format!("@echo off\r\n{script}\r\n"),
            )
            .unwrap();
            Self(folder)
        }

        fn path(&self) -> PathBuf {
            self.0.join("synnax.bat")
        }
    }

    impl Drop for Program {
        fn drop(&mut self) {
            std::fs::remove_dir_all(&self.0).unwrap();
        }
    }

    /// Sends what `script` writes to a receiver, a PowerShell script that has the pipe in
    /// `$pipe`. Returns what the person gets.
    fn send_to(receiver: &str, script: &str) -> Answer {
        let id = format!("{:032x}", random().unwrap());
        let pipe = open_pipe(&id, true).unwrap();
        let open = format!(
            "$pipe = [IO.Pipes.NamedPipeClientStream]::new('.', 'synnax-core-{id}'); $pipe.Connect(); \
             function Answer($text) {{ $line = [Text.Encoding]::ASCII.GetBytes($text + \"`n\"); \
             $pipe.Write($line, 0, $line.Length); $pipe.Flush() }}; {receiver}"
        );
        let receiver = Command::new("powershell.exe")
            .args(["-NoProfile", "-NonInteractive", "-Command", &open])
            .spawn()
            .unwrap();
        let program = Program::new(script);
        send_older(pipe, &receiver.into(), &program.path(), r"C:\my data", true)
    }

    #[test]
    fn sends_older_data_and_then_reads_the_answer() {
        // The receiver answers with what the command got as its arguments.
        let receiver = "$text = ''; while (-not $text.EndsWith(\"`n\")) { $text += [char]$pipe.ReadByte() }; \
                        Answer ('ok ' + ($text.Trim().Length + 1) + \"`n\" + $text.Trim())";
        let answer = send_to(receiver, "echo %*").unwrap();
        let answer = String::from_utf8(answer).unwrap();
        assert_eq!(answer.trim(), r#"service send-data --stop "C:\my data""#);
    }

    #[test]
    fn says_why_nothing_could_read_the_older_data() {
        // The receiver ends once the pipe does.
        let receiver = "while ($pipe.ReadByte() -ge 0) {}";
        let answer = send_to(
            receiver,
            "echo part\necho no right to open the folder>&2\nexit 1",
        );
        let Err(Refusal::Failed(reason)) = answer else {
            panic!("{answer:?} is a failure");
        };
        assert_eq!(reason, "no right to open the folder");
    }

    #[test]
    fn ends_the_command_when_the_core_refuses_the_older_data() {
        // The command would wait for an older Core that does not stop.
        let started = std::time::Instant::now();
        let answer = send_to("Answer 'an update goes on'", ":wait\ngoto wait");
        assert!(started.elapsed() < Duration::from_secs(50));
        let Err(Refusal::Failed(reason)) = answer else {
            panic!("{answer:?} is a failure");
        };
        assert_eq!(reason, "an update goes on");
    }

    #[test]
    fn does_not_send_older_data_to_a_command_that_ended() {
        for (said, want) in [
            (None, "the Core service gave no answer"),
            // The command can refuse and close the pipe before the tool looks at it.
            (Some("an update goes on\n"), "an update goes on"),
        ] {
            let id = format!("{:032x}", random().unwrap());
            let pipe = open_pipe(&id, true).unwrap();
            if let Some(said) = said {
                let mut command = std::fs::OpenOptions::new()
                    .write(true)
                    .open(format!("{PIPE}{id}"))
                    .unwrap();
                command.write_all(said.as_bytes()).unwrap();
            }
            let receiver = Command::new("cmd.exe")
                .args(["/c", "exit"])
                .spawn()
                .unwrap();
            let missing = Path::new(r"C:\missing\synnax.exe");
            let answer = send_older(pipe, &receiver.into(), missing, r"C:\data", false);
            let Err(Refusal::Failed(reason)) = answer else {
                panic!("{answer:?} is a failure");
            };
            assert_eq!(reason, want);
        }
    }

    #[test]
    fn does_not_wait_for_a_command_that_ended() {
        let mut pipe = open_pipe(&format!("{:032x}", random().unwrap()), true).unwrap();
        let mut command = std::process::Command::new("cmd.exe")
            .args(["/c", "exit"])
            .spawn()
            .unwrap();
        command.wait().unwrap();
        send(
            &mut pipe,
            HANDLE(command.as_raw_handle()),
            content(b"a Core"),
        )
        .unwrap();
        assert!(read_pipe(&mut pipe, || true).is_err());
    }

    #[test]
    fn reads_an_answer_that_is_larger_than_the_pipe() {
        let id = format!("{:032x}", random().unwrap());
        let mut pipe = open_pipe(&id, false).unwrap();
        let data = vec![b'a'; 1 << 20];
        let process = std::thread::spawn({
            let data = data.clone();
            move || {
                std::thread::sleep(Duration::from_millis(50));
                let name = format!("{PIPE}{id}");
                let mut command = std::fs::OpenOptions::new().write(true).open(name).unwrap();
                command.write_all(&data).unwrap();
            }
        });
        let ended = || {
            std::thread::sleep(Duration::from_millis(1));
            process.is_finished()
        };
        assert!(read_pipe(&mut pipe, ended).unwrap() == data);
    }

    #[test]
    fn reads_when_a_process_started() {
        let started = process_start(std::process::id()).unwrap().unwrap();
        let now = std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .unwrap()
            .as_nanos() as i64;
        let hour = 3_600_000_000_000;
        assert!(started > now - hour && started <= now, "{started} {now}");
        // The process with ID 4 is Windows itself.
        assert!(process_start(4).unwrap().is_some());
        // The ID of a process is a multiple of 4.
        assert_eq!(process_start(99_999_999).unwrap(), None);
    }

    #[test]
    fn does_not_wait_for_an_answer_that_never_came() {
        let mut pipe = open_pipe(&format!("{:032x}", random().unwrap()), false).unwrap();
        assert!(read_pipe(&mut pipe, || true).is_err());
    }
}
