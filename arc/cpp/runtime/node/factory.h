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
#include <vector>

#include "x/cpp/errors/errors.h"

#include "arc/cpp/ir/ir.h"
#include "arc/cpp/runtime/node/node.h"
#include "arc/cpp/runtime/state/state.h"

namespace arc::runtime::node {
struct Config {
    const ir::IR &prog;
    ir::Node node;
    state::Node state;

    Config(const ir::IR &prog, ir::Node node, state::Node &&state):
        prog(prog), node(std::move(node)), state(std::move(state)) {}

    Config(Config &&) = default;
    Config &operator=(Config &&) = delete;
    Config(const Config &) = delete;
    Config &operator=(const Config &) = delete;
};

class Factory {
public:
    virtual ~Factory() = default;

    /// @brief returns the module this factory belongs to (e.g. "time"), or an empty
    /// string for none. A MultiFactory gives a module factory only the node types that
    /// its module qualifies, such as "time.interval", with the prefix removed.
    [[nodiscard]] virtual std::string module_name() const { return ""; }

    [[nodiscard]] virtual bool handles(const std::string &node_type) const {
        return false;
    }

    /// @brief returns true when a module factory also creates nodes of the bare
    /// node_type, such as the deprecated "interval" for "time.interval".
    [[nodiscard]] virtual bool handles_bare(const std::string &node_type) const {
        return false;
    }

    virtual std::pair<std::unique_ptr<Node>, x::errors::Error> create(Config &&cfg) = 0;
};

/// @brief runs a node only when each of its computed arguments has a value. Without it,
/// a node of the standard library takes the zero of the argument after a runtime error.
class GuardedNode final : public Node {
    std::unique_ptr<Node> node;
    state::Arguments arguments;

public:
    GuardedNode(std::unique_ptr<Node> node, state::Arguments arguments):
        node(std::move(node)), arguments(std::move(arguments)) {}

    x::errors::Error next(Context &ctx) override {
        return this->arguments.ready() ? this->node->next(ctx) : x::errors::NIL;
    }

    void reset(Context &ctx) override { this->node->reset(ctx); }

    [[nodiscard]] bool is_output_truthy(const size_t output_idx) const override {
        return this->node->is_output_truthy(output_idx);
    }
};

class MultiFactory : public Factory {
    std::vector<std::shared_ptr<Factory>> factories;

public:
    explicit MultiFactory(std::vector<std::shared_ptr<Factory>> factories):
        factories(std::move(factories)) {}

    /// @brief creates the node with the factory that owns its type. A type with a
    /// module prefix goes to the factories of that module, with the prefix removed.
    /// Factories without a module see the full type first, since a program function is
    /// keyed by its qualified name. A bare type goes to the factories without a module,
    /// then to the module factories that handle it as a bare type. The node does not
    /// run in a cycle where one of its computed arguments has no value.
    std::pair<std::unique_ptr<Node>, x::errors::Error> create(Config &&cfg) override {
        const auto &type = cfg.node.type;
        if (auto *f = this->find([&](const Factory &factory) {
                return factory.module_name().empty() && factory.handles(type);
            }))
            return create_with(*f, std::move(cfg));
        const auto dot = type.rfind('.');
        if (dot != std::string::npos) {
            const auto module_prefix = type.substr(0, dot);
            const auto bare = type.substr(dot + 1);
            if (auto *f = this->find([&](const Factory &factory) {
                    return factory.module_name() == module_prefix &&
                           factory.handles(bare);
                })) {
                cfg.node.type = bare;
                return create_with(*f, std::move(cfg));
            }
        } else if (auto *f = this->find([&](const Factory &factory) {
                       return !factory.module_name().empty() &&
                              factory.handles_bare(type);
                   }))
            return create_with(*f, std::move(cfg));
        return {
            nullptr,
            x::errors::Error(
                x::errors::NOT_FOUND,
                "No factory registered for node type '" + type +
                    "' (node: " + cfg.node.key + ")"
            )
        };
    }

private:
    /// @brief returns the first factory for which owns returns true, or null.
    template<typename Owns>
    [[nodiscard]] Factory *find(Owns owns) const {
        for (const auto &factory: this->factories)
            if (owns(*factory)) return factory.get();
        return nullptr;
    }

    static std::pair<std::unique_ptr<Node>, x::errors::Error>
    create_with(Factory &factory, Config &&cfg) {
        const auto node_key = cfg.node.key;
        const auto node_type = cfg.node.type;
        auto arguments = cfg.state.computed_arguments();
        auto [node, err] = factory.create(std::move(cfg));
        if (err)
            return {
                nullptr,
                x::errors::Error(
                    err,
                    err.data() + " (while creating node '" + node_key + "' of type '" +
                        node_type + "')"
                )
            };
        if (!arguments.empty())
            node = std::make_unique<GuardedNode>(std::move(node), std::move(arguments));
        return {std::move(node), x::errors::NIL};
    }
};
}
