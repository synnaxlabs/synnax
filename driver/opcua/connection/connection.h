// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <chrono>
#include <condition_variable>
#include <functional>
#include <memory>
#include <mutex>
#include <optional>
#include <string>
#include <thread>
#include <unordered_map>
#include <utility>
#include <vector>

#include "open62541/client.h"

#include "client/cpp/opcua/server/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/telem/mono_clock.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/uuid/uuid.h"
#include "x/cpp/x509/x509.h"

#include "driver/opcua/certificate/certificate.h"
#include "driver/opcua/certificate/store.h"
#include "driver/opcua/types/types.h"
#include "driver/secret/secret.h"

namespace driver::opcua::connection {
/// @brief how often a task tries again to read what failed while its connection stays
/// up, since a server can add nodes and types while it runs.
inline constexpr auto RETRY_INTERVAL = 10 * x::telem::SECOND;

/// @brief the most children that one browse lists, across all of its nodes, so that a
/// server cannot fill the memory of the Driver.
constexpr size_t MAX_CHILDREN = 10000;

/// @brief the configuration for an OPC UA connection.
struct Config {
    /// @brief the endpoint of the OPC UA server.
    std::string endpoint;
    /// @brief the username to use for authentication. Optional.
    std::string username;
    /// @brief the key of the secret that holds the password. Nil for no password.
    x::uuid::UUID password_secret;
    /// @brief the password to use for authentication, which read_password fills in
    /// from password_secret. Optional.
    std::string password;
    /// @brief the security mode.
    std::string security_mode = "None";
    /// @brief the security policy.
    std::string security_policy = "None";
    /// @brief the key of the certificate that the client presents. Nil selects the
    /// Driver certificate.
    x::uuid::UUID client_certificate_item;
    /// @brief the certificate and private key of client_certificate_item, which
    /// read_certificates fills in.
    std::optional<certificate::Identity> client_identity;
    /// @brief the key of the trusted server certificate. Nil trusts no certificate,
    /// unless the connection trusts the first one it receives.
    x::uuid::UUID server_certificate_item;
    /// @brief the trusted server certificate, which read_certificates fills in from
    /// server_certificate_item.
    std::optional<x::x509::Certificate> server_certificate;
    /// @brief whether the Driver pinned the server certificate itself and no person has
    /// confirmed it.
    bool server_certificate_unconfirmed = false;
    /// @brief whether the connection accepts any server certificate.
    bool certificate_validation_disabled = false;
    /// @brief the key of the user certificate to log in with. Nil for no certificate
    /// login.
    x::uuid::UUID login_certificate_item;
    /// @brief the certificate and private key of login_certificate_item, which
    /// read_certificates fills in.
    std::optional<certificate::Identity> login_identity;
    /// @brief the SecureChannel lifetime in milliseconds. 0 selects 10 minutes.
    uint32_t secure_channel_lifetime_ms = 0;
    /// @brief the Session timeout in milliseconds. 0 selects 20 minutes.
    uint32_t session_timeout_ms = 0;
    /// @brief the timeout of each request and connection attempt in milliseconds. 0
    /// selects 5 seconds.
    uint32_t client_timeout_ms = 0;
    /// @brief how long a read node command may run, from receipt, before it fails.
    x::telem::TimeSpan read_node_timeout = ::synnax::opcua::server::Connection{}
                                               .read_node_timeout;

    Config() = default;

    explicit Config(x::json::Parser parser):
        endpoint(parser.field<std::string>("endpoint")),
        username(parser.field<std::string>("username", "")),
        security_mode(parser.field<std::string>("security_mode", "None")),
        security_policy(parser.field<std::string>("security_policy", "None")),
        certificate_validation_disabled(
            parser.field<bool>("certificate_validation_disabled", false)
        ),
        secure_channel_lifetime_ms(
            parser.field<uint32_t>("secure_channel_lifetime_ms", 0)
        ),
        session_timeout_ms(parser.field<uint32_t>("session_timeout_ms", 0)),
        client_timeout_ms(parser.field<uint32_t>("client_timeout_ms", 0)) {
        this->read_node_timeout = parser.field<x::telem::TimeSpan>(
            "read_node_timeout",
            this->read_node_timeout
        );
        if (this->read_node_timeout <= x::telem::TimeSpan{})
            parser.field_err("read_node_timeout", "must be greater than zero");
        this->password_secret = parse_item(parser, "password", "secret");
        this->client_certificate_item = parse_item(
            parser,
            "client_certificate",
            "certificate"
        );
        this->server_certificate_item = parse_item(
            parser,
            "server_certificate",
            "certificate"
        );
    }

