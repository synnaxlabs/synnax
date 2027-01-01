// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//! The menu that a click on the icon opens on macOS. A page with no window of its own
//! decides what it holds, and this draws it with the parts of the system.

use std::cell::RefCell;

use dispatch2::MainThreadBound;
use objc2::rc::Retained;
use objc2::runtime::{AnyObject, NSObject, NSObjectProtocol};
use objc2::{DefinedClass, MainThreadMarker, MainThreadOnly, define_class, msg_send, sel};
use objc2_app_kit::{
    NSAccessibility as _, NSApplication, NSAutoresizingMaskOptions, NSColor, NSControlSize, NSFont,
    NSFontWeight, NSFontWeightRegular, NSFontWeightSemibold, NSImage, NSImageSymbolConfiguration,
    NSImageView, NSLineBreakMode, NSMenu, NSMenuItem, NSPasteboard, NSPasteboardTypeString,
    NSProgressIndicator, NSTextField, NSView,
};
use objc2_foundation::{NSPoint, NSRect, NSSize, NSString};
use serde::Deserialize;
use tauri::utils::config::BackgroundThrottlingPolicy;
use tauri::{AppHandle, Emitter, Manager, WebviewUrl, WebviewWindowBuilder};

use crate::tray;

const LABEL: &str = "menu";
/// The event that tells the page which action a person picked.
const PICK: &str = "pick";

/// The width of a line that only informs. The system makes the menu wider for an action
/// that needs it, and the lines then grow.
const WIDTH: f64 = 280.0;
/// The space at both sides of a line, which the system gives its own items.
const SIDE: f64 = 16.0;
/// The same space for a label, which draws its text 2 points inside its frame.
const TEXT_SIDE: f64 = SIDE - 2.0;
/// The space between two parts of one line.
const GAP: f64 = 6.0;
const TEXT_SIZE: f64 = 13.0;
const SMALL_SIZE: f64 = 11.0;
const DOT_SIZE: f64 = 8.0;

/// The colors of a status, as the pages name them.
#[derive(Clone, Copy, Debug, Deserialize, PartialEq, Eq)]
#[serde(rename_all = "snake_case")]
pub enum Variant {
    Success,
    Loading,
    Warning,
    Error,
    #[serde(other)]
    Other,
}

impl Variant {
    fn color(self) -> Retained<NSColor> {
        match self {
            Self::Success => NSColor::systemGreenColor(),
            Self::Loading => NSColor::systemBlueColor(),
            Self::Warning => NSColor::systemOrangeColor(),
            Self::Error => NSColor::systemRedColor(),
            Self::Other => NSColor::systemGrayColor(),
        }
    }
}

/// One item of the menu, as `Native.MenuEntry` in `src/native/bridge.ts` tells it.
#[derive(Clone, Debug, Deserialize, PartialEq)]
#[serde(tag = "type", rename_all = "snake_case")]
pub enum Entry {
    State {
        name: String,
        title: String,
        variant: Variant,
    },
    Note {
        text: String,
        failed: bool,
        end: Option<String>,
    },
    Progress {
        value: f64,
        label: String,
    },
    Title {
        text: String,
    },
    Recording {
        text: String,
        end: Option<String>,
    },
    Separator,
    Action {
        key: String,
        label: String,
        note: Option<String>,
        disabled: bool,
    },
}

impl Entry {
    /// Returns the words of the entry, in the order that a person reads them.
    fn label(&self) -> String {
        let join = |text: &str, end: Option<&str>| match end {
            Some(end) => format!("{text}, {end}"),
            None => text.into(),
        };
        match self {
            Self::State { name, title, .. } => join(name, Some(title)),
            Self::Note { text, end, .. } | Self::Recording { text, end } => {
                join(text, end.as_deref())
            }
            Self::Progress { label, .. } | Self::Action { label, .. } => label.clone(),
            Self::Title { text } => text.clone(),
            Self::Separator => String::new(),
        }
    }
}

