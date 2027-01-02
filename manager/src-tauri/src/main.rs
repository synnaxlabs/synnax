// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//! A tray tool that shows the state of the Core on this computer and controls it.

#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]

mod copy;
mod export;
#[cfg(windows)]
mod frame;
#[cfg(target_os = "macos")]
mod menu;
mod network;
#[cfg(windows)]
mod panel;
mod release;
mod service;
mod settings;
mod setup;
mod snapshot;
mod tray;
mod watch;
#[cfg(windows)]
mod webview;
mod window;

use std::path::{Path, PathBuf};
use std::process::ExitCode;
use std::sync::{Mutex, PoisonError};

#[cfg(target_os = "macos")]
use menu::Menu;
#[cfg(windows)]
use panel::Panel;
use snapshot::{Change, Snapshot};
use tauri::{AppHandle, Emitter, Manager, RunEvent, State, WebviewWindow};
use tauri_plugin_dialog::{
    DialogExt, MessageDialogBuilder, MessageDialogButtons, MessageDialogKind,
};
use watch::{Notices, Watcher};
#[cfg(windows)]
use windows::Win32::UI::WindowsAndMessaging::GetForegroundWindow;

/// Starts the tool with its icon only, as the login entry does.
const BACKGROUND: &str = "--background";
/// The event that carries a question to an open window, and the command that returns the
/// one from before the window opened.
const QUESTION: &str = "question";

/// The question before an update to a file.
const UPDATE_FILE: &str = "update_file";
/// The question before the data moves to the folder that a person chose.
const MOVE: &str = "move";

/// The question that waits for a window that opens.
#[derive(Default)]
struct Question(Mutex<Option<String>>);

fn main() -> ExitCode {
    let args: Vec<String> = std::env::args().skip(1).collect();
    // The Core starts the tool with a verb and the path of the installed tool.
    if let [verb, program] = args.as_slice() {
        let result = match verb.as_str() {
            "register" => setup::register(Path::new(program)),
            "unregister" => setup::unregister(),
            _ => Err(format!("{verb} is not a verb").into()),
        };
        return match result {
            Ok(()) => ExitCode::SUCCESS,
            Err(e) => {
                eprintln!("{e}");
                ExitCode::FAILURE
            }
        };
    }
    open(args.iter().any(|arg| arg == BACKGROUND));
    ExitCode::SUCCESS
}

fn open(background: bool) {
    let builder = tauri::Builder::default()
        .plugin(tauri_plugin_dialog::init())
        .manage(copy::Successor::default());
    // macOS opens a program only once by itself.
    #[cfg(windows)]
    let builder = builder.plugin(tauri_plugin_single_instance::init(|app, args, _| {
        if !args.iter().any(|arg| arg == BACKGROUND) {
            show_window_for_another(app);
        }
    }));
    builder
        .invoke_handler(tauri::generate_handler![
            core,
            change,
            check,
            check_release,
            choose_file,
            choose_folder,
            dismiss_update,
            dismiss_move,
            question,
            save_certificate,
            open_console,
            networks,
            show_data,
            show_old_data,
            show_settings,
            open_window,
            ask,
            tell,
            #[cfg(target_os = "macos")]
            copy_text,
            #[cfg(target_os = "macos")]
            show_menu,
            #[cfg(windows)]
            close_panel,
            #[cfg(windows)]
            resize_panel,
            show_icon,
            hide_icon
        ])
        .setup(move |app| {
            let app = app.handle();
            #[cfg(target_os = "macos")]
            app.set_activation_policy(tauri::ActivationPolicy::Accessory)?;
            app.manage(Question::default());
            #[cfg(windows)]
            app.manage(webview::Notice::default());
            // A Windows computer can lack the part that draws the pages.
            #[cfg(windows)]
            if tauri::webview_version().is_ok() {
                app.manage(Panel::new(app)?);
            }
            tray::open(app)?;
            #[cfg(target_os = "macos")]
            app.manage(Menu::new(app)?);
            let dismissed = Notices {
                update: read_dismissed(app, UPDATE_DISMISSED)?,
                data_move: read_dismissed(app, MOVE_DISMISSED)?,
            };
            Watcher::start(app, hidden_path(app)?.exists(), dismissed);
            if !background {
                window::open(app)?;
            }
            Ok(())
        })
        .build(tauri::generate_context!())
        .expect("failed to build the tool")
        .run(|app, event| match event {
            // The tool stays in the tray after its window closes.
            RunEvent::ExitRequested {
                api, code: None, ..
            } => api.prevent_exit(),
            RunEvent::Exit => {
                // A copy that finds another one gives it its arguments and ends. This one
                // can take a while to end, and must not look like one that goes on.
                #[cfg(windows)]
                tauri_plugin_single_instance::destroy(app);
                app.state::<copy::Successor>().start();
            }
            // A second start from Finder or Spotlight reaches the tool that runs.
            #[cfg(target_os = "macos")]
            RunEvent::Reopen { .. } => show_window(app),
            _ => {}
        });
}

