// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include "absl/log/log.h"

#include "driver/pipeline/acquisition.h"
#include "driver/pipeline/control.h"
#include "driver/task/task.h"
#include "streamer.h"
#include "writer.h"

namespace driver::bypass::pipeline {
/// @brief creates the writer factory of the task with the key task. warn shows Core
/// delivery warnings on the task status.
inline std::shared_ptr<::driver::pipeline::WriterFactory> create_writer_factory(
    const std::shared_ptr<task::Context> &ctx,
    const synnax::task::Key &task,
    Warn warn = nullptr
) {
    auto factory = std::make_shared<::driver::pipeline::SynnaxWriterFactory>(
        ctx->client
    );
    if (ctx->bus() == nullptr) {
        VLOG(1) << "[bypass] no bus available, using direct Core writer";
        return factory;
    }
    const auto outage = ctx->outage();
    auto header = ctx->segment_header();
    header.task = task;
    VLOG(1) << "[bypass] wrapping writer factory with bus publish, group="
            << ctx->rack_key();
    return std::make_shared<WriterFactory>(
        factory,
        ctx->bus(),
        ctx->control_states(),
        ctx->rack_key(),
        [client = ctx->client](
            const std::vector<synnax::channel::Key> &keys,
            const std::shared_ptr<freighter::Canceler> &canceler
        ) { return client->channels.retrieve(keys, canceler); },
        ForwarderConfig{
            .budget = ctx->queue_budget(),
            .drop_report_interval = outage.drop_report_interval,
            .drain_timeout = outage.drain_timeout,
            .forward_interval = outage.forward_interval,
            .forward_size = outage.forward_size,
            .warn = std::move(warn),
            .breaker =
                {
                    .base_interval = outage.reopen_interval,
                    .scale = 1.1f,
                    .max_interval = outage.max_reopen_interval,
                },
            .spill_size = outage.spill_size,
        },
        SpoolConfig{.spool = ctx->spool(), .header = std::move(header)}
    );
}

inline std::shared_ptr<::driver::pipeline::StreamerFactory> create_streamer_factory(
    const std::shared_ptr<task::Context> &ctx,
    const x::control::Subject &subject
) {
    auto factory = std::make_shared<::driver::pipeline::SynnaxStreamerFactory>(
        ctx->client
    );
    if (ctx->bus() == nullptr) {
        VLOG(1) << "[bypass] no bus available, using direct Core streamer";
        return factory;
    }
    auto sub = subject;
    if (ctx->rack_key() != 0 && sub.group == 0) sub.group = ctx->rack_key();
    VLOG(1) << "[bypass] wrapping streamer factory with bus subscription, subject="
            << sub.name << ", group=" << sub.group;
    return std::make_shared<StreamerFactory>(
        factory,
        ctx->bus(),
        sub,
        x::breaker::default_config("bypass.streamer." + sub.name)
    );
}
}