define_class!(
    /// Gets the clicks on the icon and on the actions of the menu.
    #[unsafe(super(NSObject))]
    #[thread_kind = MainThreadOnly]
    #[name = "SynnaxManagerMenuTarget"]
    #[ivars = AppHandle]
    struct Target;

    impl Target {
        #[unsafe(method(pick:))]
        fn pick(&self, item: &NSMenuItem) {
            let Some(key) = item
                .representedObject()
                .and_then(|key| key.downcast::<NSString>().ok())
            else {
                return;
            };
            if let Err(e) = self.ivars().emit_to(LABEL, PICK, key.to_string()) {
                eprintln!("failed to hand on the action {key}: {e}");
            }
        }

        // This returns once the menu closes.
        #[unsafe(method(open))]
        fn open(&self) {
            let result = tray::with_native_item(self.ivars(), |icon, mtm| {
                let Some(button) = icon.button(mtm) else {
                    return;
                };
                // SAFETY: The button takes any sender, and None is one.
                unsafe { button.performClick(None) };
                // The icon lit up at the press, and the menu took the release.
                button.highlight(false);
            });
            if let Err(e) = result {
                eprintln!("failed to open the menu: {e}");
            }
        }
    }
);

impl Target {
    fn new(app: AppHandle, mtm: MainThreadMarker) -> Retained<Self> {
        let this = Self::alloc(mtm).set_ivars(app);
        // SAFETY: The type of init on NSObject matches.
        unsafe { msg_send![super(this), init] }
    }
}

struct Native {
    menu: Retained<NSMenu>,
    target: Retained<Target>,
    /// What the menu holds now, one entry for each item.
    shown: RefCell<Vec<Entry>>,
}

impl Native {
    /// Draws only the items that changed, so the menu can be open meanwhile.
    fn show(&self, entries: Vec<Entry>, mtm: MainThreadMarker) {
        let shown = self.shown.replace(entries.clone());
        for (i, entry) in (0..).zip(&entries) {
            let old = shown.get(i as usize);
            if old == Some(entry) {
                continue;
            }
            if old.is_some() {
                self.menu.removeItemAtIndex(i);
            }
            self.menu.insertItem_atIndex(&self.draw(entry, mtm), i);
        }
        for _ in entries.len()..shown.len() {
            self.menu.removeItemAtIndex(self.menu.numberOfItems() - 1);
        }
    }

    fn draw(&self, entry: &Entry, mtm: MainThreadMarker) -> Retained<NSMenuItem> {
        let view = match entry {
            Entry::Separator => return NSMenuItem::separatorItem(mtm),
            Entry::Action {
                key,
                label,
                note,
                disabled,
            } => return self.draw_action(key, label, note.as_deref(), !disabled, mtm),
            Entry::State {
                name,
                title,
                variant,
            } => draw_state(name, title, *variant, mtm),
            Entry::Note { text, failed, end } => draw_note(text, *failed, end.as_deref(), mtm),
            Entry::Progress { value, label } => draw_progress(*value, label, mtm),
            Entry::Title { text } => draw_title(text, mtm),
            Entry::Recording { text, end } => draw_recording(text, end.as_deref(), mtm),
        };
        // No one can pick it. A title would widen the menu, so VoiceOver gets a label.
        let item = new_item("", mtm);
        item.setEnabled(false);
        item.setView(Some(&view));
        item.setAccessibilityLabel(Some(&NSString::from_str(&entry.label())));
        item
    }