fn show_window(app: &AppHandle) {
    if let Err(e) = window::open(app) {
        eprintln!("failed to open the window: {e}");
    }
}

/// Shows the window for a second copy of the tool, which waits until this returns. That
/// can be before this copy is ready, or while it ends.
#[cfg(windows)]
fn show_window_for_another(app: &AppHandle) {
    if app.state::<copy::Successor>().open_window() {
        return;
    }
    let app = app.clone();
    // The main thread takes a task of another thread only once the tool is ready.
    std::thread::spawn(move || {
        let ready = app.clone();
        if let Err(e) = ready.run_on_main_thread(move || show_window(&app)) {
            eprintln!("failed to open the window: {e}");
        }
    });
}

/// Returns the path of the file that exists while the user hides the icon.
fn hidden_path(app: &AppHandle) -> tauri::Result<PathBuf> {
    Ok(app.path().app_local_data_dir()?.join("icon-hidden"))
}

/// The file that names the failed update that the user dismissed.
const UPDATE_DISMISSED: &str = "update-dismissed";
/// The file that names the result of a move of the data that the user dismissed.
const MOVE_DISMISSED: &str = "move-dismissed";

fn read_dismissed(app: &AppHandle, name: &str) -> tauri::Result<Option<i64>> {
    // Without the file, or with a broken one, the tool shows the notice again.
    let path = app.path().app_local_data_dir()?.join(name);
    let text = std::fs::read_to_string(path).unwrap_or_default();
    Ok(text.parse().ok())
}

fn keep_dismissed(app: &AppHandle, name: &str, notice: Option<i64>) -> Result<(), String> {
    let Some(notice) = notice else {
        return Ok(());
    };
    let folder = app.path().app_local_data_dir().map_err(|e| e.to_string())?;
    write_file(&folder.join(name), &notice.to_string()).map_err(|e| e.to_string())
}

/// Writes a file of this tool, and its folder when there is none.
fn write_file(path: &Path, content: &str) -> std::io::Result<()> {
    if let Some(folder) = path.parent() {
        std::fs::create_dir_all(folder)?;
    }
    std::fs::write(path, content)
}

#[tauri::command]
fn core(watcher: State<'_, Watcher>) -> Snapshot {
    watcher.snapshot()
}

#[tauri::command]
fn change(
    app: AppHandle,
    window: WebviewWindow,
    watcher: State<'_, Watcher>,
    change: Change,
    password: Option<String>,
) {
    match change {
        Change::Log => export::open_log(&app),
        Change::SupportFile => export::save_support_file(&window),
        _ => watcher.change(&app, change, password, |_| Ok(())),
    }
}

#[tauri::command]
fn check(watcher: State<'_, Watcher>) {
    watcher.check();
}

