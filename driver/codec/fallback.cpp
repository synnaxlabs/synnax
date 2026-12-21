// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstddef>
#include <functional>
#include <optional>
#include <set>
#include <string>

#include "x/cpp/errors/errors.h"

#include "driver/codec/errors.h"
#include "driver/codec/fallback.h"

namespace driver::codec {
x::errors::Error Fallback::add(
    const std::size_t i,
    const std::set<std::size_t> &replies,
    const std::function<std::string(std::size_t)> &name,
    const std::string &rule
) {
    if (!this->first.has_value()) {
        this->first = i;
        return x::errors::NIL;
    }
    this->shared = true;
    if (replies.contains(*this->first) && replies.contains(i)) return x::errors::NIL;
    return x::errors::Error(
        CONFIG_ERROR,
        "messages " + name(*this->first) + " and " + name(i) + " both have no " + rule
    );
}

std::optional<std::size_t> Fallback::of(const std::optional<std::size_t> reply) const {
    if (reply.has_value()) return reply;
    if (this->shared) return std::nullopt;
    return this->first;
}
}
