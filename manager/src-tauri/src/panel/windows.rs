// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

use std::sync::{Arc, Mutex, MutexGuard, PoisonError};

use tauri::{LogicalPosition, LogicalSize, Monitor, Rect, WebviewWindow, WindowEvent};
use windows::Win32::UI::Input::KeyboardAndMouse::{
    GetAsyncKeyState, VIRTUAL_KEY, VK_LBUTTON, VK_RBUTTON,
};

use super::place::{Area, place};

/// Where the panel opens: the icon, and the display that holds it.
#[derive(Clone)]
struct Anchor {
    icon: Area,
    /// The display without its taskbar.
    screen: Area,
    scale: f64,
}

impl Anchor {
    fn new(icon: Rect, monitor: &Monitor) -> Self {
        let scale = monitor.scale_factor();
        let work = monitor.work_area();
        Self {
            icon: area(icon.position.to_logical(scale), icon.size.to_logical(scale)),
            screen: area(work.position.to_logical(scale), work.size.to_logical(scale)),
            scale,
        }
    }
}

fn area(position: LogicalPosition<f64>, size: LogicalSize<f64>) -> Area {
    Area {
        x: position.x,
        y: position.y,
        width: size.width,
        height: size.height,
    }
}

struct State {
    /// None while the panel is closed.
    anchor: Option<Anchor>,
    height: f64,
}

struct Inner {
    page: WebviewWindow,
    state: Mutex<State>,
}

/// The panel on Windows: a window with no title bar above the other windows.
pub struct Panel(Arc<Inner>);

impl Panel {
    pub fn new(page: WebviewWindow) -> tauri::Result<Self> {
        crate::frame::round(&page)?;
        let inner = Arc::new(Inner {
            page: page.clone(),
            state: Mutex::new(State {
                anchor: None,
                height: super::HEIGHT,
            }),
        });
        let weak = Arc::downgrade(&inner);
        page.on_window_event(move |event| {
            // The end of a press on the icon closes the panel. Closing it now would make
            // that press open it again.
            if let WindowEvent::Focused(false) = event
                && let Some(inner) = weak.upgrade()
                && !inner.icon_pressed()
            {
                inner.hide();
            }
        });
        Ok(Self(inner))
    }

    pub fn toggle(&self, icon: Rect) {
        if self.0.state().anchor.is_some() {
            return self.0.hide();
        }
        if let Err(e) = self.0.show(icon) {
            eprintln!("failed to open the panel: {e}");
        }
    }

    pub fn resize(&self, height: f64) {
        self.0.state().height = height;
        if let Err(e) = self.0.fit() {
            eprintln!("failed to resize the panel: {e}");
        }
    }

    pub fn close(&self) {
        self.0.hide();
    }
}

impl Inner {
    fn state(&self) -> MutexGuard<'_, State> {
        self.state.lock().unwrap_or_else(PoisonError::into_inner)
    }

    fn show(&self, icon: Rect) -> tauri::Result<()> {
        let cursor = self.page.cursor_position()?;
        let monitor = match self.page.monitor_from_point(cursor.x, cursor.y)? {
            Some(monitor) => monitor,
            None => match self.page.primary_monitor()? {
                Some(monitor) => monitor,
                None => return Ok(()),
            },
        };
        self.state().anchor = Some(Anchor::new(icon, &monitor));
        self.fit()?;
        self.page.show()?;
        self.page.set_focus()
    }

    /// Gives the panel its place and its height at the current anchor.
    fn fit(&self) -> tauri::Result<()> {
        let state = self.state();
        let (Some(anchor), height) = (state.anchor.clone(), state.height) else {
            return Ok(());
        };
        drop(state);
        let place = place(anchor.icon, anchor.screen, height);
        // The window can still be on a display with another scale, so the pixels are
        // physical ones of the display that it opens on.
        let size = LogicalSize::new(place.width, place.height);
        let position = LogicalPosition::new(place.x, place.y);
        self.page
            .set_position(position.to_physical::<i32>(anchor.scale))?;
        self.page.set_size(size.to_physical::<u32>(anchor.scale))
    }

    fn hide(&self) {
        if self.state().anchor.take().is_none() {
            return;
        }
        if let Err(e) = self.page.hide() {
            eprintln!("failed to close the panel: {e}");
        }
    }

    /// Returns whether a mouse button is down on the icon.
    fn icon_pressed(&self) -> bool {
        let Some(anchor) = self.state().anchor.clone() else {
            return false;
        };
        let Ok(cursor) = self.page.cursor_position() else {
            return false;
        };
        let cursor = cursor.to_logical::<f64>(anchor.scale);
        // SAFETY: The function only reads the state of a key.
        let down = |key: VIRTUAL_KEY| unsafe { GetAsyncKeyState(i32::from(key.0)) } < 0;
        anchor.icon.holds(cursor.x, cursor.y) && (down(VK_LBUTTON) || down(VK_RBUTTON))
    }
}
