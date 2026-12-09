// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <cstdint>
#include <memory>
#include <mutex>
#include <optional>
#include <set>
#include <string>
#include <utility>
#include <variant>
#include <vector>

#include "absl/log/log.h"

#include "client/cpp/status/status.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"

#include "arc/cpp/program/program.h"
#include "arc/cpp/runtime/node/node.h"
#include "arc/cpp/runtime/state/state.h"
#include "arc/cpp/stl/stl.h"
#include "arc/cpp/stl/strings/state.h"
#include "arc/cpp/types/types.h"
#include "driver/arc/reporter.h"
#include "driver/arc/status/keys.h"
#include "driver/journal/journal.h"
#include "driver/outbox/outbox.h"

namespace driver::arc::status {

// Reporter text. Keep in sync with core/pkg/service/arc/status/status.go.
const std::string SET_FAILURE_MSG = "Failed to set status";
const std::string MULTI_MATCH_MSG = "Found duplicate status names";
/// @brief the message when the Core took a set, but the Driver cannot save its key.
const std::string KEY_SAVE_FAILURE_MSG = "Failed to save status key";
/// @brief the message when status.set nodes hold refused sets to try them again.
const std::string HOLD_MSG = "Holding status sets";

/// @brief what queue_set does with a set the outbox refuses.
enum class Refusal {
    /// @brief counts the set as dropped.
    Drop,
    /// @brief counts the set as held, since the caller tries it again.
    Hold,
    /// @brief counts nothing, since the caller already counted the set.
    Repeat,
};

/// @brief returns the description for sets the outbox refused. held tells whether the
/// sets wait to be tried again or are dropped.
inline std::string refused_description(
    const size_t count,
    const x::errors::Error &err,
    const bool held = false
) {
    const auto dropped = (held ? "Holding " : "Dropped ") + std::to_string(count) +
                         (count == 1 ? " set" : " sets") +
                         (held ? " to try again" : "");
    if (err.matches(::driver::outbox::BEHIND))
        return dropped +
               ", because the Driver has not yet written the changes before them to "
               "its disk. Check the disk of the Driver, or set statuses less often.";
    if (err.matches(::driver::outbox::FULL))
        return dropped +
               ", because the Driver holds the most changes it can until the Core "
               "takes them. Check the connection to the Core, or set statuses less "
               "often.";
    return dropped + ": " + err.data();
}

/// @brief returns the description for a set that matched more than one status.
inline std::string multi_match_description(
    const std::string &key_or_name,
    const std::string &resolved_key
) {
    return "Several statuses are named \"" + key_or_name +
           "\". Updated the first match, " + resolved_key +
           ". Give each status a unique name, or set it by key.";
}

/// @brief the shared state of the status module. The outbox holds it only weakly, so
/// reports stop once the module closes it. Safe for concurrent use.
class Sets {
    /// @brief held while a report runs, which can wait on the Core.
    std::mutex report_mu;
    Reporter reporter;
    std::shared_ptr<Keys> keys;
    std::mutex refused_mu;
    size_t dropped_sets = 0;
    size_t held_sets = 0;
    x::errors::Error refused_err;

public:
    Sets(std::shared_ptr<Keys> keys, Reporter reporter):
        reporter(std::move(reporter)), keys(std::move(keys)) {}

    /// @brief reports through the reporter until close.
    void report(const std::string &message, const std::string &description) {
        std::lock_guard lock(this->report_mu);
        if (this->reporter != nullptr) this->reporter(message, description);
    }

    /// @returns the key of the last resolved set of key_or_name, also from before a
    /// restart, or "" when no set of it has resolved.
    std::string key(const std::string &key_or_name) {
        return this->keys->get(key_or_name);
    }

    /// @brief counts a set the outbox refused, without waiting on the Core. held tells
    /// whether the caller tries the set again.
    /// @returns true when no other refused set waits for a report.
    bool refuse(const x::errors::Error &err, const bool held = false) {
        std::lock_guard lock(this->refused_mu);
        this->refused_err = err;
        const bool first = this->dropped_sets + this->held_sets == 0;
        ++(held ? this->held_sets : this->dropped_sets);
        return first;
    }

    /// @brief reports the sets refused since the last call, if any. It can wait on the
    /// Core, so only the outbox thread calls it.
    void report_refused() {
        size_t dropped = 0;
        size_t held = 0;
        x::errors::Error err;
        {
            std::lock_guard lock(this->refused_mu);
            dropped = std::exchange(this->dropped_sets, 0);
            held = std::exchange(this->held_sets, 0);
            err = this->refused_err;
        }
        if (dropped > 0)
            this->report(SET_FAILURE_MSG, refused_description(dropped, err));
        if (held > 0) this->report(HOLD_MSG, refused_description(held, err, true));
    }

