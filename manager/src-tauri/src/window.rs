// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//! The window of the tool.

use tauri::{AppHandle, Manager, WebviewUrl, WebviewWindowBuilder};

use crate::watch::Watcher;

pub const LABEL: &str = "window";
const WIDTH: f64 = 420.0;
/// The height of the page, which draws a title bar of 42 on macOS.
#[cfg(target_os = "macos")]
const HEIGHT: f64 = 668.0;
/// The height below the title bar of Windows, which takes 32. Windows leaves 672 above
/// its taskbar on a Full HD screen at 150 %.
#[cfg(windows)]
const HEIGHT: f64 = 626.0;

/// Opens the window, or brings it to the front when it is open.
pub fn open(app: &AppHandle) -> tauri::Result<()> {
    #[cfg(windows)]
    if crate::webview::is_missing(app) {
        crate::webview::explain(app);
        return Ok(());
    }
    app.state::<Watcher>().check_firewall();
    // Without this, macOS shows the window in no window switcher.
    #[cfg(target_os = "macos")]
    app.set_activation_policy(tauri::ActivationPolicy::Regular)?;
    if let Some(window) = app.get_webview_window(LABEL) {
        window.unminimize()?;
        return window.set_focus();
    }
    let builder =
        WebviewWindowBuilder::new(app, LABEL, WebviewUrl::App("index.html#window".into()))
            .title("Synnax Core Manager")
            .inner_size(WIDTH, HEIGHT)
            .resizable(false)
            .maximizable(false)
            .center();
    #[cfg(target_os = "macos")]
    let builder = builder
        .title_bar_style(tauri::TitleBarStyle::Overlay)
        .hidden_title(true);
    let window = builder.build()?;
    #[cfg(windows)]
    crate::frame::join_title_bar(&window)?;
    window.set_focus()?;
    #[cfg(target_os = "macos")]
    {
        let app = app.clone();
        window.on_window_event(move |event| {
            if !matches!(event, tauri::WindowEvent::Destroyed) {
                return;
            }
            if let Err(e) = app.set_activation_policy(tauri::ActivationPolicy::Accessory) {
                eprintln!("failed to leave the Dock: {e}");
            }
        });
    }
    Ok(())
}
