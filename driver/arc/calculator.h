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
#include <exception>
#include <functional>
#include <future>
#include <memory>
#include <optional>
#include <set>
#include <span>
#include <string>
#include <thread>
#include <unordered_map>
#include <unordered_set>
#include <utility>
#include <vector>

#include "client/cpp/arc/arc.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/convert.h"
#include "x/cpp/telem/frame.h"
#include "x/cpp/telem/series.h"
#include "x/cpp/telem/telem.h"

#include "arc/cpp/ir/ir.h"
#include "arc/cpp/runtime/runtime.h"
#include "arc/cpp/stl/join/module.h"
#include "driver/common/common.h"

namespace driver::arc {
/// @brief computes the calculated channels that an Arc reads from their base inputs,
/// so that the Arc does not need the Core to compute them.
class Calculator {
public:
    /// @brief returns the newest stored samples of a channel and the stamps of its
    /// index, as an iterator reads them. It runs on a thread of its own that can
    /// outlive the calculator, so it must own everything that it uses.
    using ReadStored = std::function<std::pair<x::telem::Frame, x::errors::Error>(
        const ::arc::runtime::state::ChannelDigest &
    )>;

    /// @brief where a calculator sends what it cannot compute.
    struct Hooks {
        /// @brief receives the errors that the nodes of a calculation other than its
        /// join raise. These errors and the errors of joins, which go to warn, share a
        /// limit of one a second, as a failing calculation fails on every frame.
        /// Required.
        ::arc::runtime::scheduler::ErrorHandler on_error;
        /// @brief reads the stored samples that a join holds at its first pass.
        /// Optional: with none, a join holds no stored sample.
        ReadStored read;
        /// @brief sends a warning once, for a failed read or a join that fails.
        /// Optional.
        std::function<void(const common::Warning &)> warn;
        /// @brief sets the warning of the inputs that leave a calculation with no
        /// output, which shows while they stay stale. An empty warning clears it. It is
        /// called on the compute thread and must not block. Optional.
        std::function<void(const common::Warning &)> stale;
    };

private:
    std::vector<synnax::arc::Calculation> calculations;
    ::arc::runtime::Config cfg;
    Hooks hooks;
    /// @brief reports an error of a node of the named calculation, at most once a
    /// second.
    std::function<void(
        const std::string &calculated,
        const ::arc::ir::Node &node,
        const x::errors::Error &err
    )>
        report_error;
    /// @brief a loaded calculation and the channels it reads.
    struct Module {
        std::shared_ptr<::arc::runtime::Runtime> runtime;
        std::unordered_set<::arc::types::ChannelKey> reads;
        /// @brief the calculated channel.
        ::arc::types::ChannelKey channel = 0;
        /// @brief the primary input of the calculation, whose clock times its results.
        ::arc::types::ChannelKey primary = 0;
        /// @brief the clock of the newest series of primary that named one, or 0 before
        /// the first and after a series that has the time of its group instead.
        ::arc::types::ChannelKey clock = 0;
        /// @brief the name of the calculated channel.
        std::string name;
        /// @brief the name of the channel of each input of the calculation's join, or
        /// none when it has no join.
        std::vector<std::string> joined;
    };
    std::vector<Module> modules;
    /// @brief the calculated channels.
    std::set<::arc::types::ChannelKey> computed;
    /// @brief the channels that the calculations read.
    std::set<::arc::types::ChannelKey> inputs;
    /// @brief true once a compute runs after the last open.
    bool used = false;
    /// @brief the arrival of the frame that the running compute computes, which every
    /// join reads. Shared with the joins, so a move of the calculator keeps it.
    std::shared_ptr<x::telem::Timestamp>
        arrival = std::make_shared<x::telem::Timestamp>(0);
    /// @brief the inputs that the join of each calculation found stale during the
    /// running compute, once each. Shared with the joins.
    std::shared_ptr<std::vector<std::vector<::arc::stl::join::Stale>>>
        found = std::make_shared<std::vector<std::vector<::arc::stl::join::Stale>>>();
    /// @brief the stale inputs of each calculation that the stale warning shows.
    std::vector<std::vector<::arc::stl::join::Stale>> shown;
    /// @brief true once the stale warning holds the state of this open.
    bool stale_sent = false;

