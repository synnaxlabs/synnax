// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//! Downloads the source of OpenSSL and builds the static libraries that openssl-sys
//! links. It has the part of the API of the openssl-src crate that openssl-sys calls.
//! The library also holds the code of `openssl fipsinstall`, as `openssl_main`.

use std::path::{Path, PathBuf};
use std::process::Command;
use std::{env, fs, io};

use sha2::{Digest, Sha256};

const VERSION: &str = "3.5.10";
const SHA256: &str = "809c73022dfbda5dc7c6c6908cb838d59cbbace61c02f4e6b5cbf0b3c456ca03";

/// Where Strawberry Perl installs. Git Bash puts its own Perl first on the PATH, and
/// that one cannot build for Visual C++.
const STRAWBERRY_PERL: &str = r"C:\Strawberry\perl\bin\perl.exe";

/// What `openssl fipsinstall` needs from the folder `apps`: its own file, and each command
/// that the rest of the code calls by name.
const COMMANDS: &[&str] = &[
    "dgst",
    "enc",
    "fipsinstall",
    "genpkey",
    "list",
    "openssl",
    "version",
];

/// Takes the place of `apps/progs.c`, which names every command of `openssl`.
const PROGS: &str = r#"
#include "apps.h"
#include "progs.h"

extern const OPTIONS help_options[];
int help_main(int argc, char *argv[]);

FUNCTION functions[] = {
    { FT_general, "fipsinstall", fipsinstall_main, fipsinstall_options, NULL, NULL },
    { FT_general, "help", help_main, help_options, NULL, NULL },
    { FT_general, "list", list_main, list_options, NULL, NULL },
    { FT_general, "version", version_main, version_options, NULL, NULL },
    { 0, NULL, NULL, NULL, NULL, NULL }
};
"#;

pub struct Build(());

pub struct Artifacts {
    root: PathBuf,
}

impl Artifacts {
    pub fn lib_dir(&self) -> PathBuf {
        self.root.join("lib")
    }

    pub fn include_dir(&self) -> PathBuf {
        self.root.join("include")
    }
}

impl Build {
    #[allow(clippy::new_without_default)]
    pub fn new() -> Self {
        Self(())
    }

    /// Does nothing: this build reads no OpenSSL settings from the disk.
    pub fn openssl_dir(&mut self, _: PathBuf) -> &mut Self {
        self
    }

    /// Builds OpenSSL. Ends the build script when a step fails.
    pub fn build(&mut self) -> Artifacts {
        println!("cargo:rerun-if-env-changed=OPENSSL_SRC_PERL");
        println!("cargo:rerun-if-env-changed=MACOSX_DEPLOYMENT_TARGET");
        let target = env::var("TARGET").expect("Cargo sets TARGET");
        let out = PathBuf::from(env::var_os("OUT_DIR").expect("Cargo sets OUT_DIR"));
        let root = out.join("openssl");
        let src = out.join(format!("openssl-{VERSION}"));
        remove(&root);
        remove(&src);
        let url = format!(
            "https://github.com/openssl/openssl/releases/download/openssl-{VERSION}/openssl-{VERSION}.tar.gz"
        );
        unpack(&fetch(&url, SHA256), &out);

        let msvc = target.contains("msvc");
        run(&mut configure(&target, &src, &root));
        let progs = if msvc {
            // install_dev copies this file, and /Z7 makes none.
            let pdb = src.join("ossl_static.pdb");
            fs::write(&pdb, "").unwrap_or_else(|e| panic!("cannot write {pdb:?}: {e}"));
            r"apps\progs.h"
        } else {
            "apps/progs.h"
        };
        for goal in ["build_libs", "install_dev", progs] {
            let mut make = if msvc {
                cc::windows_registry::find(&target, "nmake.exe")
                    .expect("Visual Studio has no nmake.exe")
            } else {
                Command::new("make")
            };
            // nmake cannot share the jobs of Cargo.
            if let (false, Some(flags)) = (msvc, env::var_os("CARGO_MAKEFLAGS")) {
                make.env("MAKEFLAGS", flags);
            }
            run(make.arg(goal).current_dir(&src));
        }
        compile_fipsinstall(&src, msvc);
        remove(&src);
        Artifacts { root }
    }
}

/// Compiles the unchanged code of `openssl fipsinstall`, with main under another name.
fn compile_fipsinstall(src: &Path, msvc: bool) {
    let apps = src.join("apps");
    let progs = apps.join("progs_fipsinstall.c");
    fs::write(&progs, PROGS).unwrap_or_else(|e| panic!("cannot write {progs:?}: {e}"));
    let lib = fs::read_dir(apps.join("lib"))
        .expect("the OpenSSL source has apps/lib")
        .map(|file| file.expect("apps/lib is readable").path())
        .filter(|path| {
            let name = path.file_name().unwrap_or_default().to_string_lossy();
            name.ends_with(".c")
                && !name.starts_with("vms_")
                && !name.starts_with("cmp_")
                && (msvc || name != "win32_init.c")
        });
    let mut build = cc::Build::new();
    if msvc {
        // The settings of VC-common in OpenSSL's Configurations/10-main.conf.
        for name in [
            "OPENSSL_SYS_WIN32",
            "WIN32_LEAN_AND_MEAN",
            "UNICODE",
            "_UNICODE",
            "_CRT_SECURE_NO_DEPRECATE",
            "_WINSOCK_DEPRECATED_NO_WARNINGS",
        ] {
            build.define(name, None);
        }
        build.flag("/wd4090");
    }
    build
        .files(COMMANDS.iter().map(|name| apps.join(format!("{name}.c"))))
        .files(lib)
        .file(progs)
        .includes([src, &src.join("include"), &apps, &apps.join("include")])
        .define("NDEBUG", None)
        .define("main", "openssl_main")
        .opt_level(2)
        .warnings(false)
        .compile("fipsinstall");
}

