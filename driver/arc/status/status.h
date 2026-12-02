// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <memory>
#include <optional>
#include <string>
#include <utility>
#include <variant>

#include "absl/log/log.h"

#include "client/cpp/status/status.h"
#include "client/cpp/synnax.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"

#include "arc/cpp/runtime/node/node.h"
#include "arc/cpp/runtime/state/state.h"
#include "arc/cpp/stl/stl.h"
#include "arc/cpp/stl/strings/state.h"
#include "arc/cpp/types/types.h"
#include "driver/arc/reporter.h"

namespace driver::arc::status {

// Reporter text. Keep in sync with core/pkg/service/arc/status/status.go.
const std::string SET_FAILURE_MSG = "Failed to set status";
const std::string MULTI_MATCH_MSG = "Found duplicate status names";
/// @brief returns the description for a set that matched more than one status.
inline std::string multi_match_description(
    const std::string &key_or_name,
    const std::string &resolved_key
) {
    return "Several statuses are named \"" + key_or_name +
           "\". Updated the first match, " + resolved_key +
           ". Give each status a unique name, or set it by key.";
}

/// @brief Upserts a status via the core API, stamped with the current time, and
/// surfaces failures via report. Returns the resolved key on success, "" on failure.
inline std::string dispatch_set(
    const std::shared_ptr<synnax::Synnax> &client,
    const Reporter &report,
    const std::string &key_or_name,
    const std::string &message,
    const std::string &variant
) {
    auto [res, err] = client->statuses.set_by_key_or_name(
        key_or_name,
        message,
        variant,
        x::telem::TimeStamp::now()
    );
    if (err) {
        LOG(ERROR) << "status.set failed: key_or_name=" << key_or_name
                   << " error=" << err.data();
        report(SET_FAILURE_MSG, err.data());
        return "";
    }
    if (res.multiple_matches)
        report(MULTI_MATCH_MSG, multi_match_description(key_or_name, res.key));
    return res.key;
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

/// @brief the stop that an exit call asks for. Empty fields take the defaults of the
/// final task status.
struct Exit {
    std::string message;
    std::string variant;
};

/// @brief holds the first exit that a program asks for in a run. Not thread-safe: only
/// the runtime thread, or a thread that owns the stopped runtime, may touch it.
class ExitState {
    std::optional<Exit> exit;

public:
    /// @brief records e unless the run already asked for an exit.
    void request(Exit e) {
        if (!this->exit.has_value()) this->exit = std::move(e);
    }

    /// @brief returns the exit that the run asked for, or nullopt.
    [[nodiscard]] const std::optional<Exit> &requested() const { return this->exit; }

    /// @brief forgets the exit of the last run.
    void clear() { this->exit.reset(); }
};

/// @brief flow node for `exit`. Each run asks for an exit with its message and
/// variant, read at fire time.
class ExitNode : public ::arc::runtime::node::Node {
    ::arc::runtime::state::Node state;
    std::shared_ptr<ExitState> exit;

public:
    ExitNode(::arc::runtime::state::Node &&state, std::shared_ptr<ExitState> exit):
        state(std::move(state)), exit(std::move(exit)) {}

    x::errors::Error next(::arc::runtime::node::Context &) override {
        this->exit->request({
            .message = this->state.string_input("message"),
            .variant = this->state.string_input("variant"),
        });
        return x::errors::NIL;
    }

    void reset(::arc::runtime::node::Context &) override { this->state.reset(); }

    [[nodiscard]] bool is_output_truthy(size_t) const override { return false; }
};

/// @brief Flow node for `status.set`. Calls dispatch_set on every trigger and
/// emits the resolved key on Output(0). Inputs are read at fire time so
/// var-bound params track the referenced variable's latest value.
class SetStatus : public ::arc::runtime::node::Node {
    ::arc::runtime::state::Node state;
    std::shared_ptr<synnax::Synnax> client;
    Reporter report;

public:
    SetStatus(
        ::arc::runtime::state::Node &&state,
        std::shared_ptr<synnax::Synnax> client,
        Reporter report
    ):
        state(std::move(state)), client(std::move(client)), report(std::move(report)) {}

    x::errors::Error next(::arc::runtime::node::Context &ctx) override {
        const std::string resolved_key = dispatch_set(
            this->client,
            this->report,
            this->state.string_input("key_or_name"),
            this->state.string_input("message"),
            this->state.string_input("variant")
        );
        *this->state.output(0) = x::telem::Series(resolved_key);
        *this->state.output_time(0) = x::telem::Series(ctx.cycle.now);
        this->state.emit(ctx.mark_changed, 0);
        return x::errors::NIL;
    }

    void reset(::arc::runtime::node::Context &) override { this->state.reset(); }

    [[nodiscard]] bool is_output_truthy(size_t output_idx) const override {
        return this->state.is_output_truthy(output_idx);
    }
};

class Module : public ::arc::stl::Module, public ::arc::stl::strings::StateConsumer {
    std::shared_ptr<synnax::Synnax> client;
    Reporter report;
    std::shared_ptr<::arc::stl::strings::State> str_state;
    std::shared_ptr<ExitState> exit;

public:
    /// @brief exit receives the exit that the program asks for. Without it, the module
    /// fails to create an exit node.
    Module(
        std::shared_ptr<synnax::Synnax> client,
        Reporter report,
        std::shared_ptr<ExitState> exit = nullptr
    ):
        client(std::move(client)), report(std::move(report)), exit(std::move(exit)) {}

    [[nodiscard]] std::string module_name() const override { return "status"; }

    [[nodiscard]] bool handles(const std::string &node_type) const override {
        return node_type == "set" || node_type == "exit";
    }

    void set_str_state(std::shared_ptr<::arc::stl::strings::State> ss) override {
        this->str_state = std::move(ss);
    }

    void bind_to(wasmtime::Linker &linker, wasmtime::Store::Context) override {
        auto client = this->client;
        auto report = this->report;
        auto str_state = this->str_state;
        linker
            .func_wrap(
                "status",
                "set",
                [client, report, str_state](
                    uint32_t key_or_name_h,
                    uint32_t msg_h,
                    uint32_t variant_h
                ) -> uint32_t {
                    return str_state->create(dispatch_set(
                        client,
                        report,
                        str_state->get(key_or_name_h),
                        str_state->get(msg_h),
                        str_state->get(variant_h)
                    ));
                }
            )
            .unwrap();
    }

    std::pair<std::unique_ptr<::arc::runtime::node::Node>, x::errors::Error>
    create(::arc::runtime::node::Config &&cfg) override {
        if (!this->handles(cfg.node.type)) return {nullptr, x::errors::NOT_FOUND};
        if (cfg.node.type == "exit") return this->create_exit(std::move(cfg));
        for (const auto *name: {"key_or_name", "message", "variant"})
            if (const auto err = validate_string(cfg.node.inputs, name); err)
                return {nullptr, err};
        return {
            std::make_unique<SetStatus>(
                std::move(cfg.state),
                this->client,
                this->report
            ),
            x::errors::NIL
        };
    }

private:
    std::pair<std::unique_ptr<::arc::runtime::node::Node>, x::errors::Error>
    create_exit(::arc::runtime::node::Config &&cfg) {
        if (this->exit == nullptr)
            return {
                nullptr,
                x::errors::Error(x::errors::VALIDATION, "exit needs an exit state")
            };
        for (const auto *name: {"message", "variant"})
            if (const auto err = validate_string(cfg.node.inputs, name, "exit"); err)
                return {nullptr, err};
        return {
            std::make_unique<ExitNode>(std::move(cfg.state), this->exit),
            x::errors::NIL
        };
    }
};

}
