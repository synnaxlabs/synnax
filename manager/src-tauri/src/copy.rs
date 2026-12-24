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
use std::sync::{Mutex, PoisonError};

use tauri::{AppHandle, Manager};

use crate::{BACKGROUND, window};

/// How many checks in a row must find no copy before the tool exits. An update leaves a
/// moment with none.
const GONE: u32 = 5;

/// Returns the path of the file with the version of the tool at `program`.
fn version_path(program: &Path) -> Option<PathBuf> {
    let folder = program.parent()?;
    #[cfg(target_os = "macos")]
    let folder = folder.parent()?.join("Resources");
    Some(folder.join("version"))
}

/// The new copy of the tool, which starts at the end of this one. On Windows only one
/// tool can be open.
#[derive(Default)]
pub struct Successor(Mutex<Option<Command>>);

impl Successor {
    /// Makes the next copy start with `command`.
    pub fn set(&self, command: Command) {
        *self.0.lock().unwrap_or_else(PoisonError::into_inner) = Some(command);
    }

    /// Starts the new copy, if there is one.
    pub fn start(&self) {
        let command = self.0.lock().unwrap_or_else(PoisonError::into_inner).take();
        if let Some(mut command) = command
            && let Err(e) = command.spawn()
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
    missing: u32,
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
            missing: 0,
        }
    }

    fn look(&mut self) -> Finding {
        let Some(version) = &self.version else {
            return Finding::Same;
        };
        match std::fs::read(&self.path) {
            Ok(now) => {
                self.missing = 0;
                if now == *version {
                    Finding::Same
                } else {
                    Finding::Replaced
                }
            }
            Err(_) => {
                self.missing += 1;
                if self.missing < GONE {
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
        match self.look() {
            Finding::Same => return,
            Finding::Gone => {}
            Finding::Replaced => {
                let mut command = Command::new(&self.program);
                if app.get_webview_window(window::LABEL).is_none() {
                    command.arg(BACKGROUND);
                }
                app.state::<Successor>().set(command);
            }
        }
        app.exit(0);
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn follows_the_copy_on_the_disk() {
        let dir = std::env::temp_dir().join(format!("synnax-copy-{}", std::process::id()));
        let program = dir.join("Contents/MacOS/synnax-manager");
        let path = version_path(&program).unwrap();
        std::fs::create_dir_all(path.parent().unwrap()).unwrap();

        assert_eq!(Watch::of(program.clone()).look(), Finding::Same);

        std::fs::write(&path, "0.63.0").unwrap();
        let mut watch = Watch::of(program);
        assert_eq!(watch.look(), Finding::Same);
        std::fs::remove_file(&path).unwrap();
        for _ in 1..GONE {
            assert_eq!(watch.look(), Finding::Same);
        }
        assert_eq!(watch.look(), Finding::Gone);
        std::fs::write(&path, "0.64.0").unwrap();
        assert_eq!(watch.look(), Finding::Replaced);
        std::fs::remove_dir_all(&dir).unwrap();
    }
}
