// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

use std::cmp::Ordering;
use std::io;
use std::str::FromStr;

use desktop::{background::Background, certificate, failure::report, tls_proxy};

use serde::Serialize;
use tauri::{Manager, ResourceId, Runtime, State, Url, Webview};
use tauri_plugin_updater::{Error, UpdaterExt};

/// The update in the shape that the updater plugin's JavaScript `Update` class takes.
#[derive(Serialize)]
#[serde(rename_all = "camelCase")]
pub struct Metadata {
    rid: ResourceId,
    current_version: String,
    version: String,
    /// True when the release is older than the running Console.
    downgrade: bool,
    /// True when the manifest has an ML-DSA signature for the file of the release.
    ml_dsa_signed: bool,
    raw_json: serde_json::Value,
}

/// A semantic version. Build metadata is dropped.
#[derive(Debug, Eq)]
struct Version {
    major: u64,
    minor: u64,
    patch: u64,
    /// Dot-separated pre-release identifiers, empty for a release.
    pre: String,
}

impl FromStr for Version {
    type Err = io::Error;

    fn from_str(s: &str) -> io::Result<Self> {
        let invalid = || io::Error::new(io::ErrorKind::InvalidData, format!("invalid version {s}"));
        let version = s.split_once('+').map_or(s, |(version, _)| version);
        let (numbers, pre) = match version.split_once('-') {
            Some((_, pre)) if pre.split('.').any(str::is_empty) => return Err(invalid()),
            Some((numbers, pre)) => (numbers, pre),
            None => (version, ""),
        };
        let mut numbers = numbers.split('.').map(|n| n.parse().map_err(|_| invalid()));
        let (Some(major), Some(minor), Some(patch), None) = (
            numbers.next(),
            numbers.next(),
            numbers.next(),
            numbers.next(),
        ) else {
            return Err(invalid());
        };
        Ok(Self {
            major: major?,
            minor: minor?,
            patch: patch?,
            pre: pre.to_string(),
        })
    }
}

impl Ord for Version {
    fn cmp(&self, other: &Self) -> Ordering {
        (self.major, self.minor, self.patch)
            .cmp(&(other.major, other.minor, other.patch))
            .then_with(|| match (self.pre.is_empty(), other.pre.is_empty()) {
                (true, true) => Ordering::Equal,
                (true, false) => Ordering::Greater,
                (false, true) => Ordering::Less,
                (false, false) => {
                    let other_ids = other.pre.split('.').map(identifier);
                    self.pre.split('.').map(identifier).cmp(other_ids)
                }
            })
    }
}

impl PartialOrd for Version {
    fn partial_cmp(&self, other: &Self) -> Option<Ordering> {
        Some(self.cmp(other))
    }
}

impl PartialEq for Version {
    fn eq(&self, other: &Self) -> bool {
        self.cmp(other) == Ordering::Equal
    }
}

/// Returns the sort key of a pre-release identifier. A numeric identifier sorts before
/// an alphanumeric one.
fn identifier(id: &str) -> (bool, u64, &str) {
    id.parse().map_or((true, 0, id), |n| (false, n, ""))
}

fn minor(version: &Version) -> (u64, u64) {
    (version.major, version.minor)
}

/// Reports whether a Console at current may install release from a Core at core. The
/// release must have the minor of the Core. It must be newer than current, except at an
/// older minor over a secure connection.
fn takes(current: &Version, release: &Version, core: &Version, secure: bool) -> bool {
    minor(release) == minor(core)
        && (release > current || (secure && minor(release) != minor(current)))
}

/// Checks the manifest at endpoint for a release at the minor of core_version. Only a
/// newer release qualifies, except that a secure connection also takes a release at an
/// older minor and sets downgrade. Returns None when the endpoint serves no manifest, or
/// none for this platform. The `updater_download` and `updater_install` commands take the
/// update by its rid. With cnsa2, the check and the download use the TLS of the CNSA 2.0
/// proxy. Otherwise ca, the SHA-256 of the CA that a person accepted for the Core, is the
/// only one that they trust.
#[tauri::command]
pub async fn updater_check<R: Runtime>(
    webview: Webview<R>,
    endpoint: Url,
    core_version: String,
    secure: bool,
    cnsa2: bool,
    ca: Option<String>,
    openssl: State<'_, Background<()>>,
) -> Result<Option<Metadata>, String> {
    check(
        webview,
        endpoint,
        &core_version,
        secure,
        cnsa2,
        ca,
        &openssl,
    )
    .await
    .map_err(report("check for an update of the Core"))
}

