// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <map>
#include <memory>
#include <optional>
#include <stdexcept>
#include <string>
#include <utility>
#include <variant>
#include <vector>

#include "client/cpp/secret/secret.h"
#include "client/cpp/status/types.gen.h"
#include "client/cpp/synnax.h"
#include "client/cpp/tls/types.gen.h"
#include "client/cpp/websocket/json.gen.h"
#include "client/cpp/websocket/server/json.gen.h"
#include "client/cpp/websocket/server/types.gen.h"
#include "client/cpp/websocket/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/bus/factory.h"
#include "driver/bus/scan_task.h"
#include "driver/curl/curl.h"
#include "driver/curl/secrets.h"
#include "driver/transport/connection.h"
#include "driver/transport/errors.h"
#include "driver/transport/transport.h"
#include "driver/websocket/client.h"
#include "driver/websocket/websocket.h"

namespace driver::websocket {
namespace server = ::synnax::websocket::server;

namespace {
/// @returns the URL of server with no query.
std::string address(const server::Server &server, const bool secure) {
    std::string url = secure ? "wss://" : "ws://";
    url += curl::authority(server.address.host, server.address.port);
    if (!server.path.starts_with('/')) url += '/';
    return url + curl::encode_path(server.path);
}

/// @returns base with each of params appended to its query, encoded.
std::pair<std::string, CURLUcode> with_query(
    const std::string &base,
    const std::vector<std::pair<std::string, std::string>> &params
) {
    CURLU *u = curl_url();
    auto code = curl_url_set(u, CURLUPART_URL, base.c_str(), 0);
    for (const auto &[name, value]: params) {
        if (code != CURLUE_OK) break;
        const auto param = name + "=" + value;
        code = curl_url_set(
            u,
            CURLUPART_QUERY,
            param.c_str(),
            CURLU_APPENDQUERY | CURLU_URLENCODE
        );
    }
    char *url = nullptr;
    if (code == CURLUE_OK) code = curl_url_get(u, CURLUPART_URL, &url, 0);
    std::string result = url == nullptr ? "" : url;
    curl_free(url);
    curl_url_cleanup(u);
    return {std::move(result), code};
}

/// @returns the stored settings of server that a connection depends on. It holds the
/// keys of the secrets and not their values, so a task can share the live connection of
/// another task after a secret changed.
x::json::json connection_settings(const server::Server &server) {
    auto settings = server.to_json();
    settings.erase("name");
    settings.erase("status");
    return settings;
}
}

std::pair<Config, x::errors::Error> read_connection(
    const server::Server &server,
    const secret::Reader &reader,
    const std::optional<synnax::secret::Grant> &grant
) {
    if (server.address.host.empty())
        return {
            Config{},
            x::errors::Error(transport::CONFIG_ERROR, "the host is empty"),
        };
    if (server.max_message_size == 0)
        return {
            Config{},
            x::errors::Error(transport::CONFIG_ERROR, "the maximum message size is 0"),
        };
    const auto *tls = std::get_if<synnax::tls::TLSTransport>(&server.transport);
    Config cfg{
        .address = address(server, tls != nullptr),
        .max_message_size = server.max_message_size,
        .connect_timeout = CONNECT_TIMEOUT,
        .ping_interval = PING_INTERVAL,
        .pong_timeout = PONG_TIMEOUT,
    };
    auto [creds, auth_err] = curl::read_auth(server.auth, reader, grant);
    if (auth_err) return {Config{}, auth_err};
    if (creds.digest.has_value())
        return {
            Config{},
            x::errors::Error(
                transport::CONFIG_ERROR,
                "a WebSocket server cannot use a Digest login"
            ),
        };
    if (tls != nullptr) {
        auto [tls_cfg, tls_err] = curl::read_tls(*tls, reader, grant);
        if (tls_err) return {Config{}, tls_err};
        cfg.tls = std::move(tls_cfg);
    }
    std::vector<std::pair<std::string, std::string>> query;
    query.reserve(server.query.size() + creds.query_params.size());
    for (const auto &param: server.query)
        query.emplace_back(param.parameter, param.value);
    for (const auto &[name, value]: creds.query_params)
        query.emplace_back(name, value);
    auto [url, url_err] = with_query(cfg.address, query);
    if (url_err != CURLUE_OK)
        return {
            Config{},
            x::errors::Error(
                transport::CONFIG_ERROR,
                "the URL of the server is invalid: " +
                    std::string(curl_url_strerror(url_err))
            ),
        };
    cfg.url = std::move(url);
    std::map<std::string, std::string> headers;
    for (const auto &h: server.headers)
        headers[h.name] = h.value;
    for (const auto &[name, value]: creds.headers)
        headers[name] = value;
    cfg.headers.reserve(headers.size());
    for (const auto &[name, value]: headers)
        cfg.headers.push_back(curl::header(name, value));
    return {std::move(cfg), x::errors::NIL};
}

std::pair<std::unique_ptr<transport::Transport>, x::errors::Error>
open(const Config &cfg) {
    auto [client, err] = Client::connect(cfg);
    return {std::move(client), err};
}

std::pair<Device, x::errors::Error> retrieve(
    const synnax::Synnax &client,
    const secret::Reader &reader,
    const std::string &key
) {
    const auto [server_key, parse_err] = x::uuid::UUID::parse(key);
    if (parse_err)
        return {
            Device{},
            x::errors::Error(
                x::errors::VALIDATION,
                "the WebSocket server key '" + key + "' is not a valid UUID"
            ),
        };
    auto [srv, err] = client.websocket.servers.retrieve(server_key);
    if (err) return {Device{}, err};
    if (const auto cfg_err = read_connection(srv, reader).second)
        return {Device{}, cfg_err};
    Device dev{.key = srv.key.to_string(), .name = srv.name, .rack = srv.rack};
    dev.props = std::move(srv);
    return {std::move(dev), x::errors::NIL};
}

transport::Report report_status(std::shared_ptr<task::Context> ctx, const Device &dev) {
    const auto [key, parse_err] = x::uuid::UUID::parse(dev.key);
    if (parse_err)
        throw std::invalid_argument(
            "the key of WebSocket server '" + dev.name + "' is not a UUID: " + dev.key
        );
    return [ctx = std::move(ctx),
            key](const transport::Reach reach, const x::errors::Error &err) {
        bus::set_reach_status(
            *ctx,
            server::Status{
                .details =
                    {.server = key, .connected = reach == transport::Reach::REACHED},
                .owner = server::resource_id(key),
            },
            reach,
            err
        );
    };
}

namespace {
/// @brief connects to server once and closes the connection. A connection of a task
/// with the same settings passes with no other, because some servers accept only one.
x::errors::Error test(
    transport::Connections &connections,
    const secret::Reader &reader,
    const server::Server &server,
    const std::optional<synnax::secret::Grant> &grant
) {
    if (!grant.has_value() && curl::sends_secrets(server.auth, server.transport))
        return x::errors::Error(
            transport::CONFIG_ERROR,
            "The command sends a server with a secret or a client certificate, so it "
            "must carry a grant."
        );
    if (connections.open_settings(server.key.to_string()) ==
        connection_settings(server))
        return x::errors::NIL;
    const auto [cfg, err] = read_connection(server, reader, grant);
    if (err) return err;
    return open(cfg).second;
}
}

std::unique_ptr<task::Factory>
create_factory(const std::shared_ptr<secret::Reader> &reader) {
    auto connections = std::make_shared<transport::Connections>();
    return std::make_unique<bus::Factory<
        synnax::websocket::ReadConfig,
        synnax::websocket::WriteConfig,
        server::Server>>(bus::FactoryConfig<server::Server>{
        .name = INTEGRATION_NAME,
        .read_type = READ_TASK_TYPE,
        .write_type = WRITE_TASK_TYPE,
        .kind = "WebSocket",
        .connect =
            [connections, reader](
                const std::shared_ptr<task::Context> &,
                const Device &dev,
                const transport::Report &report
            ) -> std::pair<std::shared_ptr<transport::Connection>, x::errors::Error> {
            auto [cfg, err] = read_connection(dev.props, *reader);
            if (err) return {nullptr, err};
            return connections->acquire(
                dev.key,
                connection_settings(dev.props),
                {.open = [cfg = std::move(cfg)] { return open(cfg); }, .report = report}
            );
        },
        .retrieve =
            [reader](const synnax::Synnax &client, const std::string &key) {
                return retrieve(client, *reader, key);
            },
        .report_status = report_status,
        .datagram = true,
        .scan =
            bus::Scan{
                .type = SCAN_TASK_TYPE,
                .name = SCAN_TASK_NAME,
                .commands =
                    {
                        {bus::TEST_CONNECTION_CMD_TYPE,
                         bus::test_connection<server::Server>(
                             [connections, reader](
                                 const server::Server &server,
                                 const std::optional<synnax::secret::Grant> &grant
                             ) { return test(*connections, *reader, server, grant); }
                         )},
                    },
                .reader = reader,
            },
    });
}
}
