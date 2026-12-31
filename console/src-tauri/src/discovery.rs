// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//! How scripts on this computer reach the embedded Core: its address in the discovery
//! file, and the API key in the OS keychain. The client libraries read the key through
//! the helper program that the discovery file names.

use std::collections::HashMap;
use std::io::{self, Write};
use std::path::{Path, PathBuf};
use std::process::ExitCode;

use keyring_core::{Entry, Error};
use serde::ser::{Serialize, SerializeStruct, Serializer};
use serde_json::{Map, Value};

use crate::failure::{on_file, on_keychain, on_missing_keychain};

/// The keychain service and account of the API key.
pub const KEY_SERVICE: &str = "com.synnaxlabs.desktop";
pub const KEY_ACCOUNT: &str = "api_key";

/// The file name of the program that prints the API key. Synnax Desktop installs it
/// next to its own executable.
pub const KEY_HELPER: &str = if cfg!(windows) {
    "synnax-desktop-key.exe"
} else {
    "synnax-desktop-key"
};

/// What the discovery file holds. It holds no secret.
#[derive(Debug, PartialEq)]
pub struct File {
    pub host: String,
    pub port: u16,
    pub insecure: bool,
    /// The absolute path of the program that prints the API key.
    pub api_key_helper: PathBuf,
}

impl Serialize for File {
    fn serialize<S: Serializer>(&self, serializer: S) -> Result<S::Ok, S::Error> {
        let mut file = serializer.serialize_struct("File", 5)?;
        file.serialize_field("host", &self.host)?;
        file.serialize_field("port", &self.port)?;
        file.serialize_field("insecure", &self.insecure)?;
        // Some clients read only `secure`. Drop it when no supported client reads only
        // `secure`.
        file.serialize_field("secure", &!self.insecure)?;
        file.serialize_field("api_key_helper", &self.api_key_helper)?;
        file.end()
    }
}

/// The field where Synnax Desktop 1.1 saved the API key in the discovery file.
const LEGACY_KEY: &str = "api_key";

/// The folder of Synnax that holds the discovery file.
const DIR: &str = if cfg!(target_os = "linux") {
    "synnax"
} else {
    "Synnax"
};

const FILE: &str = "desktop.json";

/// Returns the path of the discovery file in `dir`: the config directory of the OS, or
/// the local data directory on Windows.
pub fn path(dir: &Path) -> PathBuf {
    dir.join(DIR).join(FILE)
}

/// Returns the path of the discovery file in the `.synnax` directory of `home`, where
/// Synnax Desktop 1.1 saved it.
pub fn legacy_path(home: &Path) -> PathBuf {
    home.join(".synnax").join(FILE)
}

/// Returns the keychain entry of the API key.
pub fn key_entry() -> io::Result<Entry> {
    keyring::Entry::store_status()
        .as_ref()
        .map_err(on_missing_keychain)?;
    let mut modifiers = HashMap::new();
    // The uninstall docs name the Windows credential by this target name.
    let target = format!("{KEY_ACCOUNT}@{KEY_SERVICE}");
    if cfg!(windows) {
        modifiers.insert("target", target.as_str());
    }
    Entry::new_with_modifiers(KEY_SERVICE, KEY_ACCOUNT, &modifiers).map_err(on_keychain)
}

/// Returns the API key that Synnax Desktop 1.1 saved in plaintext in the discovery file
/// at `path`, or `None` when the file holds none. The caller revokes it in the Core and
/// then calls [`forget_legacy_key`]. It never moves to the keychain.
pub fn legacy_key(path: &Path) -> io::Result<Option<String>> {
    Ok(read_file(path)?
        .and_then(|mut fields| fields.remove(LEGACY_KEY))
        .and_then(|key| key.as_str().map(str::to_string)))
}

/// Rewrites the discovery file at `path` without `api_key`, a key that Synnax Desktop
/// 1.1 saved in it. Leaves the file alone when it holds another key or none.
pub fn forget_legacy_key(path: &Path, api_key: &str) -> io::Result<()> {
    let Some(mut fields) = read_file(path)? else {
        return Ok(());
    };
    if fields.get(LEGACY_KEY).and_then(|key| key.as_str()) != Some(api_key) {
        return Ok(());
    }
    fields.remove(LEGACY_KEY);
    write(path, &fields)
}

