// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

use std::path::{Path, PathBuf};
use std::{env, fs};

use sha2::{Digest, Sha256};

/// Pins the module for the Driver and the Console.
const PINS: &str = "../../vendor/openssl_fips.bzl";

fn main() {
    fips_module();
    tauri_build::build()
}

/// Writes the published OpenSSL FIPS module for the target as the constants FILES, ID,
/// and CHECKSUM, which `src/fips.rs` includes. A target with no module gets no files.
fn fips_module() {
    println!("cargo:rerun-if-changed=build.rs");
    println!("cargo:rerun-if-changed={PINS}");
    let os = env::var("CARGO_CFG_TARGET_OS").expect("Cargo sets CARGO_CFG_TARGET_OS");
    let arch = env::var("CARGO_CFG_TARGET_ARCH").expect("Cargo sets CARGO_CFG_TARGET_ARCH");
    let names = match (os.as_str(), arch.as_str()) {
        ("macos", "aarch64") => &["fips.dylib"][..],
        ("linux", "x86_64") => &["fips.so"],
        ("windows", "x86_64") => &["fips.dll", "vcruntime140.dll"],
        _ => &[],
    };
    let dir = PathBuf::from(env::var_os("OUT_DIR").expect("Cargo sets OUT_DIR")).join("fips");
    fs::create_dir_all(&dir).expect("OUT_DIR is writable");
    let mut files = String::new();
    let mut hash = Sha256::new();
    let mut checksum = String::new();
    if !names.is_empty() {
        let pins = fs::read_to_string(PINS).unwrap_or_else(|e| panic!("cannot read {PINS}: {e}"));
        let version = quoted(&pins, "VERSION = ");
        let url = format!(
            "https://github.com/synnaxlabs/synnax/releases/download/openssl-fips/v{version}/openssl-fips-v{version}-{os}.tar.gz"
        );
        let sha256 = pin(&pins, "SHA256", &os);
        checksum = pin(&pins, "MODULE_MAC", &os).to_string();
        openssl_src::unpack(&openssl_src::fetch(&url, sha256), &dir);
    }
    for name in names {
        let path = find(&dir, name).unwrap_or_else(|| panic!("the module has no {name}"));
        let bytes = fs::read(&path).unwrap_or_else(|e| panic!("cannot read {path:?}: {e}"));
        files += &format!("({name:?}, include_bytes!({path:?})),");
        hash.update(&bytes);
    }
    let id: String = hash.finalize()[..8]
        .iter()
        .map(|b| format!("{b:02x}"))
        .collect();
    let code = format!(
        "const FILES: &[(&str, &[u8])] = &[{files}];
         const ID: &str = {id:?};
         const CHECKSUM: &str = \"module-mac = {checksum}\";"
    );
    fs::write(dir.join("module.rs"), code).expect("OUT_DIR is writable");
}

/// Returns the value for the system in the dictionary of the pins.
fn pin<'a>(pins: &'a str, dictionary: &str, os: &str) -> &'a str {
    let (_, entries) = pins
        .split_once(&format!("{dictionary} = {{"))
        .unwrap_or_else(|| panic!("{PINS} has no {dictionary}"));
    quoted(entries, &format!("\"{os}\": "))
}

/// Returns the quoted text that follows key.
fn quoted<'a>(text: &'a str, key: &str) -> &'a str {
    text.split_once(key)
        .and_then(|(_, rest)| rest.split('"').nth(1))
        .unwrap_or_else(|| panic!("{PINS} has no {key}"))
}

fn find(dir: &Path, name: &str) -> Option<PathBuf> {
    fs::read_dir(dir).ok()?.flatten().find_map(|file| {
        let path = file.path();
        if path.is_dir() {
            return find(&path, name);
        }
        (file.file_name() == name).then_some(path)
    })
}
