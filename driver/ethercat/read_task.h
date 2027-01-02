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
#include <array>
#include <bit>
#include <cmath>
#include <memory>
#include <string>
#include <vector>

#include "client/cpp/ethercat/json.gen.h"
#include "client/cpp/synnax.h"
#include "x/cpp/defer/defer.h"
#include "x/cpp/json/json.h"

#include "driver/common/claims.h"
#include "driver/common/input.h"
#include "driver/common/read_task.h"
#include "driver/common/sample_clock.h"
#include "driver/ethercat/channel/channel.h"
#include "driver/ethercat/engine/engine.h"
#include "driver/ethercat/errors/errors.h"
#include "driver/ethercat/slaves.h"
#include "driver/ethercat/steps.h"
#include "driver/ethercat/telem/telem.h"

namespace driver::ethercat {
/// @brief configuration for EtherCAT read tasks.
struct ReadTaskConfig : common::BaseReadTaskConfig {
    /// @brief the slaves that the channels name.
    Slaves slaves;
    /// @brief configured input channels.
    std::vector<std::unique_ptr<channel::Input>> channels;
    /// @brief the input of each of channels, by position.
    std::vector<common::Input> inputs;
    /// @brief number of samples per channel per batch.
    size_t samples_per_chan = 0;
    /// @brief the values the task writes to each slave when it starts.
    engine::Settings settings;

    ReadTaskConfig(ReadTaskConfig &&other) noexcept:
        BaseReadTaskConfig(std::move(other)),
        slaves(std::move(other.slaves)),
        channels(std::move(other.channels)),
        inputs(std::move(other.inputs)),
        samples_per_chan(other.samples_per_chan),
        settings(std::move(other.settings)) {}

    ReadTaskConfig(const ReadTaskConfig &) = delete;
    const ReadTaskConfig &operator=(const ReadTaskConfig &) = delete;

    explicit ReadTaskConfig(
        const std::shared_ptr<synnax::Synnax> &client,
        x::json::Parser &cfg
    ):
        BaseReadTaskConfig(cfg) {
        if (!cfg.field_has_err("sample_rate") && !cfg.field_has_err("stream_rate")) {
            const auto ratio = telem::whole_ratio(this->sample_rate, this->stream_rate);
            if (!ratio) {
                cfg.field_err(
                    "stream_rate",
                    "sample_rate must be divisible by stream_rate"
                );
                return;
            }
            this->samples_per_chan = *ratio;
        }

        channel::Claims claims;
        common::ChannelClaims channel_claims;
        cfg.iter("channels", [&](x::json::Parser &ch) {
            // The channels share one error list, so an earlier channel's error shows
            // in ch.error().
            const auto errors_before = ch.errors->size();
            const auto parsed = ::synnax::ethercat::parse_read_channel(ch);
            if (ch.errors->size() != errors_before) return;
            const auto &base = ::synnax::ethercat::base(parsed);
            if (base.disabled) return;
            if (base.channel == 0) {
                ch.field_err("channel", "channel must be specified");
                return;
            }
            const auto *slave = this->slaves.resolve(*client, base.device, ch);
            if (slave == nullptr) return;
            auto channel = channel::make_input(parsed, *slave, ch);
            if (channel == nullptr) return;
            if (!channel_claims.claim(
                    client->channels,
                    ch,
                    "channel",
                    base.channel,
                    telem::format_index_sub_index(
                        channel->entry.index,
                        channel->entry.sub_index
                    ) + " on module " +
                        slave->name
                ))
                return;
            claims.claim(channel->entry, *slave, ch);
            auto &reading = channel->input.settings;
            reading = common::reading_settings(ch.get_json());
            if (const auto &cal = channel->calibration)
                reading["calibration"] = {
                    cal->index,
                    cal->gain_sub_index,
                    cal->offset_sub_index,
                    cal->divisor,
                    cal->raw_offset,
                };
            this->channels.push_back(std::move(channel));
        });

        if (cfg.has("startup_parameters"))
            cfg.iter("startup_parameters", [&](x::json::Parser &s) {
                const auto *slave = this->slaves.resolve(
                    *client,
                    s.field<std::optional<::synnax::ethercat::slave::Key>>("device"),
                    s
                );
                if (slave == nullptr) return;
                auto &params = this->settings[slave->position];
                s.iter("parameters", [&params](x::json::Parser &param) {
                    params.push_back(slave::StartupParameter::parse(param));
                });
                // A parameter can set the range of an entry.
                for (const auto &ch: this->channels)
                    if (ch->entry.slave_position == slave->position)
                        ch->input.settings["startup_parameters"].push_back(
                            s.get_json().value("parameters", x::json::json::array())
                        );
            });

        if (cfg.error()) return;

        if (this->channels.empty()) {
            cfg.field_err("channels", "task must have at least one enabled channel");
            return;
        }
        check_read_size(cfg, this->samples_per_chan, this->channels.size());
        if (cfg.error()) return;

        channel::sort_by_position(this->channels);

        std::vector<synnax::channel::Key> keys;
        keys.reserve(this->channels.size());
        for (const auto &ch: this->channels)
            keys.push_back(ch->synnax_key);

        auto [synnax_channels, ch_err] = client->channels.retrieve(keys);
        if (ch_err) {
            cfg.field_err("channels", ch_err.data());
            return;
        }

        this->inputs.reserve(this->channels.size());
        for (size_t i = 0; i < this->channels.size(); i++) {
            const auto &ch = *this->channels[i];
            auto &input = this->inputs.emplace_back(ch.input);
            input.ch = std::move(synnax_channels[i]);
            if (!ch.calibration || input.scale) continue;
            const auto &dt = input.ch.data_type;
            if (dt == x::telem::FLOAT32_T || dt == x::telem::FLOAT64_T) continue;
            cfg.field_err(
                "channels",
                "channel " + synnax::channel::display_name(input.ch) + " is " +
                    dt.name() +
                    ", but a calibrated channel must be float32 or float64. Pick a "
                    "float channel."
            );
        }
        if (const auto err = common::bind_inputs(
                client->channels,
                client->scales,
                this->inputs
            ))
            cfg.field_err("channels", err.data());
    }

