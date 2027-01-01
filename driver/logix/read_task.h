// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <algorithm>
#include <chrono>
#include <cstddef>
#include <limits>
#include <memory>
#include <optional>
#include <set>
#include <string>
#include <tuple>
#include <utility>
#include <vector>

#include "client/cpp/logix/controller/types.gen.h"
#include "client/cpp/logix/json.gen.h"
#include "client/cpp/synnax.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/loop/loop.h"
#include "x/cpp/telem/convert.h"
#include "x/cpp/telem/frame.h"
#include "x/cpp/telem/telem.h"

#include "driver/common/claims.h"
#include "driver/common/common.h"
#include "driver/common/input.h"
#include "driver/common/read_task.h"
#include "driver/common/status.h"
#include "driver/logix/address/address.h"
#include "driver/logix/connection/batch.h"
#include "driver/logix/connection/connection.h"
#include "driver/logix/errors/errors.h"
#include "driver/logix/locator.h"
#include "driver/logix/problems.h"
#include "driver/logix/tags/reader.h"
#include "driver/logix/value/value.h"
#include "driver/task/task.h"

namespace driver::logix {
/// @brief a tag that a task reads into a channel.
struct InputChan {
    /// @brief the name of the tag as the user typed it.
    std::string tag;
    address::Address address;
};

struct ReadTaskConfig : common::BaseReadTaskConfig {
    synnax::logix::controller::Key controller;
    /// @brief whether a bad value of a float channel writes NaN. Otherwise, a bad value
    /// skips the read for every stored channel.
    bool nan_fill_enabled = false;
    std::vector<InputChan> channels;
    /// @brief the input of each of channels, by position.
    std::vector<common::Input> inputs;
    /// @brief the number of samples to read on each iteration.
    std::size_t samples_per_chan = 0;

    ReadTaskConfig(
        const std::shared_ptr<synnax::Synnax> &client,
        x::json::Parser &parser
    ):
        common::BaseReadTaskConfig(parser),
        nan_fill_enabled(parser.field<bool>("nan_fill_enabled", false)),
        samples_per_chan(this->chan_samples_per_read()) {
        const auto device = parser.field<std::optional<synnax::logix::controller::Key>>(
            "device"
        );
        if (!device.has_value()) parser.field_err("device", "this field is required");
        const auto device_key = device.has_value() ? device->to_string() : "";
        common::ChannelClaims claims;
        std::vector<std::pair<x::json::Parser, synnax::channel::Key>> bindings;
        parser.iter("channels", [&](x::json::Parser &cp) {
            const auto channel = synnax::logix::ReadChannel::parse(cp);
            if (channel.disabled) return;
            auto [address, err] = address::parse(channel.tag);
            if (err) cp.field_err("tag", err.data());
            if (channel.channel == 0)
                cp.field_err("channel", "channel must be specified");
            else
                claims.claim(
                    client->channels,
                    cp,
                    "channel",
                    channel.channel,
                    channel.tag
                );
            bindings.emplace_back(cp, channel.channel);
            this->channels.push_back({channel.tag, std::move(address)});
            this->inputs.push_back({
                .scale = channel.scale,
                .raw = channel.raw,
                .settings = common::reading_settings(cp.get_json(), device_key),
            });
        });
        if (this->channels.empty())
            parser.field_err("channels", "task must have at least one enabled channel");
        if (!parser.ok()) return;
        check_read_size(parser, this->samples_per_chan, this->channels.size());
        this->controller = device.value();
        if (const auto err = Locator(client, this->controller).locate().second)
            parser.field_err("device", common::config_err_description(err));
        std::vector<synnax::channel::Key> keys;
        keys.reserve(bindings.size());
        for (const auto &[_, key]: bindings)
            keys.push_back(key);
        auto [retrieved, err] = client->channels.retrieve(keys);
        if (err) {
            parser.field_err("channels", "failed to retrieve channels: " + err.data());
            return;
        }
        for (std::size_t i = 0; i < retrieved.size(); i++) {
            if (const auto &dt = retrieved[i].data_type; !value::is_channel_type(dt))
                bindings[i].first.field_err(
                    "channel",
                    "must be a numeric channel, not a " + dt.name() + " channel"
                );
            this->inputs[i].ch = std::move(retrieved[i]);
        }
        if (const auto scale_err = common::bind_inputs(
                client->channels,
                client->scales,
                this->inputs
            ))
            parser.field_err("channels", scale_err.data());
    }

