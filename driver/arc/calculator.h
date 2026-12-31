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
#include <cstring>
#include <exception>
#include <functional>
#include <future>
#include <map>
#include <memory>
#include <optional>
#include <ranges>
#include <set>
#include <span>
#include <string>
#include <thread>
#include <unordered_map>
#include <unordered_set>
#include <utility>
#include <vector>

#include "absl/log/log.h"

#include "client/cpp/arc/arc.h"
#include "client/cpp/errors/errors.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/mem/local_shared.h"
#include "x/cpp/telem/convert.h"
#include "x/cpp/telem/frame.h"
#include "x/cpp/telem/series.h"
#include "x/cpp/telem/telem.h"

#include "arc/cpp/ir/ir.h"
#include "arc/cpp/runtime/runtime.h"
#include "arc/cpp/stl/channels/state.h"
#include "arc/cpp/stl/join/join.h"
#include "arc/cpp/stl/join/module.h"
#include "driver/arc/units.h"
#include "driver/common/common.h"
#include "driver/common/last_stored.h"

namespace driver::arc {
/// @brief computes the calculated channels that an Arc reads from their base inputs,
/// so that the Arc does not need the Core to compute them.
class Calculator {
public:
    /// @brief returns the newest count stored samples of a channel at or before at and
    /// each later one before the stamp before, as common::samples_from does. It runs on
    /// a thread of its own that can outlive the calculator, so it must own everything
    /// that it uses.
    using ReadStored = std::function<std::pair<x::telem::Frame, x::errors::Error>(
        const ::arc::stl::channels::Digest &ch,
        x::telem::Timestamp at,
        x::telem::Timestamp before,
        size_t count
    )>;

    /// @brief where a calculator sends what it cannot compute.
    struct Hooks {
        /// @brief receives the errors that the nodes of a calculation other than its
        /// join raise. These errors and the errors of joins, which go to warn, share a
        /// limit of one a second, as a failing calculation fails on every frame.
        /// Required.
        ::arc::runtime::scheduler::ErrorHandler on_error;
        /// @brief reads the stored samples that a join holds at its first stamp.
        /// Optional: with none, a join holds no stored sample.
        ReadStored read;
        /// @brief sends a warning once for each input whose stored samples fail to
        /// load, and a warning for a join that fails, within the limit of on_error.
        /// Optional.
        std::function<void(const common::Warning &)> warn;
        /// @brief sets the warning of what the inputs miss: a value, which leaves a
        /// calculation with no output, or the times of samples, which it then skips.
        /// An empty warning clears it. A skip stays in it until the calculations load
        /// again. It is called on the compute thread and must not block. Optional.
        std::function<void(const common::Warning &)> missing;
    };

private:
    // A read that stopped before the join's limit would leave the join a gap, and one
    // that went past it would read samples that the join drops.
    static_assert(common::MOST_SAMPLES == ::arc::stl::join::MOST);
    static_assert(common::MOST_SAMPLE_BYTES == ::arc::stl::join::MOST_BYTES);
    std::vector<synnax::arc::Calculation> calculations;
    ::arc::runtime::Config cfg;
    Hooks hooks;
    /// @brief the unit that the Arc takes each of its channels in.
    UnitUses arc_units;
    /// @brief reports an error of a node of the named calculation, at most once a
    /// second.
    std::function<void(
        const std::string &calculated,
        const ::arc::ir::Node &node,
        const x::errors::Error &err
    )>
        report_error;
    /// @brief the missing inputs of a join, by their index in it, each with why its
    /// stored samples did not load yet, or none.
    using MissingInputs = std::map<size_t, std::string>;
    /// @brief a loaded calculation and the channels it reads.
    struct Module {
        std::shared_ptr<::arc::runtime::Runtime> runtime;
        std::unordered_set<::arc::types::ChannelKey> reads;
        /// @brief the calculated channel.
        ::arc::types::ChannelKey channel = 0;
        /// @brief the unit of the results, as its key in the units of the calculated
        /// channel.
        std::uint16_t unit = 0;
        /// @brief the calculated channel in the unit that the Arc takes it in, or none
        /// when the results are in that unit.
        std::optional<::arc::stl::channels::Digest> read_in;
        /// @brief the primary input of the calculation, whose clock times its results,
        /// or 0 for a calculation that has a clock of its own or none.
        ::arc::types::ChannelKey primary = 0;
        /// @brief the clock of the newest series of primary that named one, or 0 before
        /// the first and after a series that has the time of its group instead. With
        /// no primary, the calculation's own clock, or 0 for one that has none.
        ::arc::types::ChannelKey clock = 0;
        /// @brief true when the newest series of primary has the time of its group.
        bool grouped = false;
        /// @brief the time at which the join of the calculation has an output to make
        /// with no further sample, or none. Shared with the join.
        std::shared_ptr<std::optional<std::int64_t>>
            wake = std::make_shared<std::optional<std::int64_t>>();
        /// @brief the name of the calculated channel.
        std::string name;
        /// @brief the name of the channel of each input of the calculation's join, or
        /// none when it has no join.
        std::vector<std::string> joined;
        /// @brief the computes with a missing input since the last output, up to
        /// MISSING_COMPUTES.
        size_t missing_computes = 0;
        /// @brief the missing inputs that the warning shows.
        MissingInputs shown;
        /// @brief the inputs whose samples lost their times.
        std::vector<::arc::stl::channels::Skip> skips;
        /// @brief the inputs whose samples do not convert to their unit.
        std::vector<::arc::stl::channels::Mix> mixes;
        /// @brief true after a unit conversion stopped at the bounds of its type.
        bool overflowed = false;
    };
    /// @brief the number of computes with a missing input and no output between them
    /// after which the warning shows. Before it, the inputs can still be starting. The
    /// warning of an input whose read failed shows at once.
    static constexpr size_t MISSING_COMPUTES = 4;
    std::vector<Module> modules;
    /// @brief the calculated channels.
    std::set<::arc::types::ChannelKey> computed;
    /// @brief the channels that the calculations read.
    std::set<::arc::types::ChannelKey> inputs;
    /// @brief true once a compute runs after the last open.
    bool used = false;
    /// @brief the inputs that the join of each calculation found missing during the
    /// running compute, once each, in input order. Shared with the joins.
    std::shared_ptr<std::vector<MissingInputs>>
        missing = std::make_shared<std::vector<MissingInputs>>();
    /// @brief true once the missing warning holds the state of this open.
    bool missing_sent = false;
    /// @brief the positions of the times with no group in the frame of the running
    /// compute, in the order of their clocks.
    std::vector<size_t> by_clock;
    /// @brief the positions of the times that the running calculation can use.
    std::vector<size_t> uses;
    /// @brief the positions of all the times with no group in that frame, those of
    /// results included, in the order of their clocks. The times of one clock are in
    /// the order in which they last came, a repeat that the frame left out included.
    std::vector<size_t> on_clocks;

