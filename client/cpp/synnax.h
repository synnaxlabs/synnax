// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <algorithm>
#include <chrono>
#include <cstdint>
#include <limits>
#include <memory>
#include <optional>
#include <string>
#include <thread>
#include <utility>
#include <vector>

#include "absl/log/log.h"

#include "client/cpp/arc/arc.h"
#include "client/cpp/auth/session/session.h"
#include "client/cpp/can/client.h"
#include "client/cpp/certificate/certificate.h"
#include "client/cpp/channel/channel.h"
#include "client/cpp/connection/checker.h"
#include "client/cpp/control/control.h"
#include "client/cpp/enumeration/enumeration.h"
#include "client/cpp/ethercat/client.h"
#include "client/cpp/framer/framer.h"
#include "client/cpp/http/client.h"
#include "client/cpp/icd/icd.h"
#include "client/cpp/labjack/client.h"
#include "client/cpp/logix/client.h"
#include "client/cpp/modbus/client.h"
#include "client/cpp/ni/client.h"
#include "client/cpp/opcua/client.h"
#include "client/cpp/rack/rack.h"
#include "client/cpp/ranger/ranger.h"
#include "client/cpp/scale/scale.h"
#include "client/cpp/secret/secret.h"
#include "client/cpp/serial/client.h"
#include "client/cpp/status/status.h"
#include "client/cpp/tcp/client.h"
#include "client/cpp/transport.h"
#include "client/cpp/udp/client.h"
#include "client/cpp/version/version.h"
#include "client/cpp/websocket/client.h"
#include "freighter/cpp/freighter.h"
#include "freighter/cpp/grpc/keepalive.h"
#include "x/cpp/env/env.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/log/log.h"

namespace synnax {
///// @brief Internal namespace. Do not use.
namespace details {
/// @brief Does a best effort check to ensure the machine is little endian, and warns
/// the user if it is not.
inline void check_little_endian() {
    int num = 1;
    if (*reinterpret_cast<char *>(&num) == 1) return;
    LOG(WARNING) << "Detected big endian system, which Synnax does not support. This "
                    "may silently corrupt telemetry."
                 << std::endl;
}
}

/// @brief reads the CA certificate path from SYNNAX_CLIENT_CA_CERT. Only when it is
/// unset or empty, reads the deprecated SYNNAX_CA_CERT and logs a warning once per
/// process. A Core also reads SYNNAX_CA_CERT as its --ca-cert.
/// @returns the path, or an empty string when neither variable is set.
inline std::string env_ca_cert() {
    x::env::Parser client_env("SYNNAX_CLIENT");
    if (auto ca_cert = client_env.field("ca_cert", std::string()); !ca_cert.empty())
        return ca_cert;
    x::env::Parser deprecated_env("SYNNAX");
    auto deprecated = deprecated_env.field("ca_cert", std::string());
    if (!deprecated.empty())
        LOG_FIRST_N(WARNING, 1)
            << "SYNNAX_CA_CERT is deprecated. Use SYNNAX_CLIENT_CA_CERT, or "
               "SYNNAX_DRIVER_CA_CERT for the Driver";
    return deprecated;
}

/// @brief reads SYNNAX_CLIENT_INSECURE.
/// @returns the value, or nullopt when it is unset or empty, and an error when it is
/// not a boolean.
inline std::pair<std::optional<bool>, x::errors::Error> env_insecure() {
    x::env::Parser env("SYNNAX_CLIENT");
    const auto insecure = env.field("insecure", std::optional<bool>());
    return {insecure, env.error()};
}

/// @brief how a client secures its connection to a Core.
struct TLS {
    /// @brief whether the client connects with TLS.
    bool enabled = true;
    /// @brief the path to a PEM file that verifies the Core's certificate. Empty for
    /// the default trust anchors.
    std::string ca_cert;
};

/// @brief Configuration for opening a Synnax client.
/// @see Synnax
struct Config {
    /// @brief the host of a Core to connect to.
    std::string host = "localhost";
    /// @brief the port for the specified host.
    std::uint16_t port = 9090;
    /// @brief the username to use when authenticating with the Core.
    std::string username = "synnax";
    /// @brief the password to use when authenticating with the Core. Required without
    /// an api_key.
    std::string password;
    /// @brief whether to connect without TLS, as to a Core that runs with --insecure.
    /// When unset, the client uses TLS. See tls.
    std::optional<bool> insecure;
    /// @brief the path to a PEM file of CA certificates that sign the Core's
    /// certificate. When both it and insecure are unset, the Synnax constructor reads
    /// SYNNAX_CLIENT_INSECURE and SYNNAX_CLIENT_CA_CERT. See tls.
    std::string ca_cert;
    /// @brief sets the clock skew threshold at which a warning will be logged. A slow
    /// connection raises it by half the round trip.
    x::telem::TimeSpan clock_skew_threshold = x::telem::SECOND * 1;
    /// @brief the most times to retry a request that fails to reach the Core. The
    /// client retries only a request that the Core lists as safe to send again, so it
    /// retries no request before the Core first answers a check.
    std::uint32_t max_retries = 3;
    /// @brief an API key to log in with. When set, the username and password are
    /// ignored.
    std::string api_key;
    /// @brief how the client finds a Core that stops answering while calls run.
    freighter::grpc::Keepalive keepalive;
    /// @brief ends the calls and streams of the client from another thread, except
    /// those given a canceler of their own. This includes the login, the logout, and
    /// the connectivity check. They then return x::errors::CANCELLED. Null means that
    /// nothing ends them.
    std::shared_ptr<freighter::Canceler> canceler;

