// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdint>
#include <limits>
#include <string>
#include <type_traits>
#include <variant>

#include "client/cpp/opcua/server/json.gen.h"

#include "driver/opcua/connection/server.h"

namespace driver::opcua::connection {
namespace {
namespace srv = ::synnax::opcua::server;

/// @brief open62541 takes timeouts as 32-bit milliseconds, so a longer span takes
/// the longest timeout it can hold.
uint32_t to_ms(const x::telem::TimeSpan span) {
    constexpr auto max = std::numeric_limits<uint32_t>::max();
    const double ms = span.milliseconds();
    if (ms >= static_cast<double>(max)) return max;
    return static_cast<uint32_t>(ms);
}

void apply_channel(Config &cfg, const srv::SecuredChannel &channel) {
    cfg.security_policy = channel.policy;
    if (channel.client_certificate.has_value())
        cfg.client_certificate_item = *channel.client_certificate;
    std::visit(
        [&cfg]<typename T>(const T &trust) {
            if constexpr (std::is_same_v<T, srv::PinnedServerTrust>)
                cfg.server_certificate_item = trust.certificate;
            else if constexpr (std::is_same_v<T, srv::ValidationDisabledServerTrust>)
                cfg.certificate_validation_disabled = true;
        },
        channel.server_trust
    );
}
}

Config from_server(const srv::Connection &conn) {
    Config cfg;
    cfg.endpoint = conn.endpoint;
    cfg.client_timeout_ms = to_ms(conn.client_timeout);
    cfg.secure_channel_lifetime_ms = to_ms(conn.secure_channel_lifetime);
    cfg.session_timeout_ms = to_ms(conn.session_timeout);
    if (conn.read_node_timeout.has_value())
        cfg.read_node_timeout = *conn.read_node_timeout;
    if (const auto *auth = std::get_if<srv::UsernameAuth>(&conn.auth)) {
        cfg.username = auth->username;
        if (auth->password.has_value()) cfg.password_secret = *auth->password;
    } else if (const auto *auth = std::get_if<srv::CertificateAuth>(&conn.auth))
        cfg.login_certificate_item = auth->certificate;
    if (const auto *sign = std::get_if<srv::SignSecurity>(&conn.security)) {
        cfg.security_mode = "Sign";
        apply_channel(cfg, *sign);
    } else if (
        const auto *enc = std::get_if<srv::SignAndEncryptSecurity>(&conn.security)
    ) {
        cfg.security_mode = "SignAndEncrypt";
        apply_channel(cfg, *enc);
    }
    return cfg;
}

Config from_command(x::json::Parser &parser) {
    if (!parser.has("server_connection")) return Config(parser.child("connection"));
    auto child = parser.child("server_connection");
    auto cfg = from_server(srv::Connection::parse(child));
    if (cfg.read_node_timeout <= x::telem::TimeSpan{})
        child.field_err("read_node_timeout", "must be greater than zero");
    return cfg;
}
}
