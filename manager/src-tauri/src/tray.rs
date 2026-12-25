// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//! The icon in the menu bar of macOS or the notification area of Windows.

use tauri::image::Image;
use tauri::tray::{MouseButtonState, TrayIconBuilder, TrayIconEvent};
use tauri::{AppHandle, Manager, include_image};

use crate::panel::Panel;
use crate::snapshot::{Condition, Snapshot};

const ID: &str = "core";

/// The frames of each image, in the order of `scripts/icons.ts`.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
enum Frame {
    Plain,
    /// Three dots, of which the one with this index is faint.
    Busy(u8),
    Stopped,
    Problem,
    Unknown,
}

impl Frame {
    const COUNT: u32 = 7;

    /// Returns the frame of the condition at the given step of a motion.
    fn of(condition: Condition, step: u8) -> Self {
        match condition {
            Condition::Running => Self::Plain,
            Condition::Starting | Condition::Stopping => Self::Busy(step % 3),
            Condition::Held | Condition::Stopped => Self::Stopped,
            Condition::Crashed | Condition::Failed => Self::Problem,
            Condition::Unknown => Self::Unknown,
        }
    }

    fn index(self) -> u32 {
        match self {
            Self::Plain => 0,
            Self::Busy(dot) => 1 + u32::from(dot),
            Self::Stopped => 4,
            Self::Problem => 5,
            Self::Unknown => 6,
        }
    }

    /// Cuts this frame out of `sheet`, which holds all of them side by side.
    fn cut(self, sheet: &Image<'_>) -> Image<'static> {
        let size = sheet.width() / Self::COUNT;
        let (width, start) = (4 * size as usize, 4 * (self.index() * size) as usize);
        let pixels = sheet
            .rgba()
            .chunks_exact(4 * sheet.width() as usize)
            .flat_map(|line| &line[start..start + width])
            .copied()
            .collect();
        Image::new_owned(pixels, size, size)
    }
}

#[cfg(target_os = "macos")]
fn sheet(_: &AppHandle) -> Image<'static> {
    include_image!("icons/tray-macos.png")
}

/// Returns the image for the color and the scale of the taskbar.
#[cfg(windows)]
fn sheet(app: &AppHandle) -> Image<'static> {
    let small = app
        .primary_monitor()
        .ok()
        .flatten()
        .is_some_and(|monitor| monitor.scale_factor() <= 1.0);
    match (crate::service::is_taskbar_light(), small) {
        (true, true) => include_image!("icons/tray-light-16.png"),
        (true, false) => include_image!("icons/tray-light-32.png"),
        (false, true) => include_image!("icons/tray-dark-16.png"),
        (false, false) => include_image!("icons/tray-dark-32.png"),
    }
}

/// The words of the tooltip, which match the titles in `src/core/describe.ts`.
fn title(condition: Condition) -> &'static str {
    match condition {
        Condition::Running => "Running",
        Condition::Starting => "Starting",
        Condition::Stopping => "Stopping",
        Condition::Held | Condition::Stopped => "Stopped",
        Condition::Crashed => "Stopped by itself",
        Condition::Failed => "Can't start",
        Condition::Unknown => "Can't tell",
    }
}

/// Puts the icon in the tray. A click on it opens and closes the panel.
pub fn open(app: &AppHandle) -> tauri::Result<()> {
    TrayIconBuilder::with_id(ID)
        .icon_templated(Frame::Plain.cut(&sheet(app)))
        .tooltip("Synnax Core")
        .on_tray_icon_event(|icon, event| {
            if let TrayIconEvent::Click {
                rect,
                button_state: MouseButtonState::Up,
                ..
            } = event
            {
                let app = icon.app_handle();
                #[cfg(windows)]
                if crate::webview::is_missing(app) {
                    return crate::webview::explain(app);
                }
                app.state::<Panel>().toggle(rect);
            }
        })
        .build(app)?;
    Ok(())
}

/// The icon as the user sees it now.
#[derive(Default)]
pub struct Icon {
    step: u8,
    /// The pixels, what the tooltip says, and whether the user hid the icon.
    shown: Option<(Vec<u8>, Condition, bool)>,
}

impl Icon {
    /// Makes the icon match the snapshot. Each call moves the dots of a busy icon on.
    pub fn show(&mut self, app: &AppHandle, snapshot: &Snapshot) {
        self.step = (self.step + 1) % 3;
        let condition = snapshot.condition;
        let image = Frame::of(condition, self.step).cut(&sheet(app));
        let next = Some((image.rgba().to_vec(), condition, snapshot.icon_hidden));
        if self.shown == next {
            return;
        }
        let Some(icon) = app.tray_by_id(ID) else {
            return;
        };
        let result = icon
            .set_icon_templated(Some(image))
            .and_then(|()| icon.set_tooltip(Some(format!("Synnax Core: {}", title(condition)))))
            .and_then(|()| icon.set_visible(!snapshot.icon_hidden));
        match result {
            Ok(()) => self.shown = next,
            Err(e) => eprintln!("failed to change the icon: {e}"),
        }
    }
}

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

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn cuts_each_frame() {
        // Two lines of seven frames with one pixel each, which holds its own place.
        let pixels: Vec<u8> = (0..14).flat_map(|i| [i, i, i, 255]).collect();
        let sheet = Image::new(&pixels, 7, 2);
        assert_eq!(
            Frame::Problem.cut(&sheet).rgba(),
            [5, 5, 5, 255, 12, 12, 12, 255]
        );
        assert_eq!(Frame::Busy(2).cut(&sheet).rgba()[..4], [3, 3, 3, 255]);
    }

    #[test]
    fn moves_only_a_busy_icon() {
        assert_ne!(
            Frame::of(Condition::Starting, 0),
            Frame::of(Condition::Starting, 1)
        );
        assert_eq!(Frame::of(Condition::Held, 0), Frame::of(Condition::Held, 1));
    }
}