    /// @brief returns the key of the clock that a calculation of channel has when no
    /// input leads all of its outputs: the key of the channel in its Core. No channel
    /// or clock that a Core issues has a key that small.
    static ::arc::types::ChannelKey own_clock(const ::arc::types::ChannelKey channel) {
        return channel & ((1U << 20) - 1);
    }

    /// @brief the clock that a join with no primary sees for each time group of a local
    /// writer, by the id of the writer and the position of the group.
    std::map<std::pair<std::uint64_t, std::uint32_t>, ::arc::types::ChannelKey>
        local_clocks;
    /// @brief the clock that it sees for each grouped result, by the calculated
    /// channel. The group of a result depends on what else its frame holds, and the
    /// frame of a late result has no writer.
    std::map<::arc::types::ChannelKey, ::arc::types::ChannelKey> result_clocks;

    /// @brief gives each series of frame that has the time of a group its clock in
    /// result_clocks or local_clocks in place of the group, and its time the same one.
    /// The keys have the last node key, which no Core has.
    void name_groups(x::telem::Frame &frame) {
        if (frame.groups == nullptr) return;
        std::map<std::uint32_t, ::arc::types::ChannelKey> clocks;
        for (size_t i = 0; i < frame.size(); i++) {
            const auto group = std::exchange(frame.groups->at(i), x::telem::NO_GROUP);
            if (group == x::telem::NO_GROUP) continue;
            const auto key = frame.channels->at(i);
            const auto next = 0xFFF00000U +
                              static_cast<std::uint32_t>(
                                  this->local_clocks.size() + this->result_clocks.size()
                              );
            const auto
                clock = this->computed.contains(key)
                          ? this->result_clocks.try_emplace(key, next).first->second
                          : this->local_clocks.try_emplace({frame.writer, group}, next)
                                .first->second;
            clocks.emplace(group, clock);
            frame.series->at(i).clock = clock;
        }
        if (frame.times == nullptr) return;
        for (auto &t: *frame.times)
            if (const auto it = clocks.find(t.group); it != clocks.end()) {
                t.series.clock = it->second;
                t.group = x::telem::NO_GROUP;
            }
    }

    /// @brief reports whether program has a join with no primary.
    static bool is_automatic(const ::arc::program::Program &program) {
        return std::ranges::any_of(program.nodes, [](const auto &n) {
            return n.type == ::arc::stl::join::TYPE &&
                   ::arc::stl::join::is_automatic(n);
        });
    }

    /// @brief an input of a join node.
    struct JoinInput {
        /// @brief the channel that feeds the input, or 0 when another node feeds it.
        ::arc::types::ChannelKey channel = 0;
        /// @brief true when the input takes the stamps of channel as its samples, as a
        /// time.of node gives them.
        bool times = false;
    };

    /// @brief a join input that stores its samples.
    struct StoredInput {
        ::arc::stl::channels::Digest channel;
        bool times = false;
    };