    /// @brief returns the channel that feeds each input of the join node of program,
    /// or nothing when it has no join. The channel of input i is the channel of the on
    /// node that feeds in_<i>, or 0 when another node feeds it.
    static std::vector<::arc::types::ChannelKey>
    join_channels(const ::arc::program::Program &program) {
        const auto join = std::ranges::find_if(program.nodes, [](const auto &n) {
            return n.type == ::arc::stl::join::TYPE;
        });
        if (join == program.nodes.end()) return {};
        std::vector<::arc::types::ChannelKey> channels(join->outputs.size(), 0);
        for (size_t i = 0; i < channels.size(); i++) {
            const auto param = "in_" + std::to_string(i);
            for (const auto &e: program.edges) {
                if (e.target.node != join->key || e.target.param != param) continue;
                const auto *source = ::arc::ir::find_node(program, e.source.node);
                if (source != nullptr && source->type == "on" &&
                    !source->channels.read.empty())
                    channels[i] = source->channels.read.begin()->first;
            }
        }
        return channels;
    }

    /// @brief appends to stamps the stamps of the samples of s, a series of key in
    /// frame, which a read holds under the clock of s.
    /// @returns whether frame holds all of them.
    static bool append_stamps(
        std::vector<std::int64_t> &stamps,
        const x::telem::Frame &frame,
        const ::arc::types::ChannelKey key,
        const x::telem::Series &s
    ) {
        const auto append = [&stamps, &s](const x::telem::Series &time) {
            const auto lower = time.alignment.uint64(), at = s.alignment.uint64();
            if (at < lower || at - lower > time.size() ||
                s.size() > time.size() - (at - lower))
                return false;
            const auto values = time.values<std::int64_t>();
            const auto first = values.begin() + static_cast<std::ptrdiff_t>(at - lower);
            stamps.insert(
                stamps.end(),
                first,
                first + static_cast<std::ptrdiff_t>(s.size())
            );
            return true;
        };
        if (s.clock == key) return append(s);
        if (s.clock == 0 || frame.times == nullptr) return false;
        return std::ranges::any_of(*frame.times, [&](const x::telem::GroupTime &t) {
            return t.series.clock == s.clock && append(t.series);
        });
    }

    /// @brief sets the data and time of out to the samples of ch in frame, a read of
    /// ch, or leaves them empty when frame holds none. A read gives each series in its
    /// stored type and on the clock that timed it, so the samples convert as live ones
    /// do, and take the stamps of that clock. It leaves out the newest series that does
    /// not convert and every one before it.
    static x::errors::Error fill(
        ::arc::stl::join::Stored &out,
        const x::telem::Frame &frame,
        const ::arc::runtime::state::ChannelDigest &ch
    ) {
        std::vector<x::telem::Series> parts;
        std::vector<std::int64_t> stamps;
        for (const auto &[key, s]: frame) {
            if (key != ch.key || s.empty()) continue;
            auto [converted, err] = x::telem::convert(s, ch.data_type);
            if (err) {
                parts.clear();
                stamps.clear();
                continue;
            }
            if (!append_stamps(stamps, frame, key, s))
                return x::errors::Error(
                    x::errors::VALIDATION,
                    "the read holds no time for stored samples of " + ch.name
                );
            parts.push_back(std::move(converted));
        }
        if (parts.empty()) return x::errors::NIL;
        size_t cap = 0;
        for (const auto &part: parts)
            cap += ch.data_type.is_variable() ? part.byte_size() : part.size();
        out.data.emplace(ch.data_type, cap);
        for (const auto &part: parts)
            out.data->write(part);
        out.data->alignment = parts.front().alignment;
        out.time.emplace(stamps.data(), stamps.size(), x::telem::TIMESTAMP_T);
        out.time->alignment = out.data->alignment;
        return x::errors::NIL;
    }

