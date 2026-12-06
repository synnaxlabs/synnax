// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <map>
#include <set>
#include <string>
#include <utility>
#include <variant>
#include <vector>

#include "driver/bus/receiver.h"
#include "driver/can/tasks.h"
#include "driver/errors/errors.h"
#include "driver/icd/retrieve.h"
#include "driver/transport/errors.h"

namespace driver::can {
namespace {
/// @returns the filter of the frames of m. A message with no CAN identifier takes
/// every frame.
Filter filter_of(const synnax::icd::Message &m) {
    const auto *binary = std::get_if<synnax::icd::BinaryPayload>(&m.payload);
    if (binary == nullptr || !binary->identifier.has_value()) return Filter{};
    const auto *id = std::get_if<synnax::icd::CANIdentifier>(&*binary->identifier);
    return id == nullptr ? Filter{} : filter(*id);
}
}

Source::Source(
    transport::Opener open,
    icd::Reader reader,
    std::vector<synnax::channel::Channel> bound,
    const bool data_saving_disabled
):
    open(std::move(open)),
    reader(std::move(reader)),
    bound(std::move(bound)),
    data_saving_disabled(data_saving_disabled) {}

synnax::framer::WriterConfig Source::writer_config() const {
    return {
        .channels = this->reader.channels(),
        .mode = common::data_saving_writer_mode(this->data_saving_disabled),
    };
}

std::vector<synnax::channel::Channel> Source::channels() const {
    return this->bound;
}

x::errors::Error Source::start(const std::string &, x::breaker::Breaker &) {
    this->conn = std::make_unique<transport::Connection>(
        transport::Connection::Config{.open = this->open}
    );
    auto guard = this->conn->lock();
    return guard.transport().second.skip(transport::UNREACHABLE_ERROR);
}

x::errors::Error Source::stop() {
    this->conn = nullptr;
    return x::errors::NIL;
}

common::ReadResult Source::read(x::breaker::Breaker &, x::telem::Frame &fr) {
    common::ReadResult res;
    auto guard = this->conn->lock();
    const auto [t, open_err] = guard.transport();
    if (open_err) return {.error = open_err};
    for (std::size_t n = 0; n < bus::BATCH; n++) {
        const auto [chunk, err] = t->read(
            n == 0 ? bus::READ_TIMEOUT : x::telem::TimeSpan::ZERO()
        );
        if (err) {
            guard.fail(err);
            if (n == 0) res.error = err;
            return res;
        }
        if (chunk.data.empty()) return res;
        if (chunk.overruns > 0 && res.warning.empty())
            res.warning = {
                .message = "Dropped frames",
                .description = "The kernel dropped frames that arrived faster than "
                               "the task read them.",
            };
        auto [f, parse_err] = parse(chunk.data);
        if (!parse_err && f.remote) continue;
        this->stamp = std::max(chunk.time, this->stamp + x::telem::NANOSECOND);
        if (!parse_err)
            parse_err = this->reader
                            .read(f.id, f.extended, f.data, this->stamp, fr, bus::BATCH)
                            .second;
        if (!parse_err && !this->reader.failures().empty())
            parse_err = this->reader.failures().front().error;
        if (parse_err && res.warning.empty())
            res.warning = {
                .message = "Failed to decode message",
                .description = parse_err.data(),
            };
    }
    return res;
}

std::pair<common::ConfigureResult, x::errors::Error> configure_entries(
    const std::shared_ptr<task::Context> &ctx,
    const synnax::task::Task &task,
    const synnax::task::PersistConfig &cfg,
    const std::vector<synnax::bus::ReadEntry> &entries,
    const synnax::can::Properties &props,
    const Open &open
) {
    std::set<synnax::icd::Key> icds;
    std::set<synnax::channel::Key> channels;
    for (const auto &entry: entries) {
        icds.insert(entry.icd);
        for (const auto &rm: entry.messages)
            for (const auto &b: rm.bindings)
                if (b.channel != 0) channels.insert(b.channel);
    }
    auto [resources, retrieve_err] = icd::retrieve(*ctx->client, icds, channels);
    if (retrieve_err) return {common::ConfigureResult{}, retrieve_err};
    std::vector<icd::Reader::Source> sources;
    std::vector<Filter> selected;
    sources.reserve(entries.size());
    for (const auto &entry: entries) {
        const auto ic = std::ranges::find(
            resources.icds,
            entry.icd,
            &synnax::icd::ICD::key
        );
        if (ic == resources.icds.end())
            return {
                common::ConfigureResult{},
                x::errors::Error(
                    driver::errors::CONFIGURATION_ERROR,
                    "ICD " + entry.icd.to_string() + " does not exist"
                ),
            };
        sources.push_back({.ic = *ic, .reads = entry.messages});
        for (const auto &rm: entry.messages)
            if (const auto m = std::ranges::find(
                    ic->messages,
                    rm.message,
                    &synnax::icd::Message::key
                );
                m != ic->messages.end())
                selected.push_back(filter_of(*m));
    }
    auto [reader, reader_err] = icd::Reader::create(
        sources,
        resources.channels,
        resources.enumerations
    );
    if (reader_err) return {common::ConfigureResult{}, reader_err};
    std::vector<synnax::channel::Channel> bound;
    bound.reserve(resources.channels.size());
    for (const auto &[_, ch]: resources.channels)
        bound.push_back(ch);
    return {
        common::ConfigureResult{
            .task = std::make_unique<common::ReadTask>(
                task,
                ctx,
                common::unlimited_retry_config(task.name),
                std::make_unique<Source>(
                    [open, props, selected = std::move(selected)] {
                        return open(props, selected);
                    },
                    std::move(reader),
                    std::move(bound),
                    cfg.data_saving_disabled
                )
            ),
            .auto_start = cfg.auto_start,
        },
        x::errors::NIL,
    };
}
}