    /// @brief returns each input of the join node of program, or nothing when it has
    /// no join. Input i reads the channel of the on or time.of node that feeds in_<i>.
    static std::vector<JoinInput> join_inputs(const ::arc::program::Program &program) {
        const auto join = std::ranges::find_if(program.nodes, [](const auto &n) {
            return n.type == ::arc::stl::join::TYPE;
        });
        if (join == program.nodes.end()) return {};
        std::vector<JoinInput> inputs(join->outputs.size());
        for (size_t i = 0; i < inputs.size(); i++) {
            const auto param = "in_" + std::to_string(i);
            for (const auto &e: program.edges) {
                if (e.target.node != join->key || e.target.param != param) continue;
                const auto *source = ::arc::ir::find_node(program, e.source.node);
                if (source == nullptr || source->channels.read.empty()) continue;
                const bool times = source->type == "time.of";
                if (source->type == "on" || times)
                    inputs[i] = {source->channels.read.begin()->first, times};
            }
        }
        return inputs;
    }

    /// @brief reads the stored samples of ch and their stamps with read. Any failure,
    /// thrown ones included, becomes the error of the result. A series that does not
    /// convert to the data type or the unit of ch drops the samples before it, with no
    /// error.
    static ::arc::stl::join::Stored read_one(
        const ReadStored &read,
        const ::arc::stl::channels::Digest &ch,
        const x::telem::Timestamp at,
        const x::telem::Timestamp before,
        const size_t count
    ) {
        ::arc::stl::join::Stored s;
        try {
            auto [frame, err] = read(ch, at, before, count);
            // A calculation of a channel that stores no samples has no history.
            if (err.matches(x::errors::UNSUPPORTED)) return s;
            if (err) {
                s.err = err;
                const auto kind = synnax::errors::classify(err);
                s.retry = kind == synnax::errors::Kind::TRANSIENT ||
                          kind == synnax::errors::Kind::INTERRUPTED;
                return s;
            }
            for (auto [key, series]: frame) {
                if (key != ch.key || series.empty()) continue;
                if (!ch.convert_unit(series)) {
                    s.parts.clear();
                    continue;
                }
                auto [data, convert_err] = x::telem::convert(series, ch.data_type);
                if (convert_err) {
                    // An older sample would hide that this one has no value.
                    s.parts.clear();
                    continue;
                }
                auto time = common::stamps_of(frame, ch.key, series);
                if (!time.has_value()) {
                    s.parts.clear();
                    s.err = x::errors::Error(
                        x::errors::VALIDATION,
                        "The Core sent stored samples of " + ch.name +
                            " without their time."
                    );
                    break;
                }
                s.parts.push_back({std::move(data), std::move(*time)});
            }
        } catch (const std::exception &e) {
            s.err = x::errors::Error(x::errors::INTERNAL, e.what());
        }
        return s;
    }

    /// @brief reads the stored samples of each input in reads with read. The inputs
    /// that read one channel share one read, so its samples and its stamps match.
    static std::vector<::arc::stl::join::Stored> read_all(
        const ReadStored &read,
        const std::vector<std::pair<::arc::stl::join::Load, StoredInput>> &reads,
        const x::telem::Timestamp at,
        const size_t count
    ) {
        std::map<
            std::pair<::arc::types::ChannelKey, std::int64_t>,
            ::arc::stl::join::Stored>
            done;
        std::vector<::arc::stl::join::Stored> out;
        out.reserve(reads.size());
        for (const auto &[load, in]: reads) {
            const auto [it, first] = done.try_emplace(
                {in.channel.key, load.before.nanoseconds()}
            );
            const auto &held = it->second;
            if (first) it->second = read_one(read, in.channel, at, load.before, count);
            auto &s = out.emplace_back();
            s.input = load.input;
            s.err = held.err;
            s.retry = held.retry;
            for (const auto &part: held.parts)
                s.parts.push_back(
                    {(in.times ? part.time : part.data).shallow_copy(),
                     part.time.shallow_copy()}
                );
        }
        return out;
    }

