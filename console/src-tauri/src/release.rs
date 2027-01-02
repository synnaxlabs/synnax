// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//! The check, download, and install of a Console update. They replace the commands of
//! the updater plugin, which check only the minisign signature. An update installs only
//! when its Ed25519 and ML-DSA statements are both valid. The plugin also checks the
//! minisign signature and can refuse an update, but it never lets one pass by itself.

mod statement;

use desktop::{background::Background, failure::report};
use serde::Serialize;
use serde_json::Value;
use statement::{HALVES, Half};
use tauri::ipc::Channel;
use tauri::{Manager, Resource, ResourceId, Runtime, State, Webview};
use tauri_plugin_updater::{Error, Update, UpdaterExt};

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

/// The downloaded file of the update at rid, after all its signatures passed.
struct Verified {
    rid: ResourceId,
    bytes: Vec<u8>,
}

impl Resource for Verified {}

/// Returns the statements in the field of the manifest platforms whose minisign
/// signature is signature. Platforms that share a file share its statements.
fn statements(manifest: &Value, signature: &str, field: &str) -> String {
    let Some(platforms) = manifest.get("platforms").and_then(Value::as_object) else {
        return String::new();
    };
    platforms
        .values()
        .filter(|p| p.get("signature").and_then(Value::as_str) == Some(signature))
        .filter_map(|p| p.get(field).and_then(Value::as_str))
        .collect::<Vec<_>>()
        .join("\n")
}

/// Returns true when the manifest of update has a statement of each half for its file.
#[cfg(not(feature = "desktop"))]
pub fn signed(update: &Update) -> bool {
    HALVES.iter().all(|half| {
        let statements = statements(&update.raw_json, &update.signature, half.field);
        !statements.trim().is_empty()
    })
}

/// Checks each half of the signature of bytes, the file of update.
fn verify(update: &Update, bytes: &[u8], halves: &[Half]) -> Result<(), String> {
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
    halves.iter().try_for_each(|half| {
        let statements = statements(&update.raw_json, &update.signature, half.field);
        statement::verify(&statements, half, &file).map_err(|e| e.describe(half.algorithm))
    })
}

/// A release that is newer than the running Console, as the page of the updater plugin
/// takes it.
#[derive(Debug, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct Latest {
    rid: ResourceId,
    current_version: String,
    version: String,
    raw_json: Value,
}

/// Checks the manifest of the newest release. It replaces the check of the plugin, which
/// does not wait for OpenSSL, and takes another library when it runs first.
#[tauri::command]
pub async fn updater_check_latest<R: Runtime>(
    webview: Webview<R>,
    openssl: State<'_, Background<()>>,
) -> Result<Option<Latest>, String> {
    check_latest(webview, &openssl)
        .await
        .map_err(report("check for an update"))
}

async fn check_latest<R: Runtime>(
    webview: Webview<R>,
    openssl: &Background<()>,
) -> Result<Option<Latest>, Error> {
    openssl.get().await?;
    let Some(update) = webview.updater()?.check().await? else {
        return Ok(None);
    };
    Ok(Some(Latest {
        current_version: update.current_version.clone(),
        version: update.version.clone(),
        raw_json: update.raw_json.clone(),
        rid: webview.resources_table().add(update),
    }))
}

/// Downloads the update at rid and checks its signatures. Returns the rid of the
/// verified file for [`updater_install`].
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
        .map_err(report("download the update"))?;
    verify(&update, &bytes, &HALVES)?;
    Ok(webview.resources_table().add(Verified { rid, bytes }))
}

/// Installs the file at bytes_rid, which [`updater_download`] verified for the update
/// at rid. The file is released whether the install passes or fails.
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
    update
        .install(&verified.bytes)
        .map_err(report("install the update"))
}

#[cfg(test)]
mod tests {
    use std::io::{self, Read, Write};
    use std::net::TcpListener;
    use std::sync::{Arc, Mutex, mpsc};
    use std::thread;
    use std::time::Duration;

