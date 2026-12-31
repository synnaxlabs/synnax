// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//! The credential store of the operating system: Keychain Services on macOS, the
//! Credential Manager on Windows, and the Secret Service on Linux.

use keyring_core::{Entry, Result};

#[cfg(target_os = "linux")]
mod secret_service;

/// Returns the entry of the account under the service. It does not read the store. On
/// Windows, target replaces the name that the entry has in the Credential Manager.
pub fn entry(service: &str, account: &str, target: Option<&str>) -> Result<Entry> {
    build(service, account, target)
}

#[cfg(target_os = "macos")]
fn build(service: &str, account: &str, _: Option<&str>) -> Result<Entry> {
    use keyring_core::api::CredentialStoreApi;
    apple_native_keyring_store::keychain::Store::new()?.build(service, account, None)
}

#[cfg(windows)]
fn build(service: &str, account: &str, target: Option<&str>) -> Result<Entry> {
    use keyring_core::api::CredentialStoreApi;
    let modifiers = target.map(|target| [("target", target)].into());
    windows_native_keyring_store::Store::new()?.build(service, account, modifiers.as_ref())
}

#[cfg(target_os = "linux")]
fn build(service: &str, account: &str, _: Option<&str>) -> Result<Entry> {
    Ok(secret_service::entry(service, account))
}
