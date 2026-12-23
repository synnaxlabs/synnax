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
#include <map>
#include <memory>
#include <optional>
#include <string>
#include <utility>
#include <vector>

#include "client/cpp/http/types.gen.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/telem/telem.h"

#include "driver/common/read_task.h"
#include "driver/common/sample_clock.h"
#include "driver/http/device/device.h"
#include "driver/http/http.h"
#include "driver/http/processor/processor.h"
#include "driver/http/types/types.h"
#include "driver/icd/reader.h"
#include "driver/icd/retrieve.h"
#include "driver/icd/writer.h"
#include "driver/task/task.h"

namespace driver::http {
const std::string READ_TASK_TYPE = INTEGRATION_NAME + "_read";

/// @brief configuration for an HTTP read task.
struct ReadTaskConfig : ::synnax::http::ReadConfig {
    /// @brief parses a read task config from a Synnax task definition. The config
    /// holds only its enabled endpoints.
    /// @returns VALIDATION when the task has no device or no enabled endpoint.
    static std::pair<ReadTaskConfig, x::errors::Error>
    parse(const synnax::task::Task &task);
};

/// @brief ReadRequest is the request that an endpoint of a read task sends on each
/// poll.
struct ReadRequest {
    /// @brief the method, path, parameters, Content-Type, and idempotent flag of the
    /// request.
    RequestConfig config;
    /// @brief encodes the body of the request. It is empty when the request sends no
    /// body: its method sends none, or its message encodes to no bytes.
    std::optional<driver::icd::Request> body;
};

/// @brief builds the request that a read endpoint sends: msg, a message of ic, with the
/// values of bindings, as request_config and driver::icd::Request build it. The request
/// is idempotent, since each poll sends the same request.
/// @param enumerations the enumerations that the fields of ic link.
/// @returns the error of request_config, or CONFIGURATION_ERROR that names the
/// endpoint when driver::icd::Request refuses the body.
[[nodiscard]] std::pair<ReadRequest, x::errors::Error> read_request(
    const synnax::icd::ICD &ic,
    const synnax::icd::Message &msg,
    const std::vector<synnax::icd::WriteBinding> &bindings,
    const codec::Enumerations &enumerations
);

/// @brief ResponseChannels holds the channels that an endpoint writes from the status
/// code and the headers of each of its responses.
struct ResponseChannels {
    /// @brief Group is the stored channels that take one time.
    struct Group {
        /// @brief index is the index channel of channels, or 0 for a group of one
        /// channel that has none.
        synnax::channel::Key index = 0;
        /// @brief channels holds the status and header channels of the group.
        std::vector<synnax::channel::Key> channels;
    };
    /// @brief status holds the channel of the status code, if the endpoint has one.
    std::optional<synnax::channel::Channel> status;
    /// @brief headers holds the name of each header and the channel of its value.
    std::vector<std::pair<std::string, synnax::channel::Channel>> headers;
    /// @brief groups holds one group for each index channel of status and headers, and
    /// one for each of their stored channels with no index channel, so that a missing
    /// header drops no other value. A virtual channel is in none.
    std::vector<Group> groups;
    /// @brief first_group is the position of the first of groups in the time groups of
    /// the writer.
    std::uint32_t first_group = 0;

    /// @returns true when the endpoint writes no status code and no header.
    [[nodiscard]] bool empty() const {
        return !this->status.has_value() && this->headers.empty();
    }
};

/// @brief Endpoints holds the reader, the request, and the response channels of each
/// endpoint of a read task.
struct Endpoints {
    /// @brief readers holds the reader of each endpoint, in endpoint order. The reader
    /// of an endpoint that reads no messages is empty.
    std::vector<driver::icd::Reader> readers;
    /// @brief requests holds the request of each endpoint, in endpoint order.
    std::vector<ReadRequest> requests;
    /// @brief responses holds the response channels of each endpoint, in endpoint
    /// order.
    std::vector<ResponseChannels> responses;
    /// @brief channels holds the channel of each binding, by key.
    std::map<synnax::channel::Key, synnax::channel::Channel> channels;
};

/// @brief source that polls HTTP endpoints and writes extracted values to a frame.
class ReadTaskSource : public common::Source {
    ReadTaskConfig cfg;
    std::shared_ptr<Processor> processor;
    device::RequestBuilder builder;
    /// @brief requests holds what builder returned for the last start. Each read puts
    /// a new body in each request that sends one.
    std::vector<Request> requests;
    Endpoints endpoints;
    /// @brief payload holds the last body that a read encoded.
    std::vector<std::uint8_t> payload;
    /// @brief keys holds each channel that the task writes: the series of the readers
    /// and the response channels, then the index channels of their time groups.
    std::vector<synnax::channel::Key> keys;
    /// @brief time_groups holds the time groups of each endpoint, in endpoint order:
    /// those of its reader, then those of its response channels.
    std::vector<std::vector<synnax::channel::Key>> time_groups;
    common::SoftwareTimedSampleClock sample_clock;
    /// @brief how long the time of a group may stop increasing before a read warns.
    x::telem::TimeSpan stalled_warning_delay;

public:
    /// @param cfg the read task configuration.
    /// @param processor the shared HTTP processor for executing requests.
    /// @param builder builds the request of each endpoint on each start, with no body.
    /// @param endpoints the reader, the request, and the response channels of each
    /// endpoint.
    /// @param stalled_warning_delay how long the time of a group may stay at or before
    /// the last one written before a read warns that it drops its samples.
    ReadTaskSource(
        ReadTaskConfig cfg,
        std::shared_ptr<Processor> processor,
        device::RequestBuilder builder,
        Endpoints endpoints,
        x::telem::TimeSpan stalled_warning_delay = driver::icd::STALL_WARNING_DELAY
    );