    static std::pair<ReadTaskConfig, x::errors::Error> parse(
        const std::shared_ptr<synnax::Synnax> &client,
        const synnax::task::Task &task
    ) {
        auto parser = x::json::Parser(task.config);
        ReadTaskConfig cfg(client, parser);
        return {std::move(cfg), parser.error()};
    }
};

/// @brief how long every sample must be late before a task warns that it is slow. One
/// late sample is normal on a busy network.
constexpr std::chrono::seconds SLOW_WARNING_DELAY{1};

/// @brief the warning of a task whose reads take longer than its sample period. It
/// holds no measured rate, so its text stays the same from read to read.
const common::Warning SLOW_WARNING{
    .message = "Reading slower than the sample rate",
    .description = "The controller answers too slowly for the sample rate. Lower the "
                   "sample rate, or put the values that you read together in one "
                   "array.",
};

/// @brief reads the tags of a task from one controller at the sample rate.
class ReadTaskSource final : public common::Source {
    const ReadTaskConfig cfg;
    Locator locator;
    const std::vector<connection::Group> groups;
    /// @brief outlives reader, whose requests count in it.
    connection::Batch batch;
    /// @brief where reader looks for the controller.
    connection::Config config;
    std::unique_ptr<tags::Reader> reader;
    /// @brief whether the last read lost the controller, which can have moved.
    bool lost = false;
    x::loop::Timer timer;
    /// @brief when the first of the late samples in a row ended, or nothing when the
    /// last sample was on time.
    std::optional<std::chrono::steady_clock::time_point> late_since;
    /// @brief the samples of each channel in the current read.
    std::vector<x::telem::Series> samples;
    /// @brief the time of each sample of the timed channels in the current read.
    std::vector<x::telem::Timestamp> stamps;
    /// @brief the first problem of each channel in the current read.
    std::vector<x::errors::Error> faults;
    /// @brief names the integer channels of float values in the current read.
    std::set<std::string> truncated;

    /// @brief points the reader at the address of the controller in the Core.
    x::errors::Error locate() {
        auto [found, err] = this->locator.locate();
        if (err) return err;
        if (this->reader != nullptr && found == this->config) return x::errors::NIL;
        std::vector<address::Address> addresses;
        addresses.reserve(this->cfg.channels.size());
        for (const auto &ch: this->cfg.channels)
            addresses.push_back(ch.address);
        this->reader = std::make_unique<tags::Reader>(
            addresses,
            found,
            this->batch,
            this->groups
        );
        this->config = std::move(found);
        return x::errors::NIL;
    }

    /// @brief reads every tag once and adds a sample to each channel. Skips every
    /// stored channel when one of them has a bad value.
    x::errors::Error sample() {
        if (this->lost)
            if (auto err = this->locate()) return err;
        const auto start = x::telem::Timestamp::now();
        const auto err = this->reader->read();
        this->lost = err.matches(errors::TEMPORARY_ERROR);
        if (err) return err;
        const auto time = x::telem::Timestamp::midpoint(
            start,
            x::telem::Timestamp::now()
        );
        const auto &readings = this->reader->results();
        std::vector<std::optional<x::telem::SampleValue>> values(readings.size());
        bool skipped = false;
        for (std::size_t i = 0; i < readings.size(); i++) {
            const auto &input = this->cfg.inputs[i];
            const auto &ch = input.ch;
            const auto read_type = input.read_type();
            auto [value, problem] = readings[i];
            if (!problem) {
                std::tie(value, problem) = x::telem::convert(value, read_type);
                if (problem)
                    problem = x::errors::Error(
                        problem,
                        "its value does not fit in a " + read_type.name() + " channel"
                    );
            }
            if (!problem) {
                const auto type = x::telem::DataType::infer(readings[i].value);
                if (x::telem::truncates(type, read_type))
                    this->truncated.insert(common::typed_name(ch));
                values[i] = value;
                continue;
            }
            if (!this->faults[i]) this->faults[i] = problem;
            if (this->cfg.nan_fill_enabled && (ch.data_type == x::telem::FLOAT32_T ||
                                               ch.data_type == x::telem::FLOAT64_T))
                values[i] = read_type.cast(std::numeric_limits<double>::quiet_NaN());
            else if (!ch.is_virtual)
                skipped = true;
        }
        for (std::size_t i = 0; i < values.size(); i++)
            if (values[i].has_value() &&
                (this->cfg.inputs[i].ch.is_virtual || !skipped))
                this->samples[i].write(values[i].value());
        if (!skipped) this->stamps.push_back(time);
        return x::errors::NIL;
    }

