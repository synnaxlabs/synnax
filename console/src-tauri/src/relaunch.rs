// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//! Restarts the program on macOS in front and without a second Dock icon. Tauri opens
//! the new process in the background while the old one still runs, and the Dock gives a
//! second instance its own icon. The Dock follows the list of running programs that
//! macOS keeps, and an old process can stay on it for about 0.1 seconds after its exit.
//! Remove this module once Tauri waits for both and opens the new process in front:
//! <https://github.com/tauri-apps/tauri/issues/16449>.

use std::ffi::OsString;
use std::io;
use std::os::unix::process::CommandExt;
use std::path::Path;
use std::process::{self, Child, Command, Stdio};

use tauri::{AppHandle, Manager, RESTART_EXIT_CODE, RunEvent, Runtime};

/// The system tools that the script calls.
struct Tools<'a> {
    lsappinfo: &'a Path,
    open: &'a Path,
}

/// Waits for the process `$1` to exit, about 10 seconds at most, then for `$2` to stop
/// listing it, about 2 seconds at most. Then it opens the bundle `$4` with `$3`. When
/// that fails, it starts the executable `$5`.
const SCRIPT: &str = r#"pid=$1 lsappinfo=$2 open=$3 bundle=$4 exe=$5
shift 5
listed() { [ -n "$("$lsappinfo" find "pid=$pid" 2>/dev/null)" ]; }
i=0
while kill -0 "$pid" 2>/dev/null && [ "$i" -lt 200 ]; do sleep 0.05; i=$((i + 1)); done
i=0
while listed && [ "$i" -lt 40 ]; do sleep 0.05; i=$((i + 1)); done
"$open" -n "$bundle" --args "$@" || exec "$exe" "$@""#;

/// Takes over the restarts of the program from Tauri.
#[derive(Default)]
pub struct Relaunch {
    requested: bool,
}

impl Relaunch {
    /// Handles an event of the program. It ends the process on the exit of a restart,
    /// so call it after every other handler. Outside a bundle, Tauri does the restart.
    pub fn handle<R: Runtime>(&mut self, app: &AppHandle<R>, event: &RunEvent) {
        match event {
            RunEvent::ExitRequested {
                code: Some(RESTART_EXIT_CODE),
                ..
            } => self.requested = true,
            RunEvent::Exit if self.requested => restart(app),
            _ => {}
        }
    }
}

fn restart<R: Runtime>(app: &AppHandle<R>) {
    let env = app.env();
    let exe = match tauri::process::current_binary(&env) {
        Ok(exe) => exe,
        Err(err) => return eprintln!("failed to find the executable to restart: {err}"),
    };
    let Some(bundle) = bundle(&exe) else {
        return;
    };
    let args = env.args_os.get(1..).unwrap_or_default();
    let tools = Tools {
        lsappinfo: Path::new("/usr/bin/lsappinfo"),
        open: Path::new("/usr/bin/open"),
    };
    match spawn(&tools, process::id(), bundle, &exe, args) {
        Ok(_) => {
            app.cleanup_before_exit();
            process::exit(0);
        }
        Err(err) => eprintln!("failed to start the shell that does the restart: {err}"),
    }
}

/// Returns the bundle that holds the executable, or None outside a bundle.
fn bundle(exe: &Path) -> Option<&Path> {
    let dir = exe.parent().filter(|dir| dir.ends_with("Contents/MacOS"))?;
    dir.ancestors().nth(2)
}

/// Starts a process that outlives this one and opens the bundle once `pid` is gone.
fn spawn(
    tools: &Tools,
    pid: u32,
    bundle: &Path,
    exe: &Path,
    args: &[OsString],
) -> io::Result<Child> {
    Command::new("/bin/sh")
        .args(["-c", SCRIPT, "sh"])
        .arg(pid.to_string())
        .args([tools.lsappinfo, tools.open, bundle, exe])
        .args(args)
        .stdin(Stdio::null())
        .stdout(Stdio::null())
        .stderr(Stdio::null())
        .process_group(0)
        .spawn()
}

#[cfg(test)]
mod tests {
    use std::fs;
    use std::os::unix::fs::PermissionsExt;
    use std::path::PathBuf;

    use super::*;

    /// Stands in for a `lsappinfo` that lists no process.
    const UNLISTED: &str = "/usr/bin/true";

    /// Writes an executable shell script.
    fn script(path: PathBuf, body: &str) -> PathBuf {
        fs::write(&path, format!("#!/bin/sh\n{body}\n")).unwrap();
        fs::set_permissions(&path, fs::Permissions::from_mode(0o755)).unwrap();
        path
    }

