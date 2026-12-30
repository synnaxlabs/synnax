// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Prevents additional console window on Windows in release, DO NOT REMOVE!!
#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]

#[cfg(feature = "desktop")]
mod install;
mod keychain;
#[cfg(target_os = "macos")]
mod mouse;
mod oidc;
mod release;
#[cfg(feature = "desktop")]
mod supervisor;
#[cfg(not(feature = "desktop"))]
mod updater;

#[cfg(not(feature = "desktop"))]
use desktop::certificate;
use desktop::tls_proxy;
use tauri::Manager;

use tauri_plugin_prevent_default::Flags;
use tauri_plugin_prevent_default::KeyboardShortcut;
use tauri_plugin_prevent_default::ModifierKey::MetaKey;

fn main() {
    desktop::fips::run_setup_command();
    // The updater plugin takes ring when the process names no provider.
    let _ = desktop::crypto::default_provider().install_default();
    // WebKitGTK's DMABUF renderer draws a black window when the WebKitGTK bundled in an
    // AppImage runs on the host's graphics stack.
    #[cfg(target_os = "linux")]
    if std::env::var_os("APPIMAGE").is_some() {
        // SAFETY: no other thread runs yet.
        unsafe { std::env::set_var("WEBKIT_DISABLE_DMABUF_RENDERER", "1") };
    }
    let prevent = tauri_plugin_prevent_default::Builder::new()
        .with_flags(Flags::all().difference(Flags::FOCUS_MOVE))
        .shortcut(KeyboardShortcut::with_modifiers("W", &[MetaKey]))
        .build();
    let context = tauri::generate_context!();
    let proxy = open_tls_proxy(&context);
    let builder = tauri::Builder::default();
    #[cfg(not(feature = "desktop"))]
    let builder = builder.invoke_handler(tauri::generate_handler![
        keychain::keychain_get,
        keychain::keychain_set,
        keychain::keychain_delete,
        #[cfg(target_os = "macos")]
        mouse::mouse_release,
        updater::updater_check,
        core_certificate,
        release::updater_download,
        release::updater_install,
        oidc::oidc_listen,
        oidc::oidc_wait,
    ]);
    #[cfg(feature = "desktop")]
    let builder = builder.invoke_handler(tauri::generate_handler![
        keychain::keychain_get,
        keychain::keychain_set,
        keychain::keychain_delete,
        #[cfg(target_os = "macos")]
        mouse::mouse_release,
        oidc::oidc_listen,
        oidc::oidc_wait,
        release::updater_download,
        release::updater_install,
        supervisor::commands::supervisor_status,
        supervisor::commands::supervisor_history,
        supervisor::commands::supervisor_restart,
        supervisor::commands::supervisor_stop,
        supervisor::commands::supervisor_quit,
        supervisor::commands::supervisor_reset,
        supervisor::commands::supervisor_show_logs,
        supervisor::commands::supervisor_show_data,
        supervisor::commands::supervisor_diagnostics,
        supervisor::commands::supervisor_log_tail,
        supervisor::commands::supervisor_export_diagnostics,
        supervisor::commands::supervisor_api_key,
        supervisor::commands::supervisor_save_api_key,
        supervisor::commands::supervisor_forget_legacy_api_key,
        supervisor::commands::supervisor_legacy_api_key,
        install::install_info,
    ]);
    #[cfg(target_os = "linux")]
    let builder = builder.plugin(desktop::webkit::init());
    let builder = builder.plugin(tls_proxy::plugin(&proxy));
    builder
        .manage(oidc::Loopback::default())
        .manage(keychain::Lock::default())
        .plugin(prevent)
        .plugin(tauri_plugin_single_instance::init(|app, _argv, _cwd| {
            #[cfg(feature = "desktop")]
            supervisor::commands::relaunched(app);
            if let Some(win) = app.get_webview_window("main") {
                let _ = win.unminimize();
                let _ = win.show();
                let _ = win.set_focus();
            }
        }))
        .plugin(tauri_plugin_deep_link::init())
        .plugin(tauri_plugin_shell::init())
        .plugin(tauri_plugin_store::Builder::default().build())
        .plugin(tauri_plugin_dialog::init())
        .plugin(tauri_plugin_fs::init())
        .plugin(tauri_plugin_os::init())
        .plugin(tauri_plugin_process::init())
        .setup(|app| {
            if let Ok((proxy, _)) = proxy {
                tauri::async_runtime::spawn(proxy.serve());
            }
            // tauri.conf.json holds the title of the Console. The Desktop config can
            // only replace its whole list of windows, so the title changes here.
            #[cfg(feature = "desktop")]
            if let Some(win) = app.get_webview_window("main") {
                win.set_title(&app.package_info().name)?;
            }
            #[cfg(feature = "desktop")]
            install::init(app.handle());
            #[cfg(feature = "desktop")]
            supervisor::commands::init(app.handle())?;
            #[cfg(desktop)]
            app.handle()
                .plugin(tauri_plugin_updater::Builder::new().build())?;
            // The .deb registers the app's scheme in its desktop file, but an AppImage
            // installs none, so it registers the scheme itself. A host without the
            // desktop tools only loses links to the app.
            #[cfg(target_os = "linux")]
            if std::env::var_os("APPIMAGE").is_some() {
                use tauri_plugin_deep_link::DeepLinkExt;
                if let Err(e) = app.deep_link().register_all() {
                    let schemes = app
                        .config()
                        .plugins
                        .0
                        .get("deep-link")
                        .and_then(|c| c.pointer("/desktop/schemes"))
                        .and_then(|s| s.as_array())
                        .into_iter()
                        .flatten()
                        .filter_map(|s| s.as_str())
                        .map(|s| format!("{s}://"))
                        .collect::<Vec<_>>()
                        .join(", ");
                    eprintln!(
                        "failed to register {schemes}: {e}. Install desktop-file-utils \
                         and xdg-utils to open {schemes} links."
                    );
                }
            }
            Ok(())
        })
        .build(context)
        .expect("error while building tauri application")
        .run(|_app, _event| {
            #[cfg(feature = "desktop")]
            match _event {
                tauri::RunEvent::ExitRequested { code, api, .. } => {
                    supervisor::commands::exit_requested(_app, code, &api);
                }
                // Windows ends a session with `Exit` and no `ExitRequested` first.
                tauri::RunEvent::Exit => supervisor::commands::shutdown(_app),
                // macOS opens a running app again with `Reopen`, not a second process.
                #[cfg(target_os = "macos")]
                tauri::RunEvent::Reopen { .. } => supervisor::commands::relaunched(_app),
                _ => {}
            }
        });
}

