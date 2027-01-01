// Copyright 2027 Synnax Labs, Inc.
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
#include <deque>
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

    /// @brief a message of an endpoint.
    struct Message {
        Request request;
        /// @brief the fields of the writer once the endpoint accepts request.
        driver::icd::Writer::Fields fields;
        /// @brief the channels whose commands the endpoint has not accepted.
        std::set<synnax::channel::Key> channels;
    };

    /// @brief a message that failed with a temporary error.
    struct Retry {
        Message message;
        /// @brief the error of the last send of message.
        x::errors::Error err;
        Clock::time_point next;
        Clock::time_point deadline;
        x::telem::TimeSpan wait;
    };

    struct Endpoint {
        /// @brief the request of each message, with no body, from the last start.
        Request request;
        /// @brief holds only commands that the endpoint accepted, or that wait for the
        /// first command of another field. So a message that fails leaves nothing
        /// behind.
        driver::icd::Writer writer;
        /// @brief the latest message, while the endpoint has not accepted it.
        std::optional<Retry> retry;
        /// @brief the channels whose last command the task dropped.
        std::set<synnax::channel::Key> dropped;
        /// @brief the error of the last drop.
        x::errors::Error drop_err;
        /// @brief the error of the last accepted message when its answer was lost, or
        /// nil.
        x::errors::Error lost_answer;
        /// @brief true when the endpoint may get a command again after the device may
        /// have run it.
        bool idempotent = false;
        /// @brief true while a write or a stop uses the endpoint, so that no retry
        /// starts.
        bool claimed = false;

        /// @brief drops the commands of retry.
        void drop();
    };

    std::shared_ptr<Processor> processor;
    device::RequestBuilder builder;
    RetryConfig retry_cfg;
    /// @brief guards the members below.
    std::mutex mu;
    /// @brief wakes the retry thread, and a write or a stop that waits for retrying.
    std::condition_variable cv;
    std::vector<Endpoint> endpoints;
    /// @brief the endpoint whose retry is on the wire, or null.
    Endpoint *retrying = nullptr;
    bool stopping = false;
    std::thread retry_thread;

    /// @brief sends each retry when it is due, until the sink is destroyed.
    void run_retries();

    /// @brief drops from the front of messages each one that repeats a refused
    /// command: one that sets no newer command for each of channels.
    /// @param messages the messages that follow a refused one, in order.
    /// @param channels the channels of the refused message. When no message is left,
    /// it gets the channels of the dropped ones.
    /// @returns whether a message is left to send.
    static bool skip_refused(
        std::deque<Message> &messages,
        std::set<synnax::channel::Key> &channels
    );

    /// @brief drops the commands that wait for a retry, and waits for a retry that is
    /// on the wire. lock holds mu.
    void drop_retries(std::unique_lock<std::mutex> &lock);

