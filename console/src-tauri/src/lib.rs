// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//! The parts of the Console shell that its programs and tests share.

pub mod background;
pub mod certificate;
pub mod credentials;
pub mod crypto;
pub mod discovery;
pub mod failure;
pub mod fips;
pub mod tls_proxy;
#[cfg(target_os = "linux")]
pub mod webkit;
