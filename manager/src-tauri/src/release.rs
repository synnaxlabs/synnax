// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//! The releases of the Core, and the feed that names the newest one.

use std::fmt;
use std::io::Read;
use std::str::FromStr;
use std::time::Duration;

use serde::{Deserialize, Serialize};

/// The feed that the Console reads too. It names the newest stable release.
const FEED: &str = "https://docs.synnaxlabs.com/releases/core/latest.json";
const TIMEOUT: Duration = Duration::from_secs(30);
/// The largest answer that the tool reads.
const MAX_SIZE: u64 = 64 << 10;

/// The version of a stable release, such as 0.64.0. It holds only numbers, so a command
/// can carry one that came from the internet.
#[derive(Clone, Copy, Debug, Deserialize, PartialEq, Eq, PartialOrd, Ord, Serialize)]
#[serde(try_from = "String", into = "String")]
pub struct Version([u32; 3]);

impl Version {
    /// Returns whether this release is newer than the Core with the given version, which
    /// can be a candidate for a release. Every other version is newer than each release.
    pub fn is_newer_than(self, version: &str) -> bool {
        let (base, candidate) = match version.split_once("-rc.") {
            Some((base, _)) => (base, true),
            None => (version, false),
        };
        base.parse::<Self>()
            .is_ok_and(|base| self > base || (candidate && self == base))
    }
}

impl FromStr for Version {
    type Err = String;

    fn from_str(text: &str) -> Result<Self, String> {
        let mut parts = text.split('.').map(|part| {
            // A number can also parse with a plus sign.
            let digits = part.bytes().all(|b| b.is_ascii_digit());
            digits.then(|| part.parse().ok()).flatten()
        });
        match [(); 4].map(|()| parts.next()) {
            [
                Some(Some(major)),
                Some(Some(minor)),
                Some(Some(patch)),
                None,
            ] => Ok(Self([major, minor, patch])),
            _ => Err(format!("{text:?} is not the version of a release")),
        }
    }
}

impl TryFrom<String> for Version {
    type Error = String;

    fn try_from(text: String) -> Result<Self, String> {
        text.parse()
    }
}

impl From<Version> for String {
    fn from(version: Version) -> Self {
        version.to_string()
    }
}

impl fmt::Display for Version {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        let [major, minor, patch] = self.0;
        write!(f, "{major}.{minor}.{patch}")
    }
}

#[derive(Deserialize)]
struct Feed {
    version: Version,
}

/// Reads the newest release from the internet.
pub fn read_latest() -> Result<Version, String> {
    let answer = reqwest::blocking::Client::builder()
        .https_only(true)
        .timeout(TIMEOUT)
        .build()
        .and_then(|client| client.get(FEED).send()?.error_for_status())
        .map_err(|e| format!("{e:?}"))?;
    parse(answer)
}

fn parse(answer: impl Read) -> Result<Version, String> {
    serde_json::from_reader::<_, Feed>(answer.take(MAX_SIZE))
        .map(|feed| feed.version)
        .map_err(|e| e.to_string())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn reads_the_version_of_a_release() {
        for text in ["0.64.0", "1.0.0", "10.20.30"] {
            assert_eq!(text.parse::<Version>().unwrap().to_string(), text);
        }
        for text in [
            "",
            "0.64",
            "0.64.0.1",
            "0.64.0-rc.1",
            "v0.64.0",
            "0.+64.0",
            "0. 64.0",
            "0..0",
            "0.64.99999999999",
            "0.64.0 --file x",
        ] {
            assert!(text.parse::<Version>().is_err(), "{text:?}");
        }
    }

    #[test]
    fn finds_a_newer_release() {
        let release: Version = "0.64.0".parse().unwrap();
        for (version, want) in [
            ("0.63.9", true),
            ("0.63.10", true),
            ("0.64.0-rc.2", true),
            ("0.63.0-rc.2", true),
            ("0.64.0", false),
            ("0.64.1", false),
            ("0.64.1-rc.1", false),
            ("1.0.0", false),
            ("dev", false),
            ("", false),
        ] {
            assert_eq!(release.is_newer_than(version), want, "{version:?}");
        }
    }

    #[test]
    fn reads_the_feed() {
        let version = parse(&br#"{"version":"0.64.0","later":true}"#[..]).unwrap();
        assert_eq!(version.to_string(), "0.64.0");
        for answer in ["", "<html>", "{}", r#"{"version":"0.64.0 --file x"}"#] {
            assert!(parse(answer.as_bytes()).is_err(), "{answer:?}");
        }
        let endless = br#"{"later":""#.chain(std::io::repeat(b'a'));
        assert!(parse(endless).is_err());
    }
}
