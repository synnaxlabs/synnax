// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <cstdint>
#include <memory>
#include <optional>
#include <utility>
#include <vector>

#include "client/cpp/http/server/types.gen.h"
#include "client/cpp/icd/json.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "client/cpp/task/task.h"
#include "x/cpp/json/json.h"
#include "x/cpp/telem/telem.h"

#include "driver/common/scan_task.h"
#include "driver/http/device/device.h"
#include "driver/http/http.h"
#include "driver/http/processor/processor.h"
#include "driver/http/read_task.h"
#include "driver/secret/secret.h"
#include "driver/task/task.h"

namespace driver::http {
inline const std::string SCAN_TASK_TYPE = INTEGRATION_NAME + "_scan";
inline const std::string SCAN_LOG_PREFIX = "[" + INTEGRATION_NAME + ".scan_task]";
inline const std::string SAMPLE_CMD_TYPE = "sample";
inline const std::string TEST_CONNECTION_CMD_TYPE = "test_connection";
/// @brief the most bytes of a response body that a sample reads.
constexpr std::int64_t SAMPLE_MAX_RESPONSE_SIZE = std::int64_t{1} << 20;
/// @brief the longest that a sample or a connection test waits for a response. The
/// scan task runs one command at a time, so a command holds the others for at most
/// this long.
inline constexpr x::telem::TimeSpan SAMPLE_MAX_TIMEOUT = 10 * x::telem::SECOND;

/// @brief configuration for the HTTP scanner.
struct ScanTaskConfig : common::ScanTaskConfig {
    [[nodiscard]] explicit ScanTaskConfig(x::json::Parser &cfg):
        common::ScanTaskConfig(cfg) {}
};

/// @brief sends the health check of each server at once and waits for every reply.
/// @returns the status of each server, in order.
[[nodiscard]] std::vector<::synnax::http::server::Status> check_health(
    Processor &processor,
    const secret::Reader &reader,
    const std::vector<::synnax::http::server::Server> &servers
);

/// @brief arguments for the sample command.
struct SampleCommandArgs {
    /// @brief the server to sample.
    ::synnax::http::server::Key server;
    /// @brief the request message that the sample sends once. It may be a draft that
    /// no ICD holds yet.
    synnax::icd::Message message;
    /// @brief the values of the parameters and the fields of message.
    synnax::icd::WriteMessage request;

    [[nodiscard]] explicit SampleCommandArgs(x::json::Parser &parser):
        server(parser.field<::synnax::http::server::Key>("server")),
        message(synnax::icd::Message::parse(parser.child("message"))),
        request(synnax::icd::WriteMessage::parse(parser.child("request"))) {}
};

/// @brief returns the request that a sample sends: req on conn with its body encoded
/// once, a timeout of at most SAMPLE_MAX_TIMEOUT, and a response body of at most
/// SAMPLE_MAX_RESPONSE_SIZE bytes.
/// @param req the request of a read endpoint, as read_request builds it.
/// @returns the error of the encode of the body.
[[nodiscard]] std::pair<Request, x::errors::Error>
sample_request(const device::ConnectionConfig &conn, ReadRequest &req);

/// @brief replaces a timeout that SAMPLE_MAX_TIMEOUT caused with an error that names
/// that limit.
/// @param request the request as it was sent, with its timeout capped.
/// @param timeout the timeout of the server, before the cap.
/// @param resp the response to request.
/// @param err the error of request.
/// @returns err for each other error, such as a connect timeout that ended first.
[[nodiscard]] x::errors::Error name_cap(
    const Request &request,
    x::telem::TimeSpan timeout,
    const Response &resp,
    const x::errors::Error &err
);

/// @brief checks the health of the HTTP servers on the rack of its task.
class Scanner final : public common::Scanner {
public:
    [[nodiscard]] Scanner(
        std::shared_ptr<task::Context> ctx,
        synnax::task::Task task,
        std::shared_ptr<Processor> processor,
        std::shared_ptr<secret::Reader> reader
    );

    /// @brief returns scanner configuration for common::ScanTask.
    [[nodiscard]] common::ScannerConfig config() const override;

    /// @brief checks the health of each HTTP server on the rack and sets its status.
    [[nodiscard]] x::errors::Error
    scan(const common::ScannerContext &scan_ctx) override;

    /// @brief handles the sample and test connection commands. A command that sends
    /// a server with secrets carries a grant that gives them.
    [[nodiscard]] bool exec(
        synnax::task::Command &cmd,
        const synnax::task::Task &task,
        const std::shared_ptr<task::Context> &ctx
    ) override;

private:
    std::shared_ptr<task::Context> ctx;
    synnax::task::Task task;
    std::shared_ptr<Processor> processor;
    std::shared_ptr<secret::Reader> reader;

    /// @brief sets statuses, without the statuses of the servers that left the rack
    /// of the task since the scan read them.
    [[nodiscard]] x::errors::Error
    set_statuses(std::vector<::synnax::http::server::Status> &statuses) const;

    /// @brief sends a request message to a server once, as a read task sends it, and
    /// answers with the shapes of the JSON documents of the response in the details of
    /// the status.
    void sample(const synnax::task::Command &cmd) const;

    /// @brief sends the health check of the server in the arguments of cmd once, and
    /// answers with its result. The server need not be saved. Only grant may give the
    /// secrets of the server, so a command cannot send a saved secret to a server of
    /// its choice.
    void test_connection(
        const synnax::task::Command &cmd,
        const std::optional<synnax::secret::Grant> &grant
    ) const;
};
}
