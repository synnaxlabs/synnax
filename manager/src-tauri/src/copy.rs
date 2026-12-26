// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//! The copy of the tool on the disk, which an update of the Core replaces.

use std::path::{Path, PathBuf};
use std::process::Command;
use std::sync::{Mutex, MutexGuard, PoisonError};
use std::time::{Duration, Instant};

use tauri::{AppHandle, Manager};

use crate::{BACKGROUND, window};

/// How long there must be no copy before the tool exits. An update leaves a moment with
/// none.
const GONE: Duration = Duration::from_secs(5);

/// Returns the path of the file with the version of the tool at `program`.
fn version_path(program: &Path) -> Option<PathBuf> {
    let folder = program.parent()?;
    #[cfg(target_os = "macos")]
    let folder = folder.parent()?.join("Resources");
    Some(folder.join("version"))
}

struct Next {
    program: PathBuf,
    window: bool,
}

impl Next {
    fn command(&self) -> Command {
        let mut command = Command::new(&self.program);
        if !self.window {
            command.arg(BACKGROUND);
        }
        command
    }
}

/// The copy of the tool that starts at the end of this one.
#[derive(Default)]
pub struct Successor(Mutex<Option<Next>>);

impl Successor {
    fn next(&self) -> MutexGuard<'_, Option<Next>> {
        self.0.lock().unwrap_or_else(PoisonError::into_inner)
    }

    /// Makes the tool at `program` the next copy, with its `window` open or not.
    pub fn set(&self, program: PathBuf, window: bool) {
        *self.next() = Some(Next { program, window });
    }

    /// Makes the next copy open its window. Returns false when there is no next copy.
    #[cfg(windows)]
    pub fn open_window(&self) -> bool {
        let mut next = self.next();
        next.as_mut().map(|next| next.window = true).is_some()
    }

    /// Starts the next copy, if there is one.
    pub fn start(&self) {
        if let Some(next) = self.next().take()
            && let Err(e) = next.command().spawn()
        {
            eprintln!("failed to start the new version of the tool: {e}");
        }
    }
}

#[derive(Debug, PartialEq, Eq)]
enum Finding {
    Same,
    Replaced,
    Gone,
}

/// Compares the copy on the disk with the one that this process started from.
pub struct Watch {
    program: PathBuf,
    path: PathBuf,
    /// None for a tool that a developer built, which no Core installed.
    version: Option<Vec<u8>>,
    /// Since when there is no copy.
    missing: Option<Instant>,
}

impl Watch {
    pub fn new() -> Self {
        let program = std::env::current_exe().unwrap_or_default();
        Self::of(program)
    }

    fn of(program: PathBuf) -> Self {
        let path = version_path(&program).unwrap_or_default();
        Self {
            version: std::fs::read(&path).ok(),
            program,
            path,
            missing: None,
        }
    }

    fn look(&mut self, now: Instant) -> Finding {
        let Some(version) = &self.version else {
            return Finding::Same;
        };
        match std::fs::read(&self.path) {
            Ok(found) => {
                self.missing = None;
                if found == *version {
                    Finding::Same
                } else {
                    Finding::Replaced
                }
            }
            Err(_) => {
                if now - *self.missing.get_or_insert(now) < GONE {
                    Finding::Same
                } else {
                    Finding::Gone
                }
            }
        }
    }

    /// Ends the tool for the new copy after an update, and when the Core removed the
    /// tool.
    pub fn check(&mut self, app: &AppHandle) {
        match self.look(Instant::now()) {
            Finding::Same => return,
            Finding::Gone => {}
            Finding::Replaced => {
                let window = app.get_webview_window(window::LABEL).is_some();
                app.state::<Successor>().set(self.program.clone(), window);
            }
        }
        app.exit(0);
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn opens_the_window_of_the_next_copy_only_when_asked() {
        for window in [true, false] {
            let next = Next {
                program: PathBuf::from("synnax-manager"),
                window,
            };
            let hides = next.command().get_args().any(|arg| arg == BACKGROUND);
            assert_eq!(hides, !window);
        }
    }

    #[cfg(windows)]
    #[test]
    fn opens_the_window_for_a_copy_that_comes_while_this_one_ends() {
        let successor = Successor::default();
        assert!(!successor.open_window());
        successor.set(PathBuf::from("synnax-manager"), false);
        assert!(successor.open_window());
        assert!(successor.next().as_ref().is_some_and(|next| next.window));
    }

    #[test]
    fn follows_the_copy_on_the_disk() {
        let dir = std::env::temp_dir().join(format!("synnax-copy-{}", std::process::id()));
        let program = dir.join("Contents/MacOS/synnax-manager");
        let path = version_path(&program).unwrap();
        std::fs::create_dir_all(path.parent().unwrap()).unwrap();

        let now = Instant::now();
        assert_eq!(Watch::of(program.clone()).look(now), Finding::Same);

        std::fs::write(&path, "0.63.0").unwrap();
        let mut watch = Watch::of(program);
        assert_eq!(watch.look(now), Finding::Same);
        // An update takes the copy away for a moment, as often as there is one.
        for later in [now, now + GONE] {
            std::fs::remove_file(&path).unwrap();
            assert_eq!(watch.look(later), Finding::Same);
            std::fs::write(&path, "0.63.0").unwrap();
            assert_eq!(watch.look(later), Finding::Same);
        }
        std::fs::remove_file(&path).unwrap();
        assert_eq!(watch.look(now), Finding::Same);
        assert_eq!(watch.look(now + GONE), Finding::Gone);
        std::fs::write(&path, "0.64.0").unwrap();
        assert_eq!(watch.look(now + GONE), Finding::Replaced);
        std::fs::remove_dir_all(&dir).unwrap();
    }
}