    /// @brief overrides each field that parser sets. insecure and ca_cert are a pair:
    /// a parser that sets either one replaces both. The parser can give the deprecated
    /// secure, the inverse of insecure, in place of insecure. It adds a field error
    /// when it gives both and they disagree.
    template<typename ParserT>
    void override(ParserT &parser) {
        this->host = parser.field("host", this->host);
        this->port = parser.field("port", this->port);
        this->username = parser.field("username", this->username);
        this->password = parser.field("password", this->password);
        auto insecure = parser.field("insecure", std::optional<bool>());
        if (const auto secure = parser.field("secure", std::optional<bool>())) {
            LOG_FIRST_N(WARNING, 1)
                << "secure is deprecated and stops working in Synnax 0.64. Use "
                   "insecure, which means the inverse";
            if (insecure.has_value() && *insecure == *secure)
                parser.field_err(
                    "insecure",
                    "insecure and the deprecated secure disagree. Give only insecure"
                );
            insecure = !*secure;
        }
        const auto ca_cert = parser.field("ca_cert", std::string());
        if (insecure.has_value() || !ca_cert.empty()) {
            this->insecure = insecure;
            this->ca_cert = ca_cert;
        }
        this->clock_skew_threshold = x::telem::span_field(
            parser,
            "clock_skew_threshold",
            this->clock_skew_threshold,
            x::telem::NANOSECOND
        );
        this->max_retries = parser.field("max_retries", this->max_retries);
        this->api_key = parser.field("api_key", this->api_key);
    }

    friend std::ostream &operator<<(std::ostream &os, const Config &cfg) {
        os << x::log::SHALE() << "  " << "cluster address" << x::log::RESET() << ": "
           << cfg.address() << "\n"
           << "  " << x::log::SHALE() << "username" << x::log::RESET() << ": "
           << cfg.username << "\n"
           << "  " << x::log::SHALE() << "password" << x::log::RESET() << ": "
           << x::log::sensitive_string(cfg.password) << "\n"
           << "  " << x::log::SHALE() << "api key" << x::log::RESET() << ": "
           << x::log::sensitive_string(cfg.api_key) << "\n"
           << "  " << x::log::SHALE() << "insecure" << x::log::RESET() << ": "
           << (cfg.insecure.has_value() ? x::log::bool_to_str(*cfg.insecure) : "unset");
        if (!cfg.ca_cert.empty())
            os << "\n  " << x::log::SHALE() << "ca cert" << x::log::RESET() << ": "
               << cfg.ca_cert;
        return os;
    }