    /// @brief reads the stored samples of each input in reads with read. Any failure,
    /// thrown ones included, becomes the error of the input.
    static std::vector<::arc::stl::join::Stored> read_all(
        const ReadStored &read,
        const std::vector<std::pair<size_t, ::arc::runtime::state::ChannelDigest>>
            &reads
    ) {
        std::vector<::arc::stl::join::Stored> out;
        out.reserve(reads.size());
        for (const auto &[input, ch]: reads) {
            auto &s = out.emplace_back();
            s.input = input;
            try {
                auto [frame, err] = read(ch);
                s.err = err ? err : fill(s, frame, ch);
            } catch (const std::exception &e) {
                s.err = x::errors::Error(x::errors::INTERNAL, e.what());
            }
        }
        return out;
    }

    /// @brief returns the join module of a calculation named calculated whose join
    /// reads the given channels and adds its stale inputs to found, or null when the
    /// calculation has no join.
    std::pair<std::shared_ptr<::arc::stl::join::Module>, x::errors::Error> join_module(
        const size_t calc,
        const std::string &calculated,
        const std::vector<::arc::types::ChannelKey> &channels,
        const std::set<::arc::types::ChannelKey> &calculated_keys,
        const std::shared_ptr<std::vector<std::vector<::arc::stl::join::Stale>>> &found,
        std::vector<std::string> &names
    ) {
        if (channels.empty()) return {nullptr, x::errors::NIL};
        std::vector<::arc::types::ChannelKey> keys;
        for (const auto key: channels)
            if (key != 0) keys.push_back(key);
        auto [digests, err] = this->cfg.retrieve_channels(keys);
        if (err) return {nullptr, err};
        std::unordered_map<
            ::arc::types::ChannelKey,
            ::arc::runtime::state::ChannelDigest>
            by_key;
        for (auto &d: digests)
            by_key.emplace(d.key, std::move(d));
        // The digest of each input to read, or none for an input that stores no
        // sample: a virtual or calculated channel, or one with no index.
        std::vector<std::optional<::arc::runtime::state::ChannelDigest>> stored(
            channels.size()
        );
        names.assign(channels.size(), "");
        for (size_t i = 0; i < channels.size(); i++) {
            const auto it = by_key.find(channels[i]);
            if (it == by_key.end()) {
                names[i] = "input " + std::to_string(i);
                continue;
            }
            names[i] = it->second.name;
            if (!it->second.is_virtual && it->second.index != 0 &&
                !calculated_keys.contains(it->second.key))
                stored[i] = it->second;
        }
        ::arc::stl::join::ModuleConfig join_cfg{
            .now = [arrival = this->arrival] { return *arrival; },
            .load = nullptr,
            .failed = nullptr,
            .stale =
                [found, calc](std::span<const ::arc::stl::join::Stale> s) {
                    auto &held = (*found)[calc];
                    for (const auto &st: s)
                        if (std::ranges::none_of(held, [&st](const auto &h) {
                                return h.input == st.input;
                            }))
                            held.push_back(st);
                },
        };
        if (this->hooks.read)
            join_cfg.load = [read = this->hooks.read,
                             stored](const std::vector<size_t> &loads) {
                std::promise<std::vector<::arc::stl::join::Stored>> promise;
                auto result = promise.get_future();
                std::vector<std::pair<size_t, ::arc::runtime::state::ChannelDigest>>
                    reads;
                for (const auto i: loads)
                    if (i < stored.size() && stored[i].has_value())
                        reads.emplace_back(i, *stored[i]);
                if (reads.empty()) {
                    promise.set_value({});
                    return result;
                }
                std::thread([read,
                             reads = std::move(reads),
                             promise = std::move(promise)]() mutable {
                    promise.set_value(read_all(read, reads));
                }).detach();
                return result;
            };
        if (this->hooks.warn)
            join_cfg.failed = [warn = this->hooks.warn,
                               calculated,
                               names](const size_t input, const x::errors::Error &err) {
                auto description = calculated + " holds no stored sample of " +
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
        std::set<::arc::types::ChannelKey> calculated_keys;
        for (const auto &c: this->calculations)
            calculated_keys.insert(c.channel);
        auto
            found = std::make_shared<std::vector<std::vector<::arc::stl::join::Stale>>>(
                this->calculations.size()
            );
        // A runtime sends the time of an output with no index beside its channels only
        // when the output is stored, so a result that has a primary input loads as one.
        std::unordered_set<::arc::types::ChannelKey> timed;
        auto runtime_cfg = this->cfg;
        runtime_cfg.retrieve_channels =
            [&timed, retrieve = this->cfg.retrieve_channels](
                const std::vector<::arc::types::ChannelKey> &keys
            ) {
                auto digests = retrieve(keys);
                for (auto &d: digests.first)
                    if (timed.contains(d.key)) d.is_virtual = false;
                return digests;
            };
        for (size_t i = 0; i < this->calculations.size(); i++) {
            const auto &c = this->calculations[i];
            auto [calculated, calc_err] = this->cfg.retrieve_channels({c.channel});
            if (calc_err) return calc_err;
            auto name = calculated.empty() ? std::to_string(c.channel)
                                           : calculated[0].name;
            std::vector<std::string> joined;
            auto [join, join_err] = this->join_module(
                i,
                name,
                join_channels(c.program),
                calculated_keys,
                found,
                joined
            );
            if (join_err) return join_err;
            if (c.primary != 0) timed.insert(c.channel);
            runtime_cfg.program = c.program;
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
                {std::move(rt),
                 std::move(reads),
                 c.channel,
                 c.primary,
                 0,
                 std::move(name),
                 std::move(joined)}
            );
        }
        this->modules = std::move(loaded);
        this->computed = std::move(loaded_computed);
        this->inputs = std::move(loaded_inputs);
        this->found = std::move(found);
        this->shown.assign(this->modules.size(), {});
        this->stale_sent = false;
        this->used = false;
        return x::errors::NIL;
    }

