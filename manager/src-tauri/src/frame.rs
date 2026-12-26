// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//! What Windows draws around the pages, in the colors of the pages.

use tauri::{Theme, WebviewWindow, WindowEvent};
use windows::Win32::Foundation::HWND;
use windows::Win32::Graphics::Dwm::{
    DWMWA_BORDER_COLOR, DWMWA_CAPTION_COLOR, DWMWA_WINDOW_CORNER_PREFERENCE, DWMWCP_ROUND,
    DWMWINDOWATTRIBUTE, DwmSetWindowAttribute,
};

/// The colors of a part in the dark and the light theme, as 0xRRGGBB.
struct Colors {
    dark: u32,
    light: u32,
}

/// --pluto-gray-l0, the background of the window.
const TITLE_BAR: Colors = Colors {
    dark: 0x04_05_06,
    light: 0xfd_fd_ff,
};
/// --pluto-gray-l6, the color of the border that macOS gets from the page.
const BORDER: Colors = Colors {
    dark: 0x36_39_3f,
    light: 0xcc_d0_d5,
};

/// Makes the title bar one surface with the page of the window.
pub fn join_title_bar(window: &WebviewWindow) -> tauri::Result<()> {
    color(window, DWMWA_CAPTION_COLOR, &TITLE_BAR)
}

/// Gives the panel, which has no title bar, the border and the corners of a menu.
pub fn round(panel: &WebviewWindow) -> tauri::Result<()> {
    set(panel, DWMWA_WINDOW_CORNER_PREFERENCE, DWMWCP_ROUND.0)?;
    color(panel, DWMWA_BORDER_COLOR, &BORDER)
}

/// Draws the part in its color now, and again when the theme changes.
fn color(
    window: &WebviewWindow,
    part: DWMWINDOWATTRIBUTE,
    colors: &'static Colors,
) -> tauri::Result<()> {
    let draw = move |window: &WebviewWindow, theme: Theme| {
        let color = if theme == Theme::Dark {
            colors.dark
        } else {
            colors.light
        };
        // Windows takes the red in the lowest byte.
        set(window, part, (color.swap_bytes() >> 8).cast_signed())
    };
    draw(window, window.theme()?)?;
    let drawn = window.clone();
    window.on_window_event(move |event| {
        if let WindowEvent::ThemeChanged(theme) = event
            && let Err(e) = draw(&drawn, *theme)
        {
            eprintln!("failed to color the frame: {e}");
        }
    });
    Ok(())
}

fn set(window: &WebviewWindow, part: DWMWINDOWATTRIBUTE, value: i32) -> tauri::Result<()> {
    let window = HWND(window.hwnd()?.0);
    // SAFETY: Each part takes a number of this size, which lives until after the call.
    let result = unsafe {
        DwmSetWindowAttribute(
            window,
            part,
            (&raw const value).cast(),
            size_of_val(&value) as u32,
        )
    };
    // Windows 10 knows none of these parts, and keeps its own look.
    if let Err(e) = result {
        eprintln!("Windows does not draw a part of the frame: {e}");
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn has_the_colors_of_the_pages() {
        let dark = include_str!("../../../lyra/src/theming/static/theme-dark.css");
        let light = include_str!("../../../lyra/src/theming/static/theme-light.css");
        for (name, colors) in [("gray-l0", TITLE_BAR), ("gray-l6", BORDER)] {
            for (theme, color) in [(dark, colors.dark), (light, colors.light)] {
                let token = format!("--pluto-{name}: #{color:06x};");
                assert!(theme.contains(&token), "no theme has {token}");
            }
        }
    }
}