    /// @brief returns the address of the Core in the form "host:port".
    [[nodiscard]]
    std::string address() const {
        return this->host + ":" + std::to_string(this->port);
    }

    /// @brief applies env_insecure and env_ca_cert as the lowest source of the
    /// insecure and ca_cert pair: it reads the environment only when neither field is
    /// set. With SYNNAX_CLIENT_INSECURE true, it ignores the deprecated SYNNAX_CA_CERT,
    /// which a Core also reads.
    /// @returns an error when SYNNAX_CLIENT_INSECURE is not a boolean.
    x::errors::Error override_tls_default() {
        if (this->insecure.has_value() || !this->ca_cert.empty()) return x::errors::NIL;
        const auto [insecure, err] = env_insecure();
        if (err) return err;
        this->insecure = insecure;
        if (insecure == true)
            this->ca_cert = x::env::Parser("SYNNAX_CLIENT")
                                .field("ca_cert", std::string());
        else
            this->ca_cert = env_ca_cert();
        return x::errors::NIL;
    }

    /// @brief resolves how the client secures its connection. The client uses TLS
    /// unless insecure is true.
    /// @returns the TLS settings, or a validation error when insecure is true and a CA
    /// certificate is set.
    [[nodiscard]] std::pair<TLS, x::errors::Error> tls() const {
        const bool enabled = !this->insecure.value_or(false);
        if (this->ca_cert.empty()) return {TLS{.enabled = enabled}, x::errors::NIL};
        if (!enabled)
            return {
                TLS{},
                x::errors::Error(
                    x::errors::VALIDATION,
                    "insecure is true, but the CA certificate " + this->ca_cert +
                        " is set. Set insecure to false, or remove the CA certificate"
                )
            };
        return {TLS{.ca_cert = this->ca_cert}, x::errors::NIL};
    }

    /// @brief checks that the configuration can log in.
    /// @returns a validation error when it has neither an API key nor a password.
    [[nodiscard]] x::errors::Error check_credentials() const {
        if (!this->api_key.empty() || !this->password.empty()) return x::errors::NIL;
        return x::errors::Error(
            x::errors::VALIDATION,
            "No credentials were given. Give an API key or a username and password."
        );
    }

    [[nodiscard]] x::json::json to_json() const {
        x::json::json j = {
            {"host", this->host},
            {"port", this->port},
            {"username", this->username},
            {"password", this->password},
            {"ca_cert", this->ca_cert},
            {"clock_skew_threshold", this->clock_skew_threshold.nanoseconds()},
            {"max_retries", this->max_retries},
            {"api_key", this->api_key}
        };
        if (this->insecure.has_value()) j["insecure"] = *this->insecure;
        return j;
    }
};

namespace details {
/// @brief returns the connection pool for cfg, with SYNNAX_CLIENT_INSECURE and
/// SYNNAX_CLIENT_CA_CERT applied as the lowest source of the TLS pair. A pool for an
/// invalid TLS configuration fails every call with the reason.
std::shared_ptr<freighter::grpc::Pool> new_pool(Config cfg);

/// @brief returns the auth middleware that logs in to the Core with the credentials in
/// cfg, using the session and API key transports of t. Without credentials in cfg, each
/// login fails with a validation error and sends nothing to the Core.
std::shared_ptr<auth::Middleware> new_auth(Transport &t, const Config &cfg);

/// @brief names the cause and the fix in each freighter::NO_TLS error of a call to the
/// Core at address.
class NoTLSMiddleware final : public freighter::Middleware {
    std::string address;

public:
    explicit NoTLSMiddleware(std::string address): address(std::move(address)) {}