    /// @brief stops reports, and waits for a report in progress, so the reporter can
    /// end.
    void close() {
        std::lock_guard lock(this->report_mu);
        this->reporter = nullptr;
    }
};

/// @brief queues a status set stamped with the current time, and reports a failure
/// through sets. Reports a set the outbox refuses from the send thread of the outbox.
/// Never waits for the Core.
/// @param refusal what to count when the outbox refuses the set. A set too large for
/// the outbox always counts as dropped.
/// @returns the key of the last resolved set of key_or_name, or "" when none has
/// resolved, and the error of the outbox when it refused the set.
inline std::pair<std::string, x::errors::Error> queue_set(
    ::driver::outbox::Outbox &outbox,
    const std::shared_ptr<Sets> &sets,
    const std::string &key_or_name,
    const std::string &message,
    const std::string &variant,
    Refusal refusal = Refusal::Drop
) {
    ::grpc::status::SetByKeyOrNameRequest req;
    req.set_key_or_name(key_or_name);
    req.set_message(message);
    req.set_variant(variant);
    req.set_time(x::telem::Timestamp::now().nanoseconds());
    const auto err = outbox.set_status(
        req,
        [weak = std::weak_ptr(sets), key_or_name](
            const synnax::status::SetByKeyOrNameResult &res,
            const x::errors::Error &err
        ) {
            const auto sets = weak.lock();
            if (err) {
                LOG(ERROR) << "status.set failed: key_or_name=" << key_or_name
                           << " error=" << err.data();
                // Only a set that the Core took has a key.
                if (sets != nullptr)
                    sets->report(
                        res.key.empty() ? SET_FAILURE_MSG : KEY_SAVE_FAILURE_MSG,
                        err.data()
                    );
            }
            // The Core can take a set whose key the outbox fails to save.
            if (sets != nullptr && res.multiple_matches)
                sets->report(
                    MULTI_MATCH_MSG,
                    multi_match_description(key_or_name, res.key)
                );
        }
    );
    if (err.matches(::driver::journal::TOO_LARGE)) refusal = Refusal::Drop;
    if (err && refusal != Refusal::Repeat &&
        sets->refuse(err, refusal == Refusal::Hold))
        outbox.post([weak = std::weak_ptr(sets)] {
            if (const auto sets = weak.lock(); sets != nullptr) sets->report_refused();
        });
    return {sets->key(key_or_name), err};
}

/// @brief validates that the named param of a node of type node_type holds a string
/// value.
inline x::errors::Error validate_string(
    const ::arc::types::Params &params,
    const std::string &name,
    const std::string &node_type = "status.set"
) {
    const auto &p = params[name];
    // A var-bound param takes its value from the variable at fire time, so the
    // declared initial carries no contract.
    if (p.type.kind == ::arc::types::Kind::VarRef) return x::errors::NIL;
    const auto sv = ::arc::types::to_sample_value(p.value, p.type);
    if (sv.has_value() && std::holds_alternative<std::string>(*sv))
        return x::errors::NIL;
    return x::errors::Error(
        x::errors::VALIDATION,
        node_type + " inputs: " + name + " must be a string"
    );
}

/// @brief Flow node for `status.set`. Queues a set on every trigger and emits the
/// last resolved key on Output(0). Inputs are read at fire time so
/// var-bound params track the referenced variable's latest value. Its output is truthy
/// once it queues a set, or drops one too large for the outbox, so a sequence step
/// moves on before the set resolves.
class SetStatus : public ::arc::runtime::node::Node {
    ::arc::runtime::state::Node state;
    std::shared_ptr<::driver::outbox::Outbox> outbox;
    std::shared_ptr<Sets> sets;
    bool queued = false;
    /// @brief the elapsed time of the next try of a refused set.
    std::optional<x::telem::TimeSpan> retry_at;

public:
    SetStatus(
        ::arc::runtime::state::Node &&state,
        std::shared_ptr<::driver::outbox::Outbox> outbox,
        std::shared_ptr<Sets> sets
    ):
        state(std::move(state)), outbox(std::move(outbox)), sets(std::move(sets)) {}

