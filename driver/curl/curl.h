// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <string>

#ifdef _WIN32
#include <winsock2.h>
#endif
#include <curl/curl.h>

namespace driver::curl {
/// @brief initializes libcurl on the first call, and cleans it up when the process
/// exits. Call it before any other curl call. It is safe for concurrent use.
void init();

/// @brief TLSConfig is the TLS settings of a connection, with its certificates read.
struct TLSConfig {
    /// @brief accepts any server certificate and host name.
    bool verification_disabled = false;
    /// @brief the PEM certificates that the server certificate must chain to, in place
    /// of the system roots. Empty trusts the system roots.
    std::string certificate_authority;
    /// @brief the PEM certificate chain that the Driver presents. Empty presents none.
    std::string certificate;
    /// @brief the PEM private key of certificate. Empty reads the key from certificate.
    std::string private_key;
};

/// @brief sets the TLS options of tls on handle. curl copies the certificates, so tls
/// need not outlive handle.
void set_tls(CURL *handle, const TLSConfig &tls);
}
