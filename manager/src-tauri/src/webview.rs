// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//! What the tool does on a computer without WebView2, which draws its pages. Only the
//! icon works there.

use std::process::Command;
use std::sync::atomic::{AtomicBool, Ordering};
use std::thread;

use tauri::{AppHandle, Manager};
use windows::Win32::UI::WindowsAndMessaging::{MB_ICONINFORMATION, MB_SETFOREGROUND, MessageBoxW};
use windows::core::w;

use crate::copy::Successor;
use crate::panel::Panel;

/// Whether the message is open.
#[derive(Default)]
pub struct Notice(AtomicBool);

/// Returns whether the computer had no WebView2 when the tool started.
pub fn is_missing(app: &AppHandle) -> bool {
    app.try_state::<Panel>().is_none()
}

/// Says how to get WebView2, or starts the tool again when it is there by now.
pub fn explain(app: &AppHandle) {
    if tauri::webview_version().is_ok() {
        match std::env::current_exe() {
            Ok(program) => {
                app.state::<Successor>().set(Command::new(program));
                app.exit(0);
            }
            Err(e) => eprintln!("failed to start the tool again: {e}"),
        }
        return;
    }
    if app.state::<Notice>().0.swap(true, Ordering::Relaxed) {
        return;
    }
    let app = app.clone();
    // The message blocks its thread until the user closes it.
    thread::spawn(move || {
        // SAFETY: The texts are constants, and the message has no parent.
        unsafe {
            MessageBoxW(
                None,
                w!(
                    "To open this tool, Windows needs Microsoft Edge WebView2, which this computer does not have.\n\nThe Synnax Core installer for Windows brings it. Run synnax-setup again, then click the icon. The Core keeps its data and settings."
                ),
                w!("Synnax Core"),
                MB_ICONINFORMATION | MB_SETFOREGROUND,
            );
        }
        app.state::<Notice>().0.store(false, Ordering::Relaxed);
    });
}
