// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//! The service of the Core: what the system says about it, and the changes that it takes.

#[cfg(target_os = "macos")]
mod macos;
#[cfg(windows)]
mod windows;

#[cfg(target_os = "macos")]
pub use macos::{change, host, is_file_vault_on, observe, open_url, process_start, state_dir};
#[cfg(windows)]
pub use windows::{
    change, host, is_file_vault_on, is_taskbar_light, observe, open_url, process_start, state_dir,
};

use std::fs::File;
use std::io::{Read, Write};
use std::path::Path;

use crate::snapshot::Change;

/// Why the system did not make a change.
#[derive(Debug)]
pub enum Refusal {
    /// The person closed the question of the system.
    Declined,
    /// The change failed, with the reason.
    Failed(String),
}

impl<E: std::error::Error> From<E> for Refusal {
    fn from(e: E) -> Self {
        Self::Failed(e.to_string())
    }
}

/// The content of a file for an update. The command that installs it has more rights than
/// this tool, so it gets the content and never the path.
struct Content {
    file: File,
    /// The size as the command gets it, before the content.
    size: [u8; 8],
}

impl Content {
    fn open(path: &Path) -> std::io::Result<Self> {
        let file = File::open(path)?;
        let size = file.metadata()?.len();
        Ok(Self {
            file,
            size: size.to_be_bytes(),
        })
    }

    /// Sends all that comes after the size.
    fn send(self, to: &mut impl Write) -> std::io::Result<()> {
        std::io::copy(&mut self.file.take(u64::from_be_bytes(self.size)), to)?;
        Ok(())
    }
}

/// Opens the file that an update installs. None for each other change.
fn open_content(change: Change, file: Option<&Path>) -> Result<Option<Content>, Refusal> {
    let Change::UpdateFile { .. } = change else {
        return Ok(None);
    };
    let Some(path) = file else {
        return Err(Refusal::Failed("no file is chosen".into()));
    };
    Ok(Some(Content::open(path)?))
}

/// Reads the answer of a `synnax` command: "ok", or why it failed.
fn read_answer(answer: &str) -> Result<(), Refusal> {
    match answer.strip_suffix('\n') {
        Some("ok") => Ok(()),
        Some(reason) => Err(Refusal::Failed(reason.to_owned())),
        None => Err(Refusal::Failed("the Core service gave no answer".into())),
    }
}

#[cfg(test)]
pub mod testutil {
    use crate::snapshot::Change;

    /// Returns one of each change, in the order of the contract. A hold matters only for
    /// the start.
    pub fn changes() -> [Change; 11] {
        let version = "0.64.0".parse().unwrap();
        [
            Change::Start,
            Change::Stop,
            Change::Restart,
            Change::SetPort { port: 9091 },
            Change::Update {
                version,
                when_idle: false,
            },
            Change::Update {
                version,
                when_idle: true,
            },
            Change::UpdateFile { when_idle: false },
            Change::UpdateFile { when_idle: true },
            Change::ResumeUpdate,
            Change::CancelUpdate,
            Change::GoBack,
        ]
    }

    /// Returns what this tool relies on. The specs of the Core read the same file.
    pub fn contract() -> serde_json::Value {
        serde_json::from_str(include_str!(
            "../../../../core/testdata/manager/requests.json"
        ))
        .unwrap()
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn sends_the_size_and_the_content_of_a_file() {
        let path = std::env::temp_dir().join(format!("synnax-content-{}", std::process::id()));
        std::fs::write(&path, "a Core").unwrap();
        let update = Change::UpdateFile { when_idle: false };
        let content = open_content(update, Some(&path)).unwrap().unwrap();
        assert_eq!(content.size, [0, 0, 0, 0, 0, 0, 0, 6]);
        // The command reads no more than the size that it got.
        std::fs::write(&path, "a Core that grew").unwrap();
        let mut sent = Vec::new();
        content.send(&mut sent).unwrap();
        assert_eq!(sent, b"a Core");
        assert!(open_content(Change::GoBack, Some(&path)).unwrap().is_none());
        std::fs::remove_file(&path).unwrap();
        for file in [Some(path.as_path()), None] {
            assert!(open_content(update, file).is_err());
        }
    }

    #[test]
    fn reads_an_answer() {
        assert!(read_answer("ok\n").is_ok());
        for (answer, want) in [
            ("no license\n", "no license"),
            ("ok", "the Core service gave no answer"),
            ("", "the Core service gave no answer"),
        ] {
            let Err(Refusal::Failed(reason)) = read_answer(answer) else {
                panic!("{answer:?} is a failure");
            };
            assert_eq!(reason, want);
        }
    }
}