fn read_file(path: &Path) -> io::Result<Option<Map<String, Value>>> {
    match std::fs::read(path) {
        Ok(bytes) => serde_json::from_slice(&bytes)
            .map(Some)
            .map_err(|err| on_file("read", path)(err.into())),
        Err(err) if err.kind() == io::ErrorKind::NotFound => Ok(None),
        Err(err) => Err(on_file("read", path)(err)),
    }
}

/// Returns the API key saved in `key`, or `None` when there is none.
pub fn read_key(key: &Entry) -> io::Result<Option<String>> {
    match key.get_password() {
        Ok(secret) => Ok(Some(secret)),
        Err(Error::NoEntry) => Ok(None),
        Err(err) => Err(on_keychain(err)),
    }
}

/// Writes the API key saved in `key` to `out`, followed by a newline, and returns
/// success. When `key` is an error, no key is saved, or the keychain fails, writes one
/// line to `err` and returns failure. Nothing written to `err` holds the key.
pub fn print_key(key: io::Result<Entry>, out: &mut impl Write, err: &mut impl Write) -> ExitCode {
    let printed = key.and_then(|key| read_key(&key)).and_then(|api_key| {
        let api_key = api_key.ok_or_else(|| {
            io::Error::other(
                "Synnax Desktop has saved no API key. Open Synnax Desktop to save one.",
            )
        })?;
        writeln!(out, "{api_key}")?;
        out.flush()
    });
    match printed {
        Ok(()) => ExitCode::SUCCESS,
        Err(error) => {
            // A failed write to stderr leaves only the exit code to report the error.
            let _ = writeln!(err, "failed to read the Synnax Desktop API key: {error}");
            ExitCode::FAILURE
        }
    }
}

/// Saves `api_key` in the keychain and `file` to each of `paths`, but only when the
/// saved key is `expected`, or, for `None`, when there is none. Callers must serialize
/// their calls and forget a legacy key first, because the write drops it from the file.
///
/// Returns whether it saved them.
pub fn swap(
    paths: &[PathBuf],
    key: &Entry,
    file: &File,
    api_key: &str,
    expected: Option<&str>,
) -> io::Result<bool> {
    if read_key(key)?.as_deref() != expected {
        return Ok(false);
    }
    for path in paths {
        write(path, file)?;
    }
    key.set_password(api_key).map_err(on_keychain)?;
    Ok(true)
}

/// Writes `file` to `path`. The write goes to a temporary file first, so a reader never
/// sees half a file.
fn write(path: &Path, file: &impl Serialize) -> io::Result<()> {
    let dir = path
        .parent()
        .ok_or_else(|| io::Error::other("the discovery file has no parent directory"))?;
    std::fs::create_dir_all(dir).map_err(on_file("create the folder", dir))?;
    let bytes = serde_json::to_vec_pretty(file)?;
    let partial = path.with_extension("json.partial");
    std::fs::File::create(&partial)
        .and_then(|mut out| {
            out.write_all(&bytes)?;
            out.sync_all()
        })
        .and_then(|()| std::fs::rename(&partial, path))
        .map_err(on_file("write to", path))
}

/// Removes each discovery file in `paths` that exists.
pub fn remove_files(paths: &[PathBuf]) -> io::Result<()> {
    paths
        .iter()
        .try_for_each(|path| match std::fs::remove_file(path) {
            Err(err) if err.kind() != io::ErrorKind::NotFound => Err(on_file("remove", path)(err)),
            _ => Ok(()),
        })
}

/// Deletes the API key from the keychain, if it exists.
pub fn remove_key(key: &Entry) -> io::Result<()> {
    match key.delete_credential() {
        Ok(()) | Err(Error::NoEntry) => Ok(()),
        Err(err) => Err(on_keychain(err)),
    }
}

#[cfg(test)]
mod tests {
    use keyring_core::api::CredentialStoreApi;

    use super::*;
    use crate::failure::{FileError, KeychainError, find};

    fn file() -> File {
        File {
            host: "127.0.0.1".to_string(),
            port: 4321,
            insecure: true,
            api_key_helper: PathBuf::from("/opt/synnax").join(KEY_HELPER),
        }
    }

    fn key() -> Entry {
        keyring_core::mock::Store::new()
            .unwrap()
            .build(KEY_SERVICE, KEY_ACCOUNT, None)
            .unwrap()
    }

    fn stored(path: &Path) -> serde_json::Value {
        serde_json::from_slice(&std::fs::read(path).unwrap()).unwrap()
    }

