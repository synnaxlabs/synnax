// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//! The download and install of a Console update. They replace the commands of the
//! updater plugin, which check only the minisign signature, so that an update installs
//! only when its minisign and ML-DSA signatures are both valid.

mod statement;

use serde::Serialize;
use serde_json::Value;
use tauri::ipc::Channel;
use tauri::{Manager, Resource, ResourceId, Runtime, Webview};
use tauri_plugin_updater::Update;

/// The download progress, in the shape of the `DownloadEvent` of the updater plugin.
#[derive(Clone, Serialize)]
#[serde(tag = "event", content = "data")]
pub enum DownloadEvent {
    #[serde(rename_all = "camelCase")]
    Started {
        content_length: Option<u64>,
    },
    #[serde(rename_all = "camelCase")]
    Progress {
        chunk_length: usize,
    },
    Finished,
}

/// The downloaded file of the update at rid, after both signatures passed.
struct Verified {
    rid: ResourceId,
    bytes: Vec<u8>,
}

impl Resource for Verified {}

/// Returns the ML-DSA statements of the manifest platforms whose minisign signature is
/// signature. Platforms that share a file share its statements.
fn statements(manifest: &Value, signature: &str) -> String {
    let Some(platforms) = manifest.get("platforms").and_then(Value::as_object) else {
        return String::new();
    };
    platforms
        .values()
        .filter(|p| p.get("signature").and_then(Value::as_str) == Some(signature))
        .filter_map(|p| p.get("ml_dsa_signature").and_then(Value::as_str))
        .collect::<Vec<_>>()
        .join("\n")
}

/// Checks the ML-DSA half of the signature of bytes, the file of update.
fn verify(update: &Update, bytes: &[u8]) -> Result<(), statement::Error> {
    let name = update
        .download_url
        .path_segments()
        .and_then(|mut segments| segments.next_back())
        .unwrap_or_default();
    let file = statement::File {
        name,
        version: &update.version,
        bytes,
    };
    let statements = statements(&update.raw_json, &update.signature);
    statement::verify(&statements, statement::KEYS, &file)
}

/// Downloads the update at rid and checks its minisign and ML-DSA signatures. Returns the
/// rid of the verified file for [`updater_install`].
#[tauri::command]
pub async fn updater_download<R: Runtime>(
    webview: Webview<R>,
    rid: ResourceId,
    on_event: Channel<DownloadEvent>,
) -> Result<ResourceId, String> {
    let update = webview
        .resources_table()
        .get::<Update>(rid)
        .map_err(|e| e.to_string())?;
    let mut started = false;
    let bytes = update
        .download(
            |chunk_length, content_length| {
                if !started {
                    started = true;
                    let _ = on_event.send(DownloadEvent::Started { content_length });
                }
                let _ = on_event.send(DownloadEvent::Progress { chunk_length });
            },
            || {
                let _ = on_event.send(DownloadEvent::Finished);
            },
        )
        .await
        .map_err(|e| e.to_string())?;
    verify(&update, &bytes).map_err(|e| e.to_string())?;
    Ok(webview.resources_table().add(Verified { rid, bytes }))
}

/// Installs the file at bytes_rid, which [`updater_download`] verified for the
/// update at rid. The file is released whether the install passes or fails.
#[tauri::command]
pub async fn updater_install<R: Runtime>(
    webview: Webview<R>,
    rid: ResourceId,
    bytes_rid: ResourceId,
) -> Result<(), String> {
    let update = webview
        .resources_table()
        .get::<Update>(rid)
        .map_err(|e| e.to_string())?;
    let verified = webview
        .resources_table()
        .take::<Verified>(bytes_rid)
        .map_err(|e| e.to_string())?;
    if verified.rid != rid {
        return Err("The downloaded file belongs to another update.".to_string());
    }
    update.install(&verified.bytes).map_err(|e| e.to_string())
}

#[cfg(test)]
mod tests {
    use serde_json::json;

    use super::*;

    fn platform(signature: &str, statement: Option<&str>) -> Value {
        let mut entry = json!({"signature": signature, "url": "https://x/Synnax.app.tar.gz"});
        if let Some(statement) = statement {
            entry["ml_dsa_signature"] = json!(statement);
        }
        entry
    }

    #[test]
    fn selects_the_statements_of_the_platforms_with_the_signature() {
        let manifest = json!({"platforms": {
            "windows-x86_64": platform("nsis", Some("a")),
            "windows-x86_64-nsis": platform("nsis", Some("a")),
            "windows-x86_64-msi": platform("msi", Some("b")),
            "linux-x86_64": platform("placeholder", None),
        }});
        assert_eq!(statements(&manifest, "nsis"), "a\na");
        assert_eq!(statements(&manifest, "msi"), "b");
        assert_eq!(statements(&manifest, "placeholder"), "");
        assert_eq!(statements(&json!({"platforms": {}}), "nsis"), "");
    }
}