    #[test]
    fn opens_the_bundle_only_after_the_old_process_exits() {
        let dir = tempfile::tempdir().unwrap();
        let out = dir.path().join("out");
        let mut old = Command::new("/bin/cat")
            .stdin(Stdio::piped())
            .spawn()
            .unwrap();
        let pid = old.id();
        let open = script(
            dir.path().join("open"),
            &format!(
                "kill -0 {pid} 2>/dev/null && echo alive >> '{out}'\n\
                 printf '%s\\n' \"$@\" >> '{out}'",
                out = out.display()
            ),
        );
        let args = ["synnax://a b".into(), "--flag".into()];
        let bundle = Path::new("/Applications/Synnax Desktop.app");
        let tools = Tools {
            lsappinfo: Path::new(UNLISTED),
            open: &open,
        };
        let mut waiter = spawn(&tools, pid, bundle, Path::new("/unused"), &args).unwrap();
        // Several polls of the waiter pass while the old process still runs.
        std::thread::sleep(std::time::Duration::from_millis(300));
        assert!(!out.exists());
        drop(old.stdin.take());
        old.wait().unwrap();
        assert!(waiter.wait().unwrap().success());
        assert_eq!(
            fs::read_to_string(out).unwrap(),
            "-n\n/Applications/Synnax Desktop.app\n--args\nsynnax://a b\n--flag\n"
        );
    }

    #[test]
    fn opens_the_bundle_only_after_macos_stops_listing_the_old_process() {
        let dir = tempfile::tempdir().unwrap();
        let (listed, out) = (dir.path().join("listed"), dir.path().join("out"));
        fs::write(&listed, "").unwrap();
        let mut old = Command::new("/usr/bin/true").spawn().unwrap();
        let pid = old.id();
        old.wait().unwrap();
        let lsappinfo = script(
            dir.path().join("lsappinfo"),
            &format!(
                "[ \"$*\" = 'find pid={pid}' ] && [ -e '{}' ] && echo 'ASN:0x0-0x1:'",
                listed.display()
            ),
        );
        let open = script(
            dir.path().join("open"),
            &format!("echo opened > '{}'", out.display()),
        );
        let tools = Tools {
            lsappinfo: &lsappinfo,
            open: &open,
        };
        let mut waiter = spawn(&tools, pid, dir.path(), Path::new("/unused"), &[]).unwrap();
        // Several polls of the waiter pass while macOS still lists the old process.
        std::thread::sleep(std::time::Duration::from_millis(300));
        assert!(!out.exists());
        fs::remove_file(listed).unwrap();
        assert!(waiter.wait().unwrap().success());
        assert_eq!(fs::read_to_string(out).unwrap(), "opened\n");
    }

    #[test]
    fn opens_the_bundle_when_macos_never_stops_listing_the_old_process() {
        let dir = tempfile::tempdir().unwrap();
        let out = dir.path().join("out");
        let mut old = Command::new("/usr/bin/true").spawn().unwrap();
        let pid = old.id();
        old.wait().unwrap();
        let open = script(
            dir.path().join("open"),
            &format!("echo opened > '{}'", out.display()),
        );
        let tools = Tools {
            // Prints its arguments, so it lists the process at every poll.
            lsappinfo: Path::new("/bin/echo"),
            open: &open,
        };
        let start = std::time::Instant::now();
        let mut waiter = spawn(&tools, pid, dir.path(), Path::new("/unused"), &[]).unwrap();
        assert!(waiter.wait().unwrap().success());
        assert!(start.elapsed() < std::time::Duration::from_secs(10));
        assert_eq!(fs::read_to_string(out).unwrap(), "opened\n");
    }

    #[test]
    fn starts_the_executable_when_the_bundle_does_not_open() {
        let dir = tempfile::tempdir().unwrap();
        let out = dir.path().join("out");
        let exe = script(
            dir.path().join("exe"),
            &format!("printf '%s\\n' \"$@\" > '{}'", out.display()),
        );
        let mut old = Command::new("/usr/bin/true").spawn().unwrap();
        let pid = old.id();
        old.wait().unwrap();
        let tools = Tools {
            lsappinfo: Path::new(UNLISTED),
            open: Path::new("/usr/bin/false"),
        };
        let args = ["a b".into()];
        let mut waiter = spawn(&tools, pid, dir.path(), &exe, &args).unwrap();
        assert!(waiter.wait().unwrap().success());
        assert_eq!(fs::read_to_string(out).unwrap(), "a b\n");
    }

    #[test]
    fn finds_the_bundle_of_an_executable() {
        assert_eq!(
            bundle(Path::new(
                "/Applications/Synnax.app/Contents/MacOS/synnax-console"
            )),
            Some(Path::new("/Applications/Synnax.app"))
        );
        assert_eq!(bundle(Path::new("/repo/target/debug/synnax-console")), None);
    }
}
