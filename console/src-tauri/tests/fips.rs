// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//! The FIPS module as the Console uses it: the Console's own program runs the setup, and
//! one process loads the module.

// The systems that have a module.
#![cfg(any(
    all(target_os = "macos", target_arch = "aarch64"),
    all(target_os = "linux", target_arch = "x86_64"),
    all(windows, target_arch = "x86_64")
))]

use std::ffi::{CStr, c_char, c_void};
use std::path::{Path, PathBuf};
use std::process::Command;
use std::sync::LazyLock;
use std::{env, fs, io, ptr, thread};

use aws_lc_rs::signature::{Ed25519KeyPair, KeyPair, ML_DSA_87_SIGNING, PqdsaKeyPair};
use desktop::{background::Background, crypto, failure, fips, tls_proxy};
use openssl::hash::{MessageDigest, hash};
use openssl::pkey::{KeyType, PKey};
use openssl::sign::Verifier;
use rustls::{NamedGroup, crypto::CryptoProvider};

const PROGRAM: &str = env!("CARGO_BIN_EXE_synnax-console");

/// The module of this process. Every spec that uses OpenSSL here must load it first.
static MODULE: LazyLock<tempfile::TempDir> = LazyLock::new(|| {
    let dir = tempfile::tempdir().unwrap();
    // The Console binds the proxy first, so this also checks that it uses no OpenSSL.
    let (proxy, _) = tls_proxy::start(None, None).unwrap();
    crypto::load(dir.path(), Path::new(PROGRAM)).unwrap();
    let tls = proxy.connectors(&Background::run(|| Ok(())));
    assert_eq!(
        tauri::async_runtime::block_on(tls_proxy::failure(&tls)),
        None
    );
    dir
});

unsafe extern "C" {
    fn EVP_MD_fetch(c: *mut c_void, n: *const c_char, p: *const c_char) -> *mut c_void;
    fn EVP_MD_get0_provider(m: *const c_void) -> *const c_void;
    fn EVP_KEM_fetch(c: *mut c_void, n: *const c_char, p: *const c_char) -> *mut c_void;
    fn EVP_KEM_get0_provider(m: *const c_void) -> *const c_void;
    fn EVP_SIGNATURE_fetch(c: *mut c_void, n: *const c_char, p: *const c_char) -> *mut c_void;
    fn EVP_SIGNATURE_get0_provider(m: *const c_void) -> *const c_void;
    fn EVP_CIPHER_fetch(c: *mut c_void, n: *const c_char, p: *const c_char) -> *mut c_void;
    fn EVP_CIPHER_get0_provider(m: *const c_void) -> *const c_void;
    fn RAND_get0_private(c: *mut c_void) -> *mut c_void;
    fn EVP_RAND_CTX_get0_rand(r: *mut c_void) -> *mut c_void;
    fn EVP_RAND_get0_provider(r: *const c_void) -> *const c_void;
    fn OSSL_PROVIDER_get0_name(p: *const c_void) -> *const c_char;
}

#[test]
fn serves_each_algorithm_from_the_module() {
    LazyLock::force(&MODULE);
    assert!(fips::active());
    let name = |p: *const c_void| unsafe { CStr::from_ptr(OSSL_PROVIDER_get0_name(p)) };
    let (ctx, props) = (ptr::null_mut(), ptr::null());
    // SAFETY: each fetch gives a method that is not null, or the test fails.
    unsafe {
        let md = EVP_MD_fetch(ctx, c"SHA512".as_ptr(), props);
        assert!(!md.is_null());
        assert_eq!(name(EVP_MD_get0_provider(md)), c"fips");
        let kem = EVP_KEM_fetch(ctx, c"ML-KEM-1024".as_ptr(), props);
        assert!(!kem.is_null());
        assert_eq!(name(EVP_KEM_get0_provider(kem)), c"fips");
        let sig = EVP_SIGNATURE_fetch(ctx, c"ML-DSA-87".as_ptr(), props);
        assert!(!sig.is_null());
        assert_eq!(name(EVP_SIGNATURE_get0_provider(sig)), c"fips");
        let aes = EVP_CIPHER_fetch(ctx, c"AES-256-GCM".as_ptr(), props);
        assert!(!aes.is_null());
        assert_eq!(name(EVP_CIPHER_get0_provider(aes)), c"fips");
        let rand = RAND_get0_private(ctx);
        assert!(!rand.is_null());
        let rand = EVP_RAND_CTX_get0_rand(rand);
        assert_eq!(name(EVP_RAND_get0_provider(rand)), c"fips");
        // The program links MD5 and ChaCha20, but only the default provider has them.
        assert!(EVP_MD_fetch(ctx, c"MD5".as_ptr(), props).is_null());
        assert!(EVP_CIPHER_fetch(ctx, c"ChaCha20-Poly1305".as_ptr(), props).is_null());
    }
}

