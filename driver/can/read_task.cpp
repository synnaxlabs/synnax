// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <chrono>
#include <cstddef>
#include <map>
#include <memory>
#include <set>
#include <string>
#include <utility>
#include <variant>
#include <vector>

#include "client/cpp/synnax.h"

#include "driver/bus/inputs.h"
#include "driver/bus/receiver.h"
#include "driver/can/tasks.h"
#include "driver/errors/errors.h"
#include "driver/icd/retrieve.h"
#include "driver/transport/errors.h"

namespace driver::can {
namespace {
/// @returns the warning about the losses that drops counts, or an empty warning when
/// it counts none. It names only the kinds of loss, so its text stays the same from
/// read to read.
common::Warning dropped(const Drops &drops) {
    std::string description;
    const auto add = [&description](const std::string &cause) {
        if (!description.empty()) description += ' ';
        description += cause;
    };
    if (drops.queue > 0)
        add("The task dropped frames that arrived faster than it read them.");
    if (drops.host > 0)
        add("The host dropped frames that arrived faster than the Driver read the "
            "bus.");
    if (drops.transfers > 0)
        add("A message of several frames did not arrive whole, because a frame was "
            "lost or its transfer stopped early.");
    if (description.empty()) return {};
    return {
        .message = drops.queue > 0 || drops.host > 0 ? "Dropped frames"
                                                     : "Lost messages",
        .description = description,
    };
}
}

Source::Source(
    Subscribe subscribe,
    icd::Reader reader,
    Requester requester,
    std::vector<common::Input> bound,
    const bool data_saving_disabled
):
    subscribe(std::move(subscribe)),
    reader(std::move(reader)),
    requester(std::move(requester)),
    bound(std::move(bound)),
    data_saving_disabled(data_saving_disabled) {}

synnax::framer::WriterConfig Source::writer_config() const {
    return {
        .channels = this->reader.channels(),
        .mode = common::data_saving_writer_mode(this->data_saving_disabled),
        .time_groups = this->reader.time_groups(),
    };
}

std::vector<common::Input> Source::inputs() const {
    return this->bound;
}

x::errors::Error Source::start(const std::string &, x::breaker::Breaker &) {
    auto [sub, err] = this->subscribe();
    if (err) return err;
    this->sub = std::move(sub);
    this->reader.reset_unseen();
    this->requester.reset();
    return x::errors::NIL;
}

x::errors::Error Source::stop() {
    this->sub = nullptr;
    return x::errors::NIL;
}

common::ReadResult Source::read(x::breaker::Breaker &, x::telem::Frame &fr) {
    const auto [drops, err] = this->sub->read(
        this->messages,
        this->requester.wait(),
        bus::BATCH
    );
    if (err) {
        // The device may have reset while the bus was down, so the start requests and
        // the requests go out again as soon as the bus is back.
        this->requester.reset();
        return {.error = err};
    }
    common::ReadResult res{.warning = dropped(drops)};
    const auto parse = [this, &fr](const auto &m) {
        this->stamp = std::max(m.time, this->stamp + x::telem::NANOSECOND);
        const auto [i, parse_err] = this->reader.read(
            m.id,
            m.extended,
            m.payload(),
            this->stamp,
            fr,
            bus::BATCH
        );
        if (i.has_value()) this->requester.received(*i, m.id, m.extended);
        return parse_err;
    };
    for (const auto &m: this->messages) {
        auto parse_err = std::visit(parse, m);
        bool missing = false;
        if (!parse_err && !this->reader.failures().empty()) {
            const auto &failure = this->reader.failures().front();
            parse_err = failure.error;
            missing = failure.missing;
        }
        if (!parse_err || !res.warning.empty()) continue;
        res.warning = {
            .message = "Failed to decode message",
            .description = parse_err.data(),
        };
        if (missing)
            res.warning.description += ". The task also skips the channels that it "
                                       "writes with the field. If the device can send "
                                       "a message this short, set a default in the ICD "
                                       "for each field past its end.";
    }
    this->requester.send(this->sub->session());
    if (res.warning.empty()) res.warning = this->requester.warning();
    res.note = icd::unseen_note(this->reader.unseen());
    return res;
}

std::pair<common::ConfigureResult, x::errors::Error> configure_entries(
    const std::shared_ptr<task::Context> &ctx,
    const synnax::task::Task &task,
    const synnax::task::PersistConfig &cfg,
    const std::vector<synnax::bus::ReadEntry> &entries,
    const bus::Device<synnax::can::bus::Bus> &dev,
    const std::shared_ptr<Sessions> &sessions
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
    std::vector<Selector> selected;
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
                m != ic->messages.end()) {
                if (const auto err = check_fd(dev, *ic, *m))
                    return {common::ConfigureResult{}, err};
                auto [s, err] = selector(*ic, *m);
                if (err) return {common::ConfigureResult{}, err};
                selected.push_back(s);
            }
    }
    auto [reader, reader_err] = icd::Reader::create(
        sources,
        resources.channels,
        resources.enumerations
    );
    if (reader_err) return {common::ConfigureResult{}, reader_err};
    auto [requester, requester_err] = Requester::create(
        dev,
        entries,
        resources.icds,
        resources.enumerations,
        std::chrono::steady_clock::now
    );
    if (requester_err) return {common::ConfigureResult{}, requester_err};
    auto bound = bus::inputs_of(entries, resources, dev.key);
    if (const auto err = common::bind_inputs(
            ctx->client->channels,
            ctx->client->scales,
            bound
        ))
        return {common::ConfigureResult{}, err};
    return {
        common::ConfigureResult{
            .task = std::make_unique<common::ReadTask>(
                task,
                ctx,
                common::unlimited_retry_config(task.name),
                std::make_unique<Source>(
                    [sessions,
                     props = dev.props,
                     report = report_status(ctx),
                     selected = std::move(selected)]()
                        -> std::pair<std::unique_ptr<Subscription>, x::errors::Error> {
                        return sessions->subscribe(props, report, selected);
                    },
                    std::move(reader),
                    std::move(requester),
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
