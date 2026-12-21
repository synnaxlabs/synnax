// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <cstdint>
#include <memory>
#include <optional>
#include <utility>
#include <vector>

#include "absl/log/log.h"

#include "client/cpp/synnax.h"

#include "driver/bypass/pipeline/factory.h"

namespace driver::bypass::pipeline {
ReadStored read_stored(const std::shared_ptr<synnax::Synnax> &client) {
    return [client](
               const std::vector<std::uint32_t> &channels,
               const x::telem::Timestamp time,
               const std::shared_ptr<freighter::Canceler> &canceler
           ) -> std::pair<std::optional<x::telem::TimeRange>, x::errors::Error> {
        if (channels.empty()) return {std::nullopt, x::errors::NIL};
        auto [iter, err] = client->telem.open_iterator(
            {
                .channels = {channels.front()},
                .bounds = {time, x::telem::TIMESTAMP_MAX},
            },
            canceler
        );
        if (err) return {std::nullopt, err};
        std::optional<x::telem::TimeRange> range;
        auto [ok, s_err] = iter.seek_ge(time);
        if (!s_err && ok) {
            // A read of one span ends at the bounds of that span, so the read takes the
            // whole chunk to get the end of its series.
            auto [read, n_err] = iter.next();
            s_err = n_err;
            for (size_t i = 0; read && !s_err && i < iter.value.size(); i++)
                if (iter.value.channels->at(i) == channels.front()) {
                    const auto &tr = iter.value.series->at(i).time_range;
                    if (tr.start <= time && tr.end > time)
                        range = x::telem::TimeRange{time, tr.end};
                    break;
                }
        }
        const auto c_err = iter.close();
        if (s_err) return {std::nullopt, s_err};
        if (c_err) return {std::nullopt, c_err};
        return {range, x::errors::NIL};
    };
}

ReadSamples read_samples(const std::shared_ptr<synnax::Synnax> &client) {
    return [client](
               const std::uint32_t index,
               const x::telem::TimeRange bounds,
               const std::shared_ptr<freighter::Canceler> &canceler
           ) -> std::pair<std::vector<x::telem::Timestamp>, x::errors::Error> {
        auto [iter, err] = client->telem.open_iterator(
            {.channels = {index}, .bounds = bounds},
            canceler
        );
        if (err) return {{}, err};
        std::vector<x::telem::Timestamp> samples;
        auto [ok, s_err] = iter.seek_ge(bounds.start);
        while (!s_err && ok) {
            auto [read, n_err] = iter.next();
            s_err = n_err;
            if (!read || s_err) break;
            for (size_t i = 0; i < iter.value.size(); i++) {
                if (iter.value.channels->at(i) != index) continue;
                const auto &series = iter.value.series->at(i);
                for (size_t j = 0; j < series.size(); j++)
                    samples.emplace_back(series.at<std::int64_t>(static_cast<int>(j)));
            }
        }
        const auto c_err = iter.close();
        if (s_err) return {{}, s_err};
        if (c_err) return {{}, c_err};
        std::ranges::sort(samples);
        return {samples, x::errors::NIL};
    };
}

std::shared_ptr<::driver::pipeline::WriterFactory> create_writer_factory(
    const std::shared_ptr<task::Context> &ctx,
    const synnax::task::Key &task,
    Warn warn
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
            .warn = std::move(warn),
            .breaker =
                {
                    .base_interval = outage.reopen_interval,
                    .scale = 1.1f,
                    .max_interval = outage.max_reopen_interval,
                },
            .spill_size = outage.spill_size,
            .read_stored = read_stored(ctx->client),
            .read_samples = read_samples(ctx->client),
        },
        SpoolConfig{.spool = ctx->spool(), .header = std::move(header)}
    );
}

std::shared_ptr<::driver::pipeline::StreamerFactory> create_streamer_factory(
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