    /// @brief waits for the next sample period, and notes whether this one was late.
    void wait(x::breaker::Breaker &breaker) {
        if (this->timer.wait(breaker).second)
            this->late_since.reset();
        else if (!this->late_since.has_value())
            this->late_since = std::chrono::steady_clock::now();
    }

    /// @brief starts a new sample period, for a task that did not read for a while.
    void restart_timer() {
        this->timer = x::loop::Timer(this->cfg.sample_rate);
        this->late_since.reset();
    }

    /// @returns whether every sample has been late for SLOW_WARNING_DELAY.
    [[nodiscard]] bool slow() const {
        return this->late_since.has_value() &&
               std::chrono::steady_clock::now() - this->late_since.value() >=
                   SLOW_WARNING_DELAY;
    }

public:
    /// @param groups the connections that the task may open.
    ReadTaskSource(
        std::shared_ptr<synnax::Synnax> client,
        ReadTaskConfig cfg,
        std::vector<connection::Group> groups
    ):
        cfg(std::move(cfg)),
        locator(std::move(client), this->cfg.controller),
        groups(std::move(groups)),
        timer(this->cfg.sample_rate) {
        this->samples.reserve(this->cfg.inputs.size());
        for (const auto &input: this->cfg.inputs)
            this->samples.emplace_back(input.read_type(), this->cfg.samples_per_chan);
    }

    [[nodiscard]] synnax::framer::WriterConfig writer_config() const override {
        return common::one_group_writer_config(
            common::channels_of(this->cfg.inputs),
            common::data_saving_writer_mode(this->cfg.data_saving_disabled)
        );
    }

    [[nodiscard]] std::vector<common::Input> inputs() const override {
        return this->cfg.inputs;
    }

    /// @brief retrieves the controller again, so a new address takes effect. A
    /// controller that is off does not stop the start.
    x::errors::Error start(const std::string &, x::breaker::Breaker &) override {
        this->batch.resume();
        this->lost = false;
        this->locator.forget();
        this->restart_timer();
        return this->locate();
    }

    void interrupt() override { this->batch.interrupt(); }

    x::errors::Error stop() override {
        this->reader.reset();
        return x::errors::NIL;
    }

    common::ReadResult
    read(x::breaker::Breaker &breaker, x::telem::Frame &fr) override {
        common::ReadResult res;
        for (auto &s: this->samples)
            s.clear();
        this->stamps.clear();
        this->faults.assign(this->cfg.channels.size(), x::errors::NIL);
        this->truncated.clear();
        for (std::size_t i = 0; i < this->cfg.samples_per_chan; i++) {
            if (res.error = this->sample(); res.error) {
                this->restart_timer();
                break;
            }
            this->wait(breaker);
        }
        fr.clear();
        const auto timed = std::ranges::any_of(this->cfg.inputs, [](const auto &in) {
            return !in.ch.is_virtual;
        });
        for (std::size_t i = 0; i < this->samples.size(); i++)
            if (!this->samples[i].empty())
                fr.emplace(this->cfg.inputs[i].ch.key, this->samples[i].deep_copy());
        if (timed && !this->stamps.empty())
            fr.emplace_time(0, x::telem::Series(this->stamps));
        Problems problems;
        for (std::size_t i = 0; i < this->faults.size(); i++)
            if (this->faults[i])
                problems.add(
                    synnax::channel::display_name(this->cfg.inputs[i].ch),
                    this->cfg.channels[i].tag,
                    this->faults[i]
                );
        res.warning = problems.warning("Received bad values");
        if (this->slow() && res.warning.empty()) res.warning = SLOW_WARNING;
        res.truncated = std::move(this->truncated);
        return res;
    }
};
}
