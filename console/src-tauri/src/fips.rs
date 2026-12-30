// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//! The validated OpenSSL FIPS module. The program holds the files of the module. Each
//! computer runs OpenSSL's own `openssl fipsinstall` on them once, in a second process
//! of this program, and OpenSSL then loads the module as the source of all algorithms.

use std::ffi::{CString, c_char, c_int, c_long, c_void};
use std::io;
use std::path::{Path, PathBuf};
use std::process::{Command, Stdio};
use std::{env, fs, ptr};

use openssl::error::ErrorStack;

use crate::failure::on_file;

include!(concat!(env!("OUT_DIR"), "/fips/module.rs"));

/// The sections that make the module the only source of algorithms. The base provider
/// has none: it reads and writes keys. The section fips_sect of the setup follows.
const CONFIG: &str = "openssl_conf = init
[init]
providers = providers
alg_section = algorithms
[providers]
fips = fips_sect
base = base_sect
[base_sect]
activate = 1
[algorithms]
default_properties = fips=yes
";

unsafe extern "C" {
    fn openssl_main(argc: c_int, argv: *mut *mut c_char) -> c_int;
    fn OPENSSL_init_crypto(options: u64, settings: *const c_void) -> c_int;
    fn NCONF_load_bio(conf: *mut c_void, bio: *mut c_void, line: *mut c_long) -> c_int;
    fn CONF_modules_load(conf: *const c_void, name: *const c_char, flags: u64) -> c_int;
    fn OSSL_PROVIDER_set_default_search_path(ctx: *mut c_void, path: *const c_char) -> c_int;
    fn OSSL_PROVIDER_available(ctx: *mut c_void, name: *const c_char) -> c_int;
}

const OPENSSL_INIT_NO_LOAD_CONFIG: u64 = 0x80;

/// Runs `openssl fipsinstall` and ends the process when the arguments ask for it. The
/// program must call it before anything else.
pub fn run_setup_command() {
    let args: Vec<_> = env::args_os().skip(1).collect();
    if args.len() < 2 || args[0] != "openssl" || args[1] != "fipsinstall" {
        return;
    }
    let args: Vec<CString> = args
        .into_iter()
        .map(|arg| CString::new(arg.into_encoded_bytes()).unwrap_or_default())
        .collect();
    let mut argv: Vec<_> = args.iter().map(|arg| arg.as_ptr().cast_mut()).collect();
    let argc = c_int::try_from(argv.len()).unwrap_or(0);
    argv.push(ptr::null_mut());
    // SAFETY: argv holds argc strings and a null, as for main.
    std::process::exit(unsafe { openssl_main(argc, argv.as_mut_ptr()) });
}

/// A module that is ready to load.
#[derive(Debug)]
pub struct Module {
    dir: PathBuf,
    config: PathBuf,
}

/// Unpacks the module into a folder of its own under dir and sets it up. Does only what
/// is missing or damaged. Several processes can call it at once. Program is the path of
/// a program that calls [`run_setup_command`].
pub fn setup(dir: &Path, program: &Path) -> io::Result<Module> {
    let (library, _) = FILES
        .first()
        .ok_or("the Console has no OpenSSL FIPS module for this system")
        .map_err(io::Error::other)?;
    // OpenSSL finds a provider by its file name, so the folder has the hash.
    let dir = std::path::absolute(dir)
        .map_err(on_file("find", dir))?
        .join(format!("openssl-fips-{ID}"));
    fs::create_dir_all(&dir).map_err(on_file("create the folder", &dir))?;
    for (name, bytes) in FILES {
        write(&dir.join(name), bytes)?;
    }
    let empty = dir.join("empty.cnf");
    write(&empty, b"")?;
    let config = dir.join("fipsmodule.cnf");
    if !configured(&config) {
        install(&dir, library, &empty, &config, program)?;
    }
    Ok(Module { dir, config })
}

/// Returns a name beside path that no other process or thread uses.
fn temporary(path: &Path) -> PathBuf {
    let mut name = path.as_os_str().to_owned();
    let thread = std::thread::current().id();
    name.push(format!(".tmp.{}.{thread:?}", std::process::id()));
    PathBuf::from(name)
}

