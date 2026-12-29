// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <array>
#include <chrono>
#include <memory>
#include <optional>
#include <ranges>
#include <set>
#include <span>
#include <string>
#include <tuple>
#include <utility>
#include <variant>
#include <vector>

#include "absl/log/log.h"
#include "open62541/client.h"
#include "open62541/client_highlevel.h"
#include "open62541/types.h"

#include "client/cpp/certificate/certificate.h"
#include "client/cpp/secret/types.gen.h"
#include "x/cpp/json/json.h"
#include "x/cpp/strings/strings.h"

#include "driver/common/status.h"
#include "driver/opcua/device/device.h"
#include "driver/opcua/errors/errors.h"
#include "driver/opcua/scan_task.h"
#include "driver/opcua/structure/structure.h"
#include "driver/opcua/telem/telem.h"
#include "driver/opcua/types/types.h"

namespace driver::opcua {
namespace srv = ::synnax::opcua::server;

namespace {
/// @returns the status message for a failed connection, or the fallback for a failure
/// that is not about certificates.
std::string failure_message(
    const x::errors::Error &err,
    const connection::Config &cfg,
    const std::string &fallback
) {
    if (err.matches(errors::SERVER_CERTIFICATE_UNTRUSTED))
        return "Server certificate not trusted";
    if (err.matches(errors::SERVER_CERTIFICATE_TIME_INVALID))
        return "Server certificate expired";
    if (err.matches(errors::CLIENT_CERTIFICATE_REJECTED))
        return cfg.uses_client_certificate() ? "Server rejected the client certificate"
                                             : "Server rejected the Driver certificate";
    if (err.matches(errors::CLIENT_CERTIFICATE_INVALID))
        return "Failed to read client certificate";
    if (err.matches(errors::DRIVER_CERTIFICATE_FAILED))
        return "Failed to load the Driver certificate";
    return fallback;
}

/// @returns true when err is a reply from the server, such as a rejected login or
/// certificate.
bool server_answered(const x::errors::Error &err) {
    return err.matches(errors::SESSION_REJECTED) ||
           err.matches(errors::SERVER_CERTIFICATE_UNTRUSTED) ||
           err.matches(errors::SERVER_CERTIFICATE_TIME_INVALID) ||
           err.matches(errors::CLIENT_CERTIFICATE_REJECTED);
}

/// @brief reads the password and certificates of a connection that a command sends.
/// Only a grant may give the password, the client certificate, or the login
/// certificate, so a command cannot send a saved credential to a server of its choice.
x::errors::Error read_sent_items(
    connection::Config &cfg,
    const secret::Reader &reader,
    const std::optional<synnax::secret::Grant> &grant
) {
    if (!grant.has_value()) {
        if (!cfg.password_secret.is_nil())
            return x::errors::Error(
                x::errors::VALIDATION,
                "The command sends a connection with a password, so it must carry a "
                "grant."
            );
        if (cfg.uses_client_certificate())
            return x::errors::Error(
                x::errors::VALIDATION,
                "The command sends a connection with a client certificate, so it must "
                "carry a grant."
            );
        if (!cfg.login_certificate_item.is_nil())
            return x::errors::Error(
                x::errors::VALIDATION,
                "The command sends a connection with a login certificate, so it must "
                "carry a grant."
            );
    }
    if (const auto err = connection::read_password(cfg, reader, grant)) return err;
    return connection::read_certificates(cfg, reader, grant);
}

/// @brief reads the namespaces of the server again, since a namespace that the server
/// added since the connection opened would print as an index, which a restart can move.
x::errors::Error read_namespaces(
    connection::Pool::Connection &conn,
    const std::chrono::steady_clock::time_point deadline
) {
    types::ReadRequestBuilder req;
    req.add_node(UA_NODEID_NUMERIC(0, UA_NS0ID_SERVER_NAMESPACEARRAY));
    auto [res, err] = conn.read(req.build(), deadline);
    if (err) return err;
    return conn.update_namespaces(res.get().results[0]).second;
}

}

std::pair<synnax::certificate::Key, x::errors::Error>
ServerCertificates::save(const std::string &name, const std::string &pem) {
    if (!this->read) {
        this->read = true;
        synnax::certificate::Where where;
        where.source = synnax::secret::SOURCE_STORED;
        // The Core does not let a rack pin a certificate that has a private key.
        where.keyed = false;
        auto [saved, err] = this->client->certificates.retrieve(where);
        this->read_err = err;
        for (auto &c: saved) {
            auto &stored = std::get<synnax::certificate::StoredCertificate>(c);
            this->keys.try_emplace(std::move(stored.pem), stored.key);
        }
    }
    if (this->read_err) return {{}, this->read_err};
    if (const auto it = this->keys.find(pem); it != this->keys.end())
        return {it->second, x::errors::NIL};
    synnax::certificate::StoredCertificate stored;
    stored.name = name;
    stored.pem = pem;
    synnax::certificate::Certificate created = std::move(stored);
    if (const auto err = this->client->certificates
                             .create(created, "", {.rename_if_taken = true}))
        return {{}, err};
    const auto key = std::get<synnax::certificate::StoredCertificate>(created).key;
    this->keys.emplace(pem, key);
    return {key, x::errors::NIL};
}

Scanner::Scanner(
    std::shared_ptr<task::Context> ctx,
    synnax::task::Task task,
    std::shared_ptr<connection::Pool> conn_pool,
    std::shared_ptr<certificate::Store> store,
    std::shared_ptr<secret::Reader> reader
):
    ctx(std::move(ctx)),
    task(std::move(task)),
    conn_pool(std::move(conn_pool)),
    store(std::move(store)),
    reader(std::move(reader)),
    records(this->store, this->ctx->client, this->task.rack.value()) {}

common::ScannerConfig Scanner::config() const {
    return common::ScannerConfig{.log_prefix = SCAN_LOG_PREFIX};
}

x::errors::Error Scanner::scan(const common::ScannerContext &) {
    auto [servers, err] = this->ctx->client->opcua.servers.retrieve(
        srv::Where{.rack = this->task.rack.value()}
    );
    if (err) return err;
    const auto renew_err = this->renew_certificate(servers);
    const auto records_err = this->records.sync(this->ctx->rack_name());
    std::vector<srv::Status> statuses;
    statuses.reserve(servers.size());
    ServerCertificates certificates(this->ctx->client);
    for (const auto &server: servers) {
        auto &status = statuses.emplace_back(
            srv::Status{
                .name = server.name,
                .variant = synnax::status::VARIANT_SUCCESS,
                .message = "Server connected",
                .details =
                    {.rack = server.rack, .server = server.key, .connected = true},
                .owner = srv::resource_id(server.key),
            }
        );
        if (const auto check_err = this->check_health(server, certificates, status))
            LOG(WARNING) << SCAN_LOG_PREFIX << "health check failed for " << server.name
                         << ": " << check_err;
    }
    if (const auto set_err = this->set_statuses(statuses))
        LOG(ERROR) << SCAN_LOG_PREFIX << "failed to propagate statuses: " << set_err;
    if (renew_err)
        return x::errors::Error(
            common::PARTIAL_SCAN_ERROR,
            "Failed to renew the Driver certificate: " + renew_err.data()
        );
    if (records_err)
        return x::errors::Error(
            common::PARTIAL_SCAN_ERROR,
            "Failed to save the Driver certificate in the Core: " + records_err.data()
        );
    return x::errors::NIL;
}

bool Scanner::exec(
    synnax::task::Command &cmd,
    const synnax::task::Task &,
    const std::shared_ptr<task::Context> &
) {
    auto [grant, err] = this->reader->spend(cmd);
    if (err) {
        auto status = common::command_status(this->task, cmd);
        status.message = "Failed to spend grant";
        status.description = err.data();
        ctx->set_status(status);
        return true;
    }
    if (!grant.has_value()) return this->run(cmd, std::nullopt);
    return this->run(grant->command, grant);
}

bool Scanner::run(
    const synnax::task::Command &cmd,
    const std::optional<synnax::secret::Grant> &grant
) const {
    if (cmd.type == BROWSE_CMD_TYPE) {
        this->browse_nodes(cmd, grant);
        return true;
    }
    if (cmd.type == BROWSE_VARIABLES_CMD_TYPE) {
        this->browse_variables(cmd, grant);
        return true;
    }
    if (cmd.type == READ_NODE_CMD_TYPE) {
        this->read_node(cmd, grant);
        return true;
    }
    if (cmd.type == TEST_CONNECTION_CMD_TYPE) {
        this->test_connection(cmd, grant);
        return true;
    }
    if (cmd.type == GET_ENDPOINTS_CMD_TYPE) {
        this->endpoints(cmd);
        return true;
    }
    if (cmd.type == GET_CERTIFICATE_CMD_TYPE) {
        this->certificates(cmd, false);
        return true;
    }
    if (cmd.type == REGENERATE_CERTIFICATE_CMD_TYPE) {
        this->certificates(cmd, true);
        return true;
    }
    return false; // Not handled
}

x::errors::Error Scanner::set_statuses(std::vector<srv::Status> &statuses) const {
    if (statuses.empty()) return x::errors::NIL;
    // A probe can take a full client timeout, so a server may move or go away first.
    auto [current, err] = this->ctx->client->opcua.servers.retrieve(
        srv::Where{.rack = this->task.rack.value()}
    );
    if (err) return err;
    return common::set_server_statuses(this->ctx->client->statuses, current, statuses);
}

x::errors::Error Scanner::check_health(
    const srv::Server &server,
    ServerCertificates &certificates,
    srv::Status &status
) {
    const auto key = server.key.to_string();
    auto cfg = connection::from_server(server.connection);
    const auto warn = [&status](const std::string &message, const std::string &desc) {
        status.variant = synnax::status::VARIANT_WARNING;
        status.message = message;
        status.description = desc;
        status.details.connected = false;
    };
    if (const auto err = connection::read_password(cfg, *this->reader)) {
        warn("Failed to read password", err.data());
        return err;
    }
    if (const auto err = connection::read_certificates(cfg, *this->reader)) {
        warn(failure_message(err, cfg, "Failed to read certificate"), err.data());
        return err;
    }
    std::string parked;
    std::string unconfirmed;
    if (cfg.server_certificate_unconfirmed && cfg.server_certificate.has_value())
        unconfirmed = cfg.server_certificate->thumbprint();
    const auto previous = this->checked[key];
    const bool pin = cfg.secured() && !cfg.certificate_validation_disabled &&
                     !cfg.server_certificate.has_value();
    if (pin || !server.unresolved.empty() ||
        this->conn_pool->last_reply(cfg) <= previous) {
        auto [conn, conn_err] = pin ? this->conn_pool->acquire_for_pin(
                                          cfg,
                                          SCAN_LOG_PREFIX
                                      )
                                    : this->conn_pool->acquire(cfg, SCAN_LOG_PREFIX);
        // Marked after the acquire, so its own reply does not skip the next probe.
        this->checked[key] = x::telem::Timestamp::now();
        if (conn_err) {
            status.message = failure_message(conn_err, cfg, "Failed to reach server");
            status.variant = conn_err.matches(errors::SECURITY)
                               ? synnax::status::VARIANT_ERROR
                               : synnax::status::VARIANT_WARNING;
            status.description = conn_err.data();
            status.details.connected = server_answered(conn_err);
            return x::errors::NIL;
        }
        if (pin)
            if (const auto cert = connection::server_certificate(conn.get())) {
                LOG(INFO) << SCAN_LOG_PREFIX << "trusting server certificate "
                          << cert->thumbprint() << " for " << server.name;
                auto [certificate, err] = certificates.save(
                    server.name + " server certificate",
                    cert->pem()
                );
                if (!err)
                    err = this->ctx->client->opcua.servers
                              .dispatch(
                                  server.key,
                                  {srv::pin({
                                      .endpoint = cfg.endpoint,
                                      .policy = cfg.security_policy,
                                      .certificate = certificate,
                                      .unconfirmed = true,
                                  })}
                              )
                              .second;
                if (err) {
                    status.variant = synnax::status::VARIANT_WARNING;
                    status.message = "Failed to save server certificate";
                    status.description = err.data();
                    return err;
                }
                unconfirmed = cert->thumbprint();
            }
        parked = this->resolve(server, conn);
    } else
        this->checked[key] = x::telem::Timestamp::now();

    const auto accepted = this->renewal.accepted.find(key);
    if (cfg.secured() && cfg.certificate_validation_disabled) {
        status.variant = synnax::status::VARIANT_WARNING;
        status.message = "Connected without certificate validation";
        status.description = "The Driver accepts any server certificate for this "
                             "server, so it cannot detect a server that impersonates "
                             "this one. Turn validation on again when you finish "
                             "troubleshooting.";
    } else if (accepted != this->renewal.accepted.end() && !accepted->second) {
        auto [current, current_err] = this->store->current();
        if (current_err) return current_err;
        status.variant = synnax::status::VARIANT_WARNING;
        status.message = "Server does not trust the next certificate";
        status.description = "Approve the next Driver certificate " +
                             this->renewal.thumbprint + " on the server before " +
                             current.certificate.not_after().iso8601() +
                             ", when the current certificate expires.";
    } else if (!parked.empty()) {
        status.variant = synnax::status::VARIANT_WARNING;
        status.message = "Failed to resolve node IDs";
        status.description = parked;
    } else if (!unconfirmed.empty()) {
        status.variant = synnax::status::VARIANT_WARNING;
        status.message = "Server certificate trusted automatically";
        status.description = "No person has checked the certificate " + unconfirmed +
                             ". Edit the connection of the device and compare the "
                             "thumbprint with the one that the server shows.";
    }
    return x::errors::NIL;
}

std::string
Scanner::resolve(const srv::Server &server, connection::Pool::Connection &conn) const {
    if (server.unresolved.empty()) return "";
    const auto timeout = std::chrono::milliseconds(
        connection::from_server(server.connection).client_timeout_ms
    );
    if (const auto err = read_namespaces(
            conn,
            std::chrono::steady_clock::now() + timeout
        ))
        return "Failed to read the namespaces of the server: " + err.data();
    const auto &namespaces = conn.server().namespaces;
    std::string parked;
    const auto park = [&parked](const std::string &from, const std::string &why) {
        if (!parked.empty()) parked += ' ';
        parked += "Node " + from + " stays unresolved: " + why + ".";
    };
    for (const auto &entry: server.unresolved) {
        const auto [key, from] = std::visit(
            [](const auto &binding) { return std::pair{binding.key, binding.node}; },
            entry
        );
        auto [node, parse_err] = types::NodeId::parse(from);
        const auto id = parse_err ? std::nullopt : node.resolve(namespaces);
        if (!id.has_value()) {
            park(from, "it is not a valid node ID");
            continue;
        }
        const auto to = types::NodeId::to_string(*id, namespaces);
        if (to.starts_with("ns=")) {
            const auto ns = id->namespaceIndex;
            const bool listed = ns < namespaces.size() && !namespaces[ns].empty();
            park(
                from,
                listed ? "the URI of its namespace is not valid UTF-8"
                       : "the server lists no namespace with its index"
            );
            continue;
        }
        const auto action = srv::resolve({
            .key = key,
            .from = from,
            .node = to,
            .endpoint = server.connection.endpoint,
        });
        if (const auto err = this->ctx->client->opcua.servers
                                 .dispatch(server.key, {action})
                                 .second)
            park(from, err.data());
    }
    return parked;
}

x::errors::Error Scanner::renew_certificate(const std::vector<srv::Server> &servers) {
    if (const auto err = this->store->renew()) return err;
    auto [next, next_err] = this->store->next();
    if (next_err) return next_err;
    if (!next.has_value()) {
        this->renewal = Renewal{};
        return x::errors::NIL;
    }
    const auto thumbprint = next->certificate.thumbprint();
    if (this->renewal.thumbprint != thumbprint)
        this->renewal = {.thumbprint = thumbprint};
    const auto now = x::telem::Timestamp::now();
    if (this->renewal.last_attempt != x::telem::Timestamp() &&
        now - this->renewal.last_attempt < RENEWAL_ATTEMPT_INTERVAL)
        return x::errors::NIL;
    this->renewal.last_attempt = now;
    this->renewal.accepted.clear();
    bool all_accepted = true;
    for (const auto &server: servers) {
        auto cfg = connection::from_server(server.connection);
        if (!cfg.secured() || cfg.uses_client_certificate()) continue;
        // Only the health check trusts the first server certificate, so renewal waits
        // for the pin.
        if (connection::read_password(cfg, *this->reader) ||
            connection::read_certificates(cfg, *this->reader) ||
            (!cfg.certificate_validation_disabled &&
             !cfg.server_certificate.has_value())) {
            all_accepted = false;
            continue;
        }
        const connection::Security sec{.identity = next};
        const auto err = connection::connect(cfg, sec, SCAN_LOG_PREFIX).second;
        if (err && !err.matches(errors::CLIENT_CERTIFICATE_REJECTED)) {
            all_accepted = false;
            continue;
        }
        this->renewal.accepted[server.key.to_string()] = !err;
        all_accepted = all_accepted && !err;
    }
    if (!all_accepted) return x::errors::NIL;
    if (const auto err = this->store->promote()) return err;
    LOG(INFO) << SCAN_LOG_PREFIX << "switched to the next certificate " << thumbprint;
    this->renewal = Renewal{};
    return x::errors::NIL;
}

void Scanner::certificates(
    const synnax::task::Command &cmd,
    const bool regenerate
) const {
    auto status = common::command_status(this->task, cmd);
    x::errors::Error err = x::errors::NIL;
    if (regenerate) err = this->store->regenerate().second;
    auto [current, current_err] = this->store->current();
    auto [next, next_err] = this->store->next();
    if (!err) err = current_err ? current_err : next_err;
    if (err) {
        status.message = regenerate ? "Failed to regenerate the Driver certificate"
                                    : "Failed to load the Driver certificate";
        status.description = err.data();
        ctx->set_status(status);
        return;
    }
    x::json::json data = {
        {"current", certificate::info(current.certificate).to_json()}
    };
    if (next.has_value()) data["next"] = certificate::info(next->certificate).to_json();
    status.variant = synnax::status::VARIANT_SUCCESS;
    status.message = regenerate ? "Regenerated the Driver certificate"
                                : "Retrieved the Driver certificate";
    status.details.data = data;
    ctx->set_status(status);
}

namespace {
std::string text(const UA_String &s) {
    return std::string(reinterpret_cast<const char *>(s.data), s.length);
}

/// @returns the scalar of type T that the result holds, or nothing.
template<typename T>
std::optional<T> scalar(const UA_DataValue &result, const UA_DataType &type) {
    if (!result.hasValue || !UA_Variant_hasScalarType(&result.value, &type))
        return std::nullopt;
    return *static_cast<const T *>(result.value.data);
}

/// @brief the data type of a variable and whether it holds an array.
struct VariableType {
    std::optional<x::telem::DataType> data_type;
    bool is_array = false;
};

/// @brief finds the type of a variable from the results of reading its DataType and
/// ValueRank. When the DataType is abstract or unknown, or the ValueRank allows both a
/// scalar and an array, value tells the rest. value is nullptr when it was not read.
/// @returns the type, and whether the DataType and ValueRank alone set it.
std::pair<VariableType, bool> variable_type(
    const UA_DataValue &data_type,
    const UA_DataValue &value_rank,
    const UA_DataValue *value
) {
    VariableType type;
    if (const auto id = scalar<UA_NodeId>(data_type, UA_TYPES[UA_TYPES_NODEID]))
        type.data_type = telem::to_data_type(*id);
    const auto rank = scalar<UA_Int32>(value_rank, UA_TYPES[UA_TYPES_INT32]);
    const bool rank_known = rank.has_value() && *rank >= UA_VALUERANK_SCALAR;
    type.is_array = rank_known && *rank != UA_VALUERANK_SCALAR;
    const bool declared = type.data_type.has_value() && rank_known;
    if (value == nullptr || !value->hasValue) return {type, declared};
    if (!type.data_type.has_value())
        type.data_type = telem::to_data_type(value->value.type);
    if (!rank_known) type.is_array = !UA_Variant_isScalar(&value->value);
    return {type, declared};
}

/// @brief finds the types of the variables that refs name from their DataType and
/// ValueRank. When a DataType is abstract or unknown, or a ValueRank allows both a
/// scalar and an array, the current value tells the type.
/// @returns one type for each reference, unknown for a node that is not a variable, or
/// errors::DEADLINE_EXCEEDED if deadline stops the reads. A read that the server
/// refuses as too large lowers the limit of conn and returns
/// errors::TOO_MANY_OPERATIONS.
std::pair<std::vector<VariableType>, x::errors::Error> variable_types(
    const connection::Pool::Connection &conn,
    const std::span<const types::Reference> refs,
    const std::chrono::steady_clock::time_point deadline
) {
    std::vector<VariableType> out(refs.size());
    std::vector<size_t> variables;
    types::ReadRequestBuilder req;
    for (size_t i = 0; i < refs.size(); ++i) {
        if (refs[i].node_class != UA_NODECLASS_VARIABLE) continue;
        req.add_node(refs[i].node.resolve({}).value(), UA_ATTRIBUTEID_DATATYPE);
        req.add_node(refs[i].node.resolve({}).value(), UA_ATTRIBUTEID_VALUERANK);
        variables.push_back(i);
    }
    if (variables.empty()) return {std::move(out), x::errors::NIL};
    auto [res, err] = conn.read(req.build(), deadline, true);
    if (err) return {{}, err};
    const auto *results = res.get().results;
    std::vector<size_t> unknown;
    types::ReadRequestBuilder values;
    for (size_t j = 0; j < variables.size(); ++j) {
        bool declared = false;
        std::tie(
            out[variables[j]],
            declared
        ) = variable_type(results[2 * j], results[2 * j + 1], nullptr);
        if (declared) continue;
        values.add_node(
            refs[variables[j]].node.resolve({}).value(),
            UA_ATTRIBUTEID_VALUE
        );
        unknown.push_back(j);
    }
    if (unknown.empty()) return {std::move(out), x::errors::NIL};
    auto [value_res, value_err] = conn.read(values.build(), deadline, true);
    if (value_err) return {{}, value_err};
    for (size_t k = 0; k < unknown.size(); ++k) {
        const auto j = unknown[k];
        out[variables[j]] = variable_type(
                                results[2 * j],
                                results[2 * j + 1],
                                &value_res.get().results[k]
        )
                                .first;
    }
    return {std::move(out), x::errors::NIL};
}

/// @brief the most variables in one step of reading types, when the server has no known
/// limit on the nodes in a Read request.
constexpr size_t TYPE_BATCH = 1000;

/// @returns the nodes that refs name, with the types of the variables. Reads the types
/// in steps of about one Read request, and drops the step that deadline stops, so it
/// can return only the first nodes of refs. Always reads the first step.
std::pair<std::vector<types::Node>, x::errors::Error> to_nodes(
    const connection::Pool::Connection &conn,
    const std::vector<types::Reference> &refs,
    const std::chrono::steady_clock::time_point deadline
) {
    constexpr auto NO_DEADLINE = std::chrono::steady_clock::time_point::max();
    std::vector<types::Node> nodes;
    nodes.reserve(refs.size());
    while (nodes.size() < refs.size()) {
        const bool late = std::chrono::steady_clock::now() >= deadline;
        if (late && !nodes.empty()) break;
        // Each variable takes two nodes of a request: its DataType and its ValueRank.
        const size_t limit = conn.server().max_nodes_per_read;
        const size_t step = limit == 0 ? TYPE_BATCH : std::max<size_t>(limit / 2, 1);
        const auto part = std::span(refs).subspan(
            nodes.size(),
            std::min(step, refs.size() - nodes.size())
        );
        auto [variables, err] = variable_types(
            conn,
            part,
            late ? NO_DEADLINE : deadline
        );
        if (!late && err.matches(errors::DEADLINE_EXCEEDED)) continue;
        // The next step fits the lower limit, so a late first step stays short.
        if (conn.server().max_nodes_per_read != limit) continue;
        if (err) return {{}, err};
        for (size_t i = 0; i < part.size(); ++i)
            nodes.emplace_back(
                variables[i].data_type,
                part[i].browse_name,
                types::NodeId::to_string(
                    part[i].node.resolve({}).value(),
                    conn.server().namespaces
                ),
                types::node_class_to_string(part[i].node_class),
                variables[i].is_array
            );
    }
    return {std::move(nodes), x::errors::NIL};
}

/// @returns the warning for a list that leaves out count things, such as nodes, whose
/// text, such as identifiers, is not valid UTF-8.
std::string
left_out(const size_t count, const std::string &things, const std::string &text) {
    return things + " left out because their " + text +
           " are not valid UTF-8: " + std::to_string(count) + ".";
}

/// @brief lists the members of the structure value of a variable, at path. A node that
/// holds no structure, and a member that holds an array, have no members.
/// @returns x::errors::VALIDATION if the structure type of the node does not build, or
/// if path is not empty and does not name a structure member of the node's value. Also
/// VALIDATION, with the other members, if the name of a member is not valid UTF-8.
std::pair<std::vector<types::Node>, x::errors::Error> structure_members(
    const connection::Pool::Connection &conn,
    const UA_NodeId &id,
    const std::string &node_id,
    const structure::Path &path
) {
    const auto none =
        [&path]() -> std::pair<std::vector<types::Node>, x::errors::Error> {
        if (path.empty()) return {{}, x::errors::NIL};
        return {
            {},
            x::errors::Error(
                x::errors::VALIDATION,
                "the node does not hold a structure"
            )
        };
    };
    types::ReadRequestBuilder req;
    req.add_node(id, UA_ATTRIBUTEID_NODECLASS);
    req.add_node(id, UA_ATTRIBUTEID_DATATYPE);
    auto [res, err] = conn.read(req.build());
    if (err) return {{}, err};
    const auto &cls = res.get().results[0].value;
    const auto &dt = res.get().results[1].value;
    // The client decodes the NodeClass enumeration as its Int32 encoding.
    if (!UA_Variant_hasScalarType(&cls, &UA_TYPES[UA_TYPES_INT32]) ||
        *static_cast<const UA_Int32 *>(cls.data) != UA_NODECLASS_VARIABLE ||
        !UA_Variant_hasScalarType(&dt, &UA_TYPES[UA_TYPES_NODEID]))
        return none();
    const auto &data_type = *static_cast<const UA_NodeId *>(dt.data);
    auto [types, types_err] = structure::Types::read(conn, {data_type});
    if (types_err) return {{}, types_err};
    auto [member, member_err] = types.describe(data_type, path);
    if (member_err.matches(structure::UNDEFINED) && path.empty())
        return {{}, x::errors::NIL};
    if (member_err) return {{}, member_err};
    // No field names an element of an array, so an array lists no members.
    std::vector<types::Node> members;
    if (member.is_array) return {std::move(members), x::errors::NIL};
    size_t unnamed = 0;
    for (const auto &m: structure::Types::members(*member.type)) {
        // The reply cannot hold the name exactly, so no field could name the member.
        if (!x::strings::valid_utf8(m.name)) {
            ++unnamed;
            continue;
        }
        auto member_path = path;
        member_path.push_back(m.name);
        members.emplace_back(
            telem::to_data_type(m.type),
            m.name,
            node_id,
            types::node_class_to_string(UA_NODECLASS_VARIABLE),
            m.is_array,
            structure::to_string(member_path)
        );
    }
    if (unnamed > 0)
        return {
            std::move(members),
            x::errors::Error(
                x::errors::VALIDATION,
                left_out(unnamed, "Members", "names")
            )
        };
    return {std::move(members), x::errors::NIL};
}

/// @brief a variable that a search under a node found.
struct Found {
    types::Reference ref;
    /// @brief the browse names from below the node where the search started.
    std::vector<std::string> path;
};

/// @brief what a search for the variables under a node found.
struct Search {
    std::vector<Found> variables;
    /// @brief whether the search stopped at a limit before it found every variable.
    bool truncated = false;
    /// @brief why variables under an object are missing, for each object that failed to
    /// browse or that holds nodes whose identifiers are not valid UTF-8.
    std::vector<x::errors::Error> skipped;
};

/// @brief the most objects in one Browse request of a search for variables.
constexpr size_t SEARCH_BATCH = 100;
/// @brief how long a browse_variables command runs before it returns what it found,
/// which is less than the 30 s that the Console waits for the reply.
constexpr auto SEARCH_DEADLINE = std::chrono::seconds(20);
/// @brief how long a browse command runs before it returns the nodes that it typed,
/// which is less than the 10 s that the Console waits for the reply.
constexpr auto BROWSE_DEADLINE = std::chrono::seconds(7);

/// @brief finds the variables under a node, through objects at any depth, breadth
/// first, until deadline. Does not look under a variable. A node that fails to browse
/// is skipped, and its error goes in the result.
std::pair<Search, x::errors::Error> find_variables(
    const connection::Pool::Connection &conn,
    const UA_NodeId &start,
    const std::chrono::steady_clock::time_point deadline
) {
    struct Object {
        types::NodeId node;
        std::vector<std::string> path;
    };
    Search search;
    std::set<std::string> visited{types::NodeId::to_string(start)};
    std::vector<Object> objects;
    objects.push_back({.node = types::NodeId(start), .path = {}});
    const size_t limit = conn.server().max_nodes_per_browse;
    const size_t batch = limit == 0 ? SEARCH_BATCH : std::min(limit, SEARCH_BATCH);
    for (size_t head = 0; head < objects.size();) {
        if (search.variables.size() >= MAX_VARIABLES ||
            std::chrono::steady_clock::now() >= deadline) {
            search.truncated = true;
            break;
        }
        const size_t count = std::min(batch, objects.size() - head);
        std::vector<UA_NodeId> ids;
        ids.reserve(count);
        for (size_t i = head; i < head + count; ++i)
            ids.push_back(objects[i].node.resolve({}).value());
        auto [results, err] = conn.browse(ids, deadline);
        if (err) return {Search{}, err};
        for (size_t i = 0; i < count; ++i) {
            if (const auto &browse_err = results[i].err) {
                search.skipped.emplace_back(
                    browse_err,
                    objects[head + i].node.to_string() + ": " + browse_err.data()
                );
                continue;
            }
            search.truncated = search.truncated || results[i].truncated;
            if (results[i].unnamed > 0)
                search.skipped.emplace_back(
                    x::errors::VALIDATION,
                    objects[head + i].node.to_string() + ": " +
                        left_out(results[i].unnamed, "Nodes", "identifiers")
                );
            for (auto &ref: results[i].references) {
                if (ref.node_class != UA_NODECLASS_VARIABLE &&
                    ref.node_class != UA_NODECLASS_OBJECT)
                    continue;
                const bool object = ref.node_class == UA_NODECLASS_OBJECT;
                if ((object && objects.size() >= MAX_OBJECTS) ||
                    (!object && search.variables.size() >= MAX_VARIABLES)) {
                    search.truncated = true;
                    continue;
                }
                if (!visited.insert(ref.node.to_string()).second) continue;
                auto path = objects[head + i].path;
                path.push_back(ref.browse_name);
                if (object)
                    objects.push_back(
                        {.node = std::move(ref.node), .path = std::move(path)}
                    );
                else
                    search.variables.push_back(
                        {.ref = std::move(ref), .path = std::move(path)}
                    );
            }
        }
        head += count;
    }
    return {std::move(search), x::errors::NIL};
}

/// @returns the DateTime as ISO 8601 text, or nothing when the server did not set it or
/// a timestamp cannot hold it.
std::optional<std::string> date_text(const UA_DateTime time) {
    if (time == 0) return std::nullopt;
    const auto [ts, err] = telem::to_timestamp(time);
    if (err) return std::nullopt;
    return ts.iso8601();
}

/// @returns the name of the data type, reading its BrowseName when the client does not
/// know it.
std::pair<std::string, x::errors::Error> type_name(
    const connection::Pool::Connection &conn,
    const UA_NodeId &data_type,
    const std::chrono::steady_clock::time_point deadline
) {
    if (const auto *type = UA_findDataType(&data_type))
        return {type->typeName, x::errors::NIL};
    types::ReadRequestBuilder req;
    req.add_node(data_type, UA_ATTRIBUTEID_BROWSENAME);
    auto [res, err] = conn.read(req.build(), deadline);
    if (err) return {"", err};
    const auto name = scalar<UA_QualifiedName>(
        res.get().results[0],
        UA_TYPES[UA_TYPES_QUALIFIEDNAME]
    );
    if (!name.has_value()) return {types::NodeId::to_string(data_type), x::errors::NIL};
    return {text(name->name), x::errors::NIL};
}

/// @returns the attributes and current value of a node as the reply to a read node
/// command. A field reads a member of the structure value of the node.
/// @returns x::errors::VALIDATION if field does not name a member of the node's value,
/// or errors::DEADLINE_EXCEEDED if deadline stops the reads.
std::pair<x::json::json, x::errors::Error> read_details(
    const connection::Pool::Connection &conn,
    const UA_NodeId &id,
    const structure::Path &field,
    const std::chrono::steady_clock::time_point deadline
) {
    constexpr std::array attributes{
        UA_ATTRIBUTEID_NODECLASS,
        UA_ATTRIBUTEID_BROWSENAME,
        UA_ATTRIBUTEID_DISPLAYNAME,
        UA_ATTRIBUTEID_DESCRIPTION,
        UA_ATTRIBUTEID_DATATYPE,
        UA_ATTRIBUTEID_VALUERANK,
        UA_ATTRIBUTEID_ARRAYDIMENSIONS,
        UA_ATTRIBUTEID_USERACCESSLEVEL,
        UA_ATTRIBUTEID_HISTORIZING,
        UA_ATTRIBUTEID_MINIMUMSAMPLINGINTERVAL,
        UA_ATTRIBUTEID_VALUE,
    };
    types::ReadRequestBuilder req;
    for (const auto attribute: attributes)
        req.add_node(id, attribute);
    auto raw_req = req.build();
    raw_req.timestampsToReturn = UA_TIMESTAMPSTORETURN_BOTH;
    auto [res, read_err] = conn.read(raw_req, deadline);
    if (read_err) return {{}, read_err};
    const auto *r = res.get().results;
    if (const auto node_err = errors::parse(r[0].status)) return {{}, node_err};
    // The client decodes the NodeClass enumeration as its Int32 encoding.
    const auto cls = static_cast<UA_NodeClass>(
        scalar<UA_Int32>(r[0], UA_TYPES[UA_TYPES_INT32]).value_or(0)
    );
    const auto browse_name = scalar<UA_QualifiedName>(
        r[1],
        UA_TYPES[UA_TYPES_QUALIFIEDNAME]
    );
    const std::string name = browse_name.has_value() ? text(browse_name->name) : "";
    x::json::json out = {
        {"node_class", types::node_class_to_string(cls)},
        {"browse_name", name},
    };
    if (const auto v = scalar<UA_LocalizedText>(r[2], UA_TYPES[UA_TYPES_LOCALIZEDTEXT]))
        out["display_name"] = text(v->text);
    if (const auto v = scalar<UA_LocalizedText>(r[3], UA_TYPES[UA_TYPES_LOCALIZEDTEXT]))
        out["description"] = text(v->text);
    VariableType type;
    if (cls == UA_NODECLASS_VARIABLE) {
        type = variable_type(r[4], r[5], &r[10]).first;
        const auto type_id = scalar<UA_NodeId>(r[4], UA_TYPES[UA_TYPES_NODEID]);
        const auto rank = scalar<UA_Int32>(r[5], UA_TYPES[UA_TYPES_INT32]);
        if (type_id.has_value()) {
            auto [type_text, name_err] = type_name(conn, *type_id, deadline);
            if (name_err) return {{}, name_err};
            out["type_name"] = type_text;
        }
        if (rank.has_value()) out["value_rank"] = *rank;
        if (r[6].hasValue &&
            UA_Variant_hasArrayType(&r[6].value, &UA_TYPES[UA_TYPES_UINT32])) {
            const auto *dims = static_cast<const UA_UInt32 *>(r[6].value.data);
            out["array_dimensions"] = std::vector<UA_UInt32>(
                dims,
                dims + r[6].value.arrayLength
            );
        }
        if (const auto access = scalar<UA_Byte>(r[7], UA_TYPES[UA_TYPES_BYTE])) {
            out["readable"] = (*access & UA_ACCESSLEVELMASK_READ) != 0;
            out["writable"] = (*access & UA_ACCESSLEVELMASK_WRITE) != 0;
            out["history_readable"] = (*access & UA_ACCESSLEVELMASK_HISTORYREAD) != 0;
        }
        if (const auto v = scalar<UA_Boolean>(r[8], UA_TYPES[UA_TYPES_BOOLEAN]))
            out["historizing"] = *v;
        if (const auto v = scalar<UA_Double>(r[9], UA_TYPES[UA_TYPES_DOUBLE]))
            out["minimum_sampling_interval"] = *v;
        const auto &value = r[10];
        out["status"] = UA_StatusCode_name(value.status);
        if (value.hasSourceTimestamp)
            if (const auto t = date_text(value.sourceTimestamp))
                out["source_timestamp"] = *t;
        if (value.hasServerTimestamp)
            if (const auto t = date_text(value.serverTimestamp))
                out["server_timestamp"] = *t;
        structure::Types types;
        if (type_id.has_value() &&
            (!field.empty() ||
             (value.value.type != nullptr &&
              value.value.type->typeKind == UA_DATATYPEKIND_EXTENSIONOBJECT))) {
            auto [read_types, types_err] = structure::Types::read(
                conn,
                {*type_id},
                deadline
            );
            if (types_err) return {{}, types_err};
            types = std::move(read_types);
        }
        if (!field.empty()) {
            if (!type_id.has_value())
                return {
                    {},
                    x::errors::Error(
                        x::errors::VALIDATION,
                        "the node does not hold a structure"
                    )
                };
            auto [member, member_err] = types.describe(*type_id, field);
            if (member_err) return {{}, member_err};
            out["type_name"] = member.type->typeName;
            // The rank and dimensions of the node describe the structure.
            out["value_rank"] = member.is_array ? UA_VALUERANK_ONE_DIMENSION
                                                : UA_VALUERANK_SCALAR;
            out.erase("array_dimensions");
            type = {
                .data_type = telem::to_data_type(member.type),
                .is_array = member.is_array,
            };
        }
        if (value.hasValue) {
            auto [value_text, text_err] = types.print(value.value, field);
            if (text_err) return {{}, text_err};
            out["value"] = value_text;
        }
    }
    out["node"] = types::Node(
                      type.data_type,
                      field.empty() ? name : field.back(),
                      types::NodeId::to_string(id, conn.server().namespaces),
                      types::node_class_to_string(cls),
                      type.is_array,
                      structure::to_string(field)
    )
                      .to_json();
    return {out, x::errors::NIL};
}
}

std::pair<connection::Config, x::errors::Error> Scanner::connection_of(
    const ScanCommandArgs &args,
    const std::optional<synnax::secret::Grant> &grant
) const {
    if (!args.device.empty())
        return device::read_connection(*this->ctx->client, *this->reader, args.device);
    auto cfg = args.connection;
    auto err = read_sent_items(cfg, *this->reader, grant);
    return {std::move(cfg), err};
}

std::optional<std::pair<connection::Pool::Connection, UA_NodeId>> Scanner::target(
    const x::json::Parser &parser,
    const ScanCommandArgs &args,
    const std::optional<synnax::secret::Grant> &grant,
    synnax::task::Status &status,
    const std::string &failure,
    const std::function<
        std::chrono::steady_clock::time_point(const connection::Config &)> &deadline_of
) const {
    if (!parser.ok()) {
        status.message = "Failed to parse scan command";
        status.description = common::config_err_description(parser.error());
        status.details.data = parser.error_json();
        ctx->set_status(status);
        return std::nullopt;
    }
    auto [cfg, cfg_err] = this->connection_of(args, grant);
    if (cfg_err) {
        status.message = "Failed to connect to server";
        status.description = cfg_err.data();
        ctx->set_status(status);
        return std::nullopt;
    }
    const auto deadline = deadline_of(cfg);
    auto [connection, err] = conn_pool->acquire(cfg, SCAN_LOG_PREFIX, deadline);
    if (err) {
        status.message = "Failed to connect to server";
        status.description = err.data();
        ctx->set_status(status);
        return std::nullopt;
    }
    if (const auto ns_err = read_namespaces(connection, deadline)) {
        status.message = failure;
        status.description = ns_err.data();
        ctx->set_status(status);
        return std::nullopt;
    }
    const auto node = args.node.resolve(connection.server().namespaces);
    if (!node.has_value()) {
        status.message = failure;
        status.description = "The server has no namespace " +
                             args.node.namespace_uri() + ".";
        ctx->set_status(status);
        return std::nullopt;
    }
    return std::pair{std::move(connection), node.value()};
}

void Scanner::browse_nodes(
    const synnax::task::Command &cmd,
    const std::optional<synnax::secret::Grant> &grant
) const {
    const auto deadline = std::chrono::steady_clock::now() + BROWSE_DEADLINE;
    x::json::Parser parser(cmd.args);
    const ScanCommandArgs args(parser);
    auto status = common::command_status(this->task, cmd);
    auto target = this->target(
        parser,
        args,
        grant,
        status,
        "Failed to browse nodes",
        [deadline](const connection::Config &) { return deadline; }
    );
    if (!target.has_value()) return;
    auto &[connection, start] = *target;

    x::errors::Error err;
    std::vector<types::Node> nodes;
    bool truncated = false;
    size_t unnamed = 0;
    if (args.field.empty()) {
        auto [results, browse_err] = connection.browse({start}, deadline);
        err = browse_err ? browse_err : results[0].err;
        if (!err) {
            const auto &refs = results[0].references;
            std::tie(nodes, err) = to_nodes(connection, refs, deadline);
            truncated = results[0].truncated || nodes.size() < refs.size();
            unnamed = results[0].unnamed;
        }
    }
    x::errors::Error members_err;
    if (!err) {
        auto [members, list_err] = structure_members(
            connection,
            start,
            args.node_id,
            args.field
        );
        for (auto &m: members)
            nodes.push_back(std::move(m));
        // A member has no children besides its own members.
        if (args.field.empty() || !members.empty())
            members_err = list_err;
        else
            err = list_err;
    }
    if (err) {
        status.message = "Failed to browse nodes";
        status.description = err.data();
        ctx->set_status(status);
        return;
    }

    x::json::json channels = x::json::json::array();
    for (const auto &node: nodes)
        channels.push_back(node.to_json());
    status.message = "Browsed nodes";
    status.variant = synnax::status::VARIANT_SUCCESS;
    if (unnamed > 0) {
        status.message = "Failed to list all nodes";
        status.variant = synnax::status::VARIANT_WARNING;
        status.description = left_out(unnamed, "Nodes", "identifiers");
    }
    if (members_err) {
        status.message = "Failed to list structure members";
        status.variant = synnax::status::VARIANT_WARNING;
        if (!status.description.empty()) status.description += ' ';
        status.description += members_err.data();
    }
    status.details.data = {{"channels", channels}, {"truncated", truncated}};
    ctx->set_status(status);
}

void Scanner::browse_variables(
    const synnax::task::Command &cmd,
    const std::optional<synnax::secret::Grant> &grant
) const {
    const auto deadline = std::chrono::steady_clock::now() + SEARCH_DEADLINE;
    x::json::Parser parser(cmd.args);
    const ScanCommandArgs args(parser);
    auto status = common::command_status(this->task, cmd);
    auto target = this->target(
        parser,
        args,
        grant,
        status,
        "Failed to find variables",
        [deadline](const connection::Config &) { return deadline; }
    );
    if (!target.has_value()) return;
    auto &[connection, start] = *target;
    auto [search, search_err] = find_variables(connection, start, deadline);
    std::vector<types::Reference> refs;
    refs.reserve(search.variables.size());
    for (auto &found: search.variables)
        refs.push_back(std::move(found.ref));
    std::vector<types::Node> nodes;
    auto err = search_err;
    if (!err) std::tie(nodes, err) = to_nodes(connection, refs, deadline);
    if (err) {
        status.message = "Failed to find variables";
        status.description = err.data();
        ctx->set_status(status);
        return;
    }
    x::json::json skipped = x::json::json::array();
    for (const auto &skip_err: search.skipped)
        skipped.push_back(skip_err.data());
    x::json::json channels = x::json::json::array();
    for (size_t i = 0; i < nodes.size(); ++i) {
        auto node = nodes[i].to_json();
        node["path"] = search.variables[i].path;
        channels.push_back(node);
    }
    status.message = "Found variables";
    status.variant = synnax::status::VARIANT_SUCCESS;
    status.details.data = {
        {"channels", channels},
        {"truncated", search.truncated || nodes.size() < refs.size()},
        {"skipped", skipped},
    };
    ctx->set_status(status);
}

void Scanner::read_node(
    const synnax::task::Command &cmd,
    const std::optional<synnax::secret::Grant> &grant
) const {
    const auto start = std::chrono::steady_clock::now();
    std::chrono::steady_clock::time_point deadline;
    x::json::Parser parser(cmd.args);
    const ScanCommandArgs args(parser);
    auto status = common::command_status(this->task, cmd);
    auto target = this->target(
        parser,
        args,
        grant,
        status,
        "Failed to read node",
        [&](const connection::Config &cfg) {
            deadline = start +
                       std::chrono::duration_cast<std::chrono::steady_clock::duration>(
                           cfg.read_node_timeout.chrono()
                       );
            return deadline;
        }
    );
    if (!target.has_value()) return;
    auto &[connection, id] = *target;
    auto [data, details_err] = read_details(connection, id, args.field, deadline);
    if (details_err) {
        status.message = "Failed to read node";
        status.description = details_err.data();
        ctx->set_status(status);
        return;
    }
    status.message = "Read node";
    status.variant = synnax::status::VARIANT_SUCCESS;
    status.details.data = data;
    ctx->set_status(status);
}

void Scanner::test_connection(
    const synnax::task::Command &cmd,
    const std::optional<synnax::secret::Grant> &grant
) const {
    x::json::Parser parser(cmd.args);
    auto cfg = connection::from_command(parser);
    auto status = common::command_status(this->task, cmd);
    if (!parser.ok()) {
        status.message = "Failed to parse test command";
        status.description = common::config_err_description(parser.error());
        status.details.data = parser.error_json();
        ctx->set_status(status);
        return;
    }
    if (const auto err = read_sent_items(cfg, *this->reader, grant)) {
        status.message = "Failed to connect to server";
        status.description = err.data();
        ctx->set_status(status);
        return;
    }
    auto [sec, sec_err] = connection::resolve_security(cfg, *this->store);
    if (sec_err) {
        status.message = failure_message(sec_err, cfg, "Failed to connect to server");
        status.description = sec_err.data();
        ctx->set_status(status);
        return;
    }
    auto [client, err] = connection::connect(cfg, sec, SCAN_LOG_PREFIX);
    if (err) {
        status.message = failure_message(err, cfg, "Failed to connect to server");
        status.description = err.data();
        if (err.matches(errors::SERVER_CERTIFICATE_UNTRUSTED))
            if (const auto cert = connection::server_certificate(client.get()))
                status.details.data = {
                    {"server_certificate", certificate::info(*cert).to_json()}
                };
        if (err.matches(errors::CLIENT_CERTIFICATE_REJECTED))
            status.details.data = {{"client_certificate_rejected", true}};
        ctx->set_status(status);
        return;
    }
    status.variant = synnax::status::VARIANT_SUCCESS;
    status.message = "Connected to server";
    ctx->set_status(status);
}

void Scanner::endpoints(const synnax::task::Command &cmd) const {
    x::json::Parser parser(cmd.args);
    const auto cfg = connection::from_command(parser);
    auto status = common::command_status(this->task, cmd);
    if (!parser.ok()) {
        status.message = "Failed to parse endpoints command";
        status.description = common::config_err_description(parser.error());
        status.details.data = parser.error_json();
        ctx->set_status(status);
        return;
    }
    auto [endpoints, err] = connection::endpoints(cfg);
    if (err) {
        status.message = "Failed to get endpoints";
        status.description = err.data();
        ctx->set_status(status);
        return;
    }
    x::json::json data = x::json::json::array();
    for (const auto &endpoint: endpoints)
        data.push_back(endpoint.to_json());
    status.variant = synnax::status::VARIANT_SUCCESS;
    status.message = "Received endpoints";
    status.details.data = {{"endpoints", data}};
    ctx->set_status(status);
}
}