    /// @brief returns the text of the stale warning of the inputs in shown.
    [[nodiscard]] common::Warning stale_warning() const {
        std::string description;
        for (size_t i = 0; i < this->modules.size(); i++) {
            const auto &m = this->modules[i];
            for (const auto &st: this->shown[i]) {
                if (!description.empty()) description += ' ';
                description += m.joined[st.input];
                if (st.limit.nanoseconds() == 0)
                    description += " has no sample before the output's stamps";
                else
                    description += " has no sample within its hold limit of " +
                                   st.limit.to_string();
                description += ", so " + m.name + " has no output.";
            }
        }
        if (description.empty()) return {};
        return {"Input stale", description};
    }

    /// @brief returns whether a and b hold the same inputs.
    static bool same_inputs(
        const std::vector<::arc::stl::join::Stale> &a,
        const std::vector<::arc::stl::join::Stale> &b
    ) {
        return a.size() == b.size() && std::ranges::all_of(a, [&b](const auto &st) {
                   return std::ranges::any_of(b, [&st](const auto &other) {
                       return other.input == st.input;
                   });
               });
    }

    /// @brief moves the clock of m to that of the newest series of its primary input in
    /// frame.
    /// @returns whether that series has the time of its group instead of a clock, as a
    /// frame that a local writer published.
    static bool follow_primary(Module &m, const x::telem::Frame &frame) {
        auto grouped = false;
        for (size_t i = 0; i < frame.size(); i++) {
            if (frame.channels->at(i) != m.primary) continue;
            if (const auto clock = frame.series->at(i).clock; clock != 0) {
                m.clock = clock;
                grouped = false;
            } else if (
                frame.groups != nullptr && frame.groups->at(i) != x::telem::NO_GROUP
            ) {
                m.clock = 0;
                grouped = true;
            }
        }
        return grouped;
    }