async fn check<R: Runtime>(
    webview: Webview<R>,
    endpoint: Url,
    core_version: &str,
    secure: bool,
    cnsa2: bool,
    ca: Option<String>,
    openssl: &Background<()>,
) -> Result<Option<Metadata>, Error> {
    openssl.get().await?;
    let core_version: Version = core_version.parse()?;
    let mut builder = webview.updater_builder();
    let tls = match ca {
        _ if cnsa2 => {
            let ca = std::env::var_os(tls_proxy::CA_CERT_VAR);
            Some(tls_proxy::config(ca.as_deref())?)
        }
        Some(ca) => Some(certificate::config(ca.parse()?)?),
        None => None,
    };
    if let Some(tls) = tls {
        builder =
            builder.configure_client(move |client| client.tls_backend_preconfigured(tls.clone()));
    }
    let updater = builder
        .endpoints(vec![endpoint])?
        .version_comparator(move |current, release| {
            let remote = release.version;
            let current = Version {
                major: current.major,
                minor: current.minor,
                patch: current.patch,
                pre: current.pre.to_string(),
            };
            let release = Version {
                major: remote.major,
                minor: remote.minor,
                patch: remote.patch,
                pre: remote.pre.to_string(),
            };
            takes(&current, &release, &core_version, secure)
        })
        .build()?;
    let update = match updater.check().await {
        Ok(update) => update,
        // A Core answers 404 when it embeds no Console update. The plugin reports every
        // non-2xx answer as ReleaseNotFound, and a manifest with no build for this
        // platform as TargetNotFound.
        Err(Error::ReleaseNotFound | Error::TargetNotFound(_) | Error::TargetsNotFound(_)) => None,
        Err(err) => return Err(err),
    };
    let Some(update) = update else {
        return Ok(None);
    };
    let running: Version = webview.package_info().version.to_string().parse()?;
    let downgrade = update.version.parse::<Version>()? < running;
    Ok(Some(Metadata {
        current_version: update.current_version.clone(),
        version: update.version.clone(),
        downgrade,
        ml_dsa_signed: crate::release::ml_dsa_signed(&update),
        raw_json: update.raw_json.clone(),
        rid: webview.resources_table().add(update),
    }))
}

#[cfg(test)]
mod tests {
    use std::ffi::OsStr;

    use super::*;

    fn v(version: &str) -> Version {
        version.parse().unwrap()
    }

    #[test]
    fn parses_a_version() {
        let version = v("0.61.2-rc.3+build.5");
        assert_eq!((version.major, version.minor, version.patch), (0, 61, 2));
        assert_eq!(version.pre, "rc.3");
        assert_eq!(v("1.2.3").pre, "");
    }

    #[test]
    fn rejects_an_invalid_version() {
        for version in [
            "",
            "1.2",
            "1.2.3.4",
            "1.2.x",
            "v1.2.3",
            "1.2.3-",
            "1.2.3-rc..1",
        ] {
            assert!(version.parse::<Version>().is_err(), "{version}");
        }
    }

    #[test]
    fn orders_versions_by_precedence() {
        let ordered = [
            "0.60.9",
            "0.61.0-alpha",
            "0.61.0-rc",
            "0.61.0-rc.1",
            "0.61.0-rc.2",
            "0.61.0-rc.10",
            "0.61.0-rc.10.1",
            "0.61.0-rc.beta",
            "0.61.0",
            "0.61.1",
            "0.62.0",
            "1.0.0",
        ];
        for pair in ordered.windows(2) {
            assert!(v(pair[0]) < v(pair[1]), "{} < {}", pair[0], pair[1]);
        }
        assert_eq!(v("0.61.0+a"), v("0.61.0+b"));
    }

    #[test]
    fn takes_a_release_after_a_candidate_of_the_same_patch() {
        for secure in [true, false] {
            assert!(takes(
                &v("0.61.0-rc.1"),
                &v("0.61.0-rc.2"),
                &v("0.61.0"),
                secure
            ));
            assert!(takes(
                &v("0.61.0-rc.2"),
                &v("0.61.0"),
                &v("0.61.0-rc.2"),
                secure
            ));
        }
    }

    #[test]
    fn takes_a_newer_release_at_the_minor_of_the_core() {
        for secure in [true, false] {
            assert!(takes(&v("0.60.2"), &v("0.61.0"), &v("0.61.1"), secure));
            assert!(takes(&v("0.61.2"), &v("0.61.3"), &v("0.61.0"), secure));
        }
    }

    #[test]
    fn takes_an_older_minor_of_the_core_only_over_a_secure_connection() {
        assert!(takes(&v("0.62.0"), &v("0.61.3"), &v("0.61.3"), true));
        assert!(!takes(&v("0.62.0"), &v("0.61.3"), &v("0.61.3"), false));
    }

    #[test]
    fn rejects_an_older_patch_at_the_minor_of_the_console() {
        for secure in [true, false] {
            assert!(!takes(&v("0.61.3"), &v("0.61.2"), &v("0.61.3"), secure));
            assert!(!takes(
                &v("0.61.0"),
                &v("0.61.0-rc.1"),
                &v("0.61.0"),
                secure
            ));
        }
    }

    #[test]
    fn rejects_a_release_at_another_minor_than_the_core() {
        for secure in [true, false] {
            assert!(!takes(&v("0.61.0"), &v("0.60.0"), &v("0.61.0"), secure));
            assert!(!takes(&v("0.61.0"), &v("0.62.0"), &v("0.61.0"), secure));
            assert!(!takes(&v("0.61.0"), &v("1.61.0"), &v("0.61.0"), secure));
        }
    }

    #[test]
    fn rejects_the_running_release() {
        for secure in [true, false] {
            assert!(!takes(&v("0.61.0"), &v("0.61.0"), &v("0.61.0"), secure));
        }
    }

    // updater_check passes the raw value of the CA variable, as the proxy does.
    #[test]
    fn treats_an_empty_ca_variable_as_unset_in_the_cnsa2_check() {
        for value in ["", " \n\t"] {
            assert!(
                tls_proxy::config(Some(OsStr::new(value))).is_ok(),
                "{value:?}"
            );
        }
    }

    #[test]
    fn trims_a_padded_ca_variable_in_the_cnsa2_check() {
        let dir = tempfile::tempdir().unwrap();
        let missing = dir.path().join("ca.pem");
        let padded = format!(" {}\n", missing.display());
        let err = tls_proxy::config(Some(OsStr::new(&padded))).unwrap_err();
        assert!(
            err.to_string()
                .starts_with(&format!("cannot read {},", missing.display())),
            "{err}"
        );
    }
}
