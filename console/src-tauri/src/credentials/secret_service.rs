// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//! A credential store that uses the plain session of the Secret Service. The stores of
//! the keyring project always take its encrypted session, whose key exchange is 1024-bit
//! Diffie-Hellman, which is not a FIPS algorithm.

use std::any::Any;
use std::collections::HashMap;
use std::sync::Arc;

use keyring_core::api::{CredentialApi, CredentialStoreApi};
use keyring_core::{Entry, Error, Result};
use secret_service::blocking::{Item, SecretService};
use secret_service::{EncryptionType, Error as ServiceError};

#[derive(Debug)]
pub struct Store;

impl CredentialStoreApi for Store {
    fn vendor(&self) -> String {
        "Synnax Secret Service store".to_string()
    }

    fn id(&self) -> String {
        env!("CARGO_PKG_VERSION").to_string()
    }

    fn build(
        &self,
        service: &str,
        user: &str,
        modifiers: Option<&HashMap<&str, &str>>,
    ) -> Result<Entry> {
        if modifiers.is_some_and(|modifiers| !modifiers.is_empty()) {
            return Err(Error::NotSupportedByStore("entry modifiers".to_string()));
        }
        Ok(Entry::new_with_credential(Arc::new(Credential {
            service: service.to_string(),
            user: user.to_string(),
        })))
    }

    fn as_any(&self) -> &dyn Any {
        self
    }
}

#[derive(Debug)]
struct Credential {
    service: String,
    user: String,
}

impl Credential {
    /// Returns the attributes that name the item. The Consoles before this store saved
    /// their items with the same ones.
    fn attributes(&self) -> HashMap<&str, &str> {
        HashMap::from([("service", &*self.service), ("username", &*self.user)])
    }

    /// Returns the item, unlocked. It can ask the person for the password of the keyring.
    fn item<'a>(&self, secrets: &'a SecretService) -> Result<Item<'a>> {
        let found = secrets.search_items(self.attributes()).map_err(error)?;
        let mut items = found.unlocked;
        items.extend(found.locked);
        let item = items.pop().ok_or(Error::NoEntry)?;
        if !items.is_empty() {
            let count = items.len() + 1;
            return Err(Error::BadStoreFormat(format!("{count} items match")));
        }
        if item.is_locked().map_err(error)? {
            item.unlock().map_err(error)?;
        }
        Ok(item)
    }

    fn create(&self, secrets: &SecretService, secret: &[u8]) -> Result<()> {
        let collection = secrets.get_default_collection().map_err(error)?;
        if collection.is_locked().map_err(error)? {
            collection.unlock().map_err(error)?;
        }
        let label = format!("keyring:{}@{}", self.user, self.service);
        collection
            .create_item(&label, self.attributes(), secret, true, CONTENT_TYPE)
            .map_err(error)?;
        Ok(())
    }
}

const CONTENT_TYPE: &str = "application/octet-stream";

fn connect() -> Result<SecretService<'static>> {
    SecretService::connect(EncryptionType::Plain).map_err(error)
}

fn error(err: ServiceError) -> Error {
    match err {
        ServiceError::Locked | ServiceError::NoResult | ServiceError::Prompt => {
            Error::NoStorageAccess(Box::new(err))
        }
        _ => Error::PlatformFailure(Box::new(err)),
    }
}

impl CredentialApi for Credential {
    fn set_secret(&self, secret: &[u8]) -> Result<()> {
        let secrets = connect()?;
        match self.item(&secrets) {
            Ok(item) => item.set_secret(secret, CONTENT_TYPE).map_err(error),
            Err(Error::NoEntry) => self.create(&secrets, secret),
            Err(err) => Err(err),
        }
    }

    fn get_secret(&self) -> Result<Vec<u8>> {
        self.item(&connect()?)?.get_secret().map_err(error)
    }

    fn delete_credential(&self) -> Result<()> {
        self.item(&connect()?)?.delete().map_err(error)
    }

    fn get_credential(&self) -> Result<Option<Arc<keyring_core::Credential>>> {
        self.item(&connect()?).map(|_| None)
    }

    fn get_specifiers(&self) -> Option<(String, String)> {
        Some((self.service.clone(), self.user.clone()))
    }

    fn as_any(&self) -> &dyn Any {
        self
    }
}
