// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

/// The width of the panel.
pub const WIDTH: f64 = 280.0;
/// The space between the panel and the icon.
const GAP: f64 = 4.0;
/// The least space between the panel and an edge of the screen.
const MARGIN: f64 = 8.0;

/// A rectangle in logical pixels. Its origin is the top left corner, and y grows down.
#[derive(Clone, Copy, Debug, PartialEq)]
pub struct Area {
    pub x: f64,
    pub y: f64,
    pub width: f64,
    pub height: f64,
}

impl Area {
    pub fn right(&self) -> f64 {
        self.x + self.width
    }

    pub fn bottom(&self) -> f64 {
        self.y + self.height
    }

    /// Returns whether the area holds the point.
    pub fn holds(&self, x: f64, y: f64) -> bool {
        (self.x..self.right()).contains(&x) && (self.y..self.bottom()).contains(&y)
    }
}

/// Returns where a panel with the given height opens. It starts at the icon, on the
/// side of the icon with more room, and stays inside screen. A panel that is too high
/// for that side gets the height of the side.
pub fn place(icon: Area, screen: Area, height: f64) -> Area {
    let x = icon
        .x
        .min(screen.right() - MARGIN - WIDTH)
        .max(screen.x + MARGIN);
    let above = icon.y - screen.y;
    let below = screen.bottom() - icon.bottom();
    let (y, height) = if below > above {
        let top = icon.bottom() + GAP;
        (top, height.min(screen.bottom() - MARGIN - top))
    } else {
        // An icon in a taskbar is below the screen without that taskbar.
        let bottom = (icon.y - GAP).min(screen.bottom() - MARGIN);
        let height = height.min(bottom - screen.y - MARGIN);
        (bottom - height, height)
    };
    Area {
        x,
        y,
        width: WIDTH,
        height,
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    const SCREEN: Area = Area {
        x: 0.0,
        y: 0.0,
        width: 1440.0,
        height: 900.0,
    };

    fn icon(x: f64, y: f64) -> Area {
        Area {
            x,
            y,
            width: 30.0,
            height: 24.0,
        }
    }

    #[test]
    fn opens_below_an_icon_in_a_taskbar_at_the_top() {
        let panel = place(icon(900.0, 0.0), SCREEN, 300.0);
        assert_eq!((panel.x, panel.y), (900.0, 28.0));
        assert_eq!((panel.width, panel.height), (WIDTH, 300.0));
    }

    #[test]
    fn opens_above_an_icon_in_the_taskbar() {
        let work = Area {
            height: 852.0,
            ..SCREEN
        };
        let panel = place(icon(900.0, 864.0), work, 300.0);
        assert_eq!(panel.bottom(), 844.0);
    }

    #[test]
    fn stays_inside_the_right_edge() {
        let panel = place(icon(1400.0, 0.0), SCREEN, 300.0);
        assert_eq!(panel.right(), 1432.0);
    }

    #[test]
    fn stays_on_a_second_display_to_the_left() {
        let screen = Area {
            x: -1920.0,
            ..SCREEN
        };
        let panel = place(icon(-1915.0, 0.0), screen, 300.0);
        assert_eq!(panel.x, -1912.0);
    }

    #[test]
    fn stays_beside_a_taskbar_on_the_left_edge() {
        let work = Area {
            x: 48.0,
            width: 1392.0,
            ..SCREEN
        };
        let panel = place(icon(8.0, 800.0), work, 300.0);
        assert_eq!((panel.x, panel.bottom()), (56.0, 796.0));
    }

    #[test]
    fn shrinks_to_the_height_of_the_screen() {
        let panel = place(icon(900.0, 0.0), SCREEN, 2000.0);
        assert_eq!(panel.bottom(), 892.0);
    }

    #[test]
    fn shrinks_to_the_screen_above_an_icon_in_the_taskbar() {
        let work = Area {
            height: 852.0,
            ..SCREEN
        };
        let panel = place(icon(900.0, 864.0), work, 2000.0);
        assert_eq!((panel.y, panel.bottom()), (8.0, 844.0));
    }

    #[test]
    fn holds_the_points_inside_the_area() {
        let area = icon(10.0, 10.0);
        assert!(area.holds(10.0, 10.0));
        assert!(!area.holds(40.0, 10.0));
        assert!(!area.holds(10.0, 34.0));
    }
}