#[test]
fn gives_tls_only_the_algorithms_of_the_module() {
    LazyLock::force(&MODULE);
    assert!(crypto::cnsa2_provider().fips());
    // The updater plugin uses the default of the process.
    let provider = CryptoProvider::get_default().unwrap();
    assert!(provider.fips());
    let groups: Vec<_> = provider.kx_groups.iter().map(|g| g.name()).collect();
    assert!(groups.contains(&NamedGroup::X25519MLKEM768));
    assert!(!groups.contains(&NamedGroup::X25519));
}

#[test]
fn hashes_and_verifies_an_update() {
    LazyLock::force(&MODULE);
    let digest = hash(MessageDigest::sha512(), b"abc").unwrap();
    assert_eq!(digest[..4], [0xdd, 0xaf, 0x35, 0xa1]);
    // Another library signs, so the check does not agree only with itself.
    let pair = PqdsaKeyPair::generate(&ML_DSA_87_SIGNING).unwrap();
    let mut signature = vec![0; ML_DSA_87_SIGNING.signature_len()];
    pair.sign(b"statement", &mut signature).unwrap();
    let read = |key| PKey::public_key_from_raw_bytes_ex(None, KeyType::ML_DSA_87, None, key);
    let key = read(pair.public_key().as_ref()).unwrap();
    let verify = |signature: &[u8]| {
        Verifier::new_without_digest(&key)
            .unwrap()
            .verify_oneshot(signature, b"statement")
            .unwrap_or(false)
    };
    assert!(verify(&signature));
    signature[100] ^= 1;
    assert!(!verify(&signature));
    read(include_bytes!("../src/release/ml_dsa_87.pub")).unwrap();
}

#[test]
fn verifies_the_ed25519_signature_of_an_update() {
    LazyLock::force(&MODULE);
    let pair = Ed25519KeyPair::generate().unwrap();
    let signature = pair.sign(b"statement");
    let verify = |key: &[u8], message: &[u8]| {
        crypto::verify(KeyType::ED25519, key, message, signature.as_ref()).unwrap_or(false)
    };
    let key = pair.public_key().as_ref();
    assert!(verify(key, b"statement"));
    assert!(!verify(key, b"another"));
    assert!(!verify(
        Ed25519KeyPair::generate().unwrap().public_key().as_ref(),
        b"statement"
    ));
}

/// Returns the one folder in dir, which the setup made.
fn folder(dir: &tempfile::TempDir) -> PathBuf {
    let mut entries = fs::read_dir(dir.path()).unwrap();
    entries.next().unwrap().unwrap().path()
}

fn library() -> String {
    format!("fips.{}", env::consts::DLL_EXTENSION)
}

#[test]
fn sets_up_once_for_many_processes_and_repairs_damage() {
    let dir = tempfile::tempdir().unwrap();
    thread::scope(|scope| {
        for _ in 0..8 {
            scope.spawn(|| fips::setup(dir.path(), Path::new(PROGRAM)).unwrap());
        }
    });
    let folder = folder(&dir);
    let names = || {
        let mut names: Vec<_> = fs::read_dir(&folder)
            .unwrap()
            .map(|f| f.unwrap().file_name().into_string().unwrap())
            .collect();
        names.sort();
        names
    };
    let library = library();
    let mut expected = vec!["empty.cnf", &library, "fipsmodule.cnf"];
    if cfg!(windows) {
        expected.push("vcruntime140.dll");
    }
    assert_eq!(names(), expected);
    let module = fs::read(folder.join(&library)).unwrap();
    let config = fs::read_to_string(folder.join("fipsmodule.cnf")).unwrap();
    assert!(config.contains("module-mac = "));
    fs::write(folder.join(&library), b"damaged").unwrap();
    fs::write(folder.join("fipsmodule.cnf"), b"damaged").unwrap();
    fips::setup(dir.path(), Path::new(PROGRAM)).unwrap();
    assert_eq!(fs::read(folder.join(&library)).unwrap(), module);
    assert_eq!(
        fs::read_to_string(folder.join("fipsmodule.cnf")).unwrap(),
        config
    );
    assert_eq!(names(), expected);
}

#[test]
fn reports_a_setup_that_fails() {
    let dir = tempfile::tempdir().unwrap();
    // This program does not run the setup command, so it refuses the arguments.
    let error = fips::setup(dir.path(), &env::current_exe().unwrap()).unwrap_err();
    assert!(
        error
            .to_string()
            .contains("setup of the FIPS module failed"),
        "{error}"
    );
}

#[test]
fn runs_no_setup_without_the_command() {
    // It ends the process when it runs the setup.
    fips::run_setup_command();
}

/// Checks that the error names the step and the path, and keeps its cause.
fn assert_names(error: &io::Error, step: &str, path: &Path) {
    let start = format!("The Console cannot {step} {}: ", path.display());
    assert!(error.to_string().starts_with(&start), "{error}");
    let file: &failure::FileError = failure::find(error).unwrap();
    assert_eq!((file.step, file.path.as_path()), (step, path));
    assert_eq!(file.source.kind(), error.kind());
}

#[test]
fn reports_a_folder_that_it_cannot_create() {
    let dir = tempfile::tempdir().unwrap();
    fips::setup(dir.path(), Path::new(PROGRAM)).unwrap();
    let name = folder(&dir).file_name().unwrap().to_owned();
    let file = dir.path().join("file");
    fs::write(&file, b"").unwrap();
    let error = fips::setup(&file, Path::new(PROGRAM)).unwrap_err();
    assert_names(&error, "create the folder", &file.join(name));
}