/// Writes the file under a temporary name and renames it, unless it already holds data.
fn write(path: &Path, data: &[u8]) -> io::Result<()> {
    let same = || fs::read(path).is_ok_and(|current| current == data);
    if same() {
        return Ok(());
    }
    let tmp = temporary(path);
    fs::write(&tmp, data)
        .and_then(|()| fs::rename(&tmp, path))
        .or_else(|e| {
            let _ = fs::remove_file(&tmp);
            // On Windows, the rename fails when another process has just written the
            // file and loaded it.
            if same() { Ok(()) } else { Err(e) }
        })
        .map_err(on_file("write to", path))
}

fn configured(config: &Path) -> bool {
    fs::read_to_string(config).is_ok_and(|text| text.contains(CHECKSUM))
}

fn install(
    dir: &Path,
    library: &str,
    empty: &Path,
    config: &Path,
    program: &Path,
) -> io::Result<()> {
    let tmp = temporary(config);
    let output = Command::new(program)
        .args(["openssl", "fipsinstall", "-pedantic", "-module"])
        .arg(format!("./{library}"))
        .arg("-out")
        .arg(tmp.file_name().unwrap_or_default())
        // Windows looks for the libraries that the module needs in the working
        // directory, but not in the folder of the module. OpenSSL on Windows also opens
        // no library whose path holds UTF-8.
        .current_dir(dir)
        .env("OPENSSL_CONF", empty)
        .env_remove("OPENSSL_MODULES")
        .env_remove("OPENSSL_WIN32_UTF8")
        .stdin(Stdio::null())
        .output()
        .map_err(on_file("run", program))?;
    let result = if !output.status.success() {
        Err(io::Error::other(format!(
            "the setup of the FIPS module failed, {}: {}",
            output.status,
            String::from_utf8_lossy(&output.stderr).trim()
        )))
    } else if let Err(e) = fs::read(&tmp)
        && e.kind() != io::ErrorKind::NotFound
    {
        Err(on_file("read", &tmp)(e))
    } else if !configured(&tmp) {
        Err(io::Error::other(
            "the setup of the FIPS module wrote another checksum than the pinned one",
        ))
    } else {
        fs::rename(&tmp, config).map_err(on_file("write to", config))
    };
    result.or_else(|e| {
        let _ = fs::remove_file(&tmp);
        // Another process can finish the same setup first.
        if configured(config) { Ok(()) } else { Err(e) }
    })
}

/// Loads the module and makes it the only source of algorithms in this process. It must
/// run before any other use of OpenSSL, and reads no OpenSSL settings of the system.
pub fn load(module: &Module) -> io::Result<()> {
    let setup = fs::read_to_string(&module.config).map_err(on_file("read", &module.config))?;
    let config = format!("{CONFIG}{setup}");
    let dir = search_path(&module.dir)?;
    // SAFETY: the pointers are valid for each call, and NCONF_free frees the config.
    unsafe {
        #[cfg(windows)]
        load_libraries(&module.dir)?;
        // The first call decides for the whole process.
        OPENSSL_init_crypto(OPENSSL_INIT_NO_LOAD_CONFIG, ptr::null());
        if OSSL_PROVIDER_set_default_search_path(ptr::null_mut(), dir.as_ptr()) != 1 {
            return Err(ErrorStack::get().into());
        }
        let conf = openssl_sys::NCONF_new(ptr::null_mut());
        let len = c_int::try_from(config.len()).map_err(io::Error::other)?;
        let bio = openssl_sys::BIO_new_mem_buf(config.as_ptr().cast(), len);
        let loaded = NCONF_load_bio(conf.cast(), bio.cast(), ptr::null_mut()) > 0
            && CONF_modules_load(conf.cast(), ptr::null(), 0) > 0;
        let error = ErrorStack::get();
        openssl_sys::BIO_free_all(bio);
        openssl_sys::NCONF_free(conf);
        if !loaded || !active() {
            return Err(io::Error::other(format!(
                "OpenSSL did not load the FIPS module, or something used OpenSSL first: {error}"
            )));
        }
    }
    // A file that does not read counts as a system that NIST did not test.
    if cfg!(target_os = "linux")
        && !tested_on(&fs::read_to_string("/etc/os-release").unwrap_or_default())
    {
        eprintln!("NIST tested this module only on Ubuntu and Debian, not on this Linux system");
    }
    Ok(())
}

/// Returns true when NIST tested the module on the Linux system whose os-release file has
/// this content.
fn tested_on(os_release: &str) -> bool {
    os_release
        .lines()
        .find_map(|line| line.strip_prefix("ID="))
        .is_some_and(|id| matches!(id.trim_matches(['"', '\'']), "ubuntu" | "debian"))
}

