// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

use std::fs::{self, Permissions};
use std::io::ErrorKind;
use std::os::unix::fs::PermissionsExt;
use std::path::Path;

use super::Result;
use crate::BACKGROUND;

/// The job that starts the tool when a user logs in.
const JOB: &str = "/Library/LaunchAgents/com.synnaxlabs.core.manager.plist";

fn job(program: &str) -> String {
    let program = program
        .replace('&', "&amp;")
        .replace('<', "&lt;")
        .replace('>', "&gt;");
    format!(
        r#"<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN"
    "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>Label</key>
    <string>com.synnaxlabs.core.manager</string>
    <key>ProgramArguments</key>
    <array>
        <string>{program}</string>
        <string>{BACKGROUND}</string>
    </array>
    <key>RunAtLoad</key>
    <true/>
    <key>LimitLoadToSessionType</key>
    <string>Aqua</string>
    <key>ProcessType</key>
    <string>Interactive</string>
</dict>
</plist>
"#
    )
}

/// Starts the tool at `program` at each login.
pub fn register(program: &Path) -> Result {
    let program = program.to_str().ok_or("the path of the tool is not text")?;
    fs::write(JOB, job(program))?;
    // launchd refuses a job that others can write, and the Core hides its new files.
    fs::set_permissions(JOB, Permissions::from_mode(0o644))?;
    Ok(())
}

pub fn unregister() -> Result {
    match fs::remove_file(JOB) {
        Err(e) if e.kind() != ErrorKind::NotFound => Err(e.into()),
        _ => Ok(()),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn escapes_the_path() {
        assert!(
            job("/A & B/tool").contains("<string>/A &amp; B/tool</string>"),
            "a path is text in the job file"
        );
    }
}
