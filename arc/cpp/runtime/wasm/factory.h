// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include "arc/cpp/runtime/node/factory.h"
#include "arc/cpp/runtime/wasm/node.h"

namespace arc::runtime::wasm {
class Factory : public node::Factory {
    mutable std::shared_ptr<Module> mod;

public:
    explicit Factory(std::shared_ptr<Module> &mod): mod(mod) {}

    bool handles(const std::string &node_type) const override {
        return this->mod->has_func(node_type);
    }

    std::pair<std::unique_ptr<node::Node>, x::errors::Error>
    create(node::Config &&cfg) override {
        auto [func, err] = this->mod->func(cfg.node.type, cfg.node.inputs);
        if (err) return {nullptr, err};
        // Node classifies its params by position against the function signature, so
        // a shape mismatch would read past the classification vectors.
        const auto &fn = cfg.prog.function(cfg.node.type);
        if (fn.inputs.size() != cfg.node.inputs.size() ||
            fn.outputs.size() != cfg.node.outputs.size())
            return {
                nullptr,
                x::errors::Error(
                    x::errors::VALIDATION,
                    "node " + cfg.node.key + " params do not match the signature of " +
                        cfg.node.type
                )
            };
        return {
            std::make_unique<Node>(
                cfg.prog,
                cfg.node,
                std::move(cfg.state),
                func,
                this->mod->strings(),
                this->mod->inputs_joined()
            ),
            x::errors::NIL
        };
    }
};
}