    static std::pair<ReadTaskConfig, x::errors::Error> parse(
        const std::shared_ptr<synnax::Synnax> &client,
        const synnax::task::Task &task
    ) {
        auto parser = x::json::Parser(task.config);
        ReadTaskConfig cfg(client, parser);
        return {std::move(cfg), parser.error()};
    }

    /// @brief configuration for opening a synnax writer for the task. One bus cycle
    /// times every channel, so the stored channels share one time group.
    [[nodiscard]] synnax::framer::WriterConfig writer_config() const {
        return common::one_group_writer_config(
            common::channels_of(this->inputs),
            common::data_saving_writer_mode(this->data_saving_disabled)
        );
    }
};

/// @brief source implementation for EtherCAT read tasks.
class ReadTaskSource final : public common::Source {
    ReadTaskConfig cfg;
    std::shared_ptr<engine::Engine> engine;
    std::unique_ptr<StartSteps> steps;
    std::unique_ptr<engine::Engine::Reader> reader;
    /// @brief the calibration of a channel, from the gain and offset that its slave
    /// held at start().
    struct Line {
        /// @brief the position of the channel.
        size_t position;
        double slope;
        double offset;
    };
    /// @brief the line of each calibrated channel.
    std::vector<Line> calibrations;
    /// @brief the bus cycle time of each sample in the latest read.
    x::telem::Series times;
    /// @brief the number of time groups of the writer: 1, or 0 when every channel is
    /// virtual.
    const size_t groups;

