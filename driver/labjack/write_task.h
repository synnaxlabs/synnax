// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <format>
#include <optional>
#include <string>
#include <utility>
#include <vector>

#include "client/cpp/labjack/json.gen.h"
#include "client/cpp/scale/scale.h"
#include "client/cpp/synnax.h"
#include "x/cpp/curve/inverse.h"
#include "x/cpp/json/json.h"
#include "x/cpp/spatial/types.gen.h"

#include "driver/common/claims.h"
#include "driver/common/holders.h"
#include "driver/common/output.h"
#include "driver/common/write_task.h"
#include "driver/errors/errors.h"
#include "driver/labjack/device/device.h"
#include "driver/labjack/labjack.h"
#include "driver/labjack/registers.h"

namespace driver::labjack {
/// @returns the range in volts of the analog outputs of the device model.
inline x::spatial::ClosedBounds output_range(const std::string &model) {
    return {.lower = 0, .upper = model == T8 ? 10.0 : 5.0};
}

/// @brief configuration for an output channel on a LabJack device.
struct OutputChan {
    /// @brief the parsed generated wire configuration for the channel.
    const ::synnax::labjack::BaseWriteChannel cfg;
    /// @brief whether the channel is enabled.
    const bool enabled;
    /// @brief the synnax channel object for the state channel.
    synnax::channel::Channel state_ch;
    /// @brief the name of the command channel.
    std::string cmd_ch_name;
    /// @brief the unit of the command channel.
    synnax::channel::Unit cmd_ch_unit;
    /// @brief the key of the scale that turns the volts of the output into the unit of
    /// its commands, or nullopt when a command is the value of the port.
    std::optional<synnax::scale::Key> scale;
    /// @brief the inverse of scale over the range of the output.
    std::optional<x::curve::Inverse> inverse;

    explicit OutputChan(
        const ::synnax::labjack::BaseWriteChannel &cfg,
        const std::optional<synnax::scale::Key> scale = std::nullopt
    ):
        cfg(cfg), enabled(!cfg.disabled), scale(scale) {}

    /// @brief binds cluster information about the channel after it has been
    /// externally fetched.
    void bind_remote_info(const synnax::channel::Channel &state_ch) {
        this->state_ch = state_ch;
    }
};

/// @brief the configuration for opening a write task.
struct WriteTaskConfig : ::synnax::labjack::WriteConfig {
    /// @brief configurations for the enabled channels, keyed by command channel.
    std::map<synnax::channel::Key, std::unique_ptr<OutputChan>> outputs;
    /// @brief the serial number that the task opens the device by.
    std::string serial;
    /// @brief the name of the device.
    std::string device_name;

    WriteTaskConfig(WriteTaskConfig &&other) noexcept:
        ::synnax::labjack::WriteConfig(std::move(other)),
        outputs(std::move(other.outputs)),
        serial(std::move(other.serial)),
        device_name(std::move(other.device_name)) {}

    WriteTaskConfig(const WriteTaskConfig &) = delete;

    const WriteTaskConfig &operator=(const WriteTaskConfig &) = delete;

