// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

use std::io::ErrorKind;
use std::path::{Path, PathBuf};

use windows::Win32::Foundation::ERROR_FILE_NOT_FOUND;
use windows::Win32::System::Com::{
    CLSCTX_INPROC_SERVER, COINIT_APARTMENTTHREADED, CoCreateInstance, CoInitializeEx, IPersistFile,
};
use windows::Win32::UI::Shell::{
    FOLDERID_CommonPrograms, IShellLinkW, KF_FLAG_DEFAULT, SHGetKnownFolderPath, ShellLink,
};
use windows::core::{HSTRING, Interface};

use super::Result;
use crate::BACKGROUND;

const NAME: &str = "Synnax Core";
/// The programs that Windows starts when a user logs in.
const RUN: &str = r"Software\Microsoft\Windows\CurrentVersion\Run";
/// The entry of the Core in the list of installed programs, which its installer makes. The
/// installer is a 32-bit program.
const LISTED: &str = r"Software\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\Synnax Core";

/// Adds the tool at `program` to the Start menu, and starts it at each login. It also
/// makes Windows list the version of the Core that this tool came with.
pub fn register(program: &Path) -> Result {
    let program = program.to_str().ok_or("the path of the tool is not text")?;
    windows_registry::LOCAL_MACHINE
        .create(RUN)?
        .set_string(NAME, format!("\"{program}\" {BACKGROUND}"))?;
    // SAFETY: This thread makes its first use of COM here, and the shell link keeps no
    // pointer to the text.
    unsafe {
        CoInitializeEx(None, COINIT_APARTMENTTHREADED).ok()?;
        let link: IShellLinkW = CoCreateInstance(&ShellLink, None, CLSCTX_INPROC_SERVER)?;
        link.SetPath(&HSTRING::from(program))?;
        link.cast::<IPersistFile>()?
            .Save(&HSTRING::from(shortcut()?.as_path()), true)?;
    }
    list_version()
}

/// Puts the version of this tool in the entry of the Core. A Core with no installer has
/// no entry.
fn list_version() -> Result {
    let entry = match windows_registry::LOCAL_MACHINE
        .options()
        .read()
        .write()
        .open(LISTED)
    {
        Err(e) if e.code() == ERROR_FILE_NOT_FOUND.to_hresult() => return Ok(()),
        entry => entry?,
    };
    let version = std::fs::read_to_string(std::env::current_exe()?.with_file_name("version"))?;
    Ok(entry.set_string("DisplayVersion", version.trim())?)
}

pub fn unregister() -> Result {
    let run = windows_registry::LOCAL_MACHINE.create(RUN)?;
    if run.get_string(NAME).is_ok() {
        run.remove_value(NAME)?;
    }
    match std::fs::remove_file(shortcut()?) {
        Err(e) if e.kind() != ErrorKind::NotFound => Err(e.into()),
        _ => Ok(()),
    }
}

/// Returns the path of the entry in the Start menu of all users.
fn shortcut() -> std::result::Result<PathBuf, Box<dyn std::error::Error>> {
    // SAFETY: Windows gives a new text, which this leaks once in a short process.
    let programs = unsafe {
        SHGetKnownFolderPath(&FOLDERID_CommonPrograms, KF_FLAG_DEFAULT, None)?.to_string()?
    };
    Ok(Path::new(&programs).join(format!("{NAME}.lnk")))
}
