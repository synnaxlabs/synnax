// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//! What the Core asks of the tool after it installs or removes it, with the rights of an
//! administrator.

#[cfg(target_os = "macos")]
mod macos;
#[cfg(windows)]
mod windows;

#[cfg(target_os = "macos")]
pub use macos::{register, unregister};
#[cfg(windows)]
pub use windows::{register, unregister};

type Result = std::result::Result<(), Box<dyn std::error::Error>>;
