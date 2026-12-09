// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <string>
#include <vector>

#include "client/cpp/labjack/json.gen.h"
#include "client/cpp/synnax.h"
#include "x/cpp/json/json.h"

#include "driver/common/write_task.h"
#include "driver/errors/errors.h"
#include "driver/labjack/device/device.h"
#include "driver/labjack/labjack.h"

namespace driver::labjack {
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

    explicit OutputChan(const ::synnax::labjack::BaseWriteChannel &cfg):
        cfg(cfg), enabled(!cfg.disabled) {}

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

    WriteTaskConfig(WriteTaskConfig &&other) noexcept:
        ::synnax::labjack::WriteConfig(std::move(other)),
        outputs(std::move(other.outputs)),
        serial(std::move(other.serial)) {}

    WriteTaskConfig(const WriteTaskConfig &) = delete;

    const WriteTaskConfig &operator=(const WriteTaskConfig &) = delete;

    explicit WriteTaskConfig(
        const std::shared_ptr<synnax::Synnax> &client,
        x::json::Parser &parser
    ):
        ::synnax::labjack::WriteConfig(::synnax::labjack::WriteConfig::parse(parser)) {
        std::unordered_map<synnax::channel::Key, synnax::channel::Key> state_to_cmd;
        for (const auto &parsed: this->channels) {
            auto ch = std::visit(
                [](const auto &c) { return std::make_unique<OutputChan>(c); },
                parsed
            );
            if (!ch->enabled) continue;
            if (ch->cfg.cmd_channel == 0 || ch->cfg.state_channel == 0) {
                parser.field_err(
                    "channels",
                    "output channels must set cmd_channel and state_channel"
                );
                continue;
            }
            state_to_cmd[ch->cfg.state_channel] = ch->cfg.cmd_channel;
            this->outputs[ch->cfg.cmd_channel] = std::move(ch);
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
        for (const auto &c: sy_channels) {
            if (const auto it = state_to_cmd.find(c.key); it != state_to_cmd.end())
                this->outputs[it->second]->bind_remote_info(c);
            if (const auto it = this->outputs.find(c.key); it != this->outputs.end())
                it->second->cmd_ch_name = c.name;
        }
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
                 ch->cmd_ch_name}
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
    /// @brief the API of the device we're writing to. Populated on start and
    /// released on stop.
    std::shared_ptr<device::Device> dev;
    /// @brief the buffer of ports to use for the next write.
    std::vector<const char *> ports_buf;
    /// @brief the buffer of values to use for the next write.
    std::vector<double> values_buf;

    /// @brief acquires the device and writes the current state of every output. A
    /// device that lost power also lost its outputs, so every connect writes them.
    x::errors::Error connect() {
        auto [d, err] = this->devs->acquire(this->cfg.serial);
        if (err) return err;
        this->dev = std::move(d);
        if (const auto write_err = this->write_curr_state_to_dev()) {
            this->dev.reset();
            return write_err;
        }
        return x::errors::NIL;
    }

public:
    explicit WriteSink(
        const std::shared_ptr<device::Manager> &devs,
        WriteTaskConfig cfg
    ):
        Sink(cfg.state_rate, cfg.output_channels(), cfg.data_saving_disabled),
        cfg(std::move(cfg)),
        devs(devs) {}

    /// @brief clears the current write port and values buffer and re-reserves it
    /// to the allocated size.
    void reset_buffer(const size_t alloc) {
        this->ports_buf.clear();
        this->values_buf.clear();
        this->ports_buf.reserve(alloc);
        this->values_buf.reserve(alloc);
    }

    /// @brief claims the device and pulls values to their initial state.
    x::errors::Error start(const std::string &, x::breaker::Breaker &) override {
        return this->connect();
    }

    /// @brief releases the claim on the device.
    x::errors::Error stop() override {
        this->dev.reset();
        return x::errors::NIL;
    }

    x::errors::Error write_curr_state_to_dev() {
        /// pull all values to the initial state (which is the current state).
        this->reset_buffer(this->cfg.outputs.size());
        for (const auto &[_, ch]: this->cfg.outputs) {
            this->ports_buf.push_back(ch->cfg.port.c_str());
            this->values_buf.push_back(
                x::telem::cast<double>(this->chan_state[ch->cfg.state_channel])
            );
        }
        return this->write_buf_to_dev();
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

    /// @brief writes the commands in the frame. After a temporary error, the sink
    /// releases the device, and the next write claims it again.
    x::errors::Error write(x::telem::Frame &frame) override {
        if (this->dev == nullptr)
            if (const auto err = this->connect()) return err;
        const auto &commands = this->convert(frame);
        this->reset_buffer(this->cfg.outputs.size());
        for (const auto &[cmd_key, ch]: this->cfg.outputs)
            if (const auto *value = commands.find(cmd_key, x::telem::FLOAT64_T)) {
                this->ports_buf.push_back(ch->cfg.port.c_str());
                this->values_buf.push_back(x::telem::cast<double>(*value));
            }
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
