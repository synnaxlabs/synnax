// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//! The panel that a click on the icon opens.

mod place;

#[cfg(target_os = "macos")]
#[path = "macos.rs"]
mod native;
#[cfg(windows)]
#[path = "windows.rs"]
mod native;

use tauri::{AppHandle, Rect, WebviewUrl, WebviewWindowBuilder};

const LABEL: &str = "panel";
/// The height until the page reports its own.
const HEIGHT: f64 = 320.0;

/// The panel. It exists while the tool does, so that it opens at once.
pub struct Panel(native::Panel);

impl Panel {
    /// Makes the panel. It stays hidden until [`Panel::toggle`].
    pub fn new(app: &AppHandle) -> tauri::Result<Self> {
        let page =
            WebviewWindowBuilder::new(app, LABEL, WebviewUrl::App("index.html#panel".into()))
                .title("Synnax Core Manager")
                .inner_size(place::WIDTH, HEIGHT)
                .resizable(false)
                .decorations(false)
                .skip_taskbar(true)
                .always_on_top(true)
                .visible(false)
                .build()?;
        Ok(Self(native::Panel::new(page)?))
    }

    /// Opens the panel at the icon, or closes it when it is open.
    pub fn toggle(&self, icon: Rect) {
        self.0.toggle(icon);
    }

    /// Gives the panel the height of its page.
    pub fn resize(&self, height: f64) {
        self.0.resize(height);
    }

    pub fn close(&self) {
        self.0.close();
    }
}
