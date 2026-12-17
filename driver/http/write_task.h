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
#include <cstddef>
#include <deque>
#include <memory>
#include <mutex>
#include <optional>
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
#include "driver/icd/reader.h"
#include "driver/icd/retrieve.h"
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

/// @brief reads the responses of the enabled endpoints of a write task.
struct Responses {
    /// @brief the reader of each enabled endpoint, in order. Empty for an endpoint that
    /// reads no response.
    std::vector<std::optional<driver::icd::Reader>> readers;
    /// @brief each channel that the readers write, index channels included.
    std::vector<synnax::channel::Key> channels;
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
        /// @brief the error of the last command that the task dropped, until the
        /// endpoint accepts a later one.
        x::errors::Error dropped;
    };

    std::shared_ptr<Processor> processor;
    /// @brief the request of each enabled endpoint, parallel to writers.
    std::vector<Request> requests;
    /// @brief the message writer of each enabled endpoint.
    std::vector<driver::icd::Writer> writers;
    /// @brief true for each enabled endpoint that may get a command again after the
    /// device may have run it, parallel to writers.
    std::vector<bool> idempotent;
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
    /// @brief guards responses, response_frames, and response_warnings.
    std::mutex resp_mu;
    /// @brief wakes a read when a response adds a frame.
    std::condition_variable resp_cv;
    Responses responses;
    /// @brief the frames of the responses that read() did not give out yet.
    std::deque<x::telem::Frame> response_frames;
    /// @brief the problem with the last response of each enabled endpoint, parallel to
    /// writers. Empty when that response read cleanly.
    std::vector<std::string> response_warnings;

    /// @brief sends each retry when it is due, until the sink is destroyed.
    void run_retries();

    /// @brief drops the commands that wait for a retry, and waits for a retry that is
    /// on the wire. lock holds mu.
    void drop_retries(std::unique_lock<std::mutex> &lock);

    /// @brief reads resp, the accepted response to req of endpoint i, into the state
    /// channels of the endpoint.
    /// @returns true when the response warning of the endpoint changed.
    bool read_response(std::size_t i, const Request &req, const Response &resp);

public:
    /// @param cmd_keys the command channels of the enabled endpoints.
    /// @param processor the shared HTTP processor for executing requests.
    /// @param requests the request of each enabled endpoint, parallel to writers.
    /// @param writers the message writer of each enabled endpoint.
    /// @param idempotent true for each enabled endpoint that may get a command again
    /// after the device may have run it, as idempotent_endpoints returns them.
    /// @param responses reads the responses of the enabled endpoints into their state
    /// channels, as build_responses returns it.
    /// @param retry_cfg how the sink sends a command again after a temporary failure.
    WriteTaskSink(
        std::vector<synnax::channel::Key> cmd_keys,
        std::shared_ptr<Processor> processor,
        std::vector<Request> requests,
        std::vector<driver::icd::Writer> writers,
        std::vector<bool> idempotent,
        Responses responses = {},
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
    /// command, or the retry window ends. A command that reached the device is sent
    /// again only when its endpoint is idempotent, or after a 408, 429, or 503, since
    /// the device may have run it. Otherwise the sink drops it. The body of each
    /// accepted response goes to the state channels of its endpoint.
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
    /// dropped after the retry window, the commands that wait for a retry, and each
    /// endpoint whose last response did not read cleanly.
    [[nodiscard]] common::Warning held_warning() override;

    /// @brief implements common::Sink to write the state channels of the responses.
    [[nodiscard]] synnax::framer::WriterConfig writer_config() const override;

    /// @brief implements pipeline::Source to give out the frame of the oldest response
    /// that it did not give out yet. Gives out an empty frame when no response arrives
    /// within a short wait.
    x::errors::Error read(
        x::breaker::Breaker &breaker,
        x::telem::Frame &fr,
        pipeline::Authorities &authorities
    ) override;

    /// @brief implements common::Sink to forget the retries and responses of the last
    /// run.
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

/// @brief builds the reader of the responses of each enabled write endpoint from the
/// messages of its ICD.
/// @param resources the ICDs, channels, and enumerations of the endpoints.
/// @param endpoints the endpoints to build readers for.
/// @returns CONFIGURATION_ERROR that names the endpoint when it reads responses but its
/// ICD does not exist, when driver::icd::Reader rejects its messages, or when it reads
/// into a command channel of the task. Returns CONFIGURATION_ERROR that names both
/// endpoints when two of them read into one channel.
[[nodiscard]] std::pair<Responses, x::errors::Error> create_responses(
    const driver::icd::Resources &resources,
    const std::vector<::synnax::http::WriteEndpoint> &endpoints
);

/// @brief retrieves the ICDs and channels of the responses of the enabled write
/// endpoints, and builds their readers as create_responses does.
/// @returns the error of a failed retrieve as is.
[[nodiscard]] std::pair<Responses, x::errors::Error> build_responses(
    const synnax::Synnax &client,
    const std::vector<::synnax::http::WriteEndpoint> &endpoints
);

/// @returns true for each enabled endpoint that may get a command again after the
/// device may have run it: an endpoint marked idempotent, or one whose method is.
[[nodiscard]] std::vector<bool>
idempotent_endpoints(const std::vector<::synnax::http::WriteEndpoint> &endpoints);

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
