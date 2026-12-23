// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//! The icon in the menu bar of macOS or the notification area of Windows.

use tauri::tray::{MouseButtonState, TrayIconBuilder, TrayIconEvent};
use tauri::{AppHandle, Manager};

use crate::panel::Panel;

const ID: &str = "core";

/// Shows the icon. A click on it opens or closes the panel.
pub fn open(app: &AppHandle) -> tauri::Result<()> {
    TrayIconBuilder::with_id(ID)
        .icon_templated(tauri::include_image!("icons/tray.png"))
        .tooltip("Synnax Core")
        .on_tray_icon_event(|icon, event| {
            if let TrayIconEvent::Click {
                rect,
                button_state: MouseButtonState::Up,
                ..
            } = event
            {
                icon.app_handle().state::<Panel>().toggle(rect);
            }
        })
        .build(app)?;
    Ok(())
}

/// Draws the icon as pressed while the panel is open, as a menu does.
#[cfg(target_os = "macos")]
pub fn highlight(app: &AppHandle, on: bool) {
    use objc2::MainThreadMarker;

    let Some(icon) = app.tray_by_id(ID) else {
        return;
    };
    let result = icon.with_inner_tray_icon(move |icon| {
        let Some(mtm) = MainThreadMarker::new() else {
            return;
        };
        if let Some(button) = icon.ns_status_item().and_then(|item| item.button(mtm)) {
            button.highlight(on);
        }
    });
    if let Err(e) = result {
        eprintln!("failed to highlight the icon: {e}");
    }
}
