// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//! A tray tool that shows the state of the Core on this computer and controls it.

#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]

mod panel;
mod tray;
mod window;

use panel::Panel;
use tauri::{AppHandle, Manager, RunEvent};

/// Starts the tool with its icon only, as the login entry does.
const BACKGROUND: &str = "--background";

fn main() {
    tauri::Builder::default()
        .invoke_handler(tauri::generate_handler![
            close_panel,
            resize_panel,
            open_window
        ])
        .setup(|app| {
            let app = app.handle();
            #[cfg(target_os = "macos")]
            app.set_activation_policy(tauri::ActivationPolicy::Accessory)?;
            app.manage(Panel::new(app)?);
            tray::open(app)?;
            if !std::env::args().any(|arg| arg == BACKGROUND) {
                window::open(app)?;
            }
            Ok(())
        })
        .build(tauri::generate_context!())
        .expect("failed to build the tool")
        .run(|app, event| match event {
            // The tool stays in the tray after its window closes.
            RunEvent::ExitRequested {
                api, code: None, ..
            } => api.prevent_exit(),
            // A second start from Finder or Spotlight reaches the tool that runs.
            #[cfg(target_os = "macos")]
            RunEvent::Reopen { .. } => {
                if let Err(e) = window::open(app) {
                    eprintln!("failed to open the window: {e}");
                }
            }
            _ => {}
        });
}

#[tauri::command]
fn close_panel(app: AppHandle) {
    app.state::<Panel>().close();
}

#[tauri::command]
fn resize_panel(app: AppHandle, height: f64) {
    app.state::<Panel>().resize(height);
}

// Windows blocks forever when a command that is not async makes a window.
#[tauri::command]
async fn open_window(app: AppHandle) -> tauri::Result<()> {
    window::open(&app)
}