fn configure(target: &str, src: &Path, root: &Path) -> Command {
    let mut configure = Command::new(perl());
    configure
        .current_dir(src)
        .arg("Configure")
        .arg(match target {
            "aarch64-apple-darwin" => "darwin64-arm64-cc",
            "aarch64-pc-windows-msvc" => "VC-WIN64-ARM",
            "aarch64-unknown-linux-gnu" => "linux-aarch64",
            "x86_64-apple-darwin" => "darwin64-x86_64-cc",
            "x86_64-pc-windows-msvc" => "VC-WIN64A",
            "x86_64-unknown-linux-gnu" => "linux-x86_64",
            _ => panic!("openssl-src has no OpenSSL settings for {target}"),
        })
        .arg(format!("--prefix={}", root.display()).replace('\\', "/"))
        .arg("--libdir=lib")
        // Without it, OpenSSL loads what openssl.cnf and OPENSSL_CONF name into the
        // Console.
        .arg("no-autoload-config")
        .args(["no-shared", "no-tests", "no-docs", "no-comp"])
        .args(["no-engine", "no-legacy", "no-ssl3", "no-weak-ssl-ciphers"]);
    if target.contains("msvc") {
        // The assembly needs NASM. /Z7 keeps the debug information in the objects: the
        // linker warns when it cannot find a separate file, and warnings fail the build.
        configure.args(["no-asm", "/Z7"]);
        return configure;
    }
    let compiler = cc::Build::new().get_compiler();
    configure.env("CC", compiler.path()).args(["-O2", "-fPIC"]);
    if target.contains("apple") {
        let minimum = env::var("MACOSX_DEPLOYMENT_TARGET").unwrap_or("12.0".to_string());
        configure.arg(format!("-mmacosx-version-min={minimum}"));
    }
    configure
}

fn perl() -> PathBuf {
    if let Some(perl) = env::var_os("OPENSSL_SRC_PERL") {
        return perl.into();
    }
    let strawberry = PathBuf::from(STRAWBERRY_PERL);
    if cfg!(windows) && strawberry.exists() {
        return strawberry;
    }
    "perl".into()
}

/// Returns the path of the file at url, which must have the SHA-256. It is downloaded
/// once into Cargo's home, so later builds need no network. Ends the build script when
/// the download fails.
pub fn fetch(url: &str, sha256: &str) -> PathBuf {
    let home = env::var_os("CARGO_HOME").map_or_else(
        || {
            env::home_dir()
                .expect("the user has no home folder")
                .join(".cargo")
        },
        PathBuf::from,
    );
    let dir = home.join("synnax-downloads");
    let path = dir.join(sha256);
    if matches(&path, sha256) {
        return path;
    }
    fs::create_dir_all(&dir).unwrap_or_else(|e| panic!("cannot create {dir:?}: {e}"));
    // Two builds can download at once.
    let tmp = dir.join(format!("{sha256}.{}", std::process::id()));
    run(Command::new("curl")
        .args(["-fsSL", "--retry", "5", "--retry-all-errors", "-o"])
        .arg(&tmp)
        .arg(url));
    if !matches(&tmp, sha256) {
        let _ = fs::remove_file(&tmp);
        panic!("{url} does not have the SHA-256 {sha256}");
    }
    fs::rename(&tmp, &path).unwrap_or_else(|e| panic!("cannot create {path:?}: {e}"));
    path
}

fn matches(path: &Path, sha256: &str) -> bool {
    fs::read(path).is_ok_and(|bytes| {
        let hash: String = Sha256::digest(bytes)
            .iter()
            .map(|byte| format!("{byte:02x}"))
            .collect();
        hash == sha256
    })
}

/// Unpacks the tar.gz archive into dir. Ends the build script when that fails.
pub fn unpack(archive: &Path, dir: &Path) {
    let file = fs::File::open(archive).unwrap_or_else(|e| panic!("cannot open {archive:?}: {e}"));
    // The tar of Git Bash reads the colon in a Windows path as a host, so tar gets no
    // path.
    run(Command::new("tar")
        .args(["-xzf", "-"])
        .current_dir(dir)
        .stdin(file));
}

fn remove(dir: &Path) {
    match fs::remove_dir_all(dir) {
        Err(e) if e.kind() != io::ErrorKind::NotFound => panic!("cannot remove {dir:?}: {e}"),
        _ => {}
    }
}

fn run(command: &mut Command) {
    let status = command
        .status()
        .unwrap_or_else(|e| panic!("cannot run {command:?}: {e}"));
    assert!(status.success(), "{command:?} failed: {status}");
}