    /// @returns true if the connection signs or encrypts its messages.
    [[nodiscard]] bool secured() const { return this->security_policy != "None"; }

    /// @returns true if the connection presents its own client certificate instead
    /// of the Driver certificate. An unsecured connection presents no certificate.
    [[nodiscard]] bool uses_client_certificate() const {
        return this->secured() && !this->client_certificate_item.is_nil();
    }

private:
    /// @returns the key in the field, or nil when the field is empty.
    static x::uuid::UUID parse_item(
        x::json::Parser &parser,
        const std::string &field,
        const std::string &item
    ) {
        const auto value = parser.field<std::string>(field, "");
        if (value.empty()) return {};
        auto [key, err] = x::uuid::UUID::parse(value);
        if (err) parser.field_err(field, "must be the key of a " + item);
        return key;
    }
};

/// @brief reads the password of cfg from the secret that it names, when it names one.
/// @param grant a spent grant, as for secret::Reader::read.
/// @returns the error of the read.
[[nodiscard]] x::errors::Error read_password(
    Config &cfg,
    const secret::Reader &reader,
    const std::optional<synnax::secret::Grant> &grant = std::nullopt
);

/// @brief reads the client, login, and server certificates of cfg from the items that
/// it names, when it names them. It reads no private key of the server certificate.
/// @param grant a spent grant, as for secret::Reader::read_certificate. It applies to
/// the client and login certificates only, since the server certificate is public.
/// @returns errors::CLIENT_CERTIFICATE_INVALID or errors::LOGIN_CERTIFICATE_INVALID if
/// the client or login certificate cannot be parsed, has no private key, or its key
/// does not match it, or the error of a read.
[[nodiscard]] x::errors::Error read_certificates(
    Config &cfg,
    const secret::Reader &reader,
    const std::optional<synnax::secret::Grant> &grant = std::nullopt
);

/// @brief the security inputs of a connection that do not come from its Config.
struct Security {
    /// @brief the certificate and private key that the client presents. Required
    /// when the connection is secured.
    std::optional<certificate::Identity> identity;
    /// @brief whether a Config with no server certificate trusts the first one that
    /// the server presents. When false, such a connection rejects every server
    /// certificate.
    bool first_certificate_trusted = false;
    /// @brief returns the time to check the server certificate's validity against.
    x::telem::NowFunc now = x::telem::Timestamp::now;
};

/// @brief resolves the client identity for the configuration: the identity that
/// read_certificates read, or the current Driver certificate. Leaves the identity
/// empty for an unsecured configuration.
/// @returns errors::CLIENT_CERTIFICATE_INVALID if the configuration names a client
/// certificate that read_certificates did not read, or
/// errors::DRIVER_CERTIFICATE_FAILED if the Driver certificate cannot be loaded.
std::pair<Security, x::errors::Error>
resolve_security(const Config &cfg, certificate::Store &store);

/// @brief connects a new client to the server.
/// @returns the client even on failure, so that server_certificate can read the
/// certificate that the server presented. On failure, the error is
/// errors::SERVER_CERTIFICATE_UNTRUSTED or errors::SERVER_CERTIFICATE_TIME_INVALID if
/// the client rejected the server certificate, or errors::CLIENT_CERTIFICATE_REJECTED
/// if the server rejected the client certificate.
std::pair<std::shared_ptr<UA_Client>, x::errors::Error>
connect(const Config &cfg, const Security &sec, std::string log_prefix);

/// @brief a way that a server accepts connections.
struct Endpoint {
    /// @brief the URL of the endpoint.
    std::string url;
    /// @brief None, Sign, or SignAndEncrypt.
    std::string security_mode;
    /// @brief the name of the security policy, such as Basic256Sha256.
    std::string security_policy;
    /// @brief the ways a user can log in: anonymous, username, certificate, or
    /// issued_token.
    std::vector<std::string> user_token_types;
    /// @brief how secure the server rates the endpoint. Higher is more secure.
    uint8_t security_level = 0;

