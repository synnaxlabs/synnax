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
#include <functional>
#include <memory>
#include <optional>
#include <string>
#include <unordered_map>
#include <utility>
#include <vector>

#include "nlohmann/json.hpp"
#include "open62541/types.h"

#include "client/cpp/certificate/certificate.h"
#include "client/cpp/opcua/server/server.h"
#include "client/cpp/secret/secret.h"
#include "client/cpp/synnax.h"
#include "client/cpp/task/task.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/telem/telem.h"

#include "driver/common/scan_task.h"
#include "driver/opcua/certificate/records.h"
#include "driver/opcua/certificate/store.h"
#include "driver/opcua/connection/connection.h"
#include "driver/opcua/connection/server.h"
#include "driver/opcua/opcua.h"
#include "driver/opcua/structure/structure.h"
#include "driver/opcua/types/types.h"
#include "driver/secret/secret.h"
#include "driver/task/task.h"

namespace driver::opcua {
inline const std::string SCAN_LOG_PREFIX = "[" + INTEGRATION_NAME + ".scan_task] ";
/// @brief Configuration for the OPC UA scanner.
struct ScanTaskConfig : common::ScanTaskConfig {
    ScanTaskConfig() = default;
    explicit ScanTaskConfig(x::json::Parser &cfg): common::ScanTaskConfig(cfg) {}
};

///@brief The parameters for connecting to and iterating through nodes in the OPC UA
/// server.
struct ScanCommandArgs {
    /// @brief the key of a stored server whose connection to use, or empty to use
    /// connection.
    std::string device;
    /// @brief the connection to use when device is empty, as connection::from_command
    /// parses it.
    connection::Config connection;
    std::string node_id;
    types::NodeId node;
    /// @brief the member of the node's structure value whose members to list, or empty
    /// to list the children of the node.
    structure::Path field;

    explicit ScanCommandArgs(x::json::Parser &parser):
        device(parser.field<std::string>("device", "")),
        node_id(parser.field<std::string>("node_id", "")) {
        if (this->device.empty()) this->connection = connection::from_command(parser);
        if (node_id.empty())
            node = types::NodeId(UA_NODEID_NUMERIC(0, UA_NS0ID_OBJECTSFOLDER));
        else
            node = types::NodeId::parse("node_id", parser);
        const auto field = parser.field<std::string>("field", "");
        if (field.empty()) return;
        auto [path, err] = structure::parse(field);
        if (err) parser.field_err("field", err.data());
        this->field = std::move(path);
    }
};

const std::string BROWSE_CMD_TYPE = "browse";
/// @brief lists the variables under a node at any depth, for adding a folder to a task.
const std::string BROWSE_VARIABLES_CMD_TYPE = "browse_variables";
/// @brief reads the attributes and the value of one node.
const std::string READ_NODE_CMD_TYPE = "read_node";
/// @brief the most variables that a browse_variables command returns.
constexpr size_t MAX_VARIABLES = 1000;
/// @brief the most objects that a browse_variables command browses.
constexpr size_t MAX_OBJECTS = 10000;
const std::string TEST_CONNECTION_CMD_TYPE = "test_connection";
const std::string GET_ENDPOINTS_CMD_TYPE = "get_endpoints";
const std::string GET_CERTIFICATE_CMD_TYPE = "get_certificate";
const std::string REGENERATE_CERTIFICATE_CMD_TYPE = "regenerate_certificate";
/// @brief how often the Scanner offers the next Driver certificate to each server.
inline const x::telem::TimeSpan RENEWAL_ATTEMPT_INTERVAL = x::telem::DAY;

/// @brief the server certificates that one scan saves in the Core. It reads the
/// certificates of the Core once, on the first save.
class ServerCertificates {
    std::shared_ptr<synnax::Synnax> client;
    bool read = false;
    x::errors::Error read_err;
    /// @brief the key of each stored certificate without a private key, by PEM.
    std::unordered_map<std::string, synnax::certificate::Key> keys;

public:
    explicit ServerCertificates(std::shared_ptr<synnax::Synnax> client):
        client(std::move(client)) {}

    /// @brief finds the stored certificate with pem and no private key, or creates one
    /// with name.
    /// @returns the key of the certificate.
    [[nodiscard]] std::pair<synnax::certificate::Key, x::errors::Error>
    save(const std::string &name, const std::string &pem);
};

/// @brief checks the health of OPC UA servers, browses their nodes, pins their
/// certificates, and renews the Driver certificate.
class Scanner final : public common::Scanner {
public:
    Scanner(
        std::shared_ptr<task::Context> ctx,
        synnax::task::Task task,
        std::shared_ptr<connection::Pool> conn_pool,
        std::shared_ptr<certificate::Store> store,
        std::shared_ptr<secret::Reader> reader
    );

    /// @brief Returns scanner configuration for common::ScanTask.
    [[nodiscard]] common::ScannerConfig config() const override;

    /// @brief checks the health of each OPC UA server on the rack and sets its
    /// status.
    x::errors::Error scan(const common::ScannerContext &scan_ctx) override;