    x::errors::Error next(::arc::runtime::node::Context &ctx) override {
        // A refused set tries again only at its deadline. An early wake re-arms it.
        if (this->retry_at.has_value() &&
            (ctx.cycle.reason != ::arc::runtime::node::RunReason::TimerTick ||
             ctx.cycle.elapsed < *this->retry_at)) {
            ctx.mark_self_changed();
            ctx.set_deadline(*this->retry_at, this->outbox->retry_interval());
            return x::errors::NIL;
        }
        // A retry is of a set the node already counted as held.
        const auto refusal = this->retry_at.has_value() ? Refusal::Repeat
                                                        : Refusal::Hold;
        this->retry_at.reset();
        const auto [resolved_key, err] = queue_set(
            *this->outbox,
            this->sets,
            this->state.string_input("key_or_name"),
            this->state.string_input("message"),
            this->state.string_input("variant"),
            refusal
        );
        *this->state.output(0) = x::telem::Series(resolved_key);
        *this->state.output_time(0) = x::telem::Series(ctx.cycle.now);
        // A retry never fits a set that is too large, so the node drops it.
        this->queued = !err || err.matches(::driver::journal::TOO_LARGE);
        // A refused set tries again while the node is active, so a step that has no
        // trigger moves on once the outbox takes it.
        if (!this->queued) {
            const auto retry = this->outbox->retry_interval();
            this->retry_at = ctx.cycle.elapsed + retry;
            ctx.mark_self_changed();
            ctx.set_deadline(*this->retry_at, retry);
        }
        this->state.emit(ctx.mark_changed, 0);
        return x::errors::NIL;
    }

    void reset(::arc::runtime::node::Context &) override {
        this->state.reset();
        this->queued = false;
        this->retry_at.reset();
    }

    [[nodiscard]] bool is_output_truthy(size_t) const override { return this->queued; }
};

/// @brief the functions that a compiled Arc program imports, as module and name pairs.
using Imports = std::set<std::pair<std::string, std::string>>;

/// @returns the imports of the WASM module of program, or none when the module does
/// not compile, which the runtime reports when it loads it. Compiles the module, so
/// call it at most once per program.
inline Imports wasm_imports(const ::arc::program::Program &program) {
    if (program.wasm.empty()) return {};
    wasmtime::Engine engine;
    auto wasm = program.wasm;
    auto mod = wasmtime::Module::compile(
        engine,
        wasmtime::Span<uint8_t>(wasm.data(), wasm.size())
    );
    if (!mod) return {};
    Imports imports;
    for (const auto &import: mod.ok().imports())
        imports.emplace(import.module(), import.name());
    return imports;
}

/// @returns whether the program sets statuses, as a node or as a function in imports.
inline bool
sets_statuses(const ::arc::program::Program &program, const Imports &imports) {
    for (const auto &node: program.nodes)
        if (node.type == "status.set" || node.type == "set") return true;
    return imports.contains({"status", "set"});
}

class Module : public ::arc::stl::Module, public ::arc::stl::strings::StateConsumer {
    std::shared_ptr<::driver::outbox::Outbox> outbox;
    std::shared_ptr<Sets> sets;
    std::shared_ptr<::arc::stl::strings::State> str_state;

public:
    /// @param keys the keys of resolved sets, shared by every task of the Driver.
    /// @param report called from the outbox thread too, until the module ends.
    Module(
        std::shared_ptr<::driver::outbox::Outbox> outbox,
        std::shared_ptr<Keys> keys,
        Reporter report
    ):
        outbox(std::move(outbox)),
        sets(std::make_shared<Sets>(std::move(keys), std::move(report))) {}

    Module(const Module &) = delete;
    Module &operator=(const Module &) = delete;

    ~Module() override { this->sets->close(); }

    [[nodiscard]] std::string module_name() const override { return "status"; }

    [[nodiscard]] bool handles(const std::string &node_type) const override {
        return node_type == "set";
    }

    void set_str_state(std::shared_ptr<::arc::stl::strings::State> ss) override {
        this->str_state = std::move(ss);
    }

    void bind_to(wasmtime::Linker &linker, wasmtime::Store::Context) override {
        auto outbox = this->outbox;
        auto sets = this->sets;
        auto str_state = this->str_state;
        linker
            .func_wrap(
                "status",
                "set",
                [outbox, sets, str_state](
                    uint32_t key_or_name_h,
                    uint32_t msg_h,
                    uint32_t variant_h
                ) -> uint32_t {
                    return str_state->create(queue_set(
                                                 *outbox,
                                                 sets,
                                                 str_state->get(key_or_name_h),
                                                 str_state->get(msg_h),
                                                 str_state->get(variant_h)
                    )
                                                 .first);
                }
            )
            .unwrap();
    }

    std::pair<std::unique_ptr<::arc::runtime::node::Node>, x::errors::Error>
    create(::arc::runtime::node::Config &&cfg) override {
        if (!this->handles(cfg.node.type)) return {nullptr, x::errors::NOT_FOUND};
        for (const auto *name: {"key_or_name", "message", "variant"})
            if (const auto err = validate_string(cfg.node.inputs, name); err)
                return {nullptr, err};
        return {
            std::make_unique<SetStatus>(std::move(cfg.state), this->outbox, this->sets),
            x::errors::NIL
        };
    }
};

}
