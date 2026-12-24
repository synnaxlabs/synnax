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
pub use macos::{change, host, is_file_vault_on, observe, show, state_dir};
#[cfg(windows)]
pub use windows::{change, host, is_file_vault_on, is_taskbar_light, observe, show, state_dir};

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

/// Reads the answer of a `synnax service` command, and returns the data in it. The first
/// line is "ok", "ok" and the size of the data that follows, or why the command failed.
fn read_answer(answer: &[u8]) -> Result<Vec<u8>, Refusal> {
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
mod tests {
    use super::*;

    /// Returns what this tool relies on. The specs of the Core read the same file.
    pub fn contract() -> serde_json::Value {
        serde_json::from_str(include_str!(
            "../../../../core/testdata/manager/requests.json"
        ))
        .unwrap()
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
