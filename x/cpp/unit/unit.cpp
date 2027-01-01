// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cmath>
#include <optional>
#include <stdexcept>
#include <string>
#include <unordered_map>
#include <utility>

#include "x/cpp/telem/convert.h"
#include "x/cpp/telem/data_type.h"
#include "x/cpp/telem/series.h"
#include "x/cpp/unit/constants.gen.h"
#include "x/cpp/unit/types.gen.h"
#include "x/cpp/unit/unit.h"

namespace x::unit {
const Unit *find(const std::string &text) {
    static const auto INDEX = [] {
        std::unordered_map<std::string, const Unit *> index;
        for (const auto &u: units()) {
            index.emplace(u.symbol, &u);
            for (const auto &alias: u.aliases)
                index.emplace(alias, &u);
        }
        return index;
    }();
    const auto it = INDEX.find(text);
    return it == INDEX.end() ? nullptr : it->second;
}

Conversion::Conversion(
    const double up,
    const double down,
    const double from,
    const double to,
    const double offset
):
    up(up), down(down), from(from), to(to), offset(offset) {}

std::optional<Conversion> Conversion::between(const Unit &from, const Unit &to) {
    if (from.kind != to.kind) return std::nullopt;
    auto up = from.factor * to.divisor;
    auto down = from.divisor * to.factor;
    if (up == down) up = down = 1;
    // To take 273.15 off a few nanokelvins and add it again would lose them, so units
    // with one zero convert by the ratio alone.
    const auto shift = to.zero - from.zero * up / down;
    if (std::abs(shift) > 1e-12 * std::abs(to.zero))
        return Conversion(up, down, from.zero, to.zero, std::abs(shift));
    return Conversion(up, down, 0, 0, 0);
}

bool measures(const telem::DataType &dt) {
    return dt.is_number();
}

telem::Series Conversion::series(const telem::Series &s) const {
    if (!measures(s.data_type())) return s.shallow_copy();
    const auto is_float32 = s.data_type() == telem::FLOAT32_T;
    auto [out, err] = telem::convert(
        s,
        is_float32 ? telem::FLOAT32_T : telem::FLOAT64_T
    );
    // A float holds every number, so the change of type cannot fail.
    if (err) throw std::runtime_error(err.message());
    out.map_inplace([this, is_float32](const double v) {
        return is_float32 ? this->value32(v) : this->value(v);
    });
    return std::move(out);
}
}
