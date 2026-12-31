// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <optional>
#include <string>
#include <type_traits>
#include <utility>
#include <variant>

#include "absl/log/log.h"

#include "x/cpp/base64/base64.h"

#include "driver/curl/secrets.h"

namespace driver::curl {
namespace http_auth = ::synnax::http::auth;

namespace {
std::pair<std::string, x::errors::Error> read_secret(
    const secret::Reader &reader,
    const synnax::secret::Key &key,
    const std::optional<synnax::secret::Grant> &grant
) {
    auto [values, err] = reader.read({key}, grant);
    if (err) return {"", err};
    return {std::move(values.at(key)), x::errors::NIL};
}

/// @returns the password that key holds, or an empty one when key is absent.
std::pair<std::string, x::errors::Error> read_password(
    const secret::Reader &reader,
    const std::optional<synnax::secret::Key> &key,
    const std::optional<synnax::secret::Grant> &grant
) {
    if (!key.has_value()) return {"", x::errors::NIL};
    return read_secret(reader, *key, grant);
}

/// @returns true when value is empty, with a warning that the login sends nothing. A
/// health check reads the login at each scan, so the warning logs at most once a
/// minute.
bool warn_empty(const std::string &value, const std::string &item) {
    if (!value.empty()) return false;
    LOG_EVERY_N_SEC(WARNING, 60) << "[curl] the " << item
                                 << " secret is empty, so requests send no "
                                    "credentials";
    return true;
}
}

std::pair<Credentials, x::errors::Error> read_auth(
    const http_auth::Auth &auth,
    const secret::Reader &reader,
    const std::optional<synnax::secret::Grant> &grant
) {
    Credentials creds;
    if (const auto *bearer = std::get_if<http_auth::BearerAuth>(&auth)) {
        auto [token, err] = read_secret(reader, bearer->token, grant);
        if (err) return {Credentials{}, err};
        if (!warn_empty(token, "bearer token"))
            creds.headers["Authorization"] = "Bearer " + token;
    } else if (const auto *basic = std::get_if<http_auth::BasicAuth>(&auth)) {
        const auto [password, err] = read_password(reader, basic->password, grant);
        if (err) return {Credentials{}, err};
        creds.headers["Authorization"] = "Basic " + x::base64::encode(
                                                        basic->username + ":" + password
                                                    );
    } else if (const auto *header = std::get_if<http_auth::APIKeyHeaderAuth>(&auth)) {
        auto [key, err] = read_secret(reader, header->key, grant);
        if (err) return {Credentials{}, err};
        if (!warn_empty(key, "API key")) creds.headers[header->header] = std::move(key);
    } else if (
        const auto *query = std::get_if<http_auth::APIKeyQueryParamAuth>(&auth)
    ) {
        auto [key, err] = read_secret(reader, query->key, grant);
        if (err) return {Credentials{}, err};
        if (!warn_empty(key, "API key"))
            creds.query_params[query->parameter] = std::move(key);
    } else if (const auto *digest = std::get_if<http_auth::DigestAuth>(&auth)) {
        auto [password, err] = read_password(reader, digest->password, grant);
        if (err) return {Credentials{}, err};
        creds.digest = DigestLogin{
            .username = digest->username,
            .password = std::move(password),
        };
    }
    return {std::move(creds), x::errors::NIL};
}

std::pair<TLSConfig, x::errors::Error> read_tls(
    const synnax::tls::TLSTransport &tls,
    const secret::Reader &reader,
    const std::optional<synnax::secret::Grant> &grant
) {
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
    auto [cert, err] = reader.read_certificate(*tls.client_certificate, grant);
    if (err) return {TLSConfig{}, err};
    cfg.certificate = std::move(cert.pem);
    cfg.private_key = std::move(cert.private_key);
    return {std::move(cfg), x::errors::NIL};
}

bool sends_secrets(
    const http_auth::Auth &auth,
    const synnax::tls::Transport &transport
) {
    const bool auth_secret = std::visit(
        [](const auto &a) {
            if constexpr (requires { a.password; })
                return a.password.has_value();
            else
                return !std::is_same_v<std::decay_t<decltype(a)>, http_auth::NoneAuth>;
        },
        auth
    );
    if (auth_secret) return true;
    const auto *tls = std::get_if<synnax::tls::TLSTransport>(&transport);
    return tls != nullptr && tls->client_certificate.has_value();
}
}