    fn draw_action(
        &self,
        key: &str,
        label: &str,
        note: Option<&str>,
        enabled: bool,
        mtm: MainThreadMarker,
    ) -> Retained<NSMenuItem> {
        let item = new_item(label, mtm);
        // SAFETY: The target has the method, which takes the item and reads a string from
        // it. The menu lives as long as the target.
        unsafe {
            item.setAction(Some(sel!(pick:)));
            item.setTarget(Some(&self.target));
            item.setRepresentedObject(Some(&NSString::from_str(key)));
        }
        item.setEnabled(enabled);
        if let Some(note) = note {
            // macOS 14.4 brought the second line of an item.
            if item.respondsToSelector(sel!(setSubtitle:)) {
                item.setSubtitle(Some(&NSString::from_str(note)));
            } else {
                item.setTitle(&NSString::from_str(&format!("{label} ({note})")));
            }
        }
        item
    }
}

fn regular() -> NSFontWeight {
    // SAFETY: AppKit sets this constant before the program starts.
    unsafe { NSFontWeightRegular }
}

fn bold() -> NSFontWeight {
    // SAFETY: AppKit sets this constant before the program starts.
    unsafe { NSFontWeightSemibold }
}

fn new_item(label: &str, mtm: MainThreadMarker) -> Retained<NSMenuItem> {
    let (label, no_key) = (NSString::from_str(label), NSString::new());
    // SAFETY: An item with no action needs no target.
    unsafe {
        NSMenuItem::initWithTitle_action_keyEquivalent(
            NSMenuItem::alloc(mtm),
            &label,
            None,
            &no_key,
        )
    }
}

/// Draws text on one line. Its digits have one width, so a time that runs moves nothing.
fn draw_text(
    text: &str,
    size: f64,
    weight: NSFontWeight,
    color: &NSColor,
    mtm: MainThreadMarker,
) -> Retained<NSTextField> {
    let field = NSTextField::labelWithString(&NSString::from_str(text), mtm);
    field.setFont(Some(&NSFont::monospacedDigitSystemFontOfSize_weight(
        size, weight,
    )));
    field.setTextColor(Some(color));
    field.setLineBreakMode(NSLineBreakMode::ByTruncatingTail);
    field.sizeToFit();
    field
}

/// Draws a view of the width of the menu.
fn draw_box(height: f64, mtm: MainThreadMarker) -> Retained<NSView> {
    let frame = NSRect::new(NSPoint::ZERO, NSSize::new(WIDTH, height));
    let view = NSView::initWithFrame(NSView::alloc(mtm), frame);
    view.setAutoresizingMask(NSAutoresizingMaskOptions::ViewWidthSizable);
    view
}

/// Draws `text` at the start of a line, and the parts of `end` at its end.
fn draw_line(
    text: &NSTextField,
    end: &[&NSView],
    top: f64,
    bottom: f64,
    mtm: MainThreadMarker,
) -> Retained<NSView> {
    let height = text.frame().size.height;
    let line = draw_box(top + height + bottom, mtm);
    let mut right = WIDTH - TEXT_SIDE;
    for part in end.iter().rev() {
        let size = part.frame().size;
        right -= size.width;
        let y = bottom + (height - size.height) / 2.0;
        part.setFrameOrigin(NSPoint::new(right, y));
        part.setAutoresizingMask(NSAutoresizingMaskOptions::ViewMinXMargin);
        line.addSubview(part);
        right -= GAP;
    }
    text.setFrame(NSRect::new(
        NSPoint::new(TEXT_SIDE, bottom),
        NSSize::new(right - TEXT_SIDE, height),
    ));
    text.setAutoresizingMask(NSAutoresizingMaskOptions::ViewWidthSizable);
    line.addSubview(text);
    line
}

fn draw_state(
    name: &str,
    title: &str,
    variant: Variant,
    mtm: MainThreadMarker,
) -> Retained<NSView> {
    let name = draw_text(name, TEXT_SIZE, bold(), &NSColor::labelColor(), mtm);
    let title = draw_text(
        title,
        TEXT_SIZE,
        regular(),
        &NSColor::secondaryLabelColor(),
        mtm,
    );
    let dot = NSImage::imageWithSystemSymbolName_accessibilityDescription(
        &NSString::from_str("circle.fill"),
        None,
    )
    .map(|dot| {
        let view = NSImageView::imageViewWithImage(&dot, mtm);
        let size =
            NSImageSymbolConfiguration::configurationWithPointSize_weight(DOT_SIZE, regular());
        view.setSymbolConfiguration(Some(&size));
        view.setContentTintColor(Some(&variant.color()));
        view.sizeToFit();
        view
    });
    let mut end: Vec<&NSView> = Vec::new();
    if let Some(dot) = &dot {
        end.push(dot);
    }
    end.push(&title);
    draw_line(&name, &end, 5.0, 2.0, mtm)
}