    /// @brief returns the writer configuration for the task.
    [[nodiscard]] synnax::framer::WriterConfig writer_config() const override;

    /// @brief returns the channels used in this task.
    [[nodiscard]] std::vector<synnax::channel::Channel> channels() const override;

    /// @brief implements common::Source to build the requests with the credentials that
    /// the server has now.
    /// @returns the error of the build.
    x::errors::Error start(const std::string &cmd_key, x::breaker::Breaker &) override;

    /// @brief encodes the body of each request again, sends the requests, and reads
    /// the responses. When every request fails, returns TEMPORARY_ERROR, or
    /// UNREACHABLE_ERROR when no request reached the device, so the pipeline backs off.
    /// The frame then holds only the samples of the response channels. A group takes no
    /// sample when the field that gives its time is at or before the last time the task
    /// wrote for it.
    /// @param breaker the breaker used to stop the read.
    /// @param frame the frame to write the data to.
    /// @returns the read result.
    common::ReadResult
    read(x::breaker::Breaker &breaker, x::telem::Frame &frame) override;
};

/// @returns the config of each request of endpoints, in order.
[[nodiscard]] std::vector<RequestConfig> request_configs(const Endpoints &endpoints);

/// @brief retrieves the ICDs, the channels, and the enumerations of endpoints, and
/// builds each endpoint as build_endpoints with resources does.
/// @param client the client that retrieves the ICDs and the channels of the endpoints.
/// @param endpoints the endpoints to build.
/// @returns the error of a failed retrieve as is, or the error of the build.
[[nodiscard]] std::pair<Endpoints, x::errors::Error> build_endpoints(
    const synnax::Synnax &client,
    const std::vector<::synnax::http::ReadEndpoint> &endpoints
);

/// @brief builds the reader, the request, and the response channels of each read
/// endpoint from its ICD and channels in resources. The time groups take their
/// positions in endpoint order, those of the messages of an endpoint before those of
/// its response channels.
/// @param resources the ICDs, channels, and enumerations of the endpoints.
/// @param endpoints the endpoints to build.
/// @returns CONFIGURATION_ERROR when an endpoint sends no request, or when its ICD or
/// its request message does not exist. Returns the error of read_request. Returns
/// CONFIGURATION_ERROR that names the endpoint when it reads no messages and writes no
/// status code or header, when driver::icd::Reader rejects its messages, or when its
/// status or header channel does not exist, is an index channel, or cannot hold the
/// value. Returns CONFIGURATION_ERROR that names both endpoints when two of them write
/// to one channel (an index channel included). The status and header channels of one
/// endpoint may share an index channel, but not with its message channels.
[[nodiscard]] std::pair<Endpoints, x::errors::Error> build_endpoints(
    driver::icd::Resources resources,
    const std::vector<::synnax::http::ReadEndpoint> &endpoints
);

/// @brief configures an HTTP read task from a Synnax task definition.
/// @param ctx the task context providing access to the Synnax client.
/// @param task the Synnax task definition containing the configuration JSON.
/// @param processor the shared HTTP processor for executing requests.
/// @param reader reads the secrets and certificates of the server of the task, here and
/// on each start.
/// @returns the configured result paired with an error.
std::pair<common::ConfigureResult, x::errors::Error> configure_read(
    const std::shared_ptr<task::Context> &ctx,
    const synnax::task::Task &task,
    const std::shared_ptr<Processor> &processor,
    const secret::Reader &reader
);
}
