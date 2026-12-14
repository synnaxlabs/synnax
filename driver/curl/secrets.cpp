// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <string>
#include <utility>
#include <variant>

#include "x/cpp/base64/base64.h"

#include "driver/curl/secrets.h"

namespace driver::curl {
namespace http_auth = ::synnax::http::auth;

namespace {
std::pair<std::string, x::errors::Error>
read_secret(const secret::Reader &reader, const synnax::secret::Key &key) {
    auto [values, err] = reader.read({key});
    if (err) return {"", err};
    return {std::move(values.at(key)), x::errors::NIL};
}
}

std::pair<Credentials, x::errors::Error>
read_auth(const http_auth::Auth &auth, const secret::Reader &reader) {
    Credentials creds;
    if (const auto *bearer = std::get_if<http_auth::BearerAuth>(&auth)) {
        auto [token, err] = read_secret(reader, bearer->token);
        if (err) return {Credentials{}, err};
        creds.headers["Authorization"] = "Bearer " + token;
    } else if (const auto *basic = std::get_if<http_auth::BasicAuth>(&auth)) {
        auto [password, err] = read_secret(reader, basic->password);
        if (err) return {Credentials{}, err};
        creds.headers["Authorization"] = "Basic " + x::base64::encode(
                                                        basic->username + ":" + password
                                                    );
    } else if (const auto *header = std::get_if<http_auth::APIKeyHeaderAuth>(&auth)) {
        auto [key, err] = read_secret(reader, header->key);
        if (err) return {Credentials{}, err};
        creds.headers[header->header] = std::move(key);
    } else if (
        const auto *query = std::get_if<http_auth::APIKeyQueryParamAuth>(&auth)
    ) {
        auto [key, err] = read_secret(reader, query->key);
        if (err) return {Credentials{}, err};
        creds.query_params[query->parameter] = std::move(key);
    }
    return {std::move(creds), x::errors::NIL};
}

std::pair<TLSConfig, x::errors::Error>
read_tls(const synnax::tls::TLSTransport &tls, const secret::Reader &reader) {
    TLSConfig cfg;
    if (std::holds_alternative<synnax::tls::ValidationDisabledServerTrust>(
            tls.server_trust
        ))
        cfg.verification_disabled = true;
    else if (
        const auto *ca = std::get_if<synnax::tls::CertificateAuthorityServerTrust>(
            &tls.server_trust
        )
    ) {
        auto [pem, err] = reader.read_chain(ca->certificate);
        if (err) return {TLSConfig{}, err};
        cfg.certificate_authority = std::move(pem);
    }
    if (!tls.client_certificate.has_value()) return {std::move(cfg), x::errors::NIL};
    auto [cert, err] = reader.read_certificate(*tls.client_certificate);
    if (err) return {TLSConfig{}, err};
    cfg.certificate = std::move(cert.pem);
    cfg.private_key = std::move(cert.private_key);
    return {std::move(cfg), x::errors::NIL};
}
}
