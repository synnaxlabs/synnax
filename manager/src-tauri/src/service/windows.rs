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
use std::io::Read;
use std::os::windows::io::{FromRawHandle, OwnedHandle};
use std::path::{Path, PathBuf};

use windows::Win32::Foundation::{
    CloseHandle, ERROR_CANCELLED, ERROR_PIPE_LISTENING, ERROR_SERVICE_ALREADY_RUNNING,
    ERROR_SERVICE_DISABLED, HANDLE, HLOCAL, LocalFree, WAIT_OBJECT_0,
};
use windows::Win32::Security::Authorization::{
    ConvertSidToStringSidW, ConvertStringSecurityDescriptorToSecurityDescriptorW, SDDL_REVISION_1,
};
use windows::Win32::Security::{
    GetTokenInformation, PSECURITY_DESCRIPTOR, SECURITY_ATTRIBUTES, TOKEN_QUERY, TOKEN_USER,
    TokenUser,
};
use windows::Win32::Storage::FileSystem::{FILE_FLAG_FIRST_PIPE_INSTANCE, PIPE_ACCESS_INBOUND};
use windows::Win32::System::Pipes::{CreateNamedPipeW, PIPE_REJECT_REMOTE_CLIENTS, PIPE_TYPE_BYTE};
use windows::Win32::System::Services::{
    CloseServiceHandle, OpenSCManagerW, OpenServiceW, QUERY_SERVICE_CONFIGW, QueryServiceConfigW,
    QueryServiceStatusEx, SC_HANDLE, SC_MANAGER_CONNECT, SC_STATUS_PROCESS_INFO, SERVICE_DISABLED,
    SERVICE_QUERY_CONFIG, SERVICE_QUERY_STATUS, SERVICE_RUNNING, SERVICE_START,
    SERVICE_START_PENDING, SERVICE_STATUS_PROCESS, SERVICE_STOP_PENDING, StartServiceW,
};
use windows::Win32::System::Threading::{
    GetCurrentProcess, INFINITE, OpenProcessToken, WaitForSingleObject,
};
use windows::Win32::UI::Shell::{
    FOLDERID_ProgramData, KF_FLAG_DEFAULT, SEE_MASK_NOCLOSEPROCESS, SHELLEXECUTEINFOW,
    SHGetKnownFolderPath, ShellExecuteExW, ShellExecuteW,
};
use windows::Win32::UI::WindowsAndMessaging::{SW_HIDE, SW_SHOWNORMAL};
use windows::core::{HSTRING, PCWSTR, PWSTR, w};
use windows_registry::CURRENT_USER;

use super::{Refusal, read_answer};
use crate::snapshot::{Change, Observation, Report, Service};

const NAME: PCWSTR = w!("SynnaxCore");
/// The name of each pipe for an answer, before its ID.
const PIPE: &str = r"\\.\pipe\synnax-core-";
const ANSWER_SIZE: u32 = 4096;
/// The time between two looks for a process that opens the pipe, in milliseconds.
const PIPE_INTERVAL: u32 = 50;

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
pub fn change(change: Change, held: bool) -> Result<Vec<u8>, Refusal> {
    if change == Change::Start && !held {
        // SAFETY: The service has the right to start, and gets no arguments.
        return read_start(unsafe { StartServiceW(open(NAME, SERVICE_START)?.0, None) })
            .map(|()| Vec::new());
    }
    elevate(&command(change))
}

