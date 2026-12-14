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
#include <memory>
#include <mutex>
#include <optional>
#include <set>
#include <string>
#include <thread>
#include <utility>
#include <vector>

#include "client/cpp/http/types.gen.h"

#include "driver/common/write_task.h"
#include "driver/http/device/device.h"
#include "driver/http/http.h"
#include "driver/http/processor/processor.h"
#include "driver/http/types/types.h"
#include "driver/icd/writer.h"
#include "driver/task/task.h"

namespace driver::http {
const std::string WRITE_TASK_TYPE = INTEGRATION_NAME + "_write";

/// @brief configuration for an HTTP write task.
struct WriteTaskConfig : ::synnax::http::WriteConfig {
    /// @brief parses a write task config from a Synnax task definition.
    /// @param task the Synnax task definition containing the configuration JSON.
    /// @returns the parsed config paired with an error.
    static std::pair<WriteTaskConfig, x::errors::Error>
    parse(const synnax::task::Task &task);
};

/// @brief how a write task sends a command again after a temporary failure.
struct RetryConfig {
    /// @brief the wait before the first retry. Each later wait doubles, up to
    /// max_wait.
    x::telem::TimeSpan initial_wait = 100 * x::telem::MILLISECOND;
    /// @brief the longest wait between two retries.
    x::telem::TimeSpan max_wait = 2 * x::telem::SECOND;
    /// @brief how long after the first failure the task drops the command.
    x::telem::TimeSpan window = 10 * x::telem::SECOND;
};

/// @brief sink that sends the commands of each enabled endpoint as HTTP requests whose
/// bodies hold the message of its ICD, one request per sample index.
class WriteTaskSink final : public common::Sink {
    using Clock = std::chrono::steady_clock;

    /// @brief the latest command of an endpoint that failed with a temporary error.
    struct Retry {
        /// @brief the request to send again. Empty when nothing waits.
        std::optional<Request> request;
        /// @brief the error of the last send of request.
        x::errors::Error err;
        Clock::time_point next;
        Clock::time_point deadline;
        x::telem::TimeSpan wait;
        /// @brief true while the retry thread sends request.
        bool sending = false;
        /// @brief true while a write holds a newer command for the endpoint, so that
        /// request does not go out again.
        bool paused = false;
        /// @brief the error of the last command that the task dropped, until lost is
        /// empty.
        x::errors::Error dropped;
        /// @brief the fields of request.
        driver::icd::Writer::Fields fields;
        /// @brief the channels whose commands request holds and the endpoint has not
        /// accepted.
        std::set<synnax::channel::Key> waiting;
        /// @brief the channels whose last command the task dropped.
        std::set<synnax::channel::Key> lost;
        /// @brief whether the writer holds commands that the endpoint has not accepted.
        bool ahead = false;
        /// @brief the fields of the writer without those commands.
        driver::icd::Writer::Fields before;

        /// @brief drops request after it failed with err.
        void drop(const x::errors::Error &err);
        /// @brief records that the endpoint accepted the message that holds fields.
        void accept(driver::icd::Writer::Fields fields);
        /// @brief forgets that the task dropped a command of channel, which has a newer
        /// one.
        void replace(synnax::channel::Key channel);
    };

    std::shared_ptr<Processor> processor;
    /// @brief the request of each enabled endpoint, parallel to writers.
    std::vector<Request> requests;
    /// @brief the message writer of each enabled endpoint.
    std::vector<driver::icd::Writer> writers;
    RetryConfig retry_cfg;
    /// @brief guards retries and stopping.
    std::mutex mu;
    /// @brief wakes the retry thread and a write that waits for a retry to finish.
    std::condition_variable cv;
    /// @brief the retry of each enabled endpoint, parallel to writers.
    std::vector<Retry> retries;
    /// @brief the error of a retry that failed for a reason that is not temporary,
    /// until write() or flush() returns it.
    x::errors::Error held_err;
    bool stopping = false;
    std::thread retry_thread;

    /// @brief sends each retry when it is due, until the sink is destroyed.
    void run_retries();

