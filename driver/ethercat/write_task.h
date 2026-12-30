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
#include <iterator>
#include <memory>
#include <mutex>
#include <set>
#include <vector>

#include "client/cpp/ethercat/json.gen.h"
#include "client/cpp/synnax.h"
#include "x/cpp/defer/defer.h"
#include "x/cpp/json/json.h"

#include "driver/common/holders.h"
#include "driver/common/write_task.h"
#include "driver/ethercat/channel/channel.h"
#include "driver/ethercat/engine/engine.h"
#include "driver/ethercat/slaves.h"
#include "driver/ethercat/steps.h"
#include "driver/ethercat/telem/telem.h"

namespace driver::ethercat {
/// @brief configuration for EtherCAT write tasks.
struct WriteTaskConfig : ::synnax::ethercat::WriteConfig {
    /// @brief the slaves that the channels name.
    Slaves slaves;
    /// @brief configured output channels.
    std::vector<std::unique_ptr<channel::Output>> outputs;

    WriteTaskConfig(WriteTaskConfig &&other) noexcept:
        ::synnax::ethercat::WriteConfig(std::move(other)),
        slaves(std::move(other.slaves)),
        outputs(std::move(other.outputs)) {}

    WriteTaskConfig(const WriteTaskConfig &) = delete;
    const WriteTaskConfig &operator=(const WriteTaskConfig &) = delete;

    explicit WriteTaskConfig(
        const std::shared_ptr<synnax::Synnax> &client,
        x::json::Parser &cfg
    ):
        ::synnax::ethercat::WriteConfig(::synnax::ethercat::WriteConfig::parse(cfg)) {
        if (cfg.error()) return;
        channel::Claims claims;
        for (std::size_t i = 0; i < this->channels.size(); ++i) {
            const auto &base = ::synnax::ethercat::base(this->channels[i]);
            if (base.disabled) continue;
            const auto path = "channels." + std::to_string(i) + ".";
            const auto *slave = this->slaves.resolve(*client, base.device, cfg, path);
            if (slave == nullptr) continue;
            auto output = channel::make_output(this->channels[i], *slave, cfg, path);
            if (output == nullptr) continue;
            claims.claim(output->entry, *slave, cfg, path);
            this->outputs.push_back(std::move(output));
        }

        if (cfg.error()) return;

        if (this->outputs.empty()) {
            cfg.field_err("channels", "task must have at least one enabled channel");
            return;
        }

        channel::sort_by_position(this->outputs);
        std::vector<synnax::channel::Key> keys;
        for (const auto &ch: this->outputs) {
            keys.push_back(ch->command_key);
            if (ch->state_key != 0) keys.push_back(ch->state_key);
        }
        auto [chs, err] = client->channels.retrieve(keys);
        if (err) {
            cfg.field_err("channels", err.data());
            return;
        }
        std::unordered_map<synnax::channel::Key, synnax::channel::Channel> by_key;
        for (auto &ch: chs)
            by_key.emplace(ch.key, std::move(ch));
        for (const auto &out: this->outputs) {
            const auto &command = by_key.at(out->command_key);
            out->command_name = command.name;
            out->command_unit = common::unit_of(command);
            if (out->state_key != 0) out->state = by_key.at(out->state_key);
        }
    }

    static std::pair<WriteTaskConfig, x::errors::Error> parse(
        const std::shared_ptr<synnax::Synnax> &client,
        const synnax::task::Task &task
    ) {
        auto parser = x::json::Parser(task.config);
        WriteTaskConfig cfg(client, parser);
        return {std::move(cfg), parser.error()};
    }

    /// @brief returns the command and state channel of each output.
    [[nodiscard]] std::vector<common::Sink::Output> output_channels() const {
        std::vector<common::Sink::Output> outs;
        outs.reserve(this->outputs.size());
        for (const auto &out: this->outputs)
            outs.push_back(
                {out->command_key,
                 out->state,
                 out->entry.data_type,
                 out->command_name,
                 out->command_unit}
            );
        return outs;
    }
};

/// @brief sink implementation for EtherCAT write tasks.
class WriteTaskSink final : public common::Sink {
    WriteTaskConfig cfg;
    std::shared_ptr<engine::Engine> engine;
    std::unique_ptr<StartSteps> steps;
    /// @brief the task that claims the outputs.
    const synnax::task::Task task;
    /// @brief the claims of every write task of the integration.
    common::OutputClaims outputs;
    /// @brief the claim on each output. Set on start and released on stop, after the
    /// writer.
    std::vector<std::unique_ptr<common::Holders::Claim>> claims;
    std::unique_ptr<engine::Engine::Writer> writer;
    /// @brief the arrival times of the next write.
    pipeline::ArrivalTimes times;