    /// @returns the endpoint as JSON.
    [[nodiscard]] x::json::json to_json() const;
};

/// @brief asks the server at cfg.endpoint for its endpoints. Opens a channel with no
/// security and no Session, and closes it before it returns.
/// @returns the error that errors::parse_connect gives if the request fails.
std::pair<std::vector<Endpoint>, x::errors::Error> endpoints(const Config &cfg);

/// @brief closes the client's channel and connects it again with the security it was
/// created with. The server activates the client's Session again, or the client creates
/// a new one if the server dropped it.
x::errors::Error
reconnect(const std::shared_ptr<UA_Client> &client, const std::string &endpoint);

/// @returns errors::NO_CONNECTION if the client has no open channel or no active
/// Session. Check it before each service call: a call on a lost connection connects
/// again by itself, outside the Pool's breaker.
x::errors::Error lost(UA_Client *client);

/// @returns the certificate that the server presented on the client's last
/// connection attempt, or nothing if the connection is not secured.
std::optional<x::x509::Certificate> server_certificate(UA_Client *client);

/// @returns the server certificate that the client trusts: the configured one, or the
/// first one the server presented. Nothing if the client trusts any certificate.
std::optional<x::x509::Certificate> trusted_certificate(UA_Client *client);

/// @brief what the Driver knows about a server, which it reads at the start of each
/// Session. A server can enforce a lower limit than it reports, so the Driver lowers a
/// limit when the server refuses a request as too large. The connection and its pool
/// entry share one Server, which only the user of the connection reads or changes.
struct Server {
    /// @brief the namespace URIs of the server, by index.
    std::vector<std::string> namespaces;
    /// @brief the most nodes that one Read request can name. 0 means no known limit.
    uint32_t max_nodes_per_read = 0;
    /// @brief the most nodes that one Write request can name. 0 means no known limit.
    uint32_t max_nodes_per_write = 0;
    /// @brief the most nodes that one Browse or BrowseNext request can name. 0 means no
    /// known limit.
    uint32_t max_nodes_per_browse = 0;
};

class Pool {
public:
    class Connection {
    public:
        Connection(
            std::shared_ptr<UA_Client> client,
            Pool *pool,
            std::string key,
            std::shared_ptr<Server> server = nullptr
        ):
            client(std::move(client)),
            pool(pool),
            key(std::move(key)),
            server_info(std::move(server)) {}

        ~Connection() {
            if (this->pool && this->client) {
                this->pool->release(this->key, this->client);
            }
        }

        Connection(const Connection &) = delete;
        Connection &operator=(const Connection &) = delete;

        Connection(Connection &&other) noexcept:
            client(std::move(other.client)),
            pool(other.pool),
            key(std::move(other.key)),
            server_info(std::move(other.server_info)) {
            other.pool = nullptr;
        }

        Connection &operator=(Connection &&other) noexcept {
            if (this != &other) {
                if (this->pool && this->client) {
                    this->pool->release(this->key, this->client);
                }
                this->client = std::move(other.client);
                this->pool = other.pool;
                this->key = std::move(other.key);
                server_info = std::move(other.server_info);
                other.pool = nullptr;
            }
            return *this;
        }

        [[nodiscard]] UA_Client *get() const { return this->client.get(); }
        [[nodiscard]] std::shared_ptr<UA_Client> shared() const { return this->client; }
        explicit operator bool() const { return this->client != nullptr; }

        /// @returns what the Driver learned about the server since the client last
        /// connected. Requires a connection from Pool::acquire, as do read and write.
        [[nodiscard]] const Server &server() const { return *server_info; }

        /// @brief reads the attributes that req names, in as many requests as the
        /// server's limit needs. Sends no request once deadline passes, so a request
        /// sent before it can still run for the client timeout. When the server refuses
        /// a request as too large, lowers the limit in server() and sends smaller
        /// requests, or stops when stops_when_refused is set.
        /// @returns errors::NO_CONNECTION without sending req when the connection is
        /// lost, errors::DEADLINE_EXCEEDED when deadline stops the read, the error of
        /// the service result, or errors::CRITICAL when the server returns a result
        /// count that does not match req.
        [[nodiscard]] std::pair<types::ReadResponse, x::errors::Error> read(
            const UA_ReadRequest &req,
            std::chrono::steady_clock::time_point deadline =
                std::chrono::steady_clock::time_point::max(),
            bool stops_when_refused = false
        ) const;

        /// @brief writes the values in req, in as many requests as the server's limit
        /// needs.
        /// @returns errors::NO_CONNECTION without sending req when the connection is
        /// lost, the error of the service result, or errors::CRITICAL when the server
        /// returns a result count that does not match req.
        [[nodiscard]] std::pair<types::WriteResponse, x::errors::Error>
        write(const UA_WriteRequest &req) const;

