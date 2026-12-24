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
pub use macos::{change, host, is_file_vault_on, observe, open_url, state_dir};
#[cfg(windows)]
pub use windows::{change, host, is_file_vault_on, is_taskbar_light, observe, open_url, state_dir};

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

/// Reads the answer of a `synnax service` command: "ok", or why it failed.
fn read_answer(answer: &str) -> Result<(), Refusal> {
    match answer.strip_suffix('\n') {
        Some("ok") => Ok(()),
        Some(reason) => Err(Refusal::Failed(reason.to_owned())),
        None => Err(Refusal::Failed("the Core service gave no answer".into())),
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