    /// @brief returns the join module of a calculation named calculated whose join
    /// has the given inputs and adds its missing inputs to missing, or null when the
    /// calculation has no join.
    std::pair<std::shared_ptr<::arc::stl::join::Module>, x::errors::Error> join_module(
        const size_t calc,
        const std::string &calculated,
        const std::vector<JoinInput> &inputs,
        const decltype(::arc::runtime::Config::retrieve_channels) &retrieve,
        const std::map<::arc::types::ChannelKey, bool> &loads,
        const std::shared_ptr<std::vector<MissingInputs>> &missing,
        const ::arc::types::ChannelKey clock,
        const std::shared_ptr<std::optional<std::int64_t>> &wake,
        std::vector<std::string> &names
    ) const {
        if (inputs.empty()) return {nullptr, x::errors::NIL};
        std::vector<::arc::types::ChannelKey> keys;
        for (const auto &in: inputs)
            if (in.channel != 0) keys.push_back(in.channel);
        auto [digests, err] = retrieve(keys);
        if (err) return {nullptr, err};
        std::unordered_map<::arc::types::ChannelKey, ::arc::stl::channels::Digest>
            by_key;
        for (auto &d: digests)
            by_key.emplace(d.key, std::move(d));
        // The digest of each input to read, or none for an input with no history: a
        // virtual channel, or a calculation whose value depends on where its read
        // starts.
        std::vector<std::optional<StoredInput>> stored(inputs.size());
        names.assign(inputs.size(), "");
        for (size_t i = 0; i < inputs.size(); i++) {
            const auto it = by_key.find(inputs[i].channel);
            if (it == by_key.end()) {
                names[i] = "input " + std::to_string(i);
                continue;
            }
            names[i] = it->second.name;
            const auto calculated_input = loads.find(it->second.key);
            if (calculated_input == loads.end() ? !it->second.is_virtual
                                                : calculated_input->second)
                stored[i] = StoredInput{it->second, inputs[i].times};
        }
        // Why the read of each input that the join reads again failed.
        auto causes = std::make_shared<MissingInputs>();
        ::arc::stl::join::ModuleConfig join_cfg{
            .load = nullptr,
            .retry_interval = common::unlimited_retry_config(calculated).max_interval,
            .failed = nullptr,
            .missing =
                [missing, causes, calc](const std::span<const size_t> inputs) {
                    for (const auto i: inputs) {
                        const auto cause = causes->find(i);
                        (*missing)[calc][i] = cause == causes->end() ? ""
                                                                     : cause->second;
                    }
                },
            .clock = clock,
            .now = now,
            .wake = [wake](const std::optional<std::int64_t> at) { *wake = at; },
        };
        if (this->hooks.read)
            join_cfg.load = [read = this->hooks.read, stored, causes](
                                const std::vector<::arc::stl::join::Load> &loads,
                                const x::telem::Timestamp at,
                                const size_t count
                            ) {
                causes->clear();
                std::promise<std::vector<::arc::stl::join::Stored>> promise;
                auto result = promise.get_future();
                std::vector<std::pair<::arc::stl::join::Load, StoredInput>> reads;
                for (const auto &load: loads)
                    if (load.input < stored.size() && stored[load.input].has_value())
                        reads.emplace_back(load, *stored[load.input]);
                if (reads.empty()) {
                    promise.set_value({});
                    return result;
                }
                std::thread([read,
                             reads = std::move(reads),
                             at,
                             count,
                             promise = std::move(promise)]() mutable {
                    promise.set_value(read_all(read, reads, at, count));
                }).detach();
                return result;
            };
        join_cfg.failed = [warn = this->hooks.warn,
                           calculated,
                           names,
                           causes,
                           logged = std::map<std::string, std::string>(),
                           warned = std::set<std::string>()](
                              const size_t input,
                              const x::errors::Error &err,
                              const bool retry
                          ) mutable {
            if (retry) {
                (*causes)[input] = err.data();
                auto &last = logged[names[input]];
                if (last == err.message()) return;
                last = err.message();
                LOG(WARNING) << "[arc] failed to load the stored samples of "
                             << names[input] << " for " << calculated << ": " << err;
                return;
            }
            // The samples and the stamps of one channel are two inputs.
            if (!warn || !warned.insert(names[input]).second) return;
            auto description = "Channel " + calculated + " holds no stored sample of " +
                               names[input] + " until its first live sample.";
            if (!err.data().empty()) description += " " + err.data();
            warn({"Failed to load calculation inputs", description});
        };
        return {
            std::make_shared<::arc::stl::join::Module>(std::move(join_cfg)),
            x::errors::NIL
        };
    }

    /// @brief loads a new runtime for each calculation. On error, the calculator keeps
    /// the runtimes it had.
    x::errors::Error open() {
        std::vector<Module> loaded;
        std::set<::arc::types::ChannelKey> loaded_computed;
        std::set<::arc::types::ChannelKey> loaded_inputs;
        // Whether a join loads the history of each calculation.
        std::map<::arc::types::ChannelKey, bool> loads;
        for (const auto &c: this->calculations)
            loads.emplace(c.channel, !c.cumulative);
        auto missing = std::make_shared<std::vector<MissingInputs>>(
            this->calculations.size()
        );
        // A runtime sends the time of an output beside its channels only when the
        // output is stored, so a result with a primary input, or with a clock of its
        // own, loads as one.
        std::unordered_set<::arc::types::ChannelKey> timed;
        auto runtime_cfg = this->cfg;
        const auto in_arc = with_units(this->cfg.retrieve_channels, this->arc_units);
        for (size_t i = 0; i < this->calculations.size(); i++) {
            const auto &c = this->calculations[i];
            const auto retrieve = with_units(
                this->cfg.retrieve_channels,
                c.program_units
            );
            auto [calculated, calc_err] = retrieve({c.channel});
            if (calc_err) return calc_err;
            const auto unit = calculated.empty() ? std::uint16_t{0}
                                                 : calculated[0].unit;
            std::optional<::arc::stl::channels::Digest> read_in;
            if (std::ranges::any_of(this->arc_units, [&c](const auto &use) {
                    return use.channel == c.channel;
                })) {
                auto [read, read_err] = in_arc({c.channel});
                if (read_err) return read_err;
                if (!read.empty() && read[0].unit != unit) read_in = std::move(read[0]);
            }
            auto name = calculated.empty() ? std::to_string(c.channel)
                                           : calculated[0].name;
            std::vector<std::string> joined;
            const auto clock = is_automatic(c.program) ? own_clock(c.channel) : 0;
            auto wake = std::make_shared<std::optional<std::int64_t>>();
            auto [join, join_err] = this->join_module(
                i,
                name,
                join_inputs(c.program),
                retrieve,
                loads,
                missing,
                clock,
                wake,
                joined
            );
            if (join_err) return join_err;
            if (c.primary != 0 || clock != 0) timed.insert(c.channel);
            runtime_cfg.program = c.program;
            runtime_cfg.retrieve_channels =
                [&timed, retrieve](const std::vector<::arc::types::ChannelKey> &keys) {
                    auto digests = retrieve(keys);
                    for (auto &d: digests.first)
                        if (timed.contains(d.key)) d.is_virtual = false;
                    return digests;
                };
            runtime_cfg.sample_time = true;
            runtime_cfg.inputs_joined = join != nullptr;
            runtime_cfg.factories.clear();
            if (join != nullptr) runtime_cfg.factories.push_back(join);
            auto [rt, err] = ::arc::runtime::load(
                runtime_cfg,
                ::arc::runtime::errors::noop_handler,
                [report = this->report_error,
                 name](const ::arc::ir::Node &node, const x::errors::Error &err) {
                    report(name, node, err);
                }
            );
            if (err) return err;
            loaded_computed.insert(c.channel);
            loaded_inputs.insert(rt->read_channels.begin(), rt->read_channels.end());
            std::unordered_set reads(
                rt->read_channels.begin(),
                rt->read_channels.end()
            );
            loaded.push_back(
                {.runtime = std::move(rt),
                 .reads = std::move(reads),
                 .channel = c.channel,
                 .unit = unit,
                 .read_in = std::move(read_in),
                 .primary = clock == 0 ? c.primary : 0,
                 .clock = clock,
                 .wake = std::move(wake),
                 .name = std::move(name),
                 .joined = std::move(joined)}
            );
        }
        this->modules = std::move(loaded);
        this->computed = std::move(loaded_computed);
        this->inputs = std::move(loaded_inputs);
        this->missing = std::move(missing);
        this->missing_sent = false;
        this->used = false;
        return x::errors::NIL;
    }