#[tauri::command]
fn check_release(watcher: State<'_, Watcher>) {
    watcher.check_release();
}

/// Lets the person choose the file for an update, then asks in the window whether to
/// install it. The page never gets the path.
#[tauri::command(async)]
fn choose_file(
    app: AppHandle,
    watcher: State<'_, Watcher>,
    window: WebviewWindow,
) -> Result<(), String> {
    let dialog = app
        .dialog()
        .file()
        .set_parent(&window)
        .set_title("Choose the new version of the Core");
    #[cfg(windows)]
    let dialog = dialog.add_filter("Synnax Core", &["exe"]);
    let Some(file) = dialog.blocking_pick_file() else {
        return Ok(());
    };
    watcher.set_file(&app, file.into_path().map_err(|e| e.to_string())?);
    window
        .emit_to(window::LABEL, QUESTION, UPDATE_FILE)
        .map_err(|e| e.to_string())
}

/// Lets the person choose a new folder for the data, then asks in the window whether to
/// move it there.
#[tauri::command(async)]
fn choose_folder(
    app: AppHandle,
    watcher: State<'_, Watcher>,
    window: WebviewWindow,
) -> Result<(), String> {
    let folder = app
        .dialog()
        .file()
        .set_parent(&window)
        .set_title("Choose where to keep the data")
        .set_can_create_directories(true)
        .blocking_pick_folder();
    let Some(folder) = folder else {
        return Ok(());
    };
    watcher.set_folder(&app, folder.into_path().map_err(|e| e.to_string())?)?;
    window
        .emit_to(window::LABEL, QUESTION, MOVE)
        .map_err(|e| e.to_string())
}

#[tauri::command]
fn dismiss_update(app: AppHandle, watcher: State<'_, Watcher>) -> Result<(), String> {
    keep_dismissed(&app, UPDATE_DISMISSED, watcher.dismiss_update())
}

#[tauri::command]
fn dismiss_move(app: AppHandle, watcher: State<'_, Watcher>) -> Result<(), String> {
    keep_dismissed(&app, MOVE_DISMISSED, watcher.dismiss_move())
}

#[tauri::command]
fn question(waiting: State<'_, Question>) -> Option<String> {
    waiting
        .0
        .lock()
        .unwrap_or_else(PoisonError::into_inner)
        .take()
}

/// Saves a copy of the certificate that other computers must trust, where the person
/// says.
#[tauri::command(async)]
fn save_certificate(
    app: AppHandle,
    watcher: State<'_, Watcher>,
    window: WebviewWindow,
) -> Result<(), String> {
    let snapshot = watcher.snapshot();
    let certificate = snapshot
        .certificate()
        .ok_or("the Core has no certificate")?;
    let dialog = app
        .dialog()
        .file()
        .set_parent(&window)
        .set_title("Save the certificate of the Core")
        .add_filter("Certificate", &["crt"])
        .set_file_name("ca.crt");
    let Some(file) = dialog.blocking_save_file() else {
        return Ok(());
    };
    let path = file.into_path().map_err(|e| e.to_string())?;
    if let Err(e) = std::fs::write(&path, certificate) {
        app.dialog()
            .message(e.to_string())
            .parent(&window)
            .title("Failed to save the certificate")
            .kind(MessageDialogKind::Error)
            .blocking_show();
    }
    Ok(())
}

#[tauri::command(async)]
fn open_console(watcher: State<'_, Watcher>) -> Result<(), String> {
    watcher.open_console()
}

/// Returns the networks that this computer is on.
#[tauri::command(async)]
fn networks() -> Result<Vec<network::Entry>, String> {
    network::read().map_err(|e| e.to_string())
}

#[tauri::command(async)]
fn show_data(watcher: State<'_, Watcher>) -> Result<(), String> {
    watcher.show_data()
}

