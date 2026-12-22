// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//! Pluto draws with WebGL on an OffscreenCanvas in a worker, which WebKitGTK allows
//! only when its AllowWebGLInWorkers feature is on. The feature is off by default.

use std::ffi::CStr;

use tauri::Runtime;
use tauri::plugin::{Builder, TauriPlugin};
use webkit2gtk::glib::translate::ToGlibPtr;
use webkit2gtk::{Settings, WebViewExt};
use webkit2gtk_sys as ffi;

const FEATURE: &CStr = c"AllowWebGLInWorkers";

fn enable(settings: &Settings) {
    // SAFETY: the list owns each feature, and it lives until the unref at the end.
    unsafe {
        let list = ffi::webkit_settings_get_all_features();
        let feature = (0..ffi::webkit_feature_list_get_length(list))
            .map(|i| ffi::webkit_feature_list_get(list, i))
            .find(|&f| CStr::from_ptr(ffi::webkit_feature_get_identifier(f)) == FEATURE);
        match feature {
            Some(f) => ffi::webkit_settings_set_feature_enabled(
                settings.to_glib_none().0,
                f,
                webkit2gtk::glib::ffi::GTRUE,
            ),
            None => eprintln!("WebKitGTK has no {FEATURE:?} feature"),
        }
        ffi::webkit_feature_list_unref(list);
    }
}

/// Turns on WebGL in workers for each webview the app creates.
pub fn init<R: Runtime>() -> TauriPlugin<R> {
    Builder::new("webkit")
        .on_webview_ready(|webview| {
            let result = webview.with_webview(|platform| {
                if let Some(settings) = platform.inner().settings() {
                    enable(&settings);
                }
            });
            if let Err(e) = result {
                eprintln!("failed to turn on WebGL in workers: {e}");
            }
        })
        .build()
}

#[cfg(test)]
mod tests {
    use webkit2gtk::glib::translate::from_glib_full;

    use super::*;

    fn enabled(settings: &Settings) -> bool {
        // SAFETY: the list owns each feature, and it lives until the unref at the end.
        unsafe {
            let list = ffi::webkit_settings_get_all_features();
            let feature = (0..ffi::webkit_feature_list_get_length(list))
                .map(|i| ffi::webkit_feature_list_get(list, i))
                .find(|&f| CStr::from_ptr(ffi::webkit_feature_get_identifier(f)) == FEATURE)
                .expect("WebKitGTK has the feature");
            let enabled =
                ffi::webkit_settings_get_feature_enabled(settings.to_glib_none().0, feature);
            ffi::webkit_feature_list_unref(list);
            enabled != webkit2gtk::glib::ffi::GFALSE
        }
    }

    #[test]
    fn turns_on_webgl_in_workers() {
        // Settings::new needs a display. SAFETY: the call returns an owned object.
        let settings: Settings = unsafe { from_glib_full(ffi::webkit_settings_new()) };
        assert!(!enabled(&settings));
        enable(&settings);
        assert!(enabled(&settings));
    }
}