fn draw_title(text: &str, mtm: MainThreadMarker) -> Retained<NSView> {
    let color = NSColor::secondaryLabelColor();
    let text = draw_text(text, SMALL_SIZE, bold(), &color, mtm);
    draw_line(&text, &[], 4.0, 2.0, mtm)
}

fn draw_recording(text: &str, end: Option<&str>, mtm: MainThreadMarker) -> Retained<NSView> {
    let text = draw_text(text, TEXT_SIZE, regular(), &NSColor::labelColor(), mtm);
    let color = NSColor::secondaryLabelColor();
    let end = end.map(|end| draw_text(end, TEXT_SIZE, regular(), &color, mtm));
    let end: Vec<&NSView> = end.iter().map(|end| &***end as &NSView).collect();
    draw_line(&text, &end, 3.0, 3.0, mtm)
}

fn draw_note(
    text: &str,
    failed: bool,
    end: Option<&str>,
    mtm: MainThreadMarker,
) -> Retained<NSView> {
    let color = if failed {
        NSColor::systemRedColor()
    } else {
        NSColor::secondaryLabelColor()
    };
    if let Some(end) = end {
        let text = draw_text(text, SMALL_SIZE, regular(), &color, mtm);
        let end = draw_text(end, SMALL_SIZE, regular(), &color, mtm);
        return draw_line(&text, &[&end], 0.0, 2.0, mtm);
    }
    let field = NSTextField::wrappingLabelWithString(&NSString::from_str(text), mtm);
    field.setFont(Some(&NSFont::monospacedDigitSystemFontOfSize_weight(
        SMALL_SIZE,
        regular(),
    )));
    field.setTextColor(Some(&color));
    field.setSelectable(false);
    let room = NSSize::new(WIDTH - 2.0 * TEXT_SIDE, f64::MAX);
    field.setFrameSize(field.sizeThatFits(room));
    draw_line(&field, &[], 0.0, 2.0, mtm)
}

fn draw_progress(value: f64, label: &str, mtm: MainThreadMarker) -> Retained<NSView> {
    let label = draw_text(
        label,
        SMALL_SIZE,
        regular(),
        &NSColor::secondaryLabelColor(),
        mtm,
    );
    let bar = NSProgressIndicator::initWithFrame(NSProgressIndicator::alloc(mtm), NSRect::ZERO);
    bar.setIndeterminate(false);
    bar.setControlSize(NSControlSize::Small);
    bar.setDoubleValue(value);
    bar.sizeToFit();
    let (text, height) = (label.frame().size.height, bar.frame().size.height);
    let view = draw_box(text + GAP + height, mtm);
    label.setFrame(NSRect::new(
        NSPoint::new(TEXT_SIDE, 2.0),
        NSSize::new(WIDTH - 2.0 * TEXT_SIDE, text),
    ));
    bar.setFrame(NSRect::new(
        NSPoint::new(SIDE, 2.0 + text),
        NSSize::new(WIDTH - 2.0 * SIDE, height),
    ));
    for part in [&*label as &NSView, &*bar] {
        part.setAutoresizingMask(NSAutoresizingMaskOptions::ViewWidthSizable);
        view.addSubview(part);
    }
    view
}

/// The menu of the icon. Its methods panic off the main thread, where Tauri calls the
/// events of the icon and the commands that are not async.
pub struct Menu(MainThreadBound<Native>);

