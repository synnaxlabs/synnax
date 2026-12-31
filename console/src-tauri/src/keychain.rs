// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//! Session tokens for the Cores the Console connects to, and the account link of Synnax
//! Desktop, kept in the operating system's keychain so they never reach the Console's
//! stored state.

use std::sync::Mutex;

use desktop::failure;
use keyring::{Entry, Error};
use tauri::State;

/// The keychain service every Console token is stored under.
const SERVICE: &str = "com.synnaxlabs.console";

/// Serializes the writes of every window, so a delete that compares the stored token
/// first runs as one step.
#[derive(Default)]
pub struct Lock(Mutex<()>);

/// Returns a function that logs an error of the keychain and returns its text for the
/// page.
fn report(action: &'static str) -> impl FnOnce(Error) -> String {
    move |error| failure::report_io(action)(failure::on_keychain(error))
}

fn entry(account: &str) -> Result<Entry, String> {
    // Entry::new does not give the reason when there is no keychain.
    Entry::store_status()
        .as_ref()
        .map_err(failure::on_missing_keychain)
        .map_err(failure::report_io("open the keychain"))?;
    Entry::new(SERVICE, account).map_err(report("open the keychain"))
}

fn get(entry: &Entry) -> Result<Option<String>, String> {
    match entry.get_password() {
        Ok(token) => Ok(Some(token)),
        Err(Error::NoEntry) => Ok(None),
        Err(e) => Err(report("read the keychain")(e)),
    }
}

fn set(entry: &Entry, secret: &str) -> Result<(), String> {
    entry
        .set_password(secret)
        .map_err(report("write to the keychain"))
}

fn delete(entry: &Entry, expected: Option<&str>) -> Result<(), String> {
    if let Some(expected) = expected {
        match entry.get_password() {
            Ok(token) if token == expected => {}
            Ok(_) | Err(Error::NoEntry) => return Ok(()),
            Err(e) => return Err(report("read the keychain")(e)),
        }
    }
    match entry.delete_credential() {
        Ok(()) | Err(Error::NoEntry) => Ok(()),
        Err(e) => Err(report("delete from the keychain")(e)),
    }
}

/// Returns the token stored for the account, or None when there is none.
#[tauri::command]
pub fn keychain_get(account: String) -> Result<Option<String>, String> {
    get(&entry(&account)?)
}

/// Stores the token for the account, replacing any earlier one.
#[tauri::command]
pub fn keychain_set(lock: State<'_, Lock>, account: String, secret: String) -> Result<(), String> {
    let _held = lock.0.lock().map_err(|e| e.to_string())?;
    set(&entry(&account)?, &secret)
}

/// Removes the account's token. Given `expected`, removes it only while the keychain
/// still holds that token, so a token another window saved since stays. Removing one
/// that is not stored is not an error.
#[tauri::command]
pub fn keychain_delete(
    lock: State<'_, Lock>,
    account: String,
    expected: Option<String>,
) -> Result<(), String> {
    let _held = lock.0.lock().map_err(|e| e.to_string())?;
    delete(&entry(&account)?, expected.as_deref())
}

#[cfg(test)]
mod tests {
    use keyring_core::api::CredentialStoreApi;

    use super::*;

    fn stored(token: &str) -> Entry {
        let inner = keyring_core::mock::Store::new()
            .unwrap()
            .build(SERVICE, "account", None)
            .unwrap();
        let entry = Entry { inner };
        entry.set_password(token).unwrap();
        entry
    }

    #[test]
    fn deletes_the_token_it_expects() {
        let entry = stored("sys_old");
        delete(&entry, Some("sys_old")).unwrap();
        assert!(matches!(entry.get_password(), Err(Error::NoEntry)));
    }

    #[test]
    fn keeps_a_token_saved_since() {
        let entry = stored("sys_new");
        delete(&entry, Some("sys_old")).unwrap();
        assert_eq!(entry.get_password().unwrap(), "sys_new");
    }

    #[test]
    fn deletes_any_token_when_none_is_expected() {
        let entry = stored("sys_new");
        delete(&entry, None).unwrap();
        assert!(matches!(entry.get_password(), Err(Error::NoEntry)));
    }

    #[test]
    fn reads_the_token_it_saved() {
        let entry = stored("sys_old");
        set(&entry, "sys_new").unwrap();
        assert_eq!(get(&entry).unwrap().as_deref(), Some("sys_new"));
        delete(&entry, None).unwrap();
        assert_eq!(get(&entry).unwrap(), None);
    }

    #[test]
    fn opens_an_entry_only_when_there_is_a_keychain() {
        // This only names an entry. It reads and writes no secret.
        let opened = entry("a spec").map(|_| ());
        match Entry::store_status() {
            Ok(()) => opened.unwrap(),
            Err(missing) => assert_eq!(
                opened.unwrap_err(),
                failure::explain(&failure::on_missing_keychain(missing))
            ),
        }
    }

    #[test]
    fn explains_why_it_cannot_use_a_token() {
        type Use = fn(&Entry) -> Result<(), String>;
        let uses: [Use; 4] = [
            |entry| get(entry).map(|_| ()),
            |entry| set(entry, "sys_new"),
            |entry| delete(entry, Some("sys_old")),
            |entry| delete(entry, None),
        ];
        for use_token in uses {
            let entry = stored("sys_old");
            let mock: &keyring_core::mock::Cred = entry.inner.as_any().downcast_ref().unwrap();
            mock.set_error(Error::PlatformFailure("no reply (os error 2)".into()));
            let text = use_token(&entry).unwrap_err();
            assert!(
                text.contains("because of this error: Platform failure: no reply. Try again."),
                "{text}"
            );
        }
    }

    #[test]
    fn ignores_a_missing_token() {
        let entry = stored("sys_old");
        entry.delete_credential().unwrap();
        delete(&entry, Some("sys_old")).unwrap();
        delete(&entry, None).unwrap();
    }
}
