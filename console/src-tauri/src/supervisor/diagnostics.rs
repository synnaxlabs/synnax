// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//! Reads what a person needs to find out why the embedded Core misbehaves: the size of
//! its data, the end of its log, and an archive of all of it for support.

use std::fs::File;
use std::io::{self, Read, Seek, SeekFrom, Write};
use std::path::Path;

use desktop::failure::on_file;
use serde::Serialize;
use zip::write::SimpleFileOptions;

use super::{History, Status};

/// The name of the Core log inside the log directory.
const LOG: &str = "core.log";

/// The most bytes [`log_tail`] reads from the end of the log.
const TAIL_BYTES: u64 = 64 * 1024;

/// Returns the total size in bytes of the files under `dir`, or zero when it is absent.
pub fn dir_size(dir: &Path) -> io::Result<u64> {
    let Some(entries) = unless_removed(std::fs::read_dir(dir)).map_err(on_file("read", dir))?
    else {
        return Ok(0);
    };
    let mut size = 0;
    for entry in entries {
        let entry = entry.map_err(on_file("read", dir))?;
        let meta = unless_removed(entry.metadata()).map_err(on_file("read", &entry.path()))?;
        let Some(meta) = meta else {
            continue;
        };
        size += if meta.is_dir() {
            dir_size(&entry.path())?
        } else {
            meta.len()
        };
    }
    Ok(size)
}

/// Returns the last whole lines of the Core log, or an empty string when it is absent.
pub fn log_tail(log_dir: &Path) -> io::Result<String> {
    let path = log_dir.join(LOG);
    let Some(file) = unless_removed(File::open(&path)).map_err(on_file("read", &path))? else {
        return Ok(String::new());
    };
    let (start, bytes) = read_tail(file).map_err(on_file("read", &path))?;
    let text = String::from_utf8_lossy(&bytes);
    // A read that starts inside the file most likely starts inside a line.
    let whole = match (start, text.find('\n')) {
        (0, _) | (_, None) => &text[..],
        (_, Some(i)) => &text[i + 1..],
    };
    Ok(whole.to_string())
}

/// Returns the last [`TAIL_BYTES`] of the file and where they start.
fn read_tail(mut file: File) -> io::Result<(u64, Vec<u8>)> {
    let start = file.metadata()?.len().saturating_sub(TAIL_BYTES);
    file.seek(SeekFrom::Start(start))?;
    let mut bytes = Vec::new();
    file.read_to_end(&mut bytes)?;
    Ok((start, bytes))
}

/// The summary at the head of a diagnostics archive.
#[derive(Serialize)]
#[serde(rename_all = "camelCase")]
struct Summary<'a> {
    version: &'a str,
    /// Joins the archive to what this install reported to analytics. None when the
    /// launch could not record the install.
    install_id: Option<&'a str>,
    os: &'static str,
    arch: &'static str,
    state: serde_json::Value,
    history: &'a History,
    data_size: u64,
}

/// Writes a zip archive to `dest` with a summary and every file of the log directory.
/// The archive never holds the launch password.
pub fn export(
    dest: &Path,
    version: &str,
    install_id: Option<&str>,
    status: &Status,
    history: &History,
    data_dir: &Path,
    log_dir: &Path,
) -> io::Result<()> {
    let mut state = serde_json::to_value(status).map_err(io::Error::other)?;
    if let Some(fields) = state.as_object_mut() {
        fields.remove("connection");
    }
    let summary = Summary {
        version,
        install_id,
        os: std::env::consts::OS,
        arch: std::env::consts::ARCH,
        state,
        history,
        data_size: dir_size(data_dir)?,
    };
    let mut archive = zip::ZipWriter::new(File::create(dest).map_err(on_file("write to", dest))?);
    let options = SimpleFileOptions::default();
    archive
        .start_file("diagnostics.json", options)
        .map_err(|err| on_file("write to", dest)(err.into()))?;
    archive
        .write_all(&serde_json::to_vec_pretty(&summary).map_err(io::Error::other)?)
        .map_err(on_file("write to", dest))?;
    if log_dir.is_dir() {
        for entry in std::fs::read_dir(log_dir).map_err(on_file("read", log_dir))? {
            let entry = entry.map_err(on_file("read", log_dir))?;
            let path = entry.path();
            let file_type = unless_removed(entry.file_type()).map_err(on_file("read", &path))?;
            let Some(file_type) = file_type else {
                continue;
            };
            if !file_type.is_file() {
                continue;
            }
            let file = unless_removed(File::open(&path)).map_err(on_file("read", &path))?;
            let Some(mut file) = file else {
                continue;
            };
            let name = format!("logs/{}", entry.file_name().to_string_lossy());
            archive
                .start_file(name, options)
                .map_err(|err| on_file("write to", dest)(err.into()))?;
            io::copy(&mut file, &mut archive).map_err(on_file("write to", dest))?;
        }
    }
    archive
        .finish()
        .map_err(|err| on_file("write to", dest)(err.into()))?;
    Ok(())
}