    /// @brief Handle OPC-specific commands (scan nodes, test connection).
    bool exec(
        synnax::task::Command &cmd,
        const synnax::task::Task &task,
        const std::shared_ptr<task::Context> &ctx
    ) override;

private:
    /// @brief the progress of offering one next Driver certificate to the servers.
    struct Renewal {
        /// @brief the thumbprint of the next certificate.
        std::string thumbprint;
        x::telem::Timestamp last_attempt;
        /// @brief whether each secured server accepted the next certificate on the last
        /// attempt, by server key. A server that failed for another reason, such as an
        /// unreachable one, has no entry.
        std::unordered_map<std::string, bool> accepted;
    };

    std::shared_ptr<task::Context> ctx;
    synnax::task::Task task;
    std::shared_ptr<connection::Pool> conn_pool;
    std::shared_ptr<certificate::Store> store;
    std::shared_ptr<secret::Reader> reader;
    /// @brief only scan() uses it, since commands run on another thread.
    certificate::Records records;
    ScanTaskConfig cfg;
    /// @brief only scan() reads or writes it, since commands run on another thread.
    Renewal renewal;
    /// @brief the time of the last health check of each server, by server key. Only
    /// scan() reads or writes it.
    std::unordered_map<std::string, x::telem::Timestamp> checked;

    /// @returns the connection that a browse command names, with its password: the
    /// stored connection of its server, or the connection in its arguments, whose
    /// password only a grant may give.
    [[nodiscard]] std::pair<connection::Config, x::errors::Error> connection_of(
        const ScanCommandArgs &args,
        const std::optional<synnax::secret::Grant> &grant
    ) const;

    /// @brief runs cmd with the grant that it carried, if any.
    /// @returns false when the scanner does not handle the type of cmd.
    [[nodiscard]] bool
    run(const synnax::task::Command &cmd,
        const std::optional<synnax::secret::Grant> &grant) const;

    /// @brief connects to the server that a browse command names and finds its node.
    /// When a step fails, sets the command's status with the failure message.
    /// @param deadline_of gives the deadline of the steps from the connection config.
    /// @returns the connection and the node, which borrows from args, or nothing after
    /// a failure.
    std::optional<std::pair<connection::Pool::Connection, UA_NodeId>> target(
        const x::json::Parser &parser,
        const ScanCommandArgs &args,
        const std::optional<synnax::secret::Grant> &grant,
        synnax::task::Status &status,
        const std::string &failure,
        const std::function<
            std::chrono::steady_clock::time_point(const connection::Config &)>
            &deadline_of
    ) const;

    /// @brief Browse child nodes of a given OPC UA node.
    void browse_nodes(
        const synnax::task::Command &cmd,
        const std::optional<synnax::secret::Grant> &grant
    ) const;

    /// @brief replies with the variables under the command's node, each with its browse
    /// path from below the node, and whether the search stopped at a limit.
    void browse_variables(
        const synnax::task::Command &cmd,
        const std::optional<synnax::secret::Grant> &grant
    ) const;

    /// @brief replies with the attributes and the value of the command's node, or of
    /// the member of its structure value that the command's field names.
    void read_node(
        const synnax::task::Command &cmd,
        const std::optional<synnax::secret::Grant> &grant
    ) const;

    /// @brief Test connection to an OPC UA server. Never trusts a server certificate
    /// that the configuration does not name.
    void test_connection(
        const synnax::task::Command &cmd,
        const std::optional<synnax::secret::Grant> &grant
    ) const;

    /// @brief replies with the endpoints of the server that the command's connection
    /// names.
    void endpoints(const synnax::task::Command &cmd) const;

    /// @brief replies with the current and next Driver certificates, replacing both
    /// first when regenerate is true.
    void certificates(const synnax::task::Command &cmd, bool regenerate) const;

    /// @brief sets statuses, without the statuses of the servers that left the rack
    /// of the task since the scan read them.
    [[nodiscard]] x::errors::Error
    set_statuses(std::vector<::synnax::opcua::server::Status> &statuses) const;

    /// @brief checks the health of a server and sets its status. Connects only when
    /// no task received a reply from the server since the last check, to pin the server
    /// certificate of a secured server that trusts the first one, or to resolve its
    /// parked bindings.
    /// @param certificates saves the certificate to pin.
    /// @returns the error that the status reports, for the log.
    [[nodiscard]] x::errors::Error check_health(
        const ::synnax::opcua::server::Server &server,
        ServerCertificates &certificates,
        ::synnax::opcua::server::Status &status
    );

    /// @brief moves each parked binding of server to the node ID that names its
    /// namespace by URI, one dispatch per binding.
    /// @returns a description of each binding that stays parked, or an empty string.
    [[nodiscard]] std::string resolve(
        const ::synnax::opcua::server::Server &server,
        connection::Pool::Connection &conn
    ) const;

    /// @brief issues the next Driver certificate when renewal is due, offers it to
    /// each server once a day, and switches to it when every server accepts it.
    /// @returns errors::DRIVER_CERTIFICATE_FAILED if the certificate files cannot be
    /// read or written.
    [[nodiscard]] x::errors::Error
    renew_certificate(const std::vector<::synnax::opcua::server::Server> &servers);
};
}
