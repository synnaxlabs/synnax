// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

use std::cell::Cell;

use dispatch2::MainThreadBound;
use objc2::rc::Retained;
use objc2::{DefinedClass, MainThreadMarker, MainThreadOnly, define_class, msg_send};
use objc2_app_kit::{
    NSBackingStoreType, NSColor, NSEvent, NSPanel, NSPopUpMenuWindowLevel, NSScreen, NSView,
    NSWindow, NSWindowCollectionBehavior, NSWindowStyleMask,
};
use objc2_foundation::{NSPoint, NSRect, NSSize};
use tauri::{AppHandle, Manager, Rect, WebviewWindow};

use super::place::{Area, WIDTH, place};
use crate::tray;

/// The radius that the page draws its border with, --pluto-border-radius-large.
const RADIUS: f64 = 12.0;

/// Where the panel opens: the icon, and the display that holds it.
#[derive(Clone, Copy)]
struct Anchor {
    icon: Area,
    screen: Area,
    /// The height of the display with the origin. AppKit measures y up from its bottom.
    flip: f64,
}

impl Anchor {
    /// Finds the display with the pointer, because each display draws its own icon.
    fn new(icon: Rect, mtm: MainThreadMarker) -> Option<Self> {
        let screens = NSScreen::screens(mtm);
        let flip = screens.firstObject()?.frame().size.height;
        let mouse = NSEvent::mouseLocation();
        let y = flip - mouse.y;
        let screen = screens
            .iter()
            .find(|screen| area(screen.frame(), flip).holds(mouse.x, y))?;
        let scale = screen.backingScaleFactor();
        let position = icon.position.to_logical::<f64>(scale);
        let size = icon.size.to_logical::<f64>(scale);
        let mut icon = Area {
            x: position.x,
            y: position.y,
            width: size.width,
            height: size.height,
        };
        // AppKit can report the icon of another display.
        if !icon.holds(mouse.x, icon.y) {
            icon.x = mouse.x - icon.width / 2.0;
            icon.y = area(screen.frame(), flip).y;
        }
        Some(Self {
            icon,
            screen: area(screen.visibleFrame(), flip),
            flip,
        })
    }

    fn holds_pointer(&self) -> bool {
        let mouse = NSEvent::mouseLocation();
        self.icon.holds(mouse.x, self.flip - mouse.y)
    }
}

fn area(rect: NSRect, flip: f64) -> Area {
    Area {
        x: rect.origin.x,
        y: flip - rect.origin.y - rect.size.height,
        width: rect.size.width,
        height: rect.size.height,
    }
}

struct State {
    app: AppHandle,
    anchor: Cell<Option<Anchor>>,
    height: Cell<f64>,
}

define_class!(
    /// A panel that takes the keyboard but never makes the tool the active program.
    /// macOS leaves the space of a full-screen program when another program becomes
    /// active, so a normal window cannot open over one.
    #[unsafe(super(NSPanel))]
    #[thread_kind = MainThreadOnly]
    #[name = "SynnaxManagerPanel"]
    #[ivars = State]
    struct Native;

    impl Native {
        // A window without a title bar takes no keyboard focus by default.
        #[unsafe(method(canBecomeKeyWindow))]
        fn can_become_key(&self) -> bool {
            true
        }

        #[unsafe(method(resignKeyWindow))]
        fn resign_key(&self) {
            let _: () = unsafe { msg_send![super(self), resignKeyWindow] };
            // The end of a press on the icon closes the panel. Closing it now would make
            // that press open it again.
            let pressed = NSEvent::pressedMouseButtons() != 0;
            let on_icon = |anchor: Anchor| anchor.holds_pointer();
            if !(pressed && self.ivars().anchor.get().is_some_and(on_icon)) {
                self.hide();
            }
        }
    }
);

