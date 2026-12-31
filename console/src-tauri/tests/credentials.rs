// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//! Runs the credential store against GNOME Keyring, on a session bus of its own.

#![cfg(target_os = "linux")]

use std::collections::HashMap;
use std::env;
use std::process::Command;

use desktop::credentials::entry;
use keyring_core::{Entry, Error};
use secret_service::EncryptionType;
use secret_service::blocking::SecretService;

const SERVICE: &str = "com.synnaxlabs.console.test";

/// Runs the named spec in a second process, which has a new and unlocked keyring.
fn with_keyring(name: &str, spec: fn()) {
    const CHILD: &str = "SYNNAX_TEST_KEYRING";
    if env::var_os(CHILD).is_some() {
        return spec();
    }
    let home = tempfile::tempdir().unwrap();
    let output = Command::new("dbus-run-session")
        .args(["--", "sh", "-c"])
        .arg("printf test | gnome-keyring-daemon --unlock --components=secrets && \"$0\" \"$@\"")
        .arg(env::current_exe().unwrap())
        .args(["--exact", name])
        .env(CHILD, "1")
        .env("HOME", home.path())
        .env("XDG_DATA_HOME", home.path())
        .env("XDG_RUNTIME_DIR", home.path())
        .output()
        .expect("the spec needs dbus-run-session and gnome-keyring-daemon");
    let text = String::from_utf8_lossy(&output.stdout);
    assert!(
        output.status.success() && text.contains("1 passed"),
        "{text}{}",
        String::from_utf8_lossy(&output.stderr)
    );
}

/// Returns whether the entry holds the secret. It keeps the secret out of the output.
fn holds(entry: &Entry, secret: &str) -> bool {
    entry.get_password().unwrap() == secret
}

#[test]
fn stores_replaces_and_deletes_a_secret() {
    with_keyring("stores_replaces_and_deletes_a_secret", || {
        let first = entry(SERVICE, "first", None).unwrap();
        let second = entry(SERVICE, "second", None).unwrap();
        assert!(matches!(first.get_password(), Err(Error::NoEntry)));
        assert!(matches!(first.delete_credential(), Err(Error::NoEntry)));
        first.set_password("sys_a").unwrap();
        second.set_password("sys_b").unwrap();
        first.set_password("sys_c").unwrap();
        assert!(holds(&first, "sys_c"));
        assert!(holds(&second, "sys_b"));
        first.delete_credential().unwrap();
        assert!(matches!(first.get_password(), Err(Error::NoEntry)));
        assert!(holds(&second, "sys_b"));
    });
}

// The Consoles before this store saved their secrets this way.
#[test]
fn reads_a_secret_saved_through_the_encrypted_session() {
    with_keyring("reads_a_secret_saved_through_the_encrypted_session", || {
        let secrets = SecretService::connect(EncryptionType::Dh).unwrap();
        secrets
            .get_default_collection()
            .unwrap()
            .create_item(
                &format!("keyring:account@{SERVICE}"),
                HashMap::from([("service", SERVICE), ("username", "account")]),
                b"sys_old",
                true,
                "application/octet-stream",
            )
            .unwrap();
        let entry = entry(SERVICE, "account", None).unwrap();
        assert!(holds(&entry, "sys_old"));
        entry.set_password("sys_new").unwrap();
        let found = secrets
            .search_items(HashMap::from([("service", SERVICE)]))
            .unwrap();
        assert_eq!(found.unlocked.len(), 1);
        assert!(found.unlocked[0].get_secret().unwrap() == b"sys_new");
    });
}

#[test]
fn fails_when_two_items_match() {
    with_keyring("fails_when_two_items_match", || {
        let secrets = SecretService::connect(EncryptionType::Plain).unwrap();
        let collection = secrets.get_default_collection().unwrap();
        for extra in ["a", "b"] {
            let attributes = HashMap::from([
                ("service", SERVICE),
                ("username", "account"),
                ("extra", extra),
            ]);
            collection
                .create_item(extra, attributes, b"sys_a", false, "text/plain")
                .unwrap();
        }
        let entry = entry(SERVICE, "account", None).unwrap();
        let ambiguous = |result| matches!(result, Err(Error::BadStoreFormat(_)));
        assert!(ambiguous(entry.set_password("sys_b")));
        assert!(ambiguous(entry.delete_credential()));
    });
}

#[test]
fn finds_an_entry_only_when_it_is_stored() {
    with_keyring("finds_an_entry_only_when_it_is_stored", || {
        let entry = entry(SERVICE, "account", None).unwrap();
        assert!(matches!(entry.get_credential(), Err(Error::NoEntry)));
        entry.set_password("sys_a").unwrap();
        assert!(entry.get_credential().is_ok());
    });
}

// No prompt can open in the spec, so the keyring stays locked.
#[test]
fn has_no_access_while_the_keyring_is_locked() {
    with_keyring("has_no_access_while_the_keyring_is_locked", || {
        let stored = entry(SERVICE, "stored", None).unwrap();
        let missing = entry(SERVICE, "missing", None).unwrap();
        stored.set_password("sys_a").unwrap();
        let secrets = SecretService::connect(EncryptionType::Plain).unwrap();
        secrets.get_default_collection().unwrap().lock().unwrap();
        let denied = |error| matches!(error, Some(Error::NoStorageAccess(_)));
        assert!(denied(stored.get_password().err()));
        assert!(denied(missing.set_password("sys_b").err()));
    });
}

#[test]
fn fails_without_a_session_bus() {
    let output = Command::new(env::current_exe().unwrap())
        .args(["--exact", "fails_when_the_bus_is_gone", "--ignored"])
        .env("DBUS_SESSION_BUS_ADDRESS", "unix:path=/nonexistent")
        .output()
        .unwrap();
    let text = String::from_utf8_lossy(&output.stdout);
    assert!(output.status.success() && text.contains("1 passed"));
}

#[test]
#[ignore = "fails_without_a_session_bus runs it"]
fn fails_when_the_bus_is_gone() {
    let entry = entry(SERVICE, "account", None).unwrap();
    let error = entry.get_password().err();
    assert!(matches!(error, Some(Error::PlatformFailure(_))));
}