/// Returns the `synnax service` command that makes the change as an administrator.
fn command(change: Change) -> String {
    match change {
        Change::Start => "start".to_owned(),
        Change::Stop => "stop --hold".to_owned(),
        Change::Restart => "restart".to_owned(),
        Change::SetPort { port } => format!("set port {port}"),
        Change::Log => "log".to_owned(),
        Change::SupportFile => "support-file".to_owned(),
    }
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

/// Does a `synnax service` command as an administrator, which Windows asks for, and
/// returns the answer that the command sends through a pipe.
fn elevate(command: &str) -> Result<Vec<u8>, Refusal> {
    // The program of the Core has the name that its installer or its user gave it.
    let program = HSTRING::from(program(&open(NAME, SERVICE_QUERY_CONFIG)?)?);
    let id = format!("{:032x}", random()?);
    let mut pipe = open_pipe(&id)?;
    let arguments = HSTRING::from(format!("service {command} --answer {id}"));
    let mut info = SHELLEXECUTEINFOW {
        cbSize: size_of::<SHELLEXECUTEINFOW>() as u32,
        fMask: SEE_MASK_NOCLOSEPROCESS,
        lpVerb: w!("runas"),
        lpFile: PCWSTR(program.as_ptr()),
        lpParameters: PCWSTR(arguments.as_ptr()),
        // The Core is a console program, and its result comes through the pipe.
        nShow: SW_HIDE.0,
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
    // SAFETY: The process handle is open until the end of this function.
    let ends_within = |milliseconds| unsafe {
        WaitForSingleObject(info.hProcess, milliseconds) == WAIT_OBJECT_0
    };
    let answer = read_pipe(&mut pipe, || ends_within(PIPE_INTERVAL)).unwrap_or_else(|e| {
        eprintln!("failed to read the answer: {e}");
        Vec::new()
    });
    ends_within(INFINITE);
    // SAFETY: Nothing uses the handle after this.
    unsafe { CloseHandle(info.hProcess)? };
    read_answer(&answer)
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
            Err(e) if !last && e.raw_os_error() == Some(ERROR_PIPE_LISTENING.0.cast_signed()) => {}
            result => return result.map(|_| data),
        }
    }
}

fn random() -> Result<u128, Refusal> {
    Ok(windows::core::GUID::new()?.to_u128())
}

/// Makes the pipe with the given ID. Only this user, SYSTEM, and administrators can open
/// it, and only on this computer.
fn open_pipe(id: &str) -> Result<File, Refusal> {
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
            PIPE_ACCESS_INBOUND | FILE_FLAG_FIRST_PIPE_INSTANCE,
            PIPE_TYPE_BYTE | PIPE_REJECT_REMOTE_CLIENTS,
            1,
            0,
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

/// Returns the name of this computer.
pub fn host() -> String {
    std::env::var("COMPUTERNAME").unwrap_or_else(|_| "This computer".to_owned())
}

/// FileVault is a part of macOS.
pub fn is_file_vault_on() -> bool {
    false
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

#[cfg(test)]
mod tests {
    use std::io::Write;
    use std::time::Duration;

    use super::super::tests::contract;
    use super::*;

    #[test]
    fn asks_for_what_the_core_knows() {
        let contract = &contract()["windows"];
        assert_eq!(contract["pipe"], PIPE);
        let port = Change::SetPort { port: 9091 };
        let commands = [
            Change::Start,
            Change::Stop,
            Change::Restart,
            port,
            Change::Log,
            Change::SupportFile,
        ]
        .map(command);
        assert_eq!(contract["commands"], serde_json::json!(commands));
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
        let mut pipe = open_pipe(&id).unwrap();
        let name = format!("{PIPE}{id}");
        let mut command = std::fs::OpenOptions::new().write(true).open(&name).unwrap();
        command.write_all(b"no license\n").unwrap();
        drop(command);
        assert_eq!(read_pipe(&mut pipe, || true).unwrap(), b"no license\n");
    }

    #[test]
    fn reads_an_answer_that_is_larger_than_the_pipe() {
        let id = format!("{:032x}", random().unwrap());
        let mut pipe = open_pipe(&id).unwrap();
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
    fn does_not_wait_for_an_answer_that_never_came() {
        let mut pipe = open_pipe(&format!("{:032x}", random().unwrap())).unwrap();
        assert!(read_pipe(&mut pipe, || true).is_err());
    }
}