/// Returns None for the result of a file that was removed after the directory listed
/// it. The Core removes files from its data and log directories while it runs. Call it
/// on the result of the file operation at once, on the same thread.
fn unless_removed<T>(result: io::Result<T>) -> io::Result<Option<T>> {
    match result {
        Ok(value) => Ok(Some(value)),
        Err(err) if removed(&err) => Ok(None),
        Err(err) => Err(err),
    }
}

/// Windows gives a file that is being removed the same error code as a file the user
/// may not read. Only the status of the failed call tells them apart.
fn removed(err: &io::Error) -> bool {
    match err.kind() {
        io::ErrorKind::NotFound => true,
        #[cfg(windows)]
        io::ErrorKind::PermissionDenied => delete_pending(),
        _ => false,
    }
}

/// Reports whether the last failed file operation of this thread found the file
/// pending removal.
#[cfg(windows)]
fn delete_pending() -> bool {
    const STATUS_DELETE_PENDING: i32 = 0xC000_0056_u32 as i32;
    #[link(name = "ntdll")]
    unsafe extern "system" {
        fn RtlGetLastNtStatus() -> i32;
    }
    // SAFETY: the call only reads the status that this thread stored last.
    unsafe { RtlGetLastNtStatus() == STATUS_DELETE_PENDING }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::supervisor::{Connection, Exit, Reason};
    use desktop::failure::{FileError, find};

    #[test]
    fn names_the_step_and_the_path_that_failed() {
        let assert_failed = |step: &str, path: &Path, error: io::Error| {
            let file = find::<FileError>(&error).unwrap();
            assert_eq!((file.step, file.path.as_path()), (step, path));
        };
        let dir = tempfile::tempdir().unwrap();
        let taken = dir.path().join("taken");
        std::fs::write(&taken, "").unwrap();
        assert_failed("read", &taken, dir_size(&taken).unwrap_err());

        let log = dir.path().join(LOG);
        std::fs::create_dir(&log).unwrap();
        assert_failed("read", &log, log_tail(dir.path()).unwrap_err());

        let export = |dest: &Path, data: &Path| {
            let (status, history) = (Status::Stopped, History::default());
            export(dest, "0.58.0", None, &status, &history, data, dir.path()).unwrap_err()
        };
        let data = dir.path().join("data");
        let dest = dir.path().join("absent").join("out.zip");
        assert_failed("write to", &dest, export(&dest, &data));
        assert_failed("read", &taken, export(&dir.path().join("out.zip"), &taken));
    }

    #[test]
    fn sums_the_files_of_a_tree_and_counts_an_absent_one_as_empty() {
        let dir = tempfile::tempdir().unwrap();
        std::fs::create_dir_all(dir.path().join("a/b")).unwrap();
        std::fs::write(dir.path().join("a/one"), [0; 10]).unwrap();
        std::fs::write(dir.path().join("a/b/two"), [0; 32]).unwrap();
        assert_eq!(dir_size(dir.path()).unwrap(), 42);
        assert_eq!(dir_size(&dir.path().join("absent")).unwrap(), 0);
    }

    #[test]
    fn sums_a_tree_while_files_in_it_are_removed() {
        let dir = tempfile::tempdir().unwrap();
        let root = dir.path().to_path_buf();
        let files: Vec<_> = (0..2000).map(|i| root.join(i.to_string())).collect();
        for file in &files {
            std::fs::write(file, [0; 1]).unwrap();
        }
        let remover = std::thread::spawn(move || {
            for file in files {
                std::fs::remove_file(file).unwrap();
            }
        });
        while !remover.is_finished() {
            dir_size(&root).unwrap();
        }
        remover.join().unwrap();
    }

    #[test]
    fn archives_the_logs_while_files_in_them_are_removed() {
        let dir = tempfile::tempdir().unwrap();
        let logs = dir.path().join("logs");
        std::fs::create_dir_all(&logs).unwrap();
        let files: Vec<_> = (0..2000).map(|i| logs.join(i.to_string())).collect();
        for file in &files {
            std::fs::write(file, [0; 1]).unwrap();
        }
        let remover = std::thread::spawn(move || {
            for file in files {
                std::fs::remove_file(file).unwrap();
            }
        });
        let dest = dir.path().join("out.zip");
        let data = dir.path().join("data");
        while !remover.is_finished() {
            let history = History::default();
            export(
                &dest,
                "0.58.0",
                None,
                &Status::Stopped,
                &history,
                &data,
                &logs,
            )
            .unwrap();
        }
        remover.join().unwrap();
    }

    /// Marks the file or empty directory at `path` for removal and returns the handle
    /// that keeps the removal pending until it is dropped.
    #[cfg(windows)]
    fn hold_pending_removal(path: &Path) -> File {
        use std::os::windows::fs::OpenOptionsExt;
        use std::os::windows::io::AsRawHandle;

        const DELETE: u32 = 0x0001_0000;
        const FILE_FLAG_BACKUP_SEMANTICS: u32 = 0x0200_0000;
        const FILE_DISPOSITION_INFO: i32 = 4;
        #[link(name = "kernel32")]
        unsafe extern "system" {
            fn SetFileInformationByHandle(
                file: *mut std::ffi::c_void,
                class: i32,
                info: *const std::ffi::c_void,
                size: u32,
            ) -> i32;
        }

        let handle = std::fs::OpenOptions::new()
            .access_mode(DELETE)
            .custom_flags(FILE_FLAG_BACKUP_SEMANTICS)
            .open(path)
            .unwrap();
        let delete_file = 1u8;
        // SAFETY: the handle has delete access, and the flag outlives the call.
        let set = unsafe {
            SetFileInformationByHandle(
                handle.as_raw_handle(),
                FILE_DISPOSITION_INFO,
                std::ptr::from_ref(&delete_file).cast(),
                1,
            )
        };
        assert_ne!(set, 0, "{}", io::Error::last_os_error());
        let err = std::fs::OpenOptions::new()
            .read(true)
            .custom_flags(FILE_FLAG_BACKUP_SEMANTICS)
            .open(path)
            .unwrap_err();
        assert_eq!(err.kind(), io::ErrorKind::PermissionDenied);
        handle
    }

    #[cfg(windows)]
    #[test]
    fn archives_the_logs_without_a_file_pending_removal() {
        let dir = tempfile::tempdir().unwrap();
        let logs = dir.path().join("logs");
        std::fs::create_dir_all(&logs).unwrap();
        std::fs::write(logs.join(LOG), "a log line\n").unwrap();
        let pending = logs.join("pending.log");
        std::fs::write(&pending, "removed\n").unwrap();
        let _held = hold_pending_removal(&pending);
        let dest = dir.path().join("out.zip");
        let history = History::default();
        export(
            &dest,
            "0.58.0",
            None,
            &Status::Stopped,
            &history,
            &dir.path().join("data"),
            &logs,
        )
        .unwrap();
        let mut archive = zip::ZipArchive::new(File::open(&dest).unwrap()).unwrap();
        assert!(archive.by_name("logs/core.log").is_ok());
        assert!(archive.by_name("logs/pending.log").is_err());
    }

    #[cfg(windows)]
    #[test]
    fn returns_a_log_pending_removal_as_empty() {
        let dir = tempfile::tempdir().unwrap();
        std::fs::write(dir.path().join(LOG), "removed\n").unwrap();
        let _held = hold_pending_removal(&dir.path().join(LOG));
        assert_eq!(log_tail(dir.path()).unwrap(), "");
    }

    #[cfg(windows)]
    #[test]
    fn sums_a_tree_without_a_directory_pending_removal() {
        let dir = tempfile::tempdir().unwrap();
        std::fs::write(dir.path().join("one"), [0; 10]).unwrap();
        std::fs::create_dir(dir.path().join("pending")).unwrap();
        let _held = hold_pending_removal(&dir.path().join("pending"));
        assert_eq!(dir_size(dir.path()).unwrap(), 10);
    }

    #[test]
    fn returns_a_short_log_whole_and_an_absent_one_as_empty() {
        let dir = tempfile::tempdir().unwrap();
        assert_eq!(log_tail(dir.path()).unwrap(), "");
        std::fs::write(dir.path().join(LOG), "first\nsecond\n").unwrap();
        assert_eq!(log_tail(dir.path()).unwrap(), "first\nsecond\n");
    }

    #[test]
    fn returns_only_whole_lines_from_the_end_of_a_long_log() {
        let dir = tempfile::tempdir().unwrap();
        let line = "x".repeat(99) + "\n";
        std::fs::write(dir.path().join(LOG), line.repeat(1000) + "last\n").unwrap();
        let tail = log_tail(dir.path()).unwrap();
        assert!(tail.len() as u64 <= TAIL_BYTES);
        assert!(tail.ends_with("last\n"));
        assert!(tail.lines().all(|l| l == "last" || l.len() == 99));
    }

    #[test]
    fn archives_the_logs_and_a_summary_without_the_password() {
        let dir = tempfile::tempdir().unwrap();
        let logs = dir.path().join("logs");
        std::fs::create_dir_all(&logs).unwrap();
        std::fs::write(logs.join(LOG), "a log line\n").unwrap();
        let status = Status::Running {
            connection: Connection {
                host: "127.0.0.1".to_string(),
                port: 1,
                username: "synnax".to_string(),
                password: "launch-secret".to_string(),
            },
        };
        let history = History {
            starts: 2,
            exits: 1,
            failures: 0,
            readies: 2,
            ready_at: Some(5),
            time_to_ready_ms: Some(400),
            last_exit: Some(Exit {
                reason: Reason::Crashed,
                message: "exited with 3".to_string(),
                uptime_seconds: 12,
                exit_code: Some(3),
                frames: vec![],
            }),
            waits: 0,
            last_wait_ms: None,
        };
        let dest = dir.path().join("out.zip");
        export(
            &dest,
            "0.58.0",
            Some("5f3c"),
            &status,
            &history,
            &dir.path().join("data"),
            &logs,
        )
        .unwrap();

        let mut archive = zip::ZipArchive::new(File::open(&dest).unwrap()).unwrap();
        let mut read = |name: &str| {
            let mut text = String::new();
            archive
                .by_name(name)
                .unwrap()
                .read_to_string(&mut text)
                .unwrap();
            text
        };
        assert_eq!(read("logs/core.log"), "a log line\n");
        let summary = read("diagnostics.json");
        assert!(!summary.contains("launch-secret"), "{summary}");
        let summary: serde_json::Value = serde_json::from_str(&summary).unwrap();
        assert_eq!(summary["state"]["state"], "running");
        assert_eq!(summary["version"], "0.58.0");
        assert_eq!(summary["installId"], "5f3c");
        assert_eq!(summary["history"]["starts"], 2);
        assert_eq!(summary["history"]["lastExit"]["reason"], "crashed");
        assert_eq!(summary["history"]["lastExit"]["message"], "exited with 3");
    }
}
