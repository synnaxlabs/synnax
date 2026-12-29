// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//! Sends the data of an older Core to the service of this one. A `synnax` command reads
//! it with the rights of this user, who can open folders that the service cannot.

use std::io::Read;
#[cfg(windows)]
use std::os::windows::process::CommandExt;
use std::path::Path;
use std::process::{Child, Command, Stdio};
use std::thread;
use std::time::Duration;

use super::Refusal;

/// The command that sends the data.
pub const SEND: &str = "service send-data";
/// The time between two looks at the command and at the service.
const INTERVAL: Duration = Duration::from_millis(50);

/// Starts the command that writes the data in the folder `path` to `to`. With `stop`, it
/// stops an older Core that works with the folder first.
pub fn start(program: &Path, path: &str, stop: bool, to: Stdio) -> Result<Child, Refusal> {
    let mut command = Command::new(program);
    // The Core is a console program.
    #[cfg(windows)]
    command.creation_flags(windows::Win32::System::Threading::CREATE_NO_WINDOW.0);
    command
        .args(SEND.split(' '))
        .args(stop.then_some("--stop"))
        .arg(path)
        .stdin(Stdio::null())
        .stdout(to)
        .stderr(Stdio::piped())
        .spawn()
        .map_err(|e| Refusal::Failed(format!("failed to start the `synnax` command: {e}")))
}

/// Waits until the command sent all of the data, and returns why it could not read it.
/// `ended` tells whether the service ended. Then nothing reads the rest, and the answer of
/// the service says why, so this ends the command.
pub fn wait(mut command: Child, ended: impl Fn() -> bool) -> Result<(), Refusal> {
    let errors = command.stderr.take();
    // The command waits while the pipe is full, so the read starts before its end.
    let reason = thread::spawn(move || {
        let mut reason = Vec::new();
        errors.map_or(Ok(0), |mut errors| errors.read_to_end(&mut reason))?;
        std::io::Result::Ok(String::from_utf8_lossy(&reason).trim().to_owned())
    });
    let status = loop {
        if let Some(status) = command.try_wait()? {
            break status;
        }
        if ended() {
            command.kill()?;
            command.wait()?;
            return Ok(());
        }
        thread::sleep(INTERVAL);
    };
    let reason = reason.join().expect("the thread only reads")?;
    // A command that could not write says nothing.
    if status.success() || reason.is_empty() {
        Ok(())
    } else {
        Err(Refusal::Failed(reason))
    }
}