    /// @brief drops the commands that wait for a retry, and waits for a retry that is
    /// on the wire. lock holds mu.
    void drop_retries(std::unique_lock<std::mutex> &lock);

public:
    /// @param cmd_keys the command channels of the enabled endpoints.
    /// @param processor the shared HTTP processor for executing requests.
    /// @param requests the request of each enabled endpoint, parallel to writers.
    /// @param writers the message writer of each enabled endpoint.
    /// @param retry_cfg how the sink sends a command again after a temporary failure.
    WriteTaskSink(
        std::vector<synnax::channel::Key> cmd_keys,
        std::shared_ptr<Processor> processor,
        std::vector<Request> requests,
        std::vector<driver::icd::Writer> writers,
        RetryConfig retry_cfg = {}
    );

    ~WriteTaskSink() override;

    WriteTaskSink(const WriteTaskSink &) = delete;
    WriteTaskSink &operator=(const WriteTaskSink &) = delete;

    /// @brief sends the commands in frame to each enabled endpoint, one request per
    /// row, in order. A failed request drops the later commands of its endpoint in
    /// frame, and the other endpoints still send theirs. After a temporary failure,
    /// the sink sends the latest command of the endpoint again in the background, with
    /// backoff, until the endpoint accepts it, a later write sends the endpoint a newer
    /// command, or the retry window ends. A newer message that still holds the command
    /// of another field keeps the end of that window. After a drop, each field goes
    /// back to its command before the dropped one.
    /// @param frame the frame containing command channel values.
    /// @returns nil when each failure is temporary, or an error that joins each
    /// failure. Its type is that of the first failure that is not temporary. When a
    /// retry failed for a reason that is not temporary, write sends nothing and returns
    /// the error of that retry.
    x::errors::Error write(x::telem::Frame &frame) override;

    /// @brief implements common::Sink to drop the commands that wait for a retry, and
    /// to wait for a retry that is on the wire.
    /// @returns the error of a retry that failed for a reason that is not temporary,
    /// if no write() returned it.
    x::errors::Error flush() override;

    /// @brief implements common::Sink to show the error of a retry that failed for a
    /// reason that is not temporary. Without one, it shows the commands that the sink
    /// dropped after the retry window and the commands that wait for a retry.
    [[nodiscard]] common::Warning held_warning() override;

    /// @brief implements common::Sink to forget the retries of the last run.
    x::errors::Error start(const std::string &cmd_key, x::breaker::Breaker &) override;

    /// @brief implements common::Sink to drop the commands that wait for a retry, and
    /// to wait for a retry that is on the wire.
    x::errors::Error stop() override;
};

/// @brief configures an HTTP write task from a Synnax task definition.
/// @param ctx the task context providing access to the Synnax client.
/// @param task the Synnax task definition containing the configuration JSON.
/// @param processor the shared HTTP processor for executing requests.
/// @param reader reads the secrets and certificates of the server of the task.
/// @returns the configured result paired with an error, which is the error of
/// build_writers when an endpoint cannot send its message.
std::pair<common::ConfigureResult, x::errors::Error> configure_write(
    const std::shared_ptr<task::Context> &ctx,
    const synnax::task::Task &task,
    const std::shared_ptr<Processor> &processor,
    const secret::Reader &reader
);

/// @brief builds the message writer of each write endpoint from the message of its ICD.
/// @param client the client that retrieves the ICDs and the command channels of the
/// endpoints.
/// @param endpoints the endpoints to build writers for.
/// @returns one writer per enabled endpoint, in order. Returns CONFIGURATION_ERROR that
/// names the endpoint when it sends no message, when its ICD does not exist, or when
/// driver::icd::Writer rejects its message. Returns the error of a failed retrieve as
/// is.
[[nodiscard]] std::pair<std::vector<driver::icd::Writer>, x::errors::Error>
build_writers(
    const synnax::Synnax &client,
    const std::vector<::synnax::http::WriteEndpoint> &endpoints
);

/// @brief builds the request of each enabled write endpoint. A request carries the
/// content type of the message format of its writer.
/// @param conn the resolved server connection.
/// @param endpoints the endpoints to build requests for.
/// @param writers the writer of each enabled endpoint, in order, as build_writers
/// returns them.
/// @returns one request per enabled endpoint, in order.
[[nodiscard]] std::vector<Request> build_requests(
    const device::ConnectionConfig &conn,
    const std::vector<::synnax::http::WriteEndpoint> &endpoints,
    const std::vector<driver::icd::Writer> &writers
);
}