    /// @brief adds to by_clock the times of frame from index from on that hold a stamp
    /// that no time in by_clock holds. The results of a frame repeat its stamps.
    void add_times(const x::telem::Frame &frame, const size_t from) {
        if (frame.times == nullptr) return;
        const auto &times = *frame.times;
        const auto clock_of = [&times](const size_t i) {
            return times[i].series.clock;
        };
        for (auto i = from; i < times.size(); i++) {
            if (times[i].group != x::telem::NO_GROUP) continue;
            const auto &added = times[i].series;
            const auto on_clock = std::ranges::equal_range(
                this->by_clock,
                added.clock,
                {},
                clock_of
            );
            const auto lower = added.alignment.uint64();
            const auto held = std::ranges::any_of(on_clock, [&](const size_t j) {
                const auto start = times[j].series.alignment.uint64();
                return start <= lower &&
                       lower + added.size() <= start + times[j].series.size();
            });
            if (!held) this->by_clock.insert(on_clock.end(), i);
        }
    }

    /// @brief adds to the times of frame each series that is its own clock, unless
    /// frame holds the times of that clock. A frame can bring the stamps of samples
    /// that wait as the samples of their clock alone.
    static void add_own_times(x::telem::Frame &frame) {
        const auto held = frame.times == nullptr ? 0 : frame.times->size();
        for (size_t i = 0; i < frame.size(); i++) {
            const auto key = frame.channels->at(i);
            const auto &ser = frame.series->at(i);
            if (key == 0 || ser.clock != key) continue;
            auto has = false;
            for (size_t j = 0; j < held && !has; j++)
                has = (*frame.times)[j].group == x::telem::NO_GROUP &&
                      (*frame.times)[j].series.clock == key;
            if (!has) frame.emplace_time(x::telem::NO_GROUP, ser.shallow_copy());
        }
    }

    /// @brief returns the warning of the skips, mixes, and unit overflow of each module
    /// and of the missing inputs that it shows.
    [[nodiscard]] common::Warning missing_warning() const {
        std::string description;
        const auto add = [&description](const std::string &sentence) {
            if (!description.empty()) description += ' ';
            description += sentence;
        };
        for (const auto &m: this->modules) {
            // The samples and the stamps of one channel are two inputs.
            std::set<std::string> named;
            for (const auto &[input, cause]: m.shown) {
                if (!named.insert(m.joined[input]).second) continue;
                add(m.joined[input] + " has no value yet, so " + m.name +
                    " has no output.");
                if (!cause.empty()) add(cause);
            }
        }
        const auto missing = !description.empty();
        for (const auto &m: this->modules)
            for (const auto &skip: m.skips)
                add(::arc::runtime::skipped_samples(m.name, skip));
        for (const auto &m: this->modules)
            for (const auto &mix: m.mixes)
                add(::arc::runtime::mixed_samples(m.name, mix));
        const auto skipped = !description.empty();
        for (const auto &m: this->modules)
            if (m.overflowed) add(::arc::runtime::unit_overflow(m.name));
        if (description.empty()) return {};
        const auto *message = ::arc::runtime::UNIT_OVERFLOW;
        if (missing)
            message = "Input has no value";
        else if (skipped)
            message = ::arc::runtime::SKIPPED_SAMPLES;
        return {message, description};
    }

