// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdint>
#include <optional>
#include <string>

#include "driver/curl/curl.h"

namespace driver::curl {
namespace {
struct Global {
    Global() { curl_global_init(CURL_GLOBAL_DEFAULT); }
    ~Global() { curl_global_cleanup(); }
    Global(const Global &) = delete;
    Global &operator=(const Global &) = delete;
};

void set_blob(CURL *handle, const CURLoption option, std::string pem) {
    curl_blob blob{
        .data = pem.data(),
        .len = pem.size(),
        .flags = CURL_BLOB_COPY,
    };
    curl_easy_setopt(handle, option, &blob);
}
}

void init() {
    static const Global global;
}

void set_tls(CURL *handle, const TLSConfig &tls) {
    if (tls.verification_disabled) {
        curl_easy_setopt(handle, CURLOPT_SSL_VERIFYPEER, 0L);
        curl_easy_setopt(handle, CURLOPT_SSL_VERIFYHOST, 0L);
    }
    if (!tls.certificate_authority.empty())
        set_blob(handle, CURLOPT_CAINFO_BLOB, tls.certificate_authority);
    if (!tls.certificate.empty()) {
        set_blob(handle, CURLOPT_SSLCERT_BLOB, tls.certificate);
        curl_easy_setopt(handle, CURLOPT_SSLCERTTYPE, "PEM");
        if (!tls.private_key.empty()) {
            set_blob(handle, CURLOPT_SSLKEY_BLOB, tls.private_key);
            curl_easy_setopt(handle, CURLOPT_SSLKEYTYPE, "PEM");
        }
    }
}

std::string
authority(const std::string &host, const std::optional<std::uint16_t> port) {
    std::string result = host.contains(':') && !host.starts_with('[') ? "[" + host + "]"
                                                                      : host;
    if (port.has_value()) result += ":" + std::to_string(*port);
    return result;
}

std::string header(const std::string &name, const std::string &value) {
    if (value.empty()) return name + ";";
    return name + ": " + value;
}
}