    /// @brief reads the gain and offset of each calibrated channel from its slave on
    /// the running bus.
    x::errors::Error calibrate() {
        this->calibrations.clear();
        for (size_t pos = 0; pos < this->cfg.channels.size(); pos++) {
            const auto &ch = this->cfg.channels[pos];
            if (!ch->calibration) continue;
            const auto &c = *ch->calibration;
            std::array<float, 2> values{};
            const std::array sub_indexes{c.gain_sub_index, c.offset_sub_index};
            for (size_t i = 0; i < values.size(); i++) {
                auto [bits, err] = this->engine->read(
                    ch->entry.slave_position,
                    c.index,
                    sub_indexes[i]
                );
                if (err)
                    return {
                        err,
                        errors::sentence(
                            "Failed to read the calibration of channel " +
                            synnax::channel::display_name(this->cfg.inputs[pos].ch) +
                            ": " + err.data()
                        ),
                    };
                values[i] = std::bit_cast<float>(bits);
            }
            const auto [slope, offset] = c.line(values[0], values[1]);
            this->calibrations.push_back({pos, slope, offset});
        }
        return x::errors::NIL;
    }

public:
    /// @param steps sends the steps of each start of the task.
    explicit ReadTaskSource(
        std::shared_ptr<engine::Engine> eng,
        ReadTaskConfig cfg,
        std::unique_ptr<StartSteps> steps = std::make_unique<StartSteps>()
    ):
        cfg(std::move(cfg)),
        engine(std::move(eng)),
        steps(std::move(steps)),
        times(x::telem::TIMESTAMP_T, this->cfg.samples_per_chan),
        groups(this->cfg.writer_config().time_groups.size()) {}

    x::errors::Error
    start(const std::string &cmd_key, x::breaker::Breaker &cancel) override {
        const auto start = this->engine->begin_start(
            cancel,
            this->steps->begin(cmd_key)
        );
        // The task answers the start once this returns, so no step may follow.
        x::defer::defer flushed([this] { this->steps->flush(); });
        const auto [slaves, discover_err] = this->engine->discover(start);
        if (discover_err) return discover_err;
        const auto [moves, bind_err] = this->cfg.slaves.bind(slaves);
        if (bind_err) return bind_err;
        for (const auto &ch: this->cfg.channels)
            ch->entry.slave_position = moves.at(ch->entry.slave_position);
        engine::Settings settings;
        for (auto &[pos, params]: this->cfg.settings)
            settings[moves.at(pos)] = std::move(params);
        this->cfg.settings = std::move(settings);

        std::vector<pdo::Entry> entries;
        entries.reserve(this->cfg.channels.size());
        for (const auto &ch: this->cfg.channels)
            entries.push_back(ch->entry);

        auto [rdr, err] = this->engine->open_reader(
            entries,
            this->cfg.sample_rate,
            this->cfg.samples_per_chan,
            start,
            this->cfg.settings
        );
        if (err) return err;
        this->reader = std::move(rdr);
        if (auto calibration_err = this->calibrate()) {
            this->reader.reset();
            return calibration_err;
        }
        return x::errors::NIL;
    }

    x::errors::Error stop() override {
        this->reader.reset();
        return x::errors::NIL;
    }

    common::ReadResult
    read(x::breaker::Breaker &breaker, x::telem::Frame &fr) override {
        common::ReadResult res;
        common::initialize_frame(
            fr,
            this->cfg.inputs,
            this->groups,
            this->cfg.samples_per_chan
        );
        for (auto &ser: *fr.series)
            ser.clear();
        if (fr.times != nullptr)
            for (auto &t: *fr.times)
                t.series.clear();
        this->times.clear();
        if (res.error = this->reader->read(breaker, fr, this->times); res.error) {
            fr.clear();
            return res;
        }
        if (!breaker.running()) {
            fr.clear();
            return res;
        }
        if (auto description = this->reader->warning(); !description.empty())
            res.warning = {
                .message = "Dropped samples",
                .description = std::move(description),
            };
        else
            res.warning = unapplied_warning(this->reader->unapplied());
        if (this->times.empty()) {
            fr.clear();
            return res;
        }
        for (const auto &[position, slope, offset]: this->calibrations)
            fr.series->at(position).map_inplace([slope, offset](const double v) {
                return v * slope + offset;
            });
        if (fr.times != nullptr)
            for (auto &t: *fr.times)
                t.series.write(this->times);
        return res;
    }

    [[nodiscard]] synnax::framer::WriterConfig writer_config() const override {
        return cfg.writer_config();
    }

    [[nodiscard]] std::vector<common::Input> inputs() const override {
        return this->cfg.inputs;
    }
};
}