    /// @brief sets how the newest series of the primary input of m in frame is timed:
    /// by its clock, by its group, as in a frame that a local writer published, or not.
    static void follow_primary(Module &m, const x::telem::Frame &frame) {
        if (m.primary == 0) return;
        for (size_t i = 0; i < frame.size(); i++) {
            if (frame.channels->at(i) != m.primary) continue;
            m.grouped = false;
            if (const auto clock = frame.series->at(i).clock; clock != 0)
                m.clock = clock;
            else if (
                frame.groups != nullptr && frame.groups->at(i) != x::telem::NO_GROUP
            ) {
                m.clock = 0;
                m.grouped = true;
            }
        }
    }

    /// @brief makes the series of key in frame, and the times of frame, which are in
    /// the same order, one series with one time, as a time group has one time.
    static void merge(x::telem::Frame &frame, const ::arc::types::ChannelKey key) {
        if (frame.size() < 2 || frame.times == nullptr) return;
        ::arc::stl::channels::Series data, time;
        for (const auto [k, series]: frame)
            if (k == key)
                ::arc::stl::channels::append_series(
                    data,
                    x::mem::make_local_shared<x::telem::Series>(series.shallow_copy())
                );
        for (const auto &t: *frame.times)
            ::arc::stl::channels::append_series(
                time,
                x::mem::make_local_shared<x::telem::Series>(t.series.shallow_copy())
            );
        if (data == nullptr || time == nullptr) return;
        x::telem::Frame merged(key, std::move(*data));
        merged.emplace_time(x::telem::NO_GROUP, std::move(*time));
        frame = std::move(merged);
    }

    /// @brief returns the part of on_clocks that holds the times of clock in times.
    std::ranges::subrange<std::vector<size_t>::iterator>
    times_on(const std::vector<x::telem::GroupTime> &times, const std::uint32_t clock) {
        return std::ranges::equal_range(
            this->on_clocks,
            clock,
            {},
            [&times](const size_t i) { return times[i].series.clock; }
        );
    }

    /// @brief adds time, the time of a result, to frame, unless frame holds the same
    /// stamps for the same samples. The results of one input repeat its time, and each
    /// calculation takes in all the times of its clock. A time that only holds the
    /// samples of the result does not do, as an average takes the place of its first
    /// sample and the stamp of its last one.
    void add_time(x::telem::Frame &frame, x::telem::Series &&time) {
        if (frame.times == nullptr)
            frame.times = std::make_unique<std::vector<x::telem::GroupTime>>();
        const auto held = this->times_on(*frame.times, time.clock);
        const auto same = std::ranges::find_if(held, [&](const size_t i) {
            const auto &other = (*frame.times)[i].series;
            return other.alignment == time.alignment && other.size() == time.size() &&
                   other.data_type() == time.data_type() &&
                   std::memcmp(other.data(), time.data(), time.byte_size()) == 0;
        });
        if (same != held.end()) {
            std::rotate(same, same + 1, held.end());
            return;
        }
        this->on_clocks.insert(held.end(), frame.times->size());
        frame.emplace_time(x::telem::NO_GROUP, std::move(time));
    }

    /// @brief adds the time of clock that last came in frame to the end of to, which
    /// holds the times of frame on clock, when add_time left out its repeat and another
    /// time follows it. A runtime holds the last time of a clock for the samples that
    /// come in a later frame.
    void repeat_last_time(
        const x::telem::Frame &frame,
        const std::uint32_t clock,
        x::telem::Frame &to
    ) {
        const auto held = this->times_on(*frame.times, clock);
        if (held.empty()) return;
        const auto last = held.back();
        if (last == std::ranges::max(held)) return;
        to.emplace_time(x::telem::NO_GROUP, (*frame.times)[last].series.shallow_copy());
    }

    /// @brief adds to frame the result that the runtime of m wrote to out, with its
    /// time beside the channels: on the clock of m, or as a group of its own when m
    /// is grouped. The stamps repeat stamps of the primary input, so an Arc must not
    /// read them as samples of a channel. A result with neither has no time.
    /// @returns whether out holds samples of the result.
    bool add_result(const Module &m, x::telem::Frame &frame, x::telem::Frame out) {
        if (m.grouped) merge(out, m.channel);
        auto output = false;
        for (auto [key, series]: out) {
            if (key != m.channel) continue;
            series.clock = m.clock;
            series.unit_key = m.unit;
            output = output || !series.empty();
            frame.emplace(key, std::move(series));
        }
        if (!output || out.times == nullptr || (m.clock == 0 && !m.grouped))
            return output;
        auto group = x::telem::NO_GROUP;
        if (m.grouped) {
            group = 0;
            if (frame.groups == nullptr)
                frame.groups = std::make_unique<std::vector<std::uint32_t>>(
                    frame.size(),
                    x::telem::NO_GROUP
                );
            for (const auto g: *frame.groups)
                if (g != x::telem::NO_GROUP) group = std::max(group, g + 1);
            frame.groups->back() = group;
        }
        for (auto &t: *out.times) {
            t.series.clock = m.clock;
            if (m.grouped)
                frame.emplace_time(group, std::move(t.series));
            else
                this->add_time(frame, std::move(t.series));
        }
        return output;
    }

