// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//! Errors as a user reads them. The log keeps the full text of each error.

use std::error::Error;
use std::fmt;
use std::io;
use std::path::{Path, PathBuf};
use std::sync::Arc;

/// A failed step on a file or folder. Its text names the step and the path, so that a
/// user can fix the cause.
#[derive(Debug)]
pub struct FileError {
    /// What the Console tried to do, such as "write to".
    pub step: &'static str,
    pub path: PathBuf,
    pub source: io::Error,
}

impl fmt::Display for FileError {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        let path = self.path.display();
        write!(
            f,
            "The Console cannot {} {path}: {}",
            self.step, self.source
        )
    }
}

impl Error for FileError {
    fn source(&self) -> Option<&(dyn Error + 'static)> {
        Some(&self.source)
    }
}

/// Returns a function that puts an error in a [`FileError`] with the step and the path.
/// The new error has the kind of the first one, and the first one as its source.
pub fn on_file(step: &'static str, path: &Path) -> impl FnOnce(io::Error) -> io::Error {
    move |source| {
        let path = path.to_path_buf();
        io::Error::new(source.kind(), FileError { step, path, source })
    }
}

/// A failure of the keychain of the operating system.
#[derive(Debug)]
pub struct KeychainError {
    cause: KeychainCause,
    text: String,
}

#[derive(Clone, Copy, Debug)]
enum KeychainCause {
    Locked,
    /// The program found no keychain when it first looked. It does not look again.
    Missing,
    Other,
}

impl fmt::Display for KeychainError {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str(&self.text)
    }
}

impl Error for KeychainError {}

/// Puts an error of an entry of the keychain in a [`KeychainError`].
pub fn on_keychain(source: keyring_core::Error) -> io::Error {
    let cause = match source {
        // Windows has no lock on its keychain. It gives this error without a logon session.
        keyring_core::Error::NoStorageAccess(_) if !cfg!(windows) => KeychainCause::Locked,
        _ => KeychainCause::Other,
    };
    let text = source.to_string();
    io::Error::other(KeychainError { cause, text })
}

/// Puts the error of [`keyring::Entry::store_status`] in a [`KeychainError`].
pub fn on_missing_keychain(source: &keyring_core::Error) -> io::Error {
    let (cause, text) = (KeychainCause::Missing, source.to_string());
    io::Error::other(KeychainError { cause, text })
}

/// Returns the T in the error, also when the error is a shared one, as from
/// [`Background`](crate::background::Background).
pub fn find<T: Error + 'static>(error: &io::Error) -> Option<&T> {
    let inner = error.get_ref()?;
    match inner.downcast_ref::<Arc<io::Error>>() {
        Some(shared) => find(shared),
        None => inner.downcast_ref(),
    }
}

/// Returns the text of the error for a user: without the number that Rust adds to an
/// error of the operating system, as in "Permission denied (os error 13)".
pub fn text(error: &impl fmt::Display) -> String {
    const START: &str = " (os error ";
    let full = error.to_string();
    let mut parts = full.split(START);
    let mut text = parts.next().unwrap_or_default().to_string();
    for part in parts {
        match part.split_once(')') {
            Some((number, rest)) if number.parse::<i32>().is_ok() => {
                // Windows ends its own text with a period.
                let rest = match rest.strip_prefix('.') {
                    Some(after) if text.ends_with('.') => after,
                    _ => rest,
                };
                text.push_str(rest);
            }
            _ => {
                text.push_str(START);
                text.push_str(part);
            }
        }
    }
    text
}

/// Returns a function that logs an error in full, with the action that failed, and
/// returns its [`text`].
pub fn report<E: fmt::Display>(action: &'static str) -> impl FnOnce(E) -> String {
    move |error| {
        eprintln!("failed to {action}: {error}");
        text(&error)
    }
}

/// The name of this program in a message.
const PROGRAM: &str = if cfg!(feature = "desktop") {
    "Synnax"
} else {
    "The Console"
};

/// How a user starts the failed work again.
#[derive(Clone, Copy)]
enum Retry {
    Again,
    /// The program does the work once, so only a new start of it helps.
    Restart,
}

impl Retry {
    fn of(error: &io::Error) -> Self {
        let saved = error
            .get_ref()
            .is_some_and(|inner| inner.is::<Arc<io::Error>>());
        if saved { Self::Restart } else { Self::Again }
    }