    explicit WriteTaskConfig(
        const std::shared_ptr<synnax::Synnax> &client,
        x::json::Parser &parser
    ):
        ::synnax::labjack::WriteConfig(::synnax::labjack::WriteConfig::parse(parser)) {
        std::unordered_map<synnax::channel::Key, synnax::channel::Key> state_to_cmd;
        common::ChannelClaims states, cmds;
        for (size_t i = 0; i < this->channels.size(); i++) {
            auto ch = std::visit(
                [](const auto &c) {
                    if constexpr (requires { c.scale; })
                        return std::make_unique<OutputChan>(c, c.scale);
                    else
                        return std::make_unique<OutputChan>(c);
                },
                this->channels[i]
            );
            if (!ch->enabled) continue;
            const auto path = "channels." + std::to_string(i);
            const auto &port = ch->cfg.port;
            if (changes_device(port))
                parser.field_err(
                    path + ".port",
                    register_name(port) +
                        " changes the device itself. Select an output port."
                );
            if (ch->cfg.cmd_channel == 0 || ch->cfg.state_channel == 0) {
                parser.field_err(
                    "channels",
                    "output channels must set cmd_channel and state_channel"
                );
                continue;
            }
            const auto cmd = ch->cfg.cmd_channel;
            const auto state = ch->cfg.state_channel;
            if (!states.claim(
                    client->channels,
                    parser,
                    path + ".state_channel",
                    state,
                    port
                ) ||
                !cmds.claim(client->channels, parser, path + ".cmd_channel", cmd, port))
                continue;
            this->outputs.emplace(cmd, std::move(ch));
            state_to_cmd[state] = cmd;
        }
        if (this->outputs.empty()) {
            parser.field_err("channels", "task must have at least one enabled channel");
            return;
        }
        if (!this->device.has_value()) {
            parser.field_err("device", "task must have a device");
            return;
        }
        const auto [dev, dev_err] = client->labjack.devices.retrieve(*this->device);
        if (dev_err) {
            parser.field_err("device", "failed to retrieve device: " + dev_err.data());
            return;
        }
        this->serial = std::to_string(dev.serial);
        this->device_name = dev.name;
        std::vector<synnax::channel::Key> keys;
        keys.reserve(2 * this->outputs.size());
        for (const auto &[_, ch]: this->outputs) {
            keys.push_back(ch->cfg.state_channel);
            keys.push_back(ch->cfg.cmd_channel);
        }
        const auto [sy_channels, ch_err] = client->channels.retrieve(keys);
        if (ch_err) {
            parser.field_err(
                "channels",
                "failed to retrieve channels: " + ch_err.data()
            );
            return;
        }
        std::vector<common::ScaledOutput> scaled;
        for (const auto &c: sy_channels) {
            if (const auto it = state_to_cmd.find(c.key); it != state_to_cmd.end())
                this->outputs[it->second]->bind_remote_info(c);
            const auto it = this->outputs.find(c.key);
            if (it == this->outputs.end()) continue;
            it->second->cmd_ch_name = synnax::channel::display_name(c);
            it->second->cmd_ch_unit = common::unit_of(c);
            if (const auto &scale = it->second->scale; scale.has_value())
                scaled.push_back({c, *scale, output_range(dev.model)});
        }
        auto [inverses, scale_err] = common::invert_scales(client->scales, scaled);
        if (scale_err) parser.field_err("channels", scale_err.data());
        for (auto &[key, inverse]: inverses)
            this->outputs.at(key)->inverse = std::move(inverse);
    }

    /// @brief parses the configuration from the given Synnax task.
    /// @returns a configuration and error if one occurs. If x::errors::Error is not
    /// NIL, then validation failed and the configuration is invalid.
    static std::pair<WriteTaskConfig, x::errors::Error> parse(
        const std::shared_ptr<synnax::Synnax> &client,
        const synnax::task::Task &task
    ) {
        auto parser = x::json::Parser(task.config);
        return {WriteTaskConfig(client, parser), parser.error()};
    }

    /// @brief returns the command and state channel of each output.
    [[nodiscard]] std::vector<common::Sink::Output> output_channels() const {
        std::vector<common::Sink::Output> outs;
        outs.reserve(this->outputs.size());
        for (const auto &[_, ch]: this->outputs)
            outs.push_back(
                {ch->cfg.cmd_channel,
                 ch->state_ch,
                 x::telem::FLOAT64_T,
                 ch->cmd_ch_name,
                 ch->cmd_ch_unit}
            );
        return outs;
    }
};

/// @brief an implementation of the common task sink that writes data to a LabJack
/// device.
class WriteSink final : public common::Sink {
    /// @brief the configuration for the sink.
    const WriteTaskConfig cfg;
    /// @brief acquires the device on each start.
    const std::shared_ptr<device::Manager> devs;
    /// @brief the task that claims the outputs.
    const synnax::task::Task task;
    /// @brief the claims of every write task of the integration.
    common::OutputClaims outputs;
    /// @brief the device that the task writes to. Set on start and released on stop.
    std::shared_ptr<device::Device> dev;
    /// @brief the claim on each output. Set on start and released on stop.
    std::vector<std::unique_ptr<common::Holders::Claim>> claims;
    /// @brief the buffer of ports to use for the next write.
    std::vector<const char *> ports_buf;
    /// @brief the buffer of values to use for the next write.
    std::vector<double> values_buf;

    /// @brief acquires the device.
    x::errors::Error acquire() {
        auto [d, err] = this->devs->acquire(this->cfg.serial);
        if (err) return err;
        this->dev = std::move(d);
        return x::errors::NIL;
    }

