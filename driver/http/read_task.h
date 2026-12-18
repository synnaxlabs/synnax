// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <cstddef>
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
#include "driver/task/task.h"

namespace driver::http {
const std::string READ_TASK_TYPE = INTEGRATION_NAME + "_read";

/// @brief configuration for an HTTP read task.
struct ReadTaskConfig : ::synnax::http::ReadConfig {
    /// @brief parses a read task config from a Synnax task definition. The config
    /// holds only its enabled endpoints.
    /// @returns VALIDATION when the task has no device, no enabled endpoint, or an
    /// enabled endpoint with an invalid request.
    static std::pair<ReadTaskConfig, x::errors::Error>
    parse(const synnax::task::Task &task);
};

/// @brief ResponseChannels holds the channels that an endpoint writes from the status
/// code and the headers of each of its responses.
struct ResponseChannels {
    /// @brief status holds the channel of the status code, if the endpoint has one.
    std::optional<synnax::channel::Channel> status;
    /// @brief headers holds the name of each header and the channel of its value.
    std::vector<std::pair<std::string, synnax::channel::Channel>> headers;
    /// @brief indexes holds the index channel of status and headers once each.
    std::vector<synnax::channel::Key> indexes;

    /// @returns true when the endpoint writes no status code and no header.
    [[nodiscard]] bool empty() const {
        return !this->status.has_value() && this->headers.empty();
    }
};

/// @brief Readers reads the responses of the endpoints of a read task.
struct Readers {
    /// @brief endpoints holds the reader of each endpoint, in endpoint order. The
    /// reader of an endpoint that reads no messages is empty.
    std::vector<driver::icd::Reader> endpoints;
    /// @brief responses holds the response channels of each endpoint, in endpoint
    /// order.
    std::vector<ResponseChannels> responses;
    /// @brief channels holds the channel of each binding, by key.
    std::map<synnax::channel::Key, synnax::channel::Channel> channels;
    /// @brief fields holds how warnings name the field of each binding, by the key of
    /// its channel: the JSON pointer of a JSON field, or the name of any other field.
    std::map<synnax::channel::Key, std::string> fields;
};

/// @brief source that polls HTTP endpoints and writes extracted values to a frame.
class ReadTaskSource : public common::Source {
    ReadTaskConfig cfg;
    std::shared_ptr<Processor> processor;
    std::vector<Request> requests;
    Readers readers;
    /// @brief keys holds each channel that the readers write.
    std::vector<synnax::channel::Key> keys;
    /// @brief backoff sets the waits between reads in which every request fails.
    x::breaker::Config backoff;
    /// @brief rejections counts the reads in a row in which every request failed and
    /// the response channels still got samples.
    std::size_t rejections = 0;
    common::SoftwareTimedSampleClock sample_clock;

public:
    /// @param cfg the read task configuration.
    /// @param processor the shared HTTP processor for executing requests.
    /// @param requests pre-built requests (one per endpoint).
    /// @param readers the readers of the responses (one per endpoint).
    /// @param backoff sets the waits after a read in which every request fails but the
    /// response channels get samples, and how many such reads in a row stop the task.
    ReadTaskSource(
        ReadTaskConfig cfg,
        std::shared_ptr<Processor> processor,
        std::vector<Request> requests,
        Readers readers,
        x::breaker::Config backoff
    );

    /// @brief returns the writer configuration for the task.
    [[nodiscard]] synnax::framer::WriterConfig writer_config() const override;

    /// @brief returns the channels used in this task.
    [[nodiscard]] std::vector<synnax::channel::Channel> channels() const override;

    /// @brief reads data from the task. When every request fails and the response
    /// channels get no sample, returns TEMPORARY_ERROR, or UNREACHABLE_ERROR when no
    /// request reached the device, so the pipeline backs off. When every request fails
    /// and the response channels get samples, returns a warning and waits before the
    /// next read, and returns CRITICAL_ERROR after max_retries such reads in a row.
    /// @param breaker the breaker used to stop the read.
    /// @param frame the frame to write the data to.
    /// @returns the read result.
    common::ReadResult
    read(x::breaker::Breaker &breaker, x::telem::Frame &frame) override;
};

/// @brief builds the static request for each read endpoint.
/// @param conn the resolved server connection.
/// @param endpoints the endpoints to build requests for.
/// @returns one request per endpoint, in order. An endpoint whose method carries no
/// request body drops the body it stores, so a value left behind by a method change
/// never reaches the wire or sets a content type.
[[nodiscard]] std::vector<Request> build_requests(
    const device::ConnectionConfig &conn,
    const std::vector<::synnax::http::ReadEndpoint> &endpoints
);

/// @brief builds the message reader of each read endpoint from the messages of its ICD.
/// @param client the client that retrieves the ICDs and the channels of the endpoints.
/// @param endpoints the endpoints to build readers for.
/// @returns CONFIGURATION_ERROR that names the endpoint when it reads no messages and
/// writes no status code or header, when its ICD does not exist, when
/// driver::icd::Reader rejects its messages, or when its status or header channel does
/// not exist, is an index channel, or cannot hold the value. Returns
/// CONFIGURATION_ERROR that names both endpoints when two of them write to one channel
/// (an index channel included). The status and header channels of one endpoint may
/// share an index channel, but not with its message channels. Returns the error of a
/// failed retrieve as is.
[[nodiscard]] std::pair<Readers, x::errors::Error> build_readers(
    const synnax::Synnax &client,
    const std::vector<::synnax::http::ReadEndpoint> &endpoints
);

/// @brief configures an HTTP read task from a Synnax task definition.
/// @param ctx the task context providing access to the Synnax client.
/// @param task the Synnax task definition containing the configuration JSON.
/// @param processor the shared HTTP processor for executing requests.
/// @param reader reads the secrets and certificates of the server of the task.
/// @returns the configured result paired with an error.
std::pair<common::ConfigureResult, x::errors::Error> configure_read(
    const std::shared_ptr<task::Context> &ctx,
    const synnax::task::Task &task,
    const std::shared_ptr<Processor> &processor,
    const secret::Reader &reader
);
}