/// Returns what the certificate of the Core at the address means for a connection to it.
/// `accepted` is the SHA-256 of the CA that a person accepted for the Core.
#[cfg(not(feature = "desktop"))]
#[tauri::command]
async fn core_certificate(
    host: String,
    port: u16,
    accepted: Option<String>,
) -> Result<certificate::Verdict, String> {
    let accepted = accepted
        .map(|ca| ca.parse::<certificate::Fingerprint>())
        .transpose()
        .map_err(|e| e.to_string())?;
    certificate::inspect(&host, port, accepted)
        .await
        .map_err(|e| e.to_string())
}

/// Binds the TLS proxy and returns it with its base URL. Without it, only the
/// connections that need it fail, so the Console starts anyway and shows why.
fn open_tls_proxy<R: tauri::Runtime>(
    context: &tauri::Context<R>,
) -> std::io::Result<(tls_proxy::Proxy, String)> {
    let dev = tauri::is_dev()
        .then(|| context.config().build.dev_url.as_ref())
        .flatten()
        .map(|url| url.origin().ascii_serialization());
    let ca = std::env::var_os(tls_proxy::CA_CERT_VAR);
    tls_proxy::start(dev, ca.as_deref())
        .inspect_err(|e| eprintln!("failed to start the TLS proxy: {e}"))
}