public:
    /// @param commands the command channels of the enabled endpoints.
    /// @param processor the shared HTTP processor for executing requests.
    /// @param builder builds the request of each enabled endpoint on each start,
    /// parallel to writers.
    /// @param writers the message writer of each enabled endpoint.
    /// @param idempotent true for each enabled endpoint that may get a command again
    /// after the device may have run it, as idempotent_endpoints returns them.
    /// @param retry_cfg how the sink sends a command again after a temporary failure.
    WriteTaskSink(
        const std::vector<synnax::channel::Channel> &commands,
        std::shared_ptr<Processor> processor,
        device::RequestBuilder builder,
        std::vector<driver::icd::Writer> writers,
        std::vector<bool> idempotent,
        RetryConfig retry_cfg = {}
    );

    ~WriteTaskSink() override;

    WriteTaskSink(const WriteTaskSink &) = delete;
    WriteTaskSink &operator=(const WriteTaskSink &) = delete;

    /// @brief sends the commands in frame to each enabled endpoint, one request per
    /// row, in order. A temporary failure drops the later commands of its endpoint in
    /// frame, and the other endpoints still send theirs. After such a failure, the sink
    /// sends the latest command of the endpoint again in the background, with backoff,
    /// until the endpoint accepts it, a later write sends the endpoint a newer command,
    /// or the retry window ends. A newer message that still holds the command of
    /// another field keeps the end of that window. A command that reached the
    /// device is sent again only when its endpoint is idempotent, or after a 408, 425,
    /// 429, or 503, since the device may have run it. Otherwise the sink drops each
    /// command of the request, of the later requests of its endpoint in frame, and of a
    /// waiting retry of that endpoint. After a failure that is not temporary, such as a
    /// 400, the sink never sends the commands of the request again. It goes on with the
    /// next request of the endpoint in frame that holds none of them. After a drop,
    /// each field goes back to its command before the dropped one. A 2xx status whose
    /// body the sink cannot read, such as one that is too large or that ends early, is
    /// not a failure: the device has the command, and the sink warns only about the
    /// lost answer.
    /// @param frame the frame containing command channel values.
    /// @returns nil, also when a request fails, so that one bad command never stops the
    /// task. A warning names each command that the sink dropped.
    x::errors::Error write(x::telem::Frame &frame) override;

    /// @brief implements common::Sink to drop the commands that wait for a retry, and
    /// to wait for a retry that is on the wire.
    x::errors::Error flush() override;

    /// @brief implements common::Sink to show the commands that the sink dropped,
    /// the commands that wait for a retry, and the answers that it could not read.
    [[nodiscard]] common::Warning held_warning() override;

    /// @brief implements common::Sink to build the requests with the credentials that
    /// the server has now, and to forget the retries before this start.
    /// @returns the error of the build.
    x::errors::Error start(const std::string &cmd_key, x::breaker::Breaker &) override;

    /// @brief implements common::Sink to drop the commands that wait for a retry, and
    /// to wait for a retry that is on the wire.
    x::errors::Error stop() override;
};

/// @brief configures an HTTP write task from a Synnax task definition.
/// @param ctx the task context providing access to the Synnax client.
/// @param task the Synnax task definition containing the configuration JSON.
/// @param processor the shared HTTP processor for executing requests.
/// @param reader reads the secrets and certificates of the server of the task, here and
/// on each start.
/// @returns the configured result paired with an error, which is the error of
/// build_writers when an endpoint cannot send its message.
std::pair<common::ConfigureResult, x::errors::Error> configure_write(
    const std::shared_ptr<task::Context> &ctx,
    const synnax::task::Task &task,
    const std::shared_ptr<Processor> &processor,
    const secret::Reader &reader
);

/// @brief the message writers and the requests of the enabled write endpoints, and the
/// command channels that they send.
struct Writers {
    /// @brief one writer per enabled endpoint, in order.
    std::vector<driver::icd::Writer> writers;
    /// @brief the request of each enabled endpoint, in order, as request_config builds
    /// it from the message of the endpoint.
    std::vector<RequestConfig> requests;
    /// @brief the command channels of the enabled endpoints.
    std::vector<synnax::channel::Channel> commands;
};

/// @brief retrieves the ICDs, the command channels, and the enumerations of endpoints,
/// and builds them as build_writers with resources does.
/// @param client the client that retrieves the ICDs and the command channels of the
/// endpoints.
/// @param endpoints the endpoints to build writers for.
/// @returns the error of a failed retrieve as is, or the error of the build.
[[nodiscard]] std::pair<Writers, x::errors::Error> build_writers(
    const synnax::Synnax &client,
    const std::vector<::synnax::http::WriteEndpoint> &endpoints
);

/// @brief builds the message writer and the request of each enabled write endpoint
/// from the message of its ICD in resources. The writer gets only the bindings of the
/// fields of the body.
/// @param resources the ICDs, command channels, and enumerations of the endpoints.
/// @param endpoints the endpoints to build writers for.
/// @returns the writers, the requests, and the command channels of the enabled
/// endpoints. Returns CONFIGURATION_ERROR when an endpoint sends no message, or when
/// its ICD or its message does not exist. Returns the error of request_config, or
/// CONFIGURATION_ERROR that names the endpoint when driver::icd::Writer rejects its
/// message.
[[nodiscard]] std::pair<Writers, x::errors::Error> build_writers(
    const driver::icd::Resources &resources,
    const std::vector<::synnax::http::WriteEndpoint> &endpoints
);

/// @returns true for each of requests that may get a command again after the device
/// may have run it: a request marked idempotent, or one whose method is.
[[nodiscard]] std::vector<bool>
idempotent_endpoints(const std::vector<RequestConfig> &requests);
}
