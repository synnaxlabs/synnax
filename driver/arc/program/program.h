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

#include "x/cpp/errors/errors.h"

#include "arc/cpp/runtime/node/node.h"
#include "arc/cpp/runtime/state/state.h"
#include "arc/cpp/stl/stl.h"
#include "driver/arc/status/status.h"

namespace driver::arc::program {

/// @brief the stop that a program.exit call asks for. Empty fields take the defaults
/// of the final task status.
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

/// @brief flow node for `program.exit`. Each run asks for an exit with its message and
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

    [[nodiscard]] bool has_truthy_sample(size_t) const override { return false; }
};

/// @brief the node factory of the Arc program module.
class Module : public ::arc::stl::Module {
    std::shared_ptr<ExitState> exit;

public:
    /// @brief exit receives the exit that the program asks for. It must not be null.
    explicit Module(std::shared_ptr<ExitState> exit): exit(std::move(exit)) {}

    [[nodiscard]] std::string module_name() const override { return "program"; }

    [[nodiscard]] bool handles(const std::string &node_type) const override {
        return node_type == "exit";
    }

    std::pair<std::unique_ptr<::arc::runtime::node::Node>, x::errors::Error>
    create(::arc::runtime::node::Config &&cfg) override {
        if (!this->handles(cfg.node.type)) return {nullptr, x::errors::NOT_FOUND};
        for (const auto *name: {"message", "variant"})
            if (const auto err = status::validate_string(
                    cfg.node.inputs,
                    name,
                    "program.exit"
                );
                err)
                return {nullptr, err};
        return {
            std::make_unique<ExitNode>(std::move(cfg.state), this->exit),
            x::errors::NIL
        };
    }
};

}
