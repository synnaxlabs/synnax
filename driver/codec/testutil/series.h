// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <utility>
#include <vector>

#include "x/cpp/telem/series.h"

namespace driver::codec::testutil {
/// @brief returns a vector that holds each series of s, in order.
template<typename... S>
std::vector<x::telem::Series> series_of(S &&...s) {
    std::vector<x::telem::Series> out;
    out.reserve(sizeof...(s));
    (out.push_back(std::forward<S>(s)), ...);
    return out;
}
}
