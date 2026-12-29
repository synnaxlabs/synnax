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
mod older;
#[cfg(windows)]
mod windows;

#[cfg(target_os = "macos")]
pub use macos::{
    change, find_data, is_file_vault_on, is_firewall_open, observe, process_start, reveal, show,
    show_settings, state_dir,
};
#[cfg(windows)]
pub use windows::{
    change, find_data, is_file_vault_on, is_firewall_open, is_taskbar_light, observe,
    process_start, reveal, show, show_settings, state_dir,
};

use std::fs::File;
use std::io::{Cursor, Read, Write};
use std::path::PathBuf;

use crate::snapshot::Change;

/// The command that looks for the data of older Cores.
const FIND: &str = "service find-data";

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

/// The bytes that a change returns, such as the log, or why the system did not make it.
/// Most changes return no bytes.
pub type Answer = Result<Vec<u8>, Refusal>;

/// What a person gives for a change. No page and no log gets it back.
#[derive(Default)]
pub struct Input {
    /// The file that the person chose last.
    pub file: Option<PathBuf>,
    /// The new folder for the data that the person chose last.
    pub folder: Option<String>,
    pub password: Option<String>,
}

/// What a command reads from this tool. Such a command has more rights than this tool, so
/// it gets the content of a file and never the path. A password never goes in the
/// arguments, which every program can read. A path stays out of them too, so
/// nothing must quote it.
struct Content {
    source: Box<dyn Read>,
    /// The size as the command gets it, before the content.
    size: [u8; 8],
}

impl Content {
    fn new(source: impl Read + 'static, size: u64) -> Self {
        Self {
            source: Box::new(source),
            size: size.to_be_bytes(),
        }
    }

    fn text(text: String) -> Self {
        let size = text.len() as u64;
        Self::new(Cursor::new(text), size)
    }

    /// Sends all that comes after the size.
    fn send(self, to: &mut impl Write) -> std::io::Result<()> {
        std::io::copy(&mut self.source.take(u64::from_be_bytes(self.size)), to)?;
        Ok(())
    }
}

/// Returns what the change sends from `input`. None for a change that sends nothing.
fn open_content(change: &Change, input: Input) -> Result<Option<Content>, Refusal> {
    let missing = |what: &str| Refusal::Failed(format!("no {what} is given"));
    Ok(Some(match change {
        Change::UpdateFile { .. } => {
            let file = File::open(input.file.ok_or_else(|| missing("file"))?)?;
            let size = file.metadata()?.len();
            Content::new(file, size)
        }
        Change::Move => Content::text(input.folder.ok_or_else(|| missing("folder"))?),
        Change::Setup => Content::text(input.password.ok_or_else(|| missing("password"))?),
        _ => return Ok(None),
    }))
}

/// Reads the answer of a `synnax` command, and returns the data in it. The first
/// line is "ok", "ok" and the size of the data that follows, or why the command failed.
fn read_answer(answer: &[u8]) -> Answer {
    let Some(end) = answer.iter().position(|byte| *byte == b'\n') else {
        return Err(Refusal::Failed("the Core service gave no answer".into()));
    };
    let line = String::from_utf8_lossy(&answer[..end]);
    let data = &answer[end + 1..];
    let size = match line.strip_prefix("ok") {
        Some("") => Some(0),
        Some(size) => size.strip_prefix(' ').and_then(|size| size.parse().ok()),
        None => None,
    };
    match size {
        Some(size) if size == data.len() => Ok(data.to_vec()),
        Some(_) => Err(Refusal::Failed(
            "the Core service sent a part of its answer".into(),
        )),
        None => Err(Refusal::Failed(line.into_owned())),
    }
}

#[cfg(test)]
pub mod testutil {
    use serde_json::json;

    use crate::snapshot::Change;