#[tauri::command(async)]
fn show_old_data(watcher: State<'_, Watcher>) -> Result<(), String> {
    watcher.show_old_data()
}

#[tauri::command(async)]
fn show_settings(watcher: State<'_, Watcher>) -> Result<(), String> {
    watcher.show_settings()
}

// Windows blocks forever when a command that is not async makes a window.
#[tauri::command(async)]
fn open_window(
    app: AppHandle,
    waiting: State<'_, Question>,
    question: Option<String>,
) -> tauri::Result<()> {
    if app.get_webview_window(window::LABEL).is_some() {
        if let Some(question) = question {
            app.emit_to(window::LABEL, QUESTION, question)?;
        }
    } else {
        *waiting.0.lock().unwrap_or_else(PoisonError::into_inner) = question;
    }
    window::open(&app)
}

/// Returns a small dialog of the system. Windows shows its title only small, in the
/// title bar, so the message goes above the detail there.
fn dialog(app: &AppHandle, message: String, detail: String) -> MessageDialogBuilder<tauri::Wry> {
    #[cfg(target_os = "macos")]
    let (title, text) = (message, detail);
    #[cfg(windows)]
    let (title, text) = ("Synnax Core Manager", format!("{message}\n\n{detail}"));
    app.dialog().message(text).title(title)
}

/// Asks the person a question, and returns whether the answer is `confirm`.
#[tauri::command(async)]
fn ask(app: AppHandle, message: String, detail: String, confirm: String) -> bool {
    dialog(&app, message, detail)
        .kind(MessageDialogKind::Warning)
        .buttons(MessageDialogButtons::OkCancelCustom(
            confirm,
            "Cancel".into(),
        ))
        .blocking_show()
}

/// Returns whether the person works in the page now.
#[cfg(target_os = "macos")]
fn is_in_front(page: &WebviewWindow) -> bool {
    page.is_focused().unwrap_or_default()
}

/// Returns whether the person works in the page now. On Windows the web view takes the
/// focus from its window, so this looks at the window in front instead.
#[cfg(windows)]
fn is_in_front(page: &WebviewWindow) -> bool {
    // SAFETY: The call takes nothing, and its answer is only compared.
    let front = unsafe { GetForegroundWindow() };
    page.hwnd().is_ok_and(|window| window.0 == front.0)
}

/// Tells the person what went wrong, unless a page of the tool is in front.
#[tauri::command(async)]
fn tell(app: AppHandle, message: String, detail: String) {
    if !app.webview_windows().values().any(is_in_front) {
        dialog(&app, message, detail)
            .kind(MessageDialogKind::Error)
            .blocking_show();
    }
}

#[cfg(target_os = "macos")]
#[tauri::command]
fn copy_text(text: &str) {
    menu::copy(text);
}

#[cfg(target_os = "macos")]
#[tauri::command]
fn show_menu(menu: State<'_, Menu>, entries: Vec<menu::Entry>) {
    menu.show(entries);
}

#[cfg(windows)]
#[tauri::command]
fn close_panel(panel: State<'_, Panel>) {
    panel.close();
}

#[cfg(windows)]
#[tauri::command]
fn resize_panel(panel: State<'_, Panel>, height: f64) {
    panel.resize(height);
}

#[tauri::command]
fn show_icon(app: AppHandle, watcher: State<'_, Watcher>) -> Result<(), String> {
    let path = hidden_path(&app).map_err(|e| e.to_string())?;
    if path.exists() {
        std::fs::remove_file(path).map_err(|e| e.to_string())?;
    }
    watcher.set_icon_hidden(false);
    Ok(())
}

#[tauri::command]
fn hide_icon(app: AppHandle, watcher: State<'_, Watcher>) -> Result<(), String> {
    let path = hidden_path(&app).map_err(|e| e.to_string())?;
    write_file(&path, "").map_err(|e| e.to_string())?;
    watcher.set_icon_hidden(true);
    Ok(())
}