        /// @brief finds the children of each node: the targets of its forward
        /// hierarchical references. Follows continuation points until the server
        /// returns every child, the browse lists MAX_CHILDREN children, or deadline
        /// passes, in as many requests as the server's limit needs. Always sends the
        /// first request. Skips a child on another server or in a namespace the server
        /// does not list.
        /// @returns one result for each node, in order, with truncated set on each
        /// result that the limit or the deadline cut short. Returns
        /// errors::NO_CONNECTION when the connection is lost, the error of a service
        /// result, or errors::CRITICAL when the server returns a result count that does
        /// not match the request, or continuation points with no children.
        [[nodiscard]] std::pair<std::vector<types::BrowseResult>, x::errors::Error>
        browse(
            const std::vector<UA_NodeId> &nodes,
            std::chrono::steady_clock::time_point deadline =
                std::chrono::steady_clock::time_point::max()
        ) const;

        /// @brief records the namespaces in value, a read of the NamespaceArray node,
        /// as those of the server, for this connection and each later one on its
        /// Session.
        /// @returns true if the namespaces changed, or errors::CRITICAL if value holds
        /// no namespace array.
        std::pair<bool, x::errors::Error> update_namespaces(const UA_DataValue &value);

    private:
        /// @brief browses count nodes in one Browse request, then follows their
        /// continuation points with BrowseNext until deadline passes. Fills count
        /// results, and takes one from room for each child that the server lists.
        [[nodiscard]] x::errors::Error browse(
            const UA_NodeId *nodes,
            size_t count,
            types::BrowseResult *results,
            size_t &room,
            std::chrono::steady_clock::time_point deadline
        ) const;

        /// @returns the error of the service result of a call. A call that fails for a
        /// lost connection closes the channel, so the next acquire connects again at
        /// once instead of probing first. Any other result records a reply.
        [[nodiscard]] x::errors::Error check(UA_StatusCode result) const;

        std::shared_ptr<UA_Client> client;
        Pool *pool;
        std::string key;
        std::shared_ptr<Server> server_info;

        friend class Pool;
    };

    /// @brief how long a Pool keeps idle connections and pauses failed attempts.
    struct Timing {
        /// @brief how long a connection stays open while no one uses it.
        std::chrono::milliseconds idle_timeout = IDLE_TIMEOUT;
        /// @brief the first pause of the attempts to a server after three failures in a
        /// row.
        std::chrono::milliseconds min_cooldown = MIN_COOLDOWN;
        /// @brief the longest pause. Each pause in a row doubles up to it.
        std::chrono::milliseconds max_cooldown = MAX_COOLDOWN;
        /// @brief the clock that times the pauses.
        std::function<std::chrono::steady_clock::time_point()>
            now = std::chrono::steady_clock::now;
    };

    /// @param store the source of the Driver certificate for secured connections.
    explicit Pool(std::shared_ptr<certificate::Store> store);
    Pool(std::shared_ptr<certificate::Store> store, Timing timing);
    /// @brief blocks while it sends CloseSession for each connection.
    ~Pool();

    Pool(const Pool &) = delete;
    Pool &operator=(const Pool &) = delete;

    /// @brief returns a connection to the server. It reuses an idle connection with the
    /// same configuration and client identity, and connects a lost one again in place,
    /// so the server keeps one Session for it.
    ///
    /// The Pool makes one connection attempt to a server at a time. After three
    /// failures in a row, it refuses attempts for a cooldown that starts at
    /// Timing::min_cooldown and doubles up to Timing::max_cooldown. A connection that
    /// no one uses for Timing::idle_timeout closes.
    ///
    /// Does not start to connect once deadline passes, and keeps a connection that
    /// opens after it. A deadline does not count as a failure.
    /// @param command_waits true when a command waits for the connection. A cooldown
    /// then refuses no attempt while the last failure is errors::NOT_OPENED, since
    /// such an attempt holds no Session on the server.
    /// @returns errors::DEADLINE_EXCEEDED when deadline stops the attempt, or
    /// errors::SERVER_CERTIFICATE_UNPINNED, without an attempt, when the secured
    /// configuration validates the server certificate and pins none.
    std::pair<Connection, x::errors::Error> acquire(
        const Config &cfg,
        const std::string &log_prefix,
        std::chrono::steady_clock::time_point deadline =
            std::chrono::steady_clock::time_point::max(),
        bool command_waits = false
    );

    /// @brief returns a connection as acquire does, except that a configuration with no
    /// server certificate trusts the first one that the server presents. Only the
    /// health check that pins that certificate calls it.
    std::pair<Connection, x::errors::Error>
    acquire_for_pin(const Config &cfg, const std::string &log_prefix);

