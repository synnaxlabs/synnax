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

use hmac::{Hmac, KeyInit, Mac};
use sha2::{Digest, Sha256};

/// Pins the module for the Driver and the Console.
const PINS: &str = "../../vendor/openssl_fips.bzl";

/// The public key of the integrity check of the module, `FIPS_KEY_STRING` in OpenSSL.
const INTEGRITY_KEY: [u8; 32] = [
    0xf4, 0x55, 0x66, 0x50, 0xac, 0x31, 0xd3, 0x54, 0x61, 0x61, 0x0b, 0xac, 0x4e, 0xd8, 0x1b, 0x1a,
    0x18, 0x1b, 0x2d, 0x8a, 0x43, 0xea, 0x28, 0x54, 0xcb, 0xae, 0x22, 0xca, 0x74, 0x56, 0x08, 0x13,
];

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
        let sha256 = quoted(&pins, &format!("\"{os}\": "));
        openssl_src::unpack(&openssl_src::fetch(&url, sha256), &dir);
    }
    for name in names {
        let path = find(&dir, name).unwrap_or_else(|| panic!("the module has no {name}"));
        let bytes = fs::read(&path).unwrap_or_else(|e| panic!("cannot read {path:?}: {e}"));
        files += &format!("({name:?}, include_bytes!({path:?})),");
        hash.update(&bytes);
        if name.starts_with("fips.") {
            checksum = integrity(&bytes);
        }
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

/// Returns the quoted text that follows key.
fn quoted<'a>(text: &'a str, key: &str) -> &'a str {
    text.split_once(key)
        .and_then(|(_, rest)| rest.split('"').nth(1))
        .unwrap_or_else(|| panic!("{PINS} has no {key}"))
}

/// Returns the checksum that the setup writes for the module.
fn integrity(module: &[u8]) -> String {
    let mut mac = Hmac::<Sha256>::new_from_slice(&INTEGRITY_KEY).expect("HMAC takes any key");
    mac.update(module);
    mac.finalize()
        .into_bytes()
        .iter()
        .map(|b| format!("{b:02X}"))
        .collect::<Vec<_>>()
        .join(":")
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