    /// Returns one of each change, in the order of the contract. A hold matters only for
    /// the start.
    pub fn changes() -> Vec<Change> {
        let version = "0.64.0".parse().unwrap();
        let settings = [
            json!({ "port": 9091 }),
            json!({ "encryption": true }),
            json!({ "encryption": false }),
            json!({ "networks": "none" }),
            json!({ "networks": "all" }),
            json!({ "networks": "192.168.1.0/24" }),
            json!({ "networks": "fd00:1234::/64" }),
            json!({ "disk_reserve": 2000 }),
            json!({ "driver": true }),
            json!({ "driver": false }),
            json!({ "verbose": true }),
            json!({ "verbose": false }),
            json!({ "console_updates": true }),
            json!({ "console_updates": false }),
            // The longest request.
            json!({
                "port": u16::MAX,
                "encryption": false,
                "networks": "2001:db8:1234:5678:9abc:def0:1234:5678/128",
                "disk_reserve": u32::MAX,
                "driver": false,
                "verbose": false,
                "console_updates": false,
            }),
        ];
        let mut changes = vec![Change::Start, Change::Stop, Change::Restart];
        for settings in settings {
            changes.push(Change::Set(serde_json::from_value(settings).unwrap()));
        }
        changes.extend([
            Change::Move,
            Change::CancelMove,
            Change::UseData {
                path: "/older".into(),
                stop: true,
            },
            Change::Log,
            Change::SupportFile,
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
            Change::RetryUpdate,
            Change::GoBack,
            Change::Setup,
            Change::KeepPassword,
            #[cfg(target_os = "macos")]
            Change::Uninstall,
        ]);
        changes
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
    use std::path::Path;

    use super::*;

    fn give_file(path: &Path) -> Input {
        Input {
            file: Some(path.to_owned()),
            ..Input::default()
        }
    }

    #[test]
    fn sends_the_size_and_the_content_of_a_file() {
        let path = std::env::temp_dir().join(format!("synnax-content-{}", std::process::id()));
        std::fs::write(&path, "a Core").unwrap();
        let update = Change::UpdateFile { when_idle: false };
        let content = open_content(&update, give_file(&path)).unwrap().unwrap();
        assert_eq!(content.size, [0, 0, 0, 0, 0, 0, 0, 6]);
        // The command reads no more than the size that it got.
        std::fs::write(&path, "a Core that grew").unwrap();
        let mut sent = Vec::new();
        content.send(&mut sent).unwrap();
        assert_eq!(sent, b"a Core");
        assert!(
            open_content(&Change::GoBack, give_file(&path))
                .unwrap()
                .is_none()
        );
        std::fs::remove_file(&path).unwrap();
        for input in [give_file(&path), Input::default()] {
            assert!(open_content(&update, input).is_err());
        }
    }

    #[test]
    fn sends_the_size_and_the_bytes_of_a_text() {
        for (text, size) in [("", 0), ("a b", 3), ("café", 5)] {
            let password = Input {
                password: Some(text.into()),
                ..Input::default()
            };
            let folder = Input {
                folder: Some(text.into()),
                ..Input::default()
            };
            for (change, input) in [(Change::Setup, password), (Change::Move, folder)] {
                let content = open_content(&change, input).unwrap().unwrap();
                assert_eq!(content.size, [0, 0, 0, 0, 0, 0, 0, size]);
                let mut sent = Vec::new();
                content.send(&mut sent).unwrap();
                assert_eq!(sent, text.as_bytes());
            }
        }
        for change in [Change::Setup, Change::Move] {
            assert!(open_content(&change, Input::default()).is_err());
        }
    }

    #[test]
    fn reads_the_data_of_an_answer() {
        for (answer, want) in [("ok\n", ""), ("ok 4\na\nb\n", "a\nb\n")] {
            assert_eq!(read_answer(answer.as_bytes()).unwrap(), want.as_bytes());
        }
    }

    #[test]
    fn reads_why_a_command_failed() {
        for (answer, want) in [
            ("no license\n", "no license"),
            ("ok, but no license\n", "ok, but no license"),
            ("ok", "the Core service gave no answer"),
            ("", "the Core service gave no answer"),
            ("ok 4\na\n", "the Core service sent a part of its answer"),
            ("ok\na\n", "the Core service sent a part of its answer"),
        ] {
            let Err(Refusal::Failed(reason)) = read_answer(answer.as_bytes()) else {
                panic!("{answer:?} is a failure");
            };
            assert_eq!(reason, want);
        }
    }
}