    #[test]
    fn places_the_file_in_the_config_directory_and_the_home() {
        let dir = Path::new("config");
        let name = if cfg!(target_os = "linux") {
            "synnax"
        } else {
            "Synnax"
        };
        assert_eq!(path(dir), dir.join(name).join("desktop.json"));
        let home = Path::new("home");
        assert_eq!(legacy_path(home), home.join(".synnax").join("desktop.json"));
    }

    #[test]
    fn saves_the_key_in_the_keychain_and_the_address_in_each_file() {
        let dir = tempfile::tempdir().unwrap();
        let paths = [path(dir.path()), legacy_path(dir.path())];
        let key = key();
        assert!(swap(&paths, &key, &file(), "syk_secret", None).unwrap());
        assert_eq!(read_key(&key).unwrap().as_deref(), Some("syk_secret"));
        for path in &paths {
            assert_eq!(
                stored(path),
                serde_json::json!({
                    "host": "127.0.0.1",
                    "port": 4321,
                    "insecure": true,
                    "secure": false,
                    "api_key_helper": file().api_key_helper,
                })
            );
        }
    }

    #[test]
    fn writes_secure_as_the_inverse_of_insecure() {
        for insecure in [true, false] {
            let file = File { insecure, ..file() };
            let fields = serde_json::to_value(&file).unwrap();
            assert_eq!(fields["insecure"], insecure);
            assert_eq!(fields["secure"], !insecure);
        }
    }

    #[test]
    fn swaps_only_when_the_keychain_holds_the_expected_key() {
        let dir = tempfile::tempdir().unwrap();
        let path = path(dir.path());
        let paths = [path.clone()];
        let key = key();
        assert!(!swap(&paths, &key, &file(), "syk_secret", Some("syk_other")).unwrap());
        assert!(!path.exists());
        assert!(swap(&paths, &key, &file(), "syk_secret", None).unwrap());
        let next = File {
            port: 5432,
            ..file()
        };
        assert!(!swap(&paths, &key, &next, "syk_next", None).unwrap());
        assert!(!swap(&paths, &key, &next, "syk_next", Some("syk_other")).unwrap());
        assert_eq!(read_key(&key).unwrap().as_deref(), Some("syk_secret"));
        assert!(swap(&paths, &key, &next, "syk_next", Some("syk_secret")).unwrap());
        assert_eq!(read_key(&key).unwrap().as_deref(), Some("syk_next"));
        assert_eq!(stored(&path)["port"], 5432);
        assert!(!path.with_extension("json.partial").exists());
    }

    fn write_legacy(path: &Path) {
        std::fs::create_dir_all(path.parent().unwrap()).unwrap();
        std::fs::write(
            path,
            r#"{"host":"127.0.0.1","port":4321,"secure":false,"api_key":"syk_old"}"#,
        )
        .unwrap();
    }

    #[test]
    fn reads_a_legacy_key_without_moving_it_to_the_keychain() {
        let dir = tempfile::tempdir().unwrap();
        let path = legacy_path(dir.path());
        write_legacy(&path);
        let key = key();
        assert_eq!(legacy_key(&path).unwrap().as_deref(), Some("syk_old"));
        assert_eq!(read_key(&key).unwrap(), None);
        assert_eq!(stored(&path)["api_key"], "syk_old");
    }

    #[test]
    fn forgets_only_the_given_legacy_key() {
        let dir = tempfile::tempdir().unwrap();
        let path = legacy_path(dir.path());
        write_legacy(&path);
        forget_legacy_key(&path, "syk_other").unwrap();
        assert_eq!(stored(&path)["api_key"], "syk_old");
        forget_legacy_key(&path, "syk_old").unwrap();
        assert_eq!(
            stored(&path),
            serde_json::json!({"host": "127.0.0.1", "port": 4321, "secure": false})
        );
        assert_eq!(legacy_key(&path).unwrap(), None);
        forget_legacy_key(&dir.path().join("missing.json"), "syk_old").unwrap();
    }

    /// Runs [`print_key`] and returns its exit code, stdout, and stderr.
    fn print(key: io::Result<Entry>) -> (ExitCode, String, String) {
        let (mut out, mut err) = (Vec::new(), Vec::new());
        let code = print_key(key, &mut out, &mut err);
        let text = |bytes| String::from_utf8(bytes).unwrap();
        (code, text(out), text(err))
    }