#[test]
fn reports_a_program_that_it_cannot_run() {
    let dir = tempfile::tempdir().unwrap();
    let missing = dir.path().join("missing");
    let error = fips::setup(dir.path(), &missing).unwrap_err();
    assert_eq!(error.kind(), io::ErrorKind::NotFound);
    assert_names(&error, "run", &missing);
}

#[test]
fn reports_a_setup_that_it_cannot_read() {
    let dir = tempfile::tempdir().unwrap();
    let module = fips::setup(dir.path(), Path::new(PROGRAM)).unwrap();
    let config = folder(&dir).join("fipsmodule.cnf");
    fs::remove_file(&config).unwrap();
    // It fails before it uses OpenSSL.
    let error = fips::load(&module).unwrap_err();
    assert_names(&error, "read", &config);
}

#[test]
fn reports_a_file_that_it_cannot_write() {
    let dir = tempfile::tempdir().unwrap();
    fips::setup(dir.path(), Path::new(PROGRAM)).unwrap();
    let folder = folder(&dir);
    let library = folder.join(library());
    fs::remove_file(&library).unwrap();
    fs::create_dir_all(library.join("in the way")).unwrap();
    let error = fips::setup(dir.path(), Path::new(PROGRAM)).unwrap_err();
    assert_names(&error, "write to", &library);
    let mut names = fs::read_dir(&folder)
        .unwrap()
        .map(|f| f.unwrap().file_name().into_string().unwrap());
    assert!(names.all(|name| !name.contains(".tmp.")));
}

/// The setup must write the checksum that vendor/openssl_fips.bzl pins.
#[cfg(unix)]
#[test]
fn refuses_a_setup_without_the_pinned_checksum() {
    let dir = tempfile::tempdir().unwrap();
    let error = fips::setup(dir.path(), Path::new("/usr/bin/true")).unwrap_err();
    assert!(error.to_string().contains("pinned"), "{error}");
}

/// Set in the process that [`alone`] starts.
const ALONE: &str = "SYNNAX_SPEC_ALONE";

/// Runs the test with the name in a process of its own, since a process loads OpenSSL
/// only once.
fn alone(name: &str, vars: &[(&str, &Path)]) {
    let output = Command::new(env::current_exe().unwrap())
        .args(["--exact", name])
        .env(ALONE, "1")
        .envs(vars.iter().copied())
        .output()
        .unwrap();
    // The test program also passes when the name matches no test.
    let text = String::from_utf8_lossy(&output.stdout);
    assert!(output.status.success(), "{text}");
    assert!(text.contains("test result: ok. 1 passed;"), "{text}");
}

/// Checks that load refuses, with the text in the error.
fn assert_refused(module: &fips::Module, text: &str) {
    let error = fips::load(module).unwrap_err().to_string();
    assert!(error.contains(text), "{error}");
    assert!(!fips::active());
}

#[test]
fn ignores_the_openssl_settings_of_the_system() {
    let dir = tempfile::tempdir().unwrap();
    let conf = dir.path().join("openssl.cnf");
    fs::write(
        &conf,
        "openssl_conf = a\n[a]\nproviders = b\n[b]\ndefault = c\n[c]\nactivate = 1\n",
    )
    .unwrap();
    alone(
        "serves_each_algorithm_from_the_module",
        &[
            ("OPENSSL_CONF", &conf),
            ("OPENSSL_MODULES", Path::new("/nonexistent")),
        ],
    );
}

#[test]
fn refuses_to_load_a_damaged_module() {
    if env::var_os(ALONE).is_none() {
        return alone("refuses_to_load_a_damaged_module", &[]);
    }
    let dir = tempfile::tempdir().unwrap();
    let module = fips::setup(dir.path(), Path::new(PROGRAM)).unwrap();
    fs::write(folder(&dir).join(library()), b"damaged").unwrap();
    assert_refused(&module, "did not load the FIPS module");
}

#[test]
fn refuses_to_load_after_another_use_of_openssl() {
    if env::var_os(ALONE).is_none() {
        return alone("refuses_to_load_after_another_use_of_openssl", &[]);
    }
    hash(MessageDigest::sha512(), b"abc").unwrap();
    let dir = tempfile::tempdir().unwrap();
    let module = fips::setup(dir.path(), Path::new(PROGRAM)).unwrap();
    assert_refused(&module, "something used OpenSSL first");
}

/// The code page of the test computers has no such letter.
#[cfg(windows)]
#[test]
fn refuses_a_path_that_windows_cannot_encode() {
    if env::var_os(ALONE).is_none() {
        return alone("refuses_a_path_that_windows_cannot_encode", &[]);
    }
    let dir = tempfile::tempdir().unwrap();
    let module = fips::setup(&dir.path().join("\u{16a0}"), Path::new(PROGRAM)).unwrap();
    assert_refused(&module, "cannot encode");
}