impl Menu {
    /// Makes the menu, and the page that fills it.
    pub fn new(app: &AppHandle) -> tauri::Result<Self> {
        let mtm = main_thread();
        let menu = NSMenu::new(mtm);
        menu.setAutoenablesItems(false);
        menu.setMinimumWidth(WIDTH);
        WebviewWindowBuilder::new(app, LABEL, WebviewUrl::App("index.html#menu".into()))
            .visible(false)
            // macOS else suspends a page that no one sees, and the menu would be old.
            .background_throttling(BackgroundThrottlingPolicy::Disabled)
            .build()?;
        let native = Native {
            menu,
            target: Target::new(app.clone(), mtm),
            shown: RefCell::default(),
        };
        Ok(Self(MainThreadBound::new(native, mtm)))
    }

    /// Gives the icon its menu, so that the system also opens it for the keyboard and for
    /// VoiceOver. A hidden icon comes back with no menu. Any thread can call this.
    pub fn attach(app: &AppHandle) -> tauri::Result<()> {
        let menus = app.clone();
        tray::with_native_item(app, move |icon, mtm| {
            if icon.menu(mtm).is_none() {
                icon.setMenu(Some(&menus.state::<Self>().0.get(mtm).menu));
            }
        })
    }

    /// Opens the menu at the icon, soon after this returns.
    pub fn open(&self) {
        let target = &self.0.get(main_thread()).target;
        // An open menu has a loop of its own. In the event of a click, that loop would
        // hold back the other events of the tool.
        // SAFETY: The target has the method, which takes no argument.
        unsafe {
            let _: () = msg_send![
                &**target,
                performSelector: sel!(open),
                withObject: None::<&AnyObject>,
                afterDelay: 0.0_f64,
            ];
        }
    }

    pub fn show(&self, entries: Vec<Entry>) {
        let mtm = main_thread();
        self.0.get(mtm).show(entries, mtm);
    }
}

/// Puts the text on the clipboard.
pub fn copy(text: &str) {
    let clipboard = NSPasteboard::generalPasteboard();
    clipboard.clearContents();
    // SAFETY: AppKit sets this constant before the program starts.
    let kind = unsafe { NSPasteboardTypeString };
    if !clipboard.setString_forType(&NSString::from_str(text), kind) {
        eprintln!("failed to copy {text}");
    }
}

/// Makes the tool the active program, so that its next dialog is in front.
pub fn activate() {
    // `activate` is only on macOS 14 and later.
    #[expect(deprecated)]
    NSApplication::sharedApplication(main_thread()).activateIgnoringOtherApps(true);
}

fn main_thread() -> MainThreadMarker {
    MainThreadMarker::new().expect("the menu is used on the main thread")
}

#[cfg(test)]
mod tests {
    use serde_json::{from_value, json};

    use super::*;

    #[test]
    fn reads_what_the_page_sends() {
        let entries: Vec<Entry> = from_value(json!([
            { "type": "state", "name": "Synnax Core", "title": "Running", "variant": "success" },
            { "type": "note", "text": "Version 0.63.0", "failed": false },
            { "type": "separator" },
            { "type": "action", "key": "stop", "label": "Stop Core", "disabled": true },
        ]))
        .unwrap();
        assert_eq!(
            entries[0],
            Entry::State {
                name: "Synnax Core".into(),
                title: "Running".into(),
                variant: Variant::Success,
            }
        );
        assert_eq!(entries[0].label(), "Synnax Core, Running");
        assert_eq!(entries[1].label(), "Version 0.63.0");
        assert_eq!(
            entries[3],
            Entry::Action {
                key: "stop".into(),
                label: "Stop Core".into(),
                note: None,
                disabled: true,
            }
        );
    }

    #[test]
    fn takes_a_status_that_it_does_not_know() {
        assert_eq!(
            from_value::<Variant>(json!("info")).unwrap(),
            Variant::Other
        );
    }
}