    /// @brief claims each output of the task by its address, since one output has
    /// several names, such as FIO4 and DIO4.
    x::errors::Error claim_outputs() {
        std::vector<const char *> ports;
        ports.reserve(this->cfg.outputs.size());
        for (const auto &[_, ch]: this->cfg.outputs)
            ports.push_back(ch->cfg.port.c_str());
        std::vector<int> addrs(ports.size());
        if (auto err = this->dev->names_to_addrs(
                ports.size(),
                ports.data(),
                addrs.data(),
                nullptr
            ))
            return err;
        std::vector<common::OutputClaims::Output> outs;
        outs.reserve(ports.size());
        for (std::size_t i = 0; i < ports.size(); i++)
            outs.push_back({
                .serial = this->cfg.serial,
                .device = this->cfg.device_name,
                .key = std::to_string(addrs[i]),
                .name = ports[i],
            });
        auto [taken, err] = this->outputs.claim(this->task, outs);
        this->claims = std::move(taken);
        return err;
    }

public:
    /// @param task the task that claims the outputs while the sink runs.
    /// @param outputs the claims of every write task of the integration.
    explicit WriteSink(
        const std::shared_ptr<device::Manager> &devs,
        WriteTaskConfig cfg,
        synnax::task::Task task,
        common::OutputClaims outputs
    ):
        Sink(cfg.state_rate, cfg.output_channels(), cfg.data_saving_disabled),
        cfg(std::move(cfg)),
        devs(devs),
        task(std::move(task)),
        outputs(std::move(outputs)) {}

    void reset_buffer(const size_t alloc) {
        this->ports_buf.clear();
        this->values_buf.clear();
        this->ports_buf.reserve(alloc);
        this->values_buf.reserve(alloc);
    }

    /// @brief claims the device and the outputs. The outputs keep the values the device
    /// has until a command comes.
    /// @returns the error of common::OutputClaims::claim when another task holds an
    /// output.
    x::errors::Error start(const std::string &, x::breaker::Breaker &) override {
        if (auto err = this->acquire()) return err;
        auto err = this->claim_outputs();
        if (err) this->dev.reset();
        return err;
    }

    /// @brief releases the claims on the device and the outputs.
    x::errors::Error stop() override {
        this->claims.clear();
        this->dev.reset();
        return x::errors::NIL;
    }

    /// @brief flushes the current value buffer to the LabJack device, executing the
    /// write.
    [[nodiscard]] x::errors::Error write_buf_to_dev() const {
        int err_addr = 0;
        auto locs = this->ports_buf;
        return this->dev->e_write_names(
            static_cast<int>(this->ports_buf.size()),
            locs.data(),
            this->values_buf.data(),
            &err_addr
        );
    }

    /// @brief writes the commands in the frame, and only to the commanded outputs.
    /// After a temporary error, the sink releases the device, and the next write
    /// claims it again. Skips a command that no signal of its output gives, and warns
    /// with it.
    x::errors::Error write(x::telem::Frame &frame) override {
        if (this->dev == nullptr)
            if (const auto err = this->acquire()) return err;
        const auto &commands = this->convert(frame);
        this->reset_buffer(this->cfg.outputs.size());
        std::string skipped;
        for (const auto &[cmd_key, ch]: this->cfg.outputs) {
            const auto *value = commands.find(cmd_key, x::telem::FLOAT64_T);
            if (value == nullptr) continue;
            const auto command = x::telem::cast<double>(*value);
            const auto signal = ch->inverse.has_value() ? ch->inverse->evaluate(command)
                                                        : command;
            if (!signal.has_value()) {
                const auto [lower, upper] = ch->inverse->values();
                skipped += std::format(
                    "Channel {} takes {:g} to {:g} through its scale, and the command "
                    "was {:g}. ",
                    ch->cmd_ch_name,
                    lower,
                    upper,
                    command
                );
                this->refuse(cmd_key);
                continue;
            }
            this->ports_buf.push_back(ch->cfg.port.c_str());
            this->values_buf.push_back(*signal);
        }
        if (!skipped.empty())
            this->warn(with_invalid(
                this->take_warning(),
                {
                    .message = "Skipped out-of-range command",
                    .description = skipped +
                                   "Send a value inside the range, or pick another "
                                   "scale.",
                }
            ));
        if (this->ports_buf.empty()) return x::errors::NIL;
        if (const auto err = this->write_buf_to_dev()) {
            if (err.matches(errors::TEMPORARY_HARDWARE_ERROR)) this->dev.reset();
            return err;
        }
        this->set_state();
        return x::errors::NIL;
    }
};
}