    use base64::Engine;
    use base64::engine::general_purpose::STANDARD;
    use serde_json::json;
    use tauri::async_runtime::block_on;
    use tauri::ipc::InvokeResponseBody;
    use tauri::test::{MockRuntime, mock_builder, mock_context, noop_assets};
    use tauri::{App, WebviewUrl, WebviewWindowBuilder};
    use tauri_plugin_updater::UpdaterExt;

    use super::statement::{Error, tests::Keys};
    use super::*;

    // A throwaway minisign key pair from the tests of the updater plugin, and its
    // signature of the bytes `test` at version 2.0.0.
    const PUBLIC_KEY: &str = "untrusted comment: minisign public key: A49EF4746FA6E6D7\nRWTX5qZvdPSepDGWg2bz8n6ArQnBMwgQK1geVosorcbLzcunD+KJ+cYe";
    const SIGNATURE: &str = "untrusted comment: signature from tauri secret key\nRUTX5qZvdPSepPF2zsjvP/L/TQtBLRnWRvaq+4omK1UEugtQp/USrGiI1v762sDy3id3aor7bRC9ETyeot6lMHHrWoZ5hjUM1Qc=\ntrusted comment: timestamp:1791649051\tfile:payload\tversion:2.0.0\nDDq2CLOEl5cQmC2eJRHlnZPVViOZsu1CjpPKQoei4A/XBfkDqGO0B+QMrcrHgEQ5qV3mne75tdFWhJpqUXh9AA==";
    const SIGNED: &[u8] = b"test";