    std::pair<freighter::Context, x::errors::Error>
    operator()(freighter::Context context, freighter::Next &next) override {
        auto [res, err] = next(context);
        if (err.matches(freighter::NO_TLS))
            err = x::errors::Error(
                freighter::NO_TLS,
                "The Core at " + this->address +
                    " does not use TLS. If it runs with --insecure, set insecure to "
                    "true or SYNNAX_CLIENT_INSECURE=true."
            );
        return {res, err};
    }
};
}

/// @brief returns the backoff of a request that the Core may have received and can
/// safely replay, with at most max_retries replays.
inline x::breaker::Config replay_breaker(const std::uint32_t max_retries) {
    // A larger value would wrap to a negative count.
    constexpr std::uint32_t largest = std::numeric_limits<int>::max();
    return {
        .name = "synnax.replay",
        .base_interval = 100 * x::telem::MILLISECOND,
        .max_retries = static_cast<int>(std::min(max_retries, largest)),
        .scale = 2,
        .max_interval = x::telem::SECOND,
    };
}

/// @brief Client to perform operations against a Synnax Core.
class Synnax {
    /// @brief the version of this client and the last version the Core reported.
    std::shared_ptr<connection::Versions> versions;
    details::Transport t;
    /// @brief the routes that the Core can safely replay, by its last answered check.
    std::shared_ptr<connection::Replayable> replayable;
    /// @brief true when auth belongs to another client, which ends the session.
    bool shares_login;

public:
    /// @brief Client for creating and retrieving channels from the Core.
    channel::Client channels;
    std::shared_ptr<auth::Middleware> auth;
    /// @brief Client for creating, listing, and deleting API keys.
    auth::apikey::Client api_keys;
    /// @brief Client for ending sessions.
    auth::session::Client sessions;
    /// @brief Connectivity checker that polls the Core for health and clock skew.
    std::shared_ptr<connection::Checker> connectivity;
    /// @brief Client for creating, retrieving, and performing operations on ranges from
    /// the Core.
    ranger::Client ranges;
    task::Client tasks;
    /// @brief Client for reading and writing telemetry to the Core.
    framer::Client telem;
    /// @brief Client for managing racks.
    rack::Client racks;
    /// @brief Clients for managing LabJack devices.
    ::synnax::labjack::Client labjack;
    /// @brief Clients for managing NI devices and chassis.
    ::synnax::ni::Client ni;
    /// @brief Clients for managing EtherCAT masters and slaves.
    ::synnax::ethercat::Client ethercat;
    /// @brief Clients for managing OPC UA servers.
    ::synnax::opcua::Client opcua;
    /// @brief Clients for managing HTTP servers.
    ::synnax::http::Client http;
    /// @brief Clients for managing Logix controllers.
    ::synnax::logix::Client logix;
    /// @brief Clients for managing Modbus servers.
    ::synnax::modbus::Client modbus;
    /// @brief Clients for managing TCP servers.
    ::synnax::tcp::Client tcp;
    /// @brief Clients for managing serial ports.
    ::synnax::serial::Client serial;
    /// @brief Clients for managing CAN buses.
    ::synnax::can::Client can;
    /// @brief Clients for managing UDP sockets.
    ::synnax::udp::Client udp;
    /// @brief Clients for managing WebSocket servers.
    ::synnax::websocket::Client websocket;
    /// @brief Client for managing statuses.
    status::Client statuses;
    /// @brief Client for reading secrets.
    secret::Client secrets;
    /// @brief Client for reading and writing certificates.
    certificate::Client certificates;
    /// @brief Client for managing Arc automation programs.
    arc::Client arcs;
    /// @brief Client for reading the control state of channels.
    control::Client control;
    /// @brief Client for creating and retrieving ICDs.
    icd::Client icds;
    /// @brief Client for retrieving enumerations.
    enumeration::Client enumerations;
    /// @brief Client for retrieving scales.
    scale::Client scales;

