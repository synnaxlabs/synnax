// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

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
}