    fn missing(half: usize) -> Result<ResourceId, String> {
        Err(statement::Error::Missing.describe(HALVES[half].algorithm))
    }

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
        }});
        let of = |signature| statements(&manifest, signature, "ml_dsa_signature");
        assert_eq!(of("nsis"), "a\na");
        assert_eq!(of("msi"), "b");
        assert_eq!(statements(&manifest, "nsis", "ed25519_signature"), "");
        // A release that predates the statements.
        let old = json!({"platforms": {"windows-x86_64": platform("nsis", None)}});
        for manifest in [old, json!({"platforms": {}}), json!({})] {
            assert_eq!(statements(&manifest, "nsis", "ml_dsa_signature"), "");
        }
    }

    /// Serves a manifest of version 2.0.0 whose file `payload` is payload, with the
    /// statements of the first halves, and returns the URL of the manifest.
    fn serve(payload: &'static [u8], statements: &[&str]) -> String {
        let listener = TcpListener::bind("127.0.0.1:0").unwrap();
        let origin = format!("http://{}", listener.local_addr().unwrap());
        let mut entry = json!({
            "url": format!("{origin}/payload"),
            "signature": STANDARD.encode(SIGNATURE),
        });
        for (half, statement) in HALVES.iter().zip(statements) {
            entry[half.field] = json!(statement);
        }
        let platform = tauri_plugin_updater::target().unwrap();
        let manifest =
            json!({"version": "2.0.0", "platforms": {"test": entry.clone(), (platform): entry}})
                .to_string();
        thread::spawn(move || {
            for mut stream in listener.incoming().flatten() {
                let mut request = [0; 4096];
                let n = stream.read(&mut request).unwrap_or(0);
                let body = if request[..n].starts_with(b"GET /manifest") {
                    manifest.as_bytes()
                } else {
                    payload
                };
                let _ = write!(
                    stream,
                    "HTTP/1.1 200 OK\r\nContent-Length: {}\r\nConnection: close\r\n\r\n",
                    body.len()
                );
                let _ = stream.write_all(body);
            }
        });
        format!("{origin}/manifest")
    }

    struct Console {
        _app: App<MockRuntime>,
        webview: Webview<MockRuntime>,
    }

    impl Console {
        fn new() -> Self {
            Self::with_endpoints(&[])
        }

        /// Creates a Console that finds the newest release at the endpoints.
        fn with_endpoints(endpoints: &[String]) -> Self {
            // Fails when another spec did it first.
            let _ = desktop::crypto::default_provider().install_default();
            let mut context = mock_context(noop_assets());
            context.config_mut().plugins.0.insert(
                "updater".into(),
                json!({
                    "pubkey": STANDARD.encode(PUBLIC_KEY),
                    "dangerousInsecureTransportProtocol": true,
                    "endpoints": endpoints,
                }),
            );
            let app = mock_builder()
                .plugin(tauri_plugin_updater::Builder::new().build())
                .build(context)
                .unwrap();
            let window = WebviewWindowBuilder::new(&app, "main", WebviewUrl::default())
                .build()
                .unwrap();
            let webview = window.as_ref().clone();
            Self { _app: app, webview }
        }

        /// Checks the manifest at endpoint and adds its update to the resources of the
        /// webview.
        fn update(&self, endpoint: &str) -> ResourceId {
            let updater = self
                .webview
                .updater_builder()
                .target("test")
                .no_proxy()
                .endpoints(vec![endpoint.parse().unwrap()])
                .unwrap()
                .build()
                .unwrap();
            let update = block_on(updater.check()).unwrap().unwrap();
            self.webview.resources_table().add(update)
        }

        fn download(&self, rid: ResourceId) -> (Result<ResourceId, String>, Vec<Value>) {
            let events = Arc::new(Mutex::new(Vec::new()));
            let sink = events.clone();
            let channel = Channel::new(move |body| {
                if let InvokeResponseBody::Json(json) = body {
                    sink.lock()
                        .unwrap()
                        .push(serde_json::from_str(&json).unwrap());
                }
                Ok(())
            });
            let result = block_on(updater_download(self.webview.clone(), rid, channel));
            let events = events.lock().unwrap().clone();
            (result, events)
        }

        fn install(&self, rid: ResourceId, bytes_rid: ResourceId) -> Result<(), String> {
            block_on(updater_install(self.webview.clone(), rid, bytes_rid))
        }

        fn verified(&self, rid: ResourceId, bytes: &[u8]) -> ResourceId {
            let bytes = bytes.to_vec();
            self.webview.resources_table().add(Verified { rid, bytes })
        }
    }

    #[test]
    fn finds_the_newest_release() {
        let console = Console::with_endpoints(&[serve(SIGNED, &[])]);
        console.webview.manage(Background::run(|| Ok(())));
        let openssl = console.webview.state();
        let latest = block_on(updater_check_latest(console.webview.clone(), openssl))
            .unwrap()
            .unwrap();
        assert_eq!(latest.version, "2.0.0");
        let (result, _) = console.download(latest.rid);
        assert_eq!(result, missing(0));
    }

    // The TLS comes from the reqwest of Cargo.toml, not from a feature of the plugin.
    #[test]
    fn opens_a_tls_connection_to_an_https_endpoint() {
        const HANDSHAKE: u8 = 22;
        let listener = TcpListener::bind("127.0.0.1:0").unwrap();
        let endpoint = format!("https://{}/manifest", listener.local_addr().unwrap());
        let (sender, first) = mpsc::channel();
        thread::spawn(move || {
            let mut byte = [0];
            listener.accept().unwrap().0.read_exact(&mut byte).unwrap();
            sender.send(byte[0])
        });
        let console = Console::new();
        let updater = console.webview.updater_builder().no_proxy();
        let updater = updater.endpoints(vec![endpoint.parse().unwrap()]).unwrap();
        assert!(block_on(updater.build().unwrap().check()).is_err());
        assert_eq!(first.recv_timeout(Duration::from_secs(10)), Ok(HANDSHAKE));
    }

    #[test]
    fn finds_no_release_when_openssl_does_not_load() {
        let console = Console::with_endpoints(&[serve(SIGNED, &[])]);
        let failed =
            Background::<()>::run(|| Err(io::Error::other("Access is denied. (os error 5)")));
        console.webview.manage(failed);
        let openssl = console.webview.state();
        let error = block_on(updater_check_latest(console.webview.clone(), openssl)).unwrap_err();
        assert_eq!(error, "Access is denied.");
    }

    #[test]
    fn rejects_a_download_with_no_statement() {
        let console = Console::new();
        let rid = console.update(&serve(SIGNED, &[]));
        let (result, events) = console.download(rid);
        assert_eq!(result, missing(0));
        assert_eq!(
            events,
            [
                json!({"event": "Started", "data": {"contentLength": SIGNED.len()}}),
                json!({"event": "Progress", "data": {"chunkLength": SIGNED.len()}}),
                json!({"event": "Finished"}),
            ]
        );
    }

    #[test]
    #[cfg(not(feature = "desktop"))]
    fn reports_whether_the_manifest_has_a_statement_of_each_half() {
        let console = Console::new();
        for (statements, want) in [
            (&["a.b.c", "a.b.c"][..], true),
            (&["a.b.c", ""], false),
            (&["", "a.b.c"], false),
            (&[], false),
        ] {
            let rid = console.update(&serve(SIGNED, statements));
            let update = console.webview.resources_table().get::<Update>(rid);
            assert_eq!(signed(&update.unwrap()), want, "{statements:?}");
        }
    }

    // The minisign signature is valid in each case.
    #[test]
    fn refuses_a_file_when_the_statement_of_one_half_is_not_valid() {
        const FILE: statement::File = statement::File {
            name: "payload",
            version: "2.0.0",
            bytes: SIGNED,
        };
        let signers = [Keys::ed25519(), Keys::ml_dsa()];
        let trusted = [signers[0].trusted("1"), signers[1].trusted("1")];
        let halves = [signers[0].half(&trusted[0]), signers[1].half(&trusted[1])];
        let valid = signers.each_ref().map(|signer| signer.statement(&FILE));
        // Another key signs with the same key id.
        let forged = [Keys::ed25519(), Keys::ml_dsa()].map(|signer| signer.statement(&FILE));
        let console = Console::new();
        let check = |statements: [&str; 2]| {
            let rid = console.update(&serve(SIGNED, &statements));
            let update = console.webview.resources_table().get::<Update>(rid);
            let update = update.unwrap();
            update.verify(SIGNED).unwrap();
            verify(&update, SIGNED, &halves)
        };
        assert_eq!(check([&valid[0], &valid[1]]), Ok(()));
        for (statements, error, algorithm) in [
            ([&*forged[0], &*valid[1]], Error::Invalid, "Ed25519"),
            ([&valid[0], &forged[1]], Error::Invalid, "ML-DSA-87"),
            (["", &valid[1]], Error::Missing, "Ed25519"),
            ([&valid[0], ""], Error::Missing, "ML-DSA-87"),
        ] {
            assert_eq!(check(statements), Err(error.describe(algorithm)));
        }
    }

    #[test]
    fn rejects_a_download_with_a_forged_statement() {
        let forged = Keys::ed25519().statement(&statement::File {
            name: "payload",
            version: "2.0.0",
            bytes: SIGNED,
        });
        let console = Console::new();
        let rid = console.update(&serve(SIGNED, &[&forged]));
        let (result, _) = console.download(rid);
        assert_eq!(result, Err(Error::Invalid.describe("Ed25519")));
    }

    #[test]
    fn rejects_a_download_whose_key_is_unknown() {
        let console = Console::new();
        let rid = console.update(&serve(SIGNED, &["a.b.c"]));
        let (result, _) = console.download(rid);
        assert_eq!(result, Err(Error::Untrusted.describe("Ed25519")));
    }

    #[test]
    fn rejects_a_download_whose_minisign_signature_is_not_valid() {
        let console = Console::new();
        let rid = console.update(&serve(b"tampered", &[]));
        let (result, _) = console.download(rid);
        assert!(result.is_err());
        assert_ne!(result, missing(0));
    }

    #[test]
    fn rejects_a_download_of_an_unknown_update() {
        let console = Console::new();
        let (result, events) = console.download(42);
        assert!(result.is_err());
        assert!(events.is_empty());
    }

    #[test]
    fn rejects_the_install_of_a_file_of_another_update() {
        let console = Console::new();
        let rid = console.update(&serve(SIGNED, &[]));
        let bytes_rid = console.verified(rid + 1000, SIGNED);
        assert_eq!(
            console.install(rid, bytes_rid),
            Err("The downloaded file belongs to another update.".to_string())
        );
        assert!(console.install(rid, bytes_rid).is_err());
    }

    #[test]
    fn rejects_the_install_of_an_unknown_update() {
        let console = Console::new();
        assert!(console.install(42, 43).is_err());
    }
}
