// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <array>
#include <memory>
#include <optional>
#include <random>
#include <span>
#include <string>
#include <string_view>
#include <system_error>

#include "x/cpp/fs/file.h"
#include "x/cpp/process/process.h"

#include "driver/fips/fips.h"
#include "driver/fips/module.h"
#include "openssl/crypto.h"
#include "openssl/evp.h"
#include "openssl/fipskey.h"

namespace driver::fips {
namespace {
/// @brief path::string throws on Windows for a character outside the code page.
std::string utf8(const std::filesystem::path &path) {
    const auto text = path.u8string();
    return {text.begin(), text.end()};
}

std::string_view text(const std::span<const unsigned char> bytes) {
    return {reinterpret_cast<const char *>(bytes.data()), bytes.size()};
}

/// @returns the bytes in hexadecimal, or an empty string when OpenSSL fails.
std::string hex(const std::span<const unsigned char> bytes, const char separator) {
    std::array<char, EVP_MAX_MD_SIZE * 3 + 1> out{};
    if (OPENSSL_buf2hexstr_ex(
            out.data(),
            out.size(),
            nullptr,
            bytes.data(),
            static_cast<long>(bytes.size()),
            separator
        ) != 1)
        return "";
    return out.data();
}

/// @brief a library context of its own. The default one must stay unused until load,
/// because its first use loads the provider that is not validated.
using Library = std::unique_ptr<OSSL_LIB_CTX, decltype(&OSSL_LIB_CTX_free)>;

/// @returns the start of the SHA-256 of all the files, or an empty string when OpenSSL
/// fails.
std::string hash(OSSL_LIB_CTX *library, const std::span<const File> files) {
    const std::unique_ptr<EVP_MD, decltype(&EVP_MD_free)> sha256(
        EVP_MD_fetch(library, "SHA256", nullptr),
        &EVP_MD_free
    );
    const std::unique_ptr<EVP_MD_CTX, decltype(&EVP_MD_CTX_free)> ctx(
        EVP_MD_CTX_new(),
        &EVP_MD_CTX_free
    );
    std::array<unsigned char, EVP_MAX_MD_SIZE> digest{};
    unsigned int size = 0;
    if (EVP_DigestInit_ex(ctx.get(), sha256.get(), nullptr) != 1) return "";
    for (const auto &file: files)
        if (EVP_DigestUpdate(ctx.get(), file.bytes.data(), file.bytes.size()) != 1)
            return "";
    if (EVP_DigestFinal_ex(ctx.get(), digest.data(), &size) != 1) return "";
    return hex(std::span(digest).first(size), '\0').substr(0, 16);
}

/// @returns the line that the setup writes for the module, or an empty string when
/// OpenSSL fails.
std::string checksum(OSSL_LIB_CTX *library, const File &module) {
    static constexpr std::array<unsigned char, 32> KEY = {FIPS_KEY_ELEMENTS};
    std::array<unsigned char, EVP_MAX_MD_SIZE> mac{};
    std::size_t size = 0;
    if (EVP_Q_mac(
            library,
            "HMAC",
            nullptr,
            "SHA256",
            nullptr,
            KEY.data(),
            KEY.size(),
            module.bytes.data(),
            module.bytes.size(),
            mac.data(),
            mac.size(),
            &size
        ) == nullptr)
        return "";
    const auto value = hex(std::span(mac).first(size), ':');
    return value.empty() ? "" : "module-mac = " + value;
}

/// @returns the content of the file, or nullopt when it does not read.
std::optional<std::string> read(const std::filesystem::path &path) {
    const auto [file, open_err] = x::fs::File::open_read(path);
    if (open_err) return std::nullopt;
    const auto [size, size_err] = file->size();
    if (size_err) return std::nullopt;
    std::string data(size, '\0');
    const auto [n, read_err] = file->read(0, data.data(), data.size());
    if (read_err) return std::nullopt;
    data.resize(n);
    return data;
}

/// @brief lets every user read the file or folder, so the user of the service can load
/// what root set up. The umask cannot narrow it.
void share(const std::filesystem::path &path) {
    using std::filesystem::perms;
    std::error_code ec;
    const bool folder = std::filesystem::is_directory(path, ec);
    std::filesystem::permissions(path, folder ? perms{0755} : perms{0644}, ec);
}

/// @brief writes the file unless it already holds data.
x::errors::Error write(const std::filesystem::path &path, const std::string_view data) {
    if (read(path) == data) return x::errors::NIL;
    const auto err = x::fs::create(path, data, std::filesystem::perms{0644});
    // On Windows, the replace fails when another process has just written the file and
    // loaded it.
    if (err) return read(path) == data ? x::errors::NIL : err;
    share(path);
    return x::errors::NIL;
}

bool configured(const std::filesystem::path &config, const std::string &checksum) {
    const auto content = read(config);
    return content && content->contains(checksum);
}

/// @brief runs the setup command of OpenSSL on the module, and puts the config file it
/// writes in place.
x::errors::Error install(
    const Module &module,
    const std::filesystem::path &empty_config,
    const std::filesystem::path &program,
    const std::string &checksum
) {
    auto tmp = module.config;
    tmp += ".tmp." + std::to_string(std::random_device()());
    const auto [result, run_err] = x::process::run({
        .program = program,
        .args =
            {"openssl",
             "fipsinstall",
             "-pedantic",
             "-module",
             utf8(module.file),
             "-out",
             utf8(tmp)},
        // Windows looks for the libraries that the module needs in the working
        // directory, but not in the folder of the module.
        .dir = module.dir,
        .env = {
            {"OPENSSL_CONF", utf8(empty_config)},
            {"OPENSSL_MODULES", std::nullopt},
            {"OPENSSL_WIN32_UTF8", std::nullopt}
        },
    });
    auto err = run_err;
    if (!err && result.code != 0)
        err = x::errors::Error(
            SETUP_ERROR,
            "exit code " + std::to_string(result.code) + ": " + result.output
        );
    if (!err) {
        share(tmp);
        err = x::fs::replace(tmp, module.config);
    }
    if (!err) return err;
    std::error_code ec;
    std::filesystem::remove(tmp, ec);
    // Another process can finish the same setup first.
    if (configured(module.config, checksum)) return x::errors::NIL;
    return err;
}

x::errors::Error setup_error(const std::string &action, const std::string &cause) {
    return {SETUP_ERROR, "failed to " + action + ": " + cause};
}
}

std::pair<Module, x::errors::Error>
setup(const std::filesystem::path &dir, const std::filesystem::path &program) {
    const auto files = module_files();
    const auto file = std::ranges::find_if(files, [](const File &f) {
        return f.name.starts_with("fips.");
    });
    if (file == files.end())
        return {
            {},
            x::errors::Error(
                UNSUPPORTED,
                "the Driver has no OpenSSL FIPS module for this system"
            )
        };
    const Library library(OSSL_LIB_CTX_new(), &OSSL_LIB_CTX_free);
    const auto id = library ? hash(library.get(), files) : "";
    const auto sum = library ? checksum(library.get(), *file) : "";
    if (id.empty() || sum.empty())
        return {{}, setup_error("hash the FIPS module", "OpenSSL returned an error")};

    // OpenSSL finds a provider by its file name, so the folder has the hash.
    std::error_code ec;
    const auto root = std::filesystem::absolute(dir, ec);
    const auto folder = root / ("openssl-fips-" + id);
    try {
        // OpenSSL loads the module by the narrow path.
        static_cast<void>(folder.string());
    } catch (const std::system_error &) {
        return {
            {},
            setup_error("use " + utf8(folder), "Windows cannot encode the path")
        };
    }
    if (!ec && std::filesystem::create_directories(folder, ec)) share(folder);
    if (ec) return {{}, setup_error("create " + utf8(folder), ec.message())};
    const Module module{
        .dir = folder,
        .file = folder / file->name,
        .config = folder / "fipsmodule.cnf",
    };
    const auto empty_config = folder / "empty.cnf";
    for (const auto &[name, bytes]: files)
        if (const auto err = write(folder / name, text(bytes)); err)
            return {{}, setup_error("unpack the FIPS module", err.data())};
    if (const auto err = write(empty_config, ""); err)
        return {{}, setup_error("unpack the FIPS module", err.data())};

    if (configured(module.config, sum)) return {module, x::errors::NIL};
    if (const auto err = install(module, empty_config, program, sum); err)
        return {{}, setup_error("set up the FIPS module", err.data())};
    return {module, x::errors::NIL};
}
}
