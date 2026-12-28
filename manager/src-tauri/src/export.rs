// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//! The copies that a person gets from the Core: its log, and a support file. The Core sends
//! their bytes, and the tool writes them as its own user.

use std::io;
use std::path::{Path, PathBuf};

use tauri::{AppHandle, Manager, WebviewWindow};
use tauri_plugin_dialog::DialogExt;

use crate::service;
use crate::snapshot::Change;
use crate::watch::Watcher;

/// Opens a copy of the recent log in the program that the user has for a log.
pub fn open_log(app: &AppHandle) {
    let paths = app.clone();
    app.state::<Watcher>()
        .change(app, Change::Log, None, move |log| {
            let path = write_log(&paths.path().app_cache_dir()?, log)?;
            Ok(service::show(path.as_os_str())?)
        });
}

/// Writes the copy of the log in `folder`, over the last copy.
fn write_log(folder: &Path, log: &[u8]) -> io::Result<PathBuf> {
    std::fs::create_dir_all(folder)?;
    let path = folder.join("synnax-core.log");
    std::fs::write(&path, log)?;
    Ok(path)
}

/// Asks where to save a support file, and then asks the Core for it.
pub fn save_support_file(window: &WebviewWindow) {
    let app = window.app_handle().clone();
    app.clone()
        .dialog()
        .file()
        .set_parent(window)
        .set_title("Save support file")
        .set_file_name("synnax-support.zip")
        .add_filter("Zip archive", &["zip"])
        .save_file(move |path| {
            // The person closed the dialog.
            let Some(path) = path else { return };
            app.state::<Watcher>()
                .change(&app, Change::SupportFile, None, move |file| {
                    Ok(std::fs::write(path.into_path()?, file)?)
                });
        });
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn keeps_one_copy_of_the_log() {
        let parent = std::env::temp_dir().join(format!("synnax-log-{}", std::process::id()));
        let folder = parent.join("cache");
        let first = write_log(&folder, b"first\n").unwrap();
        let second = write_log(&folder, b"second\n").unwrap();
        assert_eq!(first, second);
        assert_eq!(std::fs::read(&second).unwrap(), b"second\n");
        std::fs::remove_dir_all(parent).unwrap();
    }
}
