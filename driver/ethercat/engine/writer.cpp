// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <array>
#include <cstdint>
#include <format>
#include <mutex>
#include <optional>
#include <set>
#include <string>
#include <utility>
#include <vector>

#include "driver/common/common.h"
#include "driver/ethercat/engine/engine.h"
#include "driver/ethercat/errors/errors.h"
#include "driver/ethercat/telem/telem.h"

namespace driver::ethercat::engine {
Engine::Writer::Writer(Engine &engine, std::shared_ptr<Output> output):
    engine(engine), output(std::move(output)) {}

Engine::Writer::~Writer() {
    this->engine.close_output(this->output);
}

Engine::Writer::Transaction::Transaction(const Writer &writer):
    engine(writer.engine),
    lock(writer.engine.write_mu),
    writer(writer),
    at(writer.engine.config.host_clock.steady()) {
    ++this->engine.write_version;
}

x::errors::Error Engine::Writer::Transaction::write(
    const size_t pdo_index,
    const x::telem::SampleValue &value,
    const std::optional<hs_clock::time_point> at
) const {
    auto &out = *this->writer.output;
    if (pdo_index >= out.entries.size())
        return x::errors::Error(
            errors::PDO_MAPPING_ERROR,
            "output index " + std::to_string(pdo_index) + " is out of range for " +
                std::to_string(out.entries.size()) + " registered entries"
        );
    const auto &entry = out.entries[pdo_index];
    const auto &offset = out.offsets[pdo_index];
    telem::write_pdo_from_value(
        this->engine.write_staging.data() + offset.byte,
        offset.bit,
        entry.bit_length,
        entry.data_type,
        value
    );
    auto &command = out.commands[pdo_index];
    const auto arrived = at.value_or(this->at);
    command.at = arrived;
    command.version = this->engine.write_version;
    command.untaken_drop = false;
    this->engine.entry_versions[offset.byte * 8 + offset.bit] = command.version;
    if (out.slaves[command.slave].out.load(std::memory_order_relaxed)) {
        const auto drop_at = arrived + common::MAX_COMMAND_AGE.chrono();
        auto &next = this->engine.next_drop;
        next = std::min(next.value_or(drop_at), drop_at);
    }
    return x::errors::NIL;
}

Engine::Writer::Transaction Engine::Writer::open_tx() const {
    for (auto &slave: this->output->slaves)
        slave.returned.store(false, std::memory_order_relaxed);
    return Transaction(*this);
}

std::vector<size_t> Engine::Writer::dropped() const {
    std::lock_guard lock(this->engine.write_mu);
    std::vector<size_t> entries;
    const auto &commands = this->output->commands;
    for (size_t i = 0; i < commands.size(); ++i)
        if (commands[i].dropped) entries.push_back(i);
    return entries;
}

std::vector<Engine::Writer::Drop> Engine::Writer::take_drops() const {
    std::lock_guard lock(this->engine.write_mu);
    std::vector<Drop> drops;
    auto &out = *this->output;
    for (size_t i = 0; i < out.commands.size(); ++i) {
        if (!std::exchange(out.commands[i].untaken_drop, false)) continue;
        const auto &entry = out.entries[i];
        const auto &offset = out.offsets[i];
        const telem::Decoder decoder(offset.bit, entry.bit_length, entry.data_type);
        std::array<uint8_t, sizeof(uint64_t)> value{};
        decoder.decode(this->engine.write_taken.data() + offset.byte, value.data());
        x::telem::Series taken(entry.data_type, 1);
        taken.write_casted(value.data(), 1, decoder.type());
        drops.push_back({.entry = i, .taken = taken.at(0)});
    }
    return drops;
}

std::string Engine::Writer::warning() const {
    std::set<size_t> dropped;
    for (const auto i: this->dropped())
        dropped.insert(this->output->commands[i].slave);
    std::string msg;
    for (size_t i = 0; i < this->output->slaves.size(); ++i) {
        const auto &slave = this->output->slaves[i];
        std::string sentence;
        if (slave.out.load(std::memory_order_relaxed))
            sentence = out_of_op(
                slave.position,
                slave.name,
                slave.silent.load(std::memory_order_relaxed)
            );
        else if (slave.returned.load(std::memory_order_relaxed))
            sentence = std::format(
                "Module {} ({}) returned{}.",
                slave.position,
                slave.name,
                dropped.contains(i) ? ", and the Driver did not send it the dropped "
                                      "commands"
                                    : " and took the last commanded values"
            );
        else
            continue;
        msg += (msg.empty() ? "" : " ") + sentence;
    }
    return msg;
}
}
