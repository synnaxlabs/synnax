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
}