    /// @brief claims each output of the task by its slave and address. It claims all of
    /// them or none.
    x::errors::Error claim_outputs() {
        std::vector<std::unique_ptr<common::Holders::Claim>> taken;
        for (const auto &out: this->cfg.outputs) {
            const auto address = telem::format_index_sub_index(
                out->entry.index,
                out->entry.sub_index
            );
            auto [claims, err] = this->outputs.claim(
                this->task,
                out->slave.value().to_string(),
                out->slave_name,
                {{.key = address, .name = "entry " + address}}
            );
            if (err) return err;
            std::ranges::move(claims, std::back_inserter(taken));
        }
        this->claims = std::move(taken);
        return x::errors::NIL;
    }

    /// @brief finds the slaves on the bus and opens the writer of the outputs.
    x::errors::Error
    open_writer(const std::string &cmd_key, x::breaker::Breaker &cancel) {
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
        for (const auto &ch: this->cfg.outputs)
            ch->entry.slave_position = moves.at(ch->entry.slave_position);

        std::vector<engine::Engine::Writer::Entry> entries;
        entries.reserve(this->cfg.outputs.size());
        for (const auto &ch: this->cfg.outputs)
            entries.push_back({.entry = ch->entry, .stop_value = ch->stop_value});
        auto [wtr, err] = this->engine->open_writer(
            entries,
            this->cfg.execution_rate,
            start,
            [this] { this->warning_changed(); }
        );
        if (err) return err;
        this->writer = std::move(wtr);
        return x::errors::NIL;
    }

public:
    /// @param task the task that claims the outputs while the sink runs.
    /// @param outputs the claims of every write task of the integration.
    /// @param steps sends the steps of each start of the task.
    explicit WriteTaskSink(
        std::shared_ptr<engine::Engine> eng,
        WriteTaskConfig cfg,
        synnax::task::Task task,
        common::OutputClaims outputs,
        std::unique_ptr<StartSteps> steps = std::make_unique<StartSteps>()
    ):
        Sink(cfg.state_rate, cfg.output_channels(), cfg.data_saving_disabled),
        cfg(std::move(cfg)),
        engine(std::move(eng)),
        steps(std::move(steps)),
        task(std::move(task)),
        outputs(std::move(outputs)) {}

    /// @returns the error of common::OutputClaims::claim when another task holds an
    /// output.
    x::errors::Error
    start(const std::string &cmd_key, x::breaker::Breaker &cancel) override {
        if (auto err = this->claim_outputs()) return err;
        if (auto err = this->open_writer(cmd_key, cancel)) {
            this->claims.clear();
            return err;
        }
        return x::errors::NIL;
    }

    x::errors::Error stop() override {
        this->writer.reset();
        this->claims.clear();
        return x::errors::NIL;
    }

    [[nodiscard]] common::Warning held_warning() override {
        if (auto description = this->writer->warning(); !description.empty())
            return {
                .message = "Interrupted outputs",
                .description = std::move(description)
            };
        return unapplied_warning(this->writer->unapplied());
    }

    [[nodiscard]] std::vector<synnax::channel::Key> held_drops() override {
        std::vector<synnax::channel::Key> channels;
        for (const auto i: this->writer->dropped())
            channels.push_back(this->cfg.outputs[i]->command_key);
        return channels;
    }

    /// @brief reads the state of the outputs. The state of an output whose command the
    /// engine dropped goes back to the latest value that its slave took.
    x::errors::Error read(
        x::breaker::Breaker &breaker,
        x::telem::Frame &frame,
        pipeline::Authorities &authorities
    ) override {
        {
            std::lock_guard lock(this->chan_state_lock);
            for (const auto &[entry, taken]: this->writer->take_drops())
                if (const auto &state = this->cfg.outputs[entry]->state)
                    this->chan_state[state->key] = state->data_type.cast(taken);
        }
        return Sink::read(breaker, frame, authorities);
    }

    void arrived(const pipeline::ArrivalTimes &times) override { this->times = times; }

    x::errors::Error write(x::telem::Frame &frame) override {
        const auto &commands = this->convert(frame);
        {
            // read() locks the state and then the engine, so the transaction ends
            // before set_state() locks the state.
            const auto tx = this->writer->open_tx();
            for (size_t i = 0; i < this->cfg.outputs.size(); ++i) {
                const auto &ch = this->cfg.outputs[i];
                const auto *value = commands.find(ch->command_key, ch->entry.data_type);
                if (value == nullptr) continue;
                const auto at = this->times.of(ch->command_key);
                if (auto err = tx.write(i, *value, at); err) return err;
            }
        }
        this->set_state();
        return x::errors::NIL;
    }
};
}