    /// Returns the advice to do `fix` first.
    fn after(self, fix: &str) -> String {
        let retry = match self {
            Self::Again => "try again",
            Self::Restart if cfg!(feature = "desktop") => "restart Synnax",
            Self::Restart => "restart the Console",
        };
        format!("{fix}, then {retry}.")
    }

    /// Returns the advice for an error with no known fix.
    fn alone(self) -> String {
        let retry = match self {
            Self::Again => "Try again",
            Self::Restart if cfg!(feature = "desktop") => "Restart Synnax",
            Self::Restart => "Restart the Console",
        };
        format!("{retry}. If it fails again, send the log to Synnax support.")
    }
}

/// Returns what failed and what to do, as the description of a status. A path is in
/// backticks, which the page shows as code.
pub fn explain(error: &io::Error) -> String {
    let retry = Retry::of(error);
    let (failed, fix) = if let Some(file) = find::<FileError>(error) {
        let FileError { step, path, source } = file;
        (
            format!(
                "{PROGRAM} cannot {step} `{}` because of this error: {}",
                path.display(),
                text(source)
            ),
            file_fix(step, source.kind(), retry),
        )
    } else if let Some(keychain) = find::<KeychainError>(error) {
        (
            format!(
                "{PROGRAM} cannot use the keychain of this computer because of this error: {}",
                text(keychain)
            ),
            keychain_fix(keychain.cause, retry),
        )
    } else {
        (
            format!("{PROGRAM} got this error: {}", text(error)),
            retry.alone(),
        )
    };
    format!("{}. {fix}", failed.trim_end_matches('.'))
}

/// The step of a [`FileError`] for a program that Synnax installs.
pub const START: &str = "start";

fn file_fix(step: &str, kind: io::ErrorKind, retry: Retry) -> String {
    use io::ErrorKind::{NotFound, PermissionDenied, QuotaExceeded, ResourceBusy, StorageFull};
    match kind {
        NotFound if step == START => "Install Synnax again.".to_string(),
        NotFound => retry.after("Make sure that it exists"),
        PermissionDenied => retry.after("Give your user account access to it"),
        StorageFull | QuotaExceeded => retry.after("Free some disk space"),
        ResourceBusy => retry.after("Close the programs that use it"),
        _ => retry.alone(),
    }
}

fn keychain_fix(cause: KeychainCause, retry: Retry) -> String {
    match cause {
        KeychainCause::Locked => retry.after("Unlock the keychain"),
        KeychainCause::Missing if cfg!(target_os = "linux") => {
            Retry::Restart.after("Start a Secret Service, such as GNOME Keyring")
        }
        KeychainCause::Missing => Retry::Restart.alone(),
        KeychainCause::Other => retry.alone(),
    }
}