    /// @brief adds to frame the result that the runtime of m wrote to out, with its
    /// time beside the channels: on the clock of m, or as a group of its own when
    /// grouped. The stamps repeat stamps of the primary input, so an Arc must not read
    /// them as samples of a channel. A result with neither has no time.
    /// @returns whether out holds samples of the result.
    static bool add_result(
        const Module &m,
        x::telem::Frame &frame,
        x::telem::Frame &&out,
        const bool grouped
    ) {
        auto output = false;
        for (auto [key, series]: out) {
            if (key != m.channel) continue;
            series.clock = m.clock;
            output = output || !series.empty();
            frame.emplace(key, std::move(series));
        }
        if (!output || out.times == nullptr || (m.clock == 0 && !grouped))
            return output;
        auto group = x::telem::NO_GROUP;
        if (grouped) {
            group = 0;
            for (const auto g: *frame.groups)
                if (g != x::telem::NO_GROUP) group = std::max(group, g + 1);
            frame.groups->back() = group;
        }
        for (auto &t: *out.times) {
            t.series.clock = m.clock;
            frame.emplace_time(group, std::move(t.series));
        }
        return output;
    }

public:
    /// @brief loads a runtime for each calculation.
    /// @param calculations the compiled calculations, dependencies first.
    /// @param cfg the runtime config. Its program and factories are not used. Its
    /// retrieve_channels runs only here, so that reset needs no Core.
    /// @param hooks where the calculator sends what it cannot compute.
    static std::pair<Calculator, x::errors::Error> load(
        const std::vector<synnax::arc::Calculation> &calculations,
        ::arc::runtime::Config cfg,
        Hooks hooks
    ) {
        Calculator calc;
        calc.calculations = calculations;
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
            ::arc::runtime::state::ChannelDigest>>();
        cfg.retrieve_channels = [digests, retrieve = std::move(cfg.retrieve_channels)](
                                    const std::vector<::arc::types::ChannelKey> &keys
                                )
            -> std::pair<
                std::vector<::arc::runtime::state::ChannelDigest>,
                x::errors::Error> {
            std::vector<::arc::runtime::state::ChannelDigest> found;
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

    /// @brief adds to frame the series of each calculated channel that its inputs in
    /// frame let it compute, and the time of each to the times of frame. A calculation
    /// reads the series that the ones before it added. A calculation with no input in
    /// frame does not run. A join reads the arrival of frame from the clock of the
    /// runtime config, or from a monotonic clock when the config has none, once per
    /// call.
    void compute(x::telem::Frame &frame) {
        this->used = true;
        // A join judges arrivals only by their gaps, so a step of the system clock
        // must not move them.
        const auto now = this->cfg.now
                           ? this->cfg.now()
                           : x::telem::Timestamp(
                                 std::chrono::duration_cast<std::chrono::nanoseconds>(
                                     std::chrono::steady_clock::now().time_since_epoch()
                                 )
                                     .count()
                             );
        if (now > *this->arrival) *this->arrival = now;
        auto stale_changed = false;
        auto any_output = false;
        auto any_stale = false;
        for (size_t i = 0; i < this->modules.size(); i++) {
            auto &m = this->modules[i];
            const auto &reads = m.reads;
            auto read = false;
            for (const auto [key, _]: frame)
                if (reads.contains(key)) {
                    read = true;
                    break;
                }
            if (!read) continue;
            const auto grouped = follow_primary(m, frame);
            const auto in = frame.keep([&reads](const ::arc::types::ChannelKey key) {
                return reads.contains(key);
            });
            auto &found = (*this->found)[i];
            found.clear();
            const auto output = add_result(m, frame, m.runtime->compute(in), grouped);
            if (m.joined.empty()) continue;
            any_output = any_output || output;
            any_stale = any_stale || !found.empty();
            auto &shown = this->shown[i];
            if (!found.empty() && !same_inputs(found, shown)) {
                shown = found;
                stale_changed = true;
            } else if (output && found.empty() && !shown.empty()) {
                shown.clear();
                stale_changed = true;
            }
        }
        // A new open sends its state once, so that it replaces the warning of the
        // calculator it replaced. With no join, no input can go stale, so that state
        // is known at the first compute.
        const auto first = !this->stale_sent &&
                           (any_output || any_stale ||
                            std::ranges::all_of(this->modules, [](const Module &m) {
                                return m.joined.empty();
                            }));
        if (!this->hooks.stale || (!stale_changed && !first)) return;
        this->stale_sent = true;
        this->hooks.stale(this->stale_warning());
    }
};
}
