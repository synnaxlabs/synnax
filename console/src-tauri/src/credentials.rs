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

use std::collections::HashMap;
use std::io;
use std::sync::{Arc, LazyLock};

use keyring_core::{CredentialStore, Entry, Result};

#[cfg(target_os = "linux")]
mod secret_service;

static STORE: LazyLock<Result<Arc<CredentialStore>>> = LazyLock::new(|| {
    #[cfg(target_os = "macos")]
    let store = apple_native_keyring_store::keychain::Store::new()?;
    #[cfg(windows)]
    let store = windows_native_keyring_store::Store::new()?;
    #[cfg(target_os = "linux")]
    let store = Arc::new(secret_service::Store);
    Ok(store)
});

/// Returns the entry of the account under the service. It does not read the store. The
/// modifiers are those of the store of this system.
pub fn entry(
    service: &str,
    account: &str,
    modifiers: Option<&HashMap<&str, &str>>,
) -> io::Result<Entry> {
    STORE
        .as_ref()
        .map_err(|err| io::Error::other(err.to_string()))?
        .build(service, account, modifiers)
        .map_err(io::Error::other)
}
