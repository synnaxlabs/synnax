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
use keyring_core::Error;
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
        assert_eq!(first.get_password().unwrap(), "sys_c");
        assert_eq!(second.get_password().unwrap(), "sys_b");
        first.delete_credential().unwrap();
        assert!(matches!(first.get_password(), Err(Error::NoEntry)));
        assert_eq!(second.get_password().unwrap(), "sys_b");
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
        assert_eq!(entry.get_password().unwrap(), "sys_old");
        entry.set_password("sys_new").unwrap();
        let found = secrets
            .search_items(HashMap::from([("service", SERVICE)]))
            .unwrap();
        assert_eq!(found.unlocked.len(), 1);
        assert_eq!(found.unlocked[0].get_secret().unwrap(), b"sys_new");
    });
}

#[test]
fn unlocks_nothing_and_fails_when_two_items_match() {
    with_keyring("unlocks_nothing_and_fails_when_two_items_match", || {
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
        for result in [entry.set_password("sys_b"), entry.delete_credential()] {
            assert!(
                matches!(result, Err(Error::BadStoreFormat(_))),
                "{result:?}"
            );
        }
    });
}

#[test]
fn takes_no_modifiers() {
    let modifiers = HashMap::from([("target", "other")]);
    assert!(entry(SERVICE, "account", Some(&modifiers)).is_err());
    assert!(entry(SERVICE, "account", Some(&HashMap::new())).is_ok());
}