    #[test]
    fn prints_the_saved_key_and_a_newline() {
        let key = key();
        key.set_password("syk_secret").unwrap();
        let (code, out, err) = print(Ok(key));
        assert_eq!(code, ExitCode::SUCCESS);
        assert_eq!(out, "syk_secret\n");
        assert_eq!(err, "");
    }

    #[test]
    fn fails_with_one_line_when_no_key_is_saved() {
        let (code, out, err) = print(Ok(key()));
        assert_eq!(code, ExitCode::FAILURE);
        assert_eq!(out, "");
        assert_eq!(
            err,
            "failed to read the Synnax Desktop API key: Synnax Desktop has saved no API \
             key. Open Synnax Desktop to save one.\n"
        );
    }

    #[test]
    fn fails_with_one_line_when_there_is_no_keychain() {
        let (code, out, err) = print(Err(io::Error::other("no keychain")));
        assert_eq!(code, ExitCode::FAILURE);
        assert_eq!(out, "");
        assert_eq!(
            err,
            "failed to read the Synnax Desktop API key: no keychain\n"
        );
    }

    #[test]
    fn hides_the_key_when_the_keychain_fails() {
        let key = key();
        key.set_password("syk_secret").unwrap();
        let mock: &keyring_core::mock::Cred = key.as_any().downcast_ref().unwrap();
        mock.set_error(Error::NoStorageAccess("the keychain is locked".into()));
        let (code, out, err) = print(Ok(key));
        assert_eq!(code, ExitCode::FAILURE);
        assert_eq!(out, "");
        assert!(err.contains("the keychain is locked"));
        assert!(!err.contains("syk_secret"));
    }

    #[test]
    fn reads_no_key_when_nothing_is_saved() {
        let dir = tempfile::tempdir().unwrap();
        assert_eq!(legacy_key(&legacy_path(dir.path())).unwrap(), None);
        assert_eq!(read_key(&key()).unwrap(), None);
    }

    #[test]
    fn fails_to_read_a_malformed_file() {
        let dir = tempfile::tempdir().unwrap();
        let path = legacy_path(dir.path());
        std::fs::create_dir_all(path.parent().unwrap()).unwrap();
        std::fs::write(&path, "not json").unwrap();
        assert_failed("read", &path, legacy_key(&path));
    }

    fn assert_failed<T: std::fmt::Debug>(step: &str, path: &Path, result: io::Result<T>) {
        let error = result.unwrap_err();
        let file = find::<FileError>(&error).unwrap();
        assert_eq!((file.step, file.path.as_path()), (step, path));
    }

    #[test]
    fn names_the_step_and_the_path_that_failed() {
        let dir = tempfile::tempdir().unwrap();
        let folder = dir.path().join("folder.json");
        std::fs::create_dir(&folder).unwrap();
        assert_failed("read", &folder, legacy_key(&folder));
        assert_failed(
            "remove",
            &folder,
            remove_files(std::slice::from_ref(&folder)),
        );

        let write = |path: &Path| swap(&[path.to_path_buf()], &key(), &file(), "syk_secret", None);
        assert_failed("write to", &folder, write(&folder));
        let taken = dir.path().join("taken");
        std::fs::write(&taken, "").unwrap();
        assert_failed(
            "create the folder",
            &taken,
            write(&taken.join("desktop.json")),
        );
    }

    #[test]
    fn marks_a_failure_of_the_keychain() {
        let fail = |run: fn(&Entry) -> io::Result<()>| {
            let key = key();
            let mock: &keyring_core::mock::Cred = key.as_any().downcast_ref().unwrap();
            mock.set_error(Error::NoStorageAccess("the keychain is locked".into()));
            run(&key).unwrap_err()
        };
        for error in [fail(remove_key), fail(|key| read_key(key).map(|_| ()))] {
            assert!(find::<KeychainError>(&error).is_some(), "{error}");
        }
    }

    #[test]
    fn removes_the_files_and_the_key_and_accepts_missing_ones() {
        let dir = tempfile::tempdir().unwrap();
        let paths = [path(dir.path()), legacy_path(dir.path())];
        let key = key();
        assert!(swap(&paths, &key, &file(), "syk_secret", None).unwrap());
        remove_files(&paths).unwrap();
        remove_key(&key).unwrap();
        assert!(paths.iter().all(|path| !path.exists()));
        assert!(matches!(key.get_password(), Err(Error::NoEntry)));
        remove_files(&paths).unwrap();
        remove_key(&key).unwrap();
    }
}