    /// @brief constructs the Synnax client from the provided configuration. When cfg
    /// sets neither insecure nor ca_cert, the client reads them from
    /// SYNNAX_CLIENT_INSECURE and SYNNAX_CLIENT_CA_CERT. A client without credentials
    /// can only check connectivity: each other call fails with a validation error.
    /// @param middleware runs, in order, before authentication on each call except
    /// login, logout, API key rotation, and the connectivity check.
    /// @param login the auth of another client to the same Core, whose session and
    /// credentials this client shares. This client then ignores the credentials in cfg
    /// and leaves the session open when it closes. Null logs in with cfg.
    explicit Synnax(
        const Config &cfg,
        const std::vector<std::shared_ptr<freighter::Middleware>> &middleware = {},
        const std::shared_ptr<auth::Middleware> &login = nullptr
    ):
        versions(std::make_shared<connection::Versions>(synnax::version::get())),
        t(cfg.port, cfg.host, details::new_pool(cfg), this->versions),
        replayable([&] {
            const auto no_tls = std::make_shared<details::NoTLSMiddleware>(
                cfg.address()
            );
            this->t.use(no_tls);
            this->t.auth_session_create->use(no_tls);
            this->t.auth_api_key_rotate->use(no_tls);
            this->t.connectivity_check->use(no_tls);
            auto r = std::make_shared<connection::Replayable>();
            this->t.use(
                std::make_shared<connection::ReplayMiddleware>(
                    r,
                    replay_breaker(cfg.max_retries),
                    [](const x::telem::TimeSpan span) {
                        std::this_thread::sleep_for(
                            std::chrono::nanoseconds(span.nanoseconds())
                        );
                    }
                )
            );
            return r;
        }()),
        shares_login(login != nullptr),
        channels(this->t.chan_retrieve, this->t.chan_create),
        auth([&]() -> std::shared_ptr<auth::Middleware> {
            for (const auto &m: middleware)
                this->t.use(m);
            if (login != nullptr) {
                this->t.use(login);
                return login;
            }
            auto mw = details::new_auth(this->t, cfg);
            this->t.use(mw);
            return mw;
        }()),
        api_keys(
            std::move(this->t.auth_api_key_create),
            std::move(this->t.auth_api_key_retrieve),
            std::move(this->t.auth_api_key_delete)
        ),
        sessions(std::move(this->t.auth_sessions_delete)),
        connectivity(
            std::make_shared<connection::Checker>(
                std::move(this->t.connectivity_check),
                30 * x::telem::SECOND,
                this->versions,
                cfg.host,
                cfg.clock_skew_threshold,
                this->replayable
            )
        ),
        ranges(
            std::move(this->t.range_retrieve),
            std::move(this->t.range_create),
            std::move(this->t.range_dispatch)
        ),
        tasks(
            this->t.task_create,
            this->t.task_retrieve,
            this->t.task_delete,
            this->t.task_dispatch,
            this->t.task_tare
        ),
        telem(
            std::move(this->t.frame_stream),
            std::move(this->t.frame_write),
            std::move(this->t.frame_iterate),
            channel::Client(this->t.chan_retrieve, this->t.chan_create),
            this->versions
        ),
        racks(
            std::move(this->t.rack_create_client),
            std::move(this->t.rack_retrieve),
            std::move(this->t.rack_delete),
            std::move(this->t.rack_dispatch),
            std::move(this->t.rack_write_log),
            std::move(this->t.rack_check_update),
            this->tasks
        ),
        labjack{
            .devices = ::synnax::labjack::device::Client(
                std::move(this->t.labjack_device_create),
                std::move(this->t.labjack_device_retrieve),
                std::move(this->t.labjack_device_dispatch),
                std::move(this->t.labjack_device_delete)
            ),
        },
        ni{
            .devices = ::synnax::ni::device::Client(
                std::move(this->t.ni_device_create),
                std::move(this->t.ni_device_retrieve),
                std::move(this->t.ni_device_dispatch),
                std::move(this->t.ni_device_delete)
            ),
            .chassis = ::synnax::ni::chassis::Client(
                std::move(this->t.ni_chassis_create),
                std::move(this->t.ni_chassis_retrieve),
                std::move(this->t.ni_chassis_dispatch),
                std::move(this->t.ni_chassis_delete)
            ),
        },
        ethercat{
            .masters = ::synnax::ethercat::master::Client(
                std::move(this->t.ethercat_master_create),
                std::move(this->t.ethercat_master_retrieve),
                std::move(this->t.ethercat_master_dispatch),
                std::move(this->t.ethercat_master_delete)
            ),
            .slaves = ::synnax::ethercat::slave::Client(
                std::move(this->t.ethercat_slave_create),
                std::move(this->t.ethercat_slave_retrieve),
                std::move(this->t.ethercat_slave_dispatch),
                std::move(this->t.ethercat_slave_delete)
            ),
        },
        opcua{
            .servers = ::synnax::opcua::server::Client(
                std::move(this->t.opcua_server_create),
                std::move(this->t.opcua_server_retrieve),
                std::move(this->t.opcua_server_dispatch),
                std::move(this->t.opcua_server_delete)
            ),
        },
        http{
            .servers = ::synnax::http::server::Client(
                std::move(this->t.http_server_create),
                std::move(this->t.http_server_retrieve)
            ),
        },
        logix{
            .controllers = ::synnax::logix::controller::Client(
                std::move(this->t.logix_controller_create),
                std::move(this->t.logix_controller_retrieve)
            ),
        },
        modbus{
            .servers = ::synnax::modbus::server::Client(
                std::move(this->t.modbus_server_create),
                std::move(this->t.modbus_server_retrieve)
            ),
        },
        tcp{
            .servers = ::synnax::tcp::server::Client(
                std::move(this->t.tcp_server_create),
                std::move(this->t.tcp_server_retrieve)
            ),
        },
        serial{
            .ports = ::synnax::serial::port::Client(
                std::move(this->t.serial_port_create),
                std::move(this->t.serial_port_retrieve)
            ),
        },
        can{
            .buses = ::synnax::can::bus::Client(
                std::move(this->t.can_bus_create),
                std::move(this->t.can_bus_retrieve)
            ),
        },
        udp{
            .sockets = ::synnax::udp::socket::Client(
                std::move(this->t.udp_socket_create),
                std::move(this->t.udp_socket_retrieve)
            ),
        },
        websocket{
            .servers = ::synnax::websocket::server::Client(
                std::move(this->t.websocket_server_create),
                std::move(this->t.websocket_server_retrieve)
            ),
        },
        statuses(
            this->t.status_retrieve,
            this->t.status_set,
            this->t.status_delete,
            this->t.status_set_by_key_or_name
        ),
        secrets(this->t.secret_retrieve, this->t.secret_resolve),
        certificates(
            this->t.certificate_retrieve,
            this->t.certificate_create,
            this->t.certificate_refresh,
            this->t.certificate_dispatch,
            this->t.certificate_delete
        ),
        arcs(this->t.arc_retrieve, this->t.arc_create, this->t.arc_calculations),
        control(this->t.control_retrieve),
        icds(this->t.icd_create, this->t.icd_retrieve, this->t.icd_shapes),
        enumerations(this->t.enumeration_retrieve),
        scales(this->t.scale_retrieve) {
        details::check_little_endian();
    }

    Synnax(Synnax &&) = default;
    Synnax &operator=(Synnax &&) = default;

    ~Synnax() {
        if (this->connectivity) this->connectivity->stop();
        // The destructor is the client's close, so the session ends here. It cannot
        // report a failure, and a session it cannot reach idles out on its own.
        if (this->auth && !this->shares_login) this->auth->log_out();
    }
};
}
