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
use crate::watch::Watcher;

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
    /// An arrow, for a new release of a Core that works.
    Update,
}

impl Frame {
    const COUNT: u32 = 8;

    /// Returns the frame of the snapshot at the given step of a motion.
    fn of(snapshot: &Snapshot, step: u8) -> Self {
        match snapshot.condition {
            Condition::Running if snapshot.full_disk().is_some() || snapshot.is_setup_left() => {
                Self::Problem
            }
            Condition::Running if snapshot.offer().is_some() => Self::Update,
            Condition::Running => Self::Plain,
            Condition::Starting | Condition::Stopping | Condition::Updating | Condition::Moving => {
                Self::Busy(step % 3)
            }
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
            Self::Update => 7,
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
        Condition::Updating => "Updating",
        Condition::Moving => "Moving data",
        Condition::Held | Condition::Stopped => "Stopped",
        Condition::Crashed => "Stopped by itself",
        Condition::Failed => "Can't start",
        Condition::Unknown => "Can't tell",
    }
}

/// Windows shows no more UTF-16 units of a tooltip.
const MAX_TOOLTIP: usize = 127;

fn tooltip(snapshot: &Snapshot) -> String {
    if let Some(data) = snapshot.full_disk() {
        const WORDS: &str = "Synnax Core: Data is not being saved. Free space on the disk";
        let named = format!("{WORDS} that holds {data}");
        return if named.encode_utf16().count() <= MAX_TOOLTIP {
            named
        } else {
            format!("{WORDS} of its data")
        };
    }
    if snapshot.awaits_older() {
        return "Synnax Core: Copying data".to_owned();
    }
    let title = title(snapshot.condition);
    if snapshot.is_setup_left() {
        return format!("Synnax Core: {title}, and one step of the setup is left");
    }
    match snapshot.offer() {
        Some(version) if snapshot.condition == Condition::Running => {
            format!("Synnax Core: {title}, and version {version} is out")
        }
        _ => format!("Synnax Core: {title}"),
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
                app.state::<Watcher>().check_firewall();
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
    shown: Option<(Vec<u8>, String, bool)>,
}

impl Icon {
    /// Makes the icon match the snapshot. Each call moves the dots of a busy icon on.
    pub fn show(&mut self, app: &AppHandle, snapshot: &Snapshot) {
        self.step = (self.step + 1) % 3;
        let tooltip = tooltip(snapshot);
        let image = Frame::of(snapshot, self.step).cut(&sheet(app));
        let next = Some((image.rgba().to_vec(), tooltip.clone(), snapshot.icon_hidden));
        if self.shown == next {
            return;
        }
        let Some(icon) = app.tray_by_id(ID) else {
            return;
        };
        let result = icon
            .set_icon_templated(Some(image))
            .and_then(|()| icon.set_tooltip(Some(tooltip)))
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
    use serde_json::{Value, json};

    use super::*;

    #[test]
    fn cuts_each_frame() {
        // Two lines of eight frames with one pixel each, which holds its own place.
        let pixels: Vec<u8> = (0..16).flat_map(|i| [i, i, i, 255]).collect();
        let sheet = Image::new(&pixels, 8, 2);
        assert_eq!(
            Frame::Problem.cut(&sheet).rgba(),
            [5, 5, 5, 255, 13, 13, 13, 255]
        );
        assert_eq!(Frame::Busy(2).cut(&sheet).rgba()[..4], [3, 3, 3, 255]);
    }

    #[test]
    fn moves_only_a_busy_icon() {
        for (condition, moves) in [
            (Condition::Starting, true),
            (Condition::Updating, true),
            (Condition::Held, false),
        ] {
            let snapshot = Snapshot::new(condition);
            assert_eq!(Frame::of(&snapshot, 0) != Frame::of(&snapshot, 1), moves);
        }
    }

    #[test]
    fn shows_the_setup_that_is_left_until_it_is_done() {
        let mut snapshot = Snapshot::new(Condition::Running);
        snapshot.latest = "0.64.0".parse().ok();
        snapshot.state = Some(serde_json::json!({ "setup": { "username": "synnax" } }));
        assert_eq!(Frame::of(&snapshot, 0), Frame::Problem);
        assert_eq!(
            tooltip(&snapshot),
            "Synnax Core: Running, and one step of the setup is left"
        );
        // A Core that does not serve cannot take a password.
        snapshot.condition = Condition::Held;
        assert_eq!(Frame::of(&snapshot, 0), Frame::Stopped);
        assert_eq!(tooltip(&snapshot), "Synnax Core: Stopped");
        snapshot.condition = Condition::Running;
        snapshot.state = Some(serde_json::json!({}));
        assert_eq!(Frame::of(&snapshot, 0), Frame::Update);
    }

    #[test]
    fn says_that_the_data_of_an_older_core_is_copied() {
        let setup = json!({ "username": "synnax" });
        let shared = json!({ "username": "synnax", "shared": true });
        for (condition, setup, older, phase, words) in [
            (Condition::Running, &setup, true, "copying", "Copying data"),
            (Condition::Failed, &setup, true, "waiting", "Copying data"),
            (
                Condition::Moving,
                &Value::Null,
                true,
                "switching",
                "Copying data",
            ),
            (
                Condition::Moving,
                &Value::Null,
                false,
                "switching",
                "Moving data",
            ),
            (Condition::Running, &Value::Null, true, "copying", "Running"),
            (Condition::Failed, &setup, true, "failed", "Can't start"),
            (
                Condition::Running,
                &shared,
                true,
                "done",
                "Running, and one step of the setup is left",
            ),
        ] {
            let mut snapshot = Snapshot::new(condition);
            snapshot.state = Some(json!({ "setup": setup }));
            snapshot.data_move = Some(json!({ "older": older, "phase": phase }));
            assert_eq!(tooltip(&snapshot), format!("Synnax Core: {words}"));
        }
    }

    #[test]
    fn shows_a_new_release_on_a_core_that_works() {
        for (condition, frame, words) in [
            (
                Condition::Running,
                Frame::Update,
                "Synnax Core: Running, and version 0.64.0 is out",
            ),
            (Condition::Held, Frame::Stopped, "Synnax Core: Stopped"),
        ] {
            let mut snapshot = Snapshot::new(condition);
            assert_ne!(Frame::of(&snapshot, 0), Frame::Update);
            snapshot.latest = "0.64.0".parse().ok();
            assert_eq!(Frame::of(&snapshot, 0), frame);
            assert_eq!(tooltip(&snapshot), words);
        }
    }

    #[test]
    fn shows_no_release_that_the_core_refuses() {
        for (refused, latest, frame, words) in [
            (
                Some("0.64.0"),
                "0.64.0",
                Frame::Plain,
                "Synnax Core: Running",
            ),
            (
                Some("0.64.0"),
                "0.65.0",
                Frame::Update,
                "Synnax Core: Running, and version 0.65.0 is out",
            ),
            (
                None,
                "0.64.0",
                Frame::Update,
                "Synnax Core: Running, and version 0.64.0 is out",
            ),
        ] {
            let mut snapshot = Snapshot::new(Condition::Running);
            snapshot.latest = latest.parse().ok();
            snapshot.refused = refused.and_then(|refused| refused.parse().ok());
            assert_eq!(Frame::of(&snapshot, 0), frame);
            assert_eq!(tooltip(&snapshot), words);
        }
    }

    #[test]
    fn says_what_to_do_when_the_disk_is_full() {
        let long = format!(r"D:\{}\data", "x".repeat(80));
        for (data, end) in [
            (
                r"C:\ProgramData\Synnax\data",
                r"that holds C:\ProgramData\Synnax\data",
            ),
            (long.as_str(), "of its data"),
        ] {
            let mut snapshot = Snapshot::new(Condition::Running);
            snapshot.latest = "0.64.0".parse().ok();
            for setup in [Value::Null, json!({ "username": "synnax" })] {
                snapshot.state = Some(json!({ "data": data, "disk_full": true, "setup": setup }));
                assert_eq!(Frame::of(&snapshot, 0), Frame::Problem);
                let words = tooltip(&snapshot);
                assert!(words.starts_with("Synnax Core: Data is not being saved. Free space"));
                assert!(words.ends_with(end), "{words}");
                assert!(words.encode_utf16().count() <= MAX_TOOLTIP);
            }
        }
    }
}
