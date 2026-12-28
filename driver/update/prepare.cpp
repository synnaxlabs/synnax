// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdint>
#include <fstream>
#include <iterator>
#include <limits>
#include <memory>
#include <system_error>
#include <vector>

#include "driver/update/prepare.h"
#include "driver/update/process.h"

namespace driver::update {
namespace {
constexpr long CONNECT_TIMEOUT_SECONDS = 30;
/// @brief far above the size of an ML-DSA statement, about 6.5 kB. The Core has the
/// same limit.
constexpr std::uint64_t MAX_STATEMENTS_SIZE = 32 << 10;
/// @brief the groups that the gRPC connection to the Core offers, because a Core can
/// accept ML-KEM-1024 only, which OpenSSL does not offer by default.
constexpr const char *KEY_EXCHANGE_GROUPS = "X25519MLKEM768:MLKEM1024:X25519:P-256:"
                                            "P-384";
const std::vector<std::string> SIGNATURE_EXTENSIONS{".ed25519", ".mldsa"};

/// @brief one file that curl writes to the disk.
struct Transfer {
    const Source &source;
    const x::breaker::Breaker &breaker;
    std::ofstream file;
    std::uint64_t left;
    std::chrono::steady_clock::time_point last = std::chrono::steady_clock::now();
    bool answered = false;
};

std::size_t on_data(const char *data, std::size_t, const std::size_t n, void *arg) {
    auto &transfer = *static_cast<Transfer *>(arg);
    transfer.answered = true;
    transfer.last = std::chrono::steady_clock::now();
    if (n > transfer.left) return CURL_WRITEFUNC_ERROR;
    transfer.left -= n;
    transfer.file.write(data, static_cast<std::streamsize>(n));
    return transfer.file ? n : CURL_WRITEFUNC_ERROR;
}

/// @brief curl calls it at least once a second, also while no data arrives.
/// @returns not 0 to end the transfer.
int on_progress(void *arg, curl_off_t, curl_off_t, curl_off_t, curl_off_t) {
    const auto &transfer = *static_cast<const Transfer *>(arg);
    if (!transfer.breaker.running()) return 1;
    const auto limit = transfer.answered ? transfer.source.stall_timeout
                                         : transfer.source.answer_timeout;
    return std::chrono::steady_clock::now() - transfer.last > limit ? 1 : 0;
}

struct CurlDeleter {
    void operator()(CURL *handle) const { curl_easy_cleanup(handle); }
};

x::errors::Error download(
    const Source &source,
    const std::string &name,
    const std::filesystem::path &dst,
    const std::uint64_t max_size,
    const x::breaker::Breaker &breaker
) {
    const auto failed = [&name](const std::string &why) {
        return x::errors::Error(
            DOWNLOAD_ERROR,
            "failed to download " + name + " from the Core: " + why
        );
    };
    curl::init();
    const std::unique_ptr<CURL, CurlDeleter> handle(curl_easy_init());
    if (handle == nullptr) return failed("curl did not start");
    Transfer transfer{
        .source = source,
        .breaker = breaker,
        .file = std::ofstream(dst, std::ios::binary | std::ios::trunc),
        .left = max_size,
    };
    if (!transfer.file) return failed("cannot write to " + dst.string());
    CURL *const h = handle.get();
    const auto url = source.url + "/driver/update/" + name;
    curl_easy_setopt(h, CURLOPT_URL, url.c_str());
    curl_easy_setopt(h, CURLOPT_FAILONERROR, 1L);
    curl_easy_setopt(h, CURLOPT_NOSIGNAL, 1L);
    curl_easy_setopt(h, CURLOPT_CONNECTTIMEOUT, CONNECT_TIMEOUT_SECONDS);
    // Finds a Core that went away while it prepares its answer.
    curl_easy_setopt(h, CURLOPT_TCP_KEEPALIVE, 1L);
    curl_easy_setopt(h, CURLOPT_WRITEFUNCTION, on_data);
    curl_easy_setopt(h, CURLOPT_WRITEDATA, &transfer);
    curl_easy_setopt(h, CURLOPT_NOPROGRESS, 0L);
    curl_easy_setopt(h, CURLOPT_XFERINFOFUNCTION, on_progress);
    curl_easy_setopt(h, CURLOPT_XFERINFODATA, &transfer);
    curl::set_tls(h, source.tls);
    curl_easy_setopt(h, CURLOPT_SSL_EC_CURVES, KEY_EXCHANGE_GROUPS);
    const auto code = curl_easy_perform(h);
    long status = 0;
    curl_easy_getinfo(h, CURLINFO_RESPONSE_CODE, &status);
    if (code == CURLE_HTTP_RETURNED_ERROR && status == 404)
        return failed(
            "the Core does not have it. Add it to the Core with `synnax driver add`"
        );
    if (code == CURLE_HTTP_RETURNED_ERROR)
        return failed(
            "it answered with HTTP status " + std::to_string(status) +
            ". Read the log of the Core for the cause"
        );
    if (code == CURLE_ABORTED_BY_CALLBACK)
        return failed(breaker.running() ? "it stopped sending" : "the Driver stops");
    if (code == CURLE_WRITE_ERROR)
        return failed(
            transfer.file ? "the file is too large" : "cannot write to " + dst.string()
        );
    if (code != CURLE_OK) return failed(curl_easy_strerror(code));
    if (status != 200)
        return failed("it answered with HTTP status " + std::to_string(status));
    transfer.file.close();
    if (!transfer.file) return failed("cannot write to " + dst.string());
    return x::errors::NIL;
}

std::string read(const std::filesystem::path &path) {
    std::ifstream file(path, std::ios::binary);
    return {std::istreambuf_iterator<char>(file), {}};
}

std::filesystem::path
with_extension(const std::filesystem::path &path, const std::string &extension) {
    return path.string() + extension;
}

x::errors::Error download_checked(
    const Source &source,
    const Release &release,
    const std::filesystem::path &binary,
    const x::breaker::Breaker &breaker,
    const Keys &keys
) {
    const auto name = release.name();
    // The binary comes first, so a release that the Core does not have names it and not
    // a signature.
    if (const auto err = download(
            source,
            name,
            binary,
            std::numeric_limits<std::uint64_t>::max(),
            breaker
        ))
        return err;
    std::vector<std::string> statements;
    for (const auto &extension: SIGNATURE_EXTENSIONS) {
        const auto path = with_extension(binary, extension);
        if (const auto err = download(
                source,
                name + extension,
                path,
                MAX_STATEMENTS_SIZE,
                breaker
            ))
            return err;
        statements.push_back(read(path));
    }
    const auto [hash, err] = sha512(binary);
    if (err) return err;
    return verify(
        keys,
        statements[0],
        statements[1],
        {.file = name, .version = release.version, .sha512 = hash}
    );
}
}

std::string Release::name() const {
    return "synnax-driver-v" + this->version + "-" + this->platform +
           (this->platform == "windows" ? ".exe" : "");
}

std::pair<std::filesystem::path, x::errors::Error> prepare(
    const Source &source,
    const Release &release,
    const std::filesystem::path &dir,
    x::breaker::Breaker &breaker,
    const Keys &keys
) {
    std::error_code code;
    std::filesystem::create_directories(dir, code);
    if (code)
        return {
            {},
            x::errors::Error(
                DOWNLOAD_ERROR,
                "failed to create " + dir.string() + ": " + code.message()
            )
        };
    const auto binary = dir / release.name();
    auto err = download_checked(source, release, binary, breaker, keys);
    if (!err) {
        std::filesystem::permissions(
            binary,
            std::filesystem::perms::owner_exec,
            std::filesystem::perm_options::add,
            code
        );
        err = prove(binary, release.version, breaker);
    }
    if (!err) return {binary, x::errors::NIL};
    // The next prepare writes over a file that this cannot delete.
    std::filesystem::remove(binary, code);
    for (const auto &extension: SIGNATURE_EXTENSIONS)
        std::filesystem::remove(with_extension(binary, extension), code);
    return {{}, err};
}

x::errors::Error prove(
    const std::filesystem::path &binary,
    const std::string &version,
    x::breaker::Breaker &breaker,
    const std::chrono::milliseconds timeout
) {
    const auto output = with_extension(binary, ".out");
    const auto [exit_code, err] = run_program(
        binary,
        {"version", "--no-color"},
        output,
        timeout,
        breaker
    );
    const auto text = read(output);
    std::error_code ignored;
    std::filesystem::remove(output, ignored);
    if (err) return x::errors::Error(START_ERROR, err.data());
    if (exit_code != 0)
        return x::errors::Error(
            START_ERROR,
            binary.string() + " does not run on this computer. It exited with code " +
                std::to_string(exit_code) + " and printed: " + text
        );
    const std::string want = "Synnax Driver v" + version;
    const auto pos = text.find(want);
    const auto end = pos + want.size();
    // A longer version, such as a candidate of the same release, does not match.
    if (pos == std::string::npos ||
        (end < text.size() && text[end] != '\n' && text[end] != '\r'))
        return x::errors::Error(
            START_ERROR,
            binary.string() + " is not version " + version + ". It printed: " + text
        );
    return x::errors::NIL;
}
}