    /// @brief converts each result in frame to the unit that the Arc takes it in, once
    /// every calculation has read it. The Arc loaded before a later unit of the
    /// channel, so it cannot convert from one. A result that does not convert keeps
    /// its unit, and the Arc then warns.
    void convert_results(x::telem::Frame &frame) const {
        for (const auto &m: this->modules) {
            if (!m.read_in.has_value()) continue;
            const auto &read_in = m.read_in.value();
            for (size_t i = 0; i < frame.size(); i++)
                if (frame.channels->at(i) == m.channel)
                    (void) read_in.convert_unit(frame.series->at(i));
        }
    }

public:
    /// @brief loads a runtime for each calculation.
    /// @param calculations the compiled calculations, dependencies first.
    /// @param cfg the runtime config. Its program and factories are not used. Its
    /// retrieve_channels runs only here, so that reset needs no Core.
    /// @param hooks where the calculator sends what it cannot compute.
    /// @param arc_units the unit that the Arc takes each of its channels in. The
    /// results of a channel that it names come in that unit.
    static std::pair<Calculator, x::errors::Error> load(
        const std::vector<synnax::arc::Calculation> &calculations,
        ::arc::runtime::Config cfg,
        Hooks hooks,
        UnitUses arc_units = {}
    ) {
        Calculator calc;
        calc.calculations = calculations;
        calc.arc_units = std::move(arc_units);
        calc.report_error =
            [on_error = hooks.on_error,
             warn = hooks.warn,
             last = std::make_shared<std::chrono::steady_clock::time_point>(
                 std::chrono::steady_clock::now() - x::telem::SECOND.chrono()
             )](const std::string &calculated,
                const ::arc::ir::Node &node,
                const x::errors::Error &err) {
                const auto now = std::chrono::steady_clock::now();
                if (now - *last < x::telem::SECOND.chrono()) return;
                *last = now;
                // The type of a join holds U+0000, so its error names the calculated
                // channel instead.
                if (node.type == ::arc::stl::join::TYPE && warn) {
                    warn(
                        {"Failed to run calculation",
                         calculated + " failed to join its inputs: " + err.data()}
                    );
                    return;
                }
                on_error(node, err);
            };
        calc.hooks = std::move(hooks);
        cfg.factories.clear();
        cfg.rt_handle = nullptr;
        auto digests = std::make_shared<std::unordered_map<
            ::arc::types::ChannelKey,
            ::arc::stl::channels::Digest>>();
        cfg.retrieve_channels = [digests, retrieve = std::move(cfg.retrieve_channels)](
                                    const std::vector<::arc::types::ChannelKey> &keys
                                )
            -> std::pair<std::vector<::arc::stl::channels::Digest>, x::errors::Error> {
            std::vector<::arc::stl::channels::Digest> found;
            for (const auto key: keys)
                if (const auto it = digests->find(key); it != digests->end())
                    found.push_back(it->second);
            if (found.size() == keys.size()) return {found, x::errors::NIL};
            auto [fetched, err] = retrieve(keys);
            if (err) return {{}, err};
            for (const auto &d: fetched)
                digests->emplace(d.key, d);
            return {fetched, x::errors::NIL};
        };
        calc.cfg = std::move(cfg);
        if (const auto err = calc.open()) return {Calculator{}, err};
        return {std::move(calc), x::errors::NIL};
    }

    /// @brief returns the channels to stream for an Arc that reads the given channels.
    /// A calculated channel gives way to the base channels it reads.
    [[nodiscard]] std::vector<::arc::types::ChannelKey>
    streamed(const std::vector<::arc::types::ChannelKey> &reads) const {
        std::set keys(reads.begin(), reads.end());
        keys.insert(this->inputs.begin(), this->inputs.end());
        for (const auto key: this->computed)
            keys.erase(key);
        return {keys.begin(), keys.end()};
    }

    /// @brief returns the calculated channels and the channels they read.
    [[nodiscard]] std::set<::arc::types::ChannelKey> channels() const {
        auto keys = this->computed;
        keys.insert(this->inputs.begin(), this->inputs.end());
        return keys;
    }

    /// @brief returns each calculated channel and the channels it reads, dependencies
    /// first.
    [[nodiscard]] std::vector<
        std::pair<::arc::types::ChannelKey, std::set<::arc::types::ChannelKey>>>
    dependencies() const {
        std::vector<
            std::pair<::arc::types::ChannelKey, std::set<::arc::types::ChannelKey>>>
            deps;
        deps.reserve(this->modules.size());
        for (size_t i = 0; i < this->modules.size(); i++)
            deps.emplace_back(
                this->calculations[i].channel,
                std::set(this->modules[i].reads.begin(), this->modules[i].reads.end())
            );
        return deps;
    }

    /// @brief loads every calculation again if a compute ran since the last load, so
    /// that the next compute starts from a fresh state. On error, the calculator keeps
    /// its runtimes. Call it only while no compute runs.
    x::errors::Error reset() {
        if (!this->used) return x::errors::NIL;
        return this->open();
    }