/// Returns a function that logs an error in full, with the action that failed, and
/// returns what [`explain`] says about it.
pub fn report_io(action: &'static str) -> impl FnOnce(io::Error) -> String {
    move |error| {
        eprintln!("failed to {action}: {error}");
        explain(&error)
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn drops_the_number_of_a_system_error() {
        for (full, short) in [
            ("Permission denied (os error 13)", "Permission denied"),
            ("Access is denied. (os error 5)", "Access is denied."),
            ("Access is denied. (os error 5).", "Access is denied."),
            ("Unknown. (os error -2147024891)", "Unknown."),
            (
                "a: Not found (os error 2), b: Denied (os error 13)",
                "a: Not found, b: Denied",
            ),
        ] {
            assert_eq!(text(&full), short);
        }
    }

    #[test]
    fn keeps_any_other_text() {
        for full in [
            "",
            "address in use",
            "it failed (os error unknown)",
            "it failed (os error 13",
            "error:80000002:system library:dlopen:No such file or directory:a.c:1:",
        ] {
            assert_eq!(text(&full), full);
        }
    }

    #[test]
    fn drops_the_number_that_this_system_adds() {
        let error = io::Error::from_raw_os_error(5);
        assert!(error.to_string().contains("os error 5"), "{error}");
        assert!(!text(&error).contains("os error"), "{}", text(&error));
    }

    #[test]
    fn names_the_step_and_the_path_and_keeps_the_source() {
        let path = Path::new("/data/fips.so");
        let error = on_file("write to", path)(io::Error::from_raw_os_error(5));
        let source = io::Error::from_raw_os_error(5);
        assert_eq!(
            error.to_string(),
            format!("The Console cannot write to /data/fips.so: {source}")
        );
        assert_eq!(error.kind(), source.kind());
        assert!(error.get_ref().unwrap().source().is_some());
        // As when work in the background waits for other work.
        let shared = io::Error::other(Arc::new(io::Error::other(Arc::new(error))));
        let file: &FileError = find(&shared).unwrap();
        assert_eq!((file.step, file.path.as_path()), ("write to", path));
        assert_eq!(file.source.raw_os_error(), Some(5));
    }

    #[test]
    fn finds_no_file_error_in_another_error() {
        let shared = io::Error::other(Arc::new(io::Error::other("address in use")));
        for error in [shared, io::Error::from_raw_os_error(5)] {
            assert!(find::<FileError>(&error).is_none(), "{error}");
        }
    }

    #[test]
    fn returns_the_text_of_an_error_that_it_logs() {
        let error = io::Error::other("Access is denied. (os error 5)");
        assert_eq!(report("check for an update")(error), "Access is denied.");
    }

    #[test]
    fn explains_a_file_that_the_program_cannot_use() {
        use io::ErrorKind::{NotFound, Other, PermissionDenied, ResourceBusy, StorageFull};
        for (step, kind, fix) in [
            (START, NotFound, "Install Synnax again."),
            (
                "read",
                NotFound,
                "Make sure that it exists, then try again.",
            ),
            (
                "read",
                PermissionDenied,
                "Give your user account access to it, then try again.",
            ),
            ("read", StorageFull, "Free some disk space, then try again."),
            (
                "read",
                ResourceBusy,
                "Close the programs that use it, then try again.",
            ),
            (
                "read",
                Other,
                "Try again. If it fails again, send the log to Synnax support.",
            ),
        ] {
            let source = io::Error::new(kind, "It failed. (os error 5)");
            let error = on_file(step, Path::new("/data/core"))(source);
            assert_eq!(
                report_io("start the Core")(error),
                format!(
                    "{PROGRAM} cannot {step} `/data/core` because of this error: It failed. {fix}"
                )
            );
        }
    }

    const RESTART: &str = if cfg!(feature = "desktop") {
        "restart Synnax"
    } else {
        "restart the Console"
    };

    #[test]
    fn explains_a_locked_keychain() {
        let locked = keyring_core::Error::NoStorageAccess("it is locked (os error 2)".into());
        let fix = if cfg!(windows) {
            "Try again. If it fails again, send the log to Synnax support."
        } else {
            "Unlock the keychain, then try again."
        };
        assert_eq!(
            explain(&on_keychain(locked)),
            format!(
                "{PROGRAM} cannot use the keychain of this computer because of this error: \
                 Couldn't access platform storage: it is locked. {fix}"
            )
        );
    }

    #[test]
    fn explains_any_other_failure_of_the_keychain() {
        let failure = keyring_core::Error::PlatformFailure("no reply".into());
        assert_eq!(
            explain(&on_keychain(failure)),
            format!(
                "{PROGRAM} cannot use the keychain of this computer because of this error: \
                 Platform failure: no reply. Try again. If it fails again, send the log to \
                 Synnax support."
            )
        );
    }

    #[test]
    fn tells_to_restart_when_there_is_no_keychain() {
        let missing = keyring_core::Error::PlatformFailure("no bus".into());
        let text = explain(&on_missing_keychain(&missing));
        let fix = if cfg!(target_os = "linux") {
            format!("Start a Secret Service, such as GNOME Keyring, then {RESTART}.")
        } else {
            format!(
                "R{}. If it fails again, send the log to Synnax support.",
                &RESTART[1..]
            )
        };
        assert!(
            text.ends_with(&format!("Platform failure: no bus. {fix}")),
            "{text}"
        );
    }

    #[tokio::test]
    async fn tells_to_restart_after_work_that_runs_once() {
        use crate::background::Background;
        let denied = io::Error::from(io::ErrorKind::PermissionDenied);
        let work = Background::<()>::run(|| Err(on_file("read", Path::new("/data"))(denied)));
        let text = explain(&work.get().await.unwrap_err());
        assert!(
            text.ends_with(&format!(
                "Give your user account access to it, then {RESTART}."
            )),
            "{text}"
        );
        let work = Background::<()>::run(|| panic!("a spec that panics"));
        let text = explain(&work.get().await.unwrap_err());
        assert!(
            text.contains(&format!("panic. R{}.", &RESTART[1..])),
            "{text}"
        );
    }

    #[test]
    fn explains_any_other_error() {
        assert_eq!(
            explain(&io::Error::other("the supervisor has stopped")),
            format!(
                "{PROGRAM} got this error: the supervisor has stopped. Try again. If it fails \
                 again, send the log to Synnax support."
            )
        );
    }
}