impl Native {
    fn new(app: AppHandle, content: &NSView, mtm: MainThreadMarker) -> Retained<Self> {
        let this = Self::alloc(mtm).set_ivars(State {
            app,
            anchor: Cell::new(None),
            height: Cell::new(super::HEIGHT),
        });
        let frame = NSRect::new(NSPoint::ZERO, NSSize::new(WIDTH, super::HEIGHT));
        // SAFETY: This is the designated initializer, and the types match it.
        let this: Retained<Self> = unsafe {
            msg_send![
                super(this),
                initWithContentRect: frame,
                styleMask: NSWindowStyleMask::Borderless | NSWindowStyleMask::NonactivatingPanel,
                backing: NSBackingStoreType::Buffered,
                defer: false,
            ]
        };
        // SAFETY: Retained owns the panel, so a close must not release it.
        unsafe { this.setReleasedWhenClosed(false) };
        this.setLevel(NSPopUpMenuWindowLevel);
        this.setCollectionBehavior(
            NSWindowCollectionBehavior::CanJoinAllSpaces
                | NSWindowCollectionBehavior::FullScreenAuxiliary
                | NSWindowCollectionBehavior::Stationary
                | NSWindowCollectionBehavior::IgnoresCycle,
        );
        // A panel hides while its program is not active, which this one never is.
        this.setHidesOnDeactivate(false);
        // The rounded content makes the shape of the window and its shadow.
        this.setOpaque(false);
        this.setBackgroundColor(Some(&NSColor::clearColor()));
        this.setHasShadow(true);
        content.setWantsLayer(true);
        if let Some(layer) = content.layer() {
            layer.setCornerRadius(RADIUS);
            layer.setMasksToBounds(true);
        }
        this.setContentView(Some(content));
        this
    }

    fn show(&self, anchor: Anchor) {
        self.ivars().anchor.set(Some(anchor));
        self.fit();
        self.makeKeyAndOrderFront(None);
        // The page takes the keys, not the view around it.
        if let Some(page) = self
            .contentView()
            .and_then(|content| content.subviews().firstObject())
        {
            self.makeFirstResponder(Some(&page));
        }
        tray::highlight(&self.ivars().app, true);
    }

    /// Gives the panel its place and its height at the current anchor.
    fn fit(&self) {
        let Some(anchor) = self.ivars().anchor.get() else {
            return;
        };
        let place = place(anchor.icon, anchor.screen, self.ivars().height.get());
        let frame = NSRect::new(
            NSPoint::new(place.x, anchor.flip - place.bottom()),
            NSSize::new(place.width, place.height),
        );
        self.setFrame_display(frame, true);
        self.invalidateShadow();
    }

    fn hide(&self) {
        // The order out below calls resignKeyWindow, which calls this again.
        if self.ivars().anchor.take().is_none() {
            return;
        }
        self.orderOut(None);
        tray::highlight(&self.ivars().app, false);
    }
}

/// The panel on macOS. Its methods panic off the main thread, where Tauri calls the
/// events of the icon and the commands that are not async.
pub struct Panel(MainThreadBound<Retained<Native>>);

impl Panel {
    /// Moves the page out of its window into a panel. Tauri makes only normal windows.
    pub fn new(page: WebviewWindow) -> tauri::Result<Self> {
        let mtm = main_thread();
        // SAFETY: Tauri returns the NSWindow of the page, which lives as long as page.
        let window = unsafe { &*page.ns_window()?.cast::<NSWindow>() };
        let content = window.contentView().expect("the window has a page");
        let native = Native::new(page.app_handle().clone(), &content, mtm);
        Ok(Self(MainThreadBound::new(native, mtm)))
    }

    pub fn toggle(&self, icon: Rect) {
        let native = self.native();
        if native.ivars().anchor.get().is_some() {
            native.hide();
        } else if let Some(anchor) = Anchor::new(icon, main_thread()) {
            native.show(anchor);
        }
    }

    pub fn resize(&self, height: f64) {
        let native = self.native();
        native.ivars().height.set(height);
        native.fit();
    }

    pub fn close(&self) {
        self.native().hide();
    }

    fn native(&self) -> &Native {
        self.0.get(main_thread())
    }
}

fn main_thread() -> MainThreadMarker {
    MainThreadMarker::new().expect("the panel is used on the main thread")
}