    /// @brief returns the time of the steady clock, in nanoseconds, which wakes_at and
    /// the joins use.
    static std::int64_t now() { return ::arc::stl::join::Module::steady_now(); }

    /// @brief returns the time of now at which a calculation has work to do with no
    /// further sample, or none. The caller then computes with an empty frame.
    [[nodiscard]] std::optional<std::int64_t> wakes_at() const {
        std::optional<std::int64_t> at;
        for (const auto &m: this->modules) {
            const auto &wake = *m.wake;
            if (wake.has_value() && (!at.has_value() || *wake < *at)) at = wake;
        }
        return at;
    }

    /// @brief adds to frame the series of each calculated channel that its inputs in
    /// frame let it compute, and the time of each to the times of frame. A calculation
    /// reads the series that the ones before it added. A calculation with no input in
    /// frame does not run, unless frame holds the time that an input waits for or its
    /// time to wake has come.
    void compute(x::telem::Frame &frame) {
        this->used = true;
        auto changed = false;
        auto any_output = false;
        this->by_clock.clear();
        add_own_times(frame);
        if (frame.has_times()) {
            const auto &times = *frame.times;
            for (size_t i = 0; i < times.size(); i++)
                if (times[i].group == x::telem::NO_GROUP) this->by_clock.push_back(i);
            std::ranges::sort(this->by_clock, {}, [&times](const size_t i) {
                return std::pair(times[i].series.clock, i);
            });
        }
        this->on_clocks = this->by_clock;
        for (size_t i = 0; i < this->modules.size(); i++) {
            auto &m = this->modules[i];
            const auto &reads = m.reads;
            const auto &wake = *m.wake;
            auto read = wake.has_value() && *wake <= now();
            for (const auto [key, _]: frame)
                if (reads.contains(key)) {
                    read = true;
                    break;
                }
            auto &uses = this->uses;
            uses.clear();
            const auto completes = !this->by_clock.empty() && m.runtime->use_times(
                                                                  *frame.times,
                                                                  this->by_clock,
                                                                  uses
                                                              );
            if (!read && !completes) {
                if (uses.empty()) continue;
                x::telem::Frame held;
                for (const auto j: uses) {
                    const auto &t = (*frame.times)[j];
                    held.emplace_time(t.group, t.series.shallow_copy());
                }
                m.runtime->hold(held);
                continue;
            }
            follow_primary(m, frame);
            auto in = frame.keep([&reads](const ::arc::types::ChannelKey key) {
                return reads.contains(key);
            });
            if (in.has_times())
                for (size_t j = 0; j < in.size(); j++) {
                    const auto clock = in.series->at(j).clock;
                    const auto before = std::span(*in.series).first(j);
                    if (std::ranges::find(before, clock, &x::telem::Series::clock) ==
                        before.end())
                        this->repeat_last_time(frame, clock, in);
                }
            // The times of samples in other frames.
            for (const auto j: uses)
                if (const auto &t = (*frame.times)[j]; !in.timed_by(t))
                    in.emplace_time(t.group, t.series.shallow_copy());
            if (m.primary == 0 && m.clock != 0) this->name_groups(in);
            auto &missing = (*this->missing)[i];
            missing.clear();
            const auto held = frame.times == nullptr ? 0 : frame.times->size();
            const auto output = add_result(m, frame, m.runtime->compute(in));
            this->add_times(frame, held);
            for (auto &skip: m.runtime->take_skips()) {
                m.skips.push_back(std::move(skip));
                changed = true;
            }
            for (auto &mix: m.runtime->take_mixes()) {
                m.mixes.push_back(std::move(mix));
                changed = true;
            }
            if (m.runtime->take_unit_overflow()) {
                m.overflowed = true;
                changed = true;
            }
            if (m.joined.empty()) continue;
            any_output = any_output || output;
            if (output) {
                m.missing_computes = 0;
                changed = changed || !m.shown.empty();
                m.shown.clear();
                continue;
            }
            if (missing.empty()) continue;
            if (m.missing_computes < MISSING_COMPUTES) m.missing_computes++;
            const auto failed = std::ranges::any_of(missing, [](const auto &in) {
                return !in.second.empty();
            });
            if ((m.missing_computes < MISSING_COMPUTES && !failed) ||
                missing == m.shown)
                continue;
            m.shown = missing;
            changed = true;
        }
        this->convert_results(frame);
        const auto clock_at = [&](const size_t i) {
            return (*frame.times)[this->on_clocks[i]].series.clock;
        };
        for (size_t i = 0; i < this->on_clocks.size(); i++)
            if (i == 0 || clock_at(i) != clock_at(i - 1))
                this->repeat_last_time(frame, clock_at(i), frame);
        // A new open sends its state once, so that it replaces the warning of the
        // calculator it replaced. With no join, no input can be missing, so that state
        // is known at the first compute.
        const auto first = !this->missing_sent &&
                           (any_output ||
                            std::ranges::all_of(this->modules, [](const Module &m) {
                                return m.joined.empty();
                            }));
        if (!this->hooks.missing || (!changed && !first)) return;
        this->missing_sent = true;
        this->hooks.missing(this->missing_warning());
    }
};
}