    /// @brief connects again when the configuration now resolves to another client
    /// certificate than conn uses, such as after the Driver certificate changes. The
    /// new connection trusts only the server certificate that conn trusts.
    /// @returns the new connection, or an empty one when the client certificate is the
    /// same.
    std::pair<Connection, x::errors::Error>
    refresh(const Connection &conn, const Config &cfg, const std::string &log_prefix);

    /// @returns the time of the last reply from the server on a connection with the
    /// configuration, or a zero timestamp if none replied.
    x::telem::Timestamp last_reply(const Config &cfg) const;

    size_t size() const;
    size_t available_count(const std::string &endpoint) const;

private:
    static constexpr int BREAKER_THRESHOLD = 3;
    static constexpr std::chrono::seconds MIN_COOLDOWN{5};
    static constexpr std::chrono::seconds MAX_COOLDOWN{30};
    static constexpr std::chrono::seconds IDLE_TIMEOUT{60};

    struct Entry {
        std::shared_ptr<UA_Client> client;
        /// @brief what the Driver learned about the server since the Session started.
        std::shared_ptr<Server> server;
        bool in_use;
        /// @brief whether the connection uses a replaced client certificate. A retired
        /// connection closes when it is released.
        bool retired;
        /// @brief when the connection was last released.
        std::chrono::steady_clock::time_point idle_since;
    };

    /// @brief the connection attempts to one server. Failures in a row open the
    /// breaker, which refuses attempts until cooldown_until, so that a server that
    /// refuses Sessions is not flooded with them.
    struct BreakerState {
        int consecutive_failures = 0;
        std::chrono::steady_clock::time_point cooldown_until;
        /// @brief the next pause, or zero for the first one.
        std::chrono::milliseconds cooldown{0};
        /// @brief true while a thread connects. Other threads wait on connect_cv.
        bool connecting = false;
        /// @brief the trusted server certificate of the counted failures. A new
        /// one resets the count.
        std::optional<x::x509::Certificate> trusted;
        x::errors::Error last_error = x::errors::NIL;

        /// @returns the error for an acquire that the open breaker refuses. A
        /// security error repeats, since waiting does not fix it.
        [[nodiscard]] x::errors::Error open_error() const;
        [[nodiscard]] bool open(const Timing &timing) const;
        void failed(
            const x::errors::Error &err,
            const Timing &timing,
            const std::string &log_prefix
        );
        void succeeded();
    };

    std::shared_ptr<certificate::Store> store;
    Timing timing;
    mutable std::mutex mu;
    /// @brief notified when a connecting thread finishes.
    std::condition_variable connect_cv;
    /// @brief notified when a connection goes idle or the Pool closes.
    std::condition_variable idle_cv;
    bool closing = false;
    std::unordered_map<std::string, std::vector<Entry>> connections;
    std::unordered_map<std::string, BreakerState> breakers;
    /// @brief the key of the client certificate that each group of settings uses now.
    std::unordered_map<std::string, std::string> current_keys;
    /// @brief the time of the last reply from each server, by pool key.
    std::unordered_map<std::string, x::telem::Timestamp> replies;

    void release(const std::string &key, const std::shared_ptr<UA_Client> &client);

    /// @brief acquire, where first_certificate_trusted is as in Security.
    std::pair<Connection, x::errors::Error> connect_pooled(
        const Config &cfg,
        const std::string &log_prefix,
        std::chrono::steady_clock::time_point deadline,
        bool first_certificate_trusted,
        bool command_waits
    );

    /// @brief records a reply from the server of key. Requires mu not held.
    void replied(const std::string &key);

    /// @brief marks an idle entry of key that trusts cfg as in use, preferring one with
    /// an active Session. Requires mu.
    std::shared_ptr<UA_Client> take(const std::string &key, const Config &cfg);

    /// @brief marks the entry of client as idle again. Requires mu.
    void put_back(const std::string &key, const std::shared_ptr<UA_Client> &client);

    /// @returns the entry of client. Requires mu and an entry in use.
    Entry &entry(const std::string &key, const std::shared_ptr<UA_Client> &client);

    /// @brief records key as the client certificate that settings uses now. Removes
    /// the idle connections of the certificate it replaces and retires the ones in use.
    /// The caller holds mu and closes the returned connections outside it.
    std::vector<std::shared_ptr<UA_Client>>
    retire(const std::string &settings, const std::string &key);

    /// @brief closes each connection that no one used for the idle timeout, outside
    /// mu, until the Pool closes.
    void evict();

    /// @brief runs evict. It starts last, after the members it uses.
    std::thread evictor;

    friend class Connection;
};
}