/// Returns the path as OpenSSL takes it.
#[cfg(not(windows))]
fn search_path(dir: &Path) -> io::Result<CString> {
    Ok(CString::new(dir.as_os_str().as_encoded_bytes())?)
}

/// Returns the path as OpenSSL takes it, in the code page of the system.
#[cfg(windows)]
fn search_path(dir: &Path) -> io::Result<CString> {
    use std::os::windows::ffi::OsStrExt;

    #[link(name = "kernel32")]
    unsafe extern "system" {
        fn GetACP() -> u32;
        fn WideCharToMultiByte(
            code_page: u32,
            flags: u32,
            wide: *const u16,
            wide_len: c_int,
            out: *mut u8,
            out_len: c_int,
            default: *const u8,
            used_default: *mut c_int,
        ) -> c_int;
    }
    const CP_ACP: u32 = 0;
    const CP_UTF8: u32 = 65001;
    const WC_NO_BEST_FIT_CHARS: u32 = 0x400;
    // SAFETY: it takes nothing. WideCharToMultiByte refuses these settings for UTF-8.
    if unsafe { GetACP() } == CP_UTF8 {
        return Ok(CString::new(dir.as_os_str().as_encoded_bytes())?);
    }
    let wide: Vec<u16> = dir.as_os_str().encode_wide().collect();
    let wide_len = c_int::try_from(wide.len()).map_err(io::Error::other)?;
    // A character takes at most four bytes in any code page.
    let mut out = vec![0; wide.len() * 4];
    let out_len = c_int::try_from(out.len()).map_err(io::Error::other)?;
    let mut lossy = 0;
    // SAFETY: each pointer goes with its length, and lossy outlives the call.
    let len = unsafe {
        WideCharToMultiByte(
            CP_ACP,
            WC_NO_BEST_FIT_CHARS,
            wide.as_ptr(),
            wide_len,
            out.as_mut_ptr(),
            out_len,
            ptr::null(),
            &mut lossy,
        )
    };
    if len <= 0 {
        let error = io::Error::last_os_error();
        return Err(on_file("use the path", dir)(error));
    }
    if lossy != 0 {
        return Err(io::Error::other(format!(
            "Windows cannot encode the path of the FIPS module: {}",
            dir.display()
        )));
    }
    out.truncate(usize::try_from(len).unwrap_or_default());
    Ok(CString::new(out)?)
}

/// Loads the libraries that the module needs. Windows does not look for them in the
/// folder of the module, but takes a library that is already loaded.
#[cfg(windows)]
fn load_libraries(dir: &Path) -> io::Result<()> {
    use std::os::windows::ffi::OsStrExt;

    #[link(name = "kernel32")]
    unsafe extern "system" {
        fn LoadLibraryW(name: *const u16) -> *mut c_void;
    }
    for (name, _) in &FILES[1..] {
        let path = dir.join(name);
        let wide: Vec<u16> = path.as_os_str().encode_wide().chain([0]).collect();
        // SAFETY: wide ends with a null. The library stays loaded.
        if unsafe { LoadLibraryW(wide.as_ptr()) }.is_null() {
            let error = io::Error::last_os_error();
            return Err(on_file("load", &path)(error));
        }
    }
    Ok(())
}

/// Returns true when the module serves this process and the default provider does not.
pub fn active() -> bool {
    // SAFETY: a null context is the default one, and the names are C strings.
    unsafe {
        OSSL_PROVIDER_available(ptr::null_mut(), c"fips".as_ptr()) == 1
            && OSSL_PROVIDER_available(ptr::null_mut(), c"default".as_ptr()) == 0
            && openssl_sys::EVP_default_properties_is_fips_enabled(ptr::null_mut()) == 1
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn knows_the_linux_systems_that_nist_tested() {
        assert!(tested_on("NAME=\"Ubuntu\"\nID=ubuntu\nID_LIKE=debian\n"));
        assert!(tested_on("ID=\"debian\""));
        assert!(!tested_on(
            "NAME=\"Linux Mint\"\nID=linuxmint\nID_LIKE=ubuntu\n"
        ));
        assert!(!tested_on("ID=\"rhel\"\n"));
        assert!(!tested_on(""));
    }
}
