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
#include <cstring>
#include <memory>
#include <optional>
#include <string>
#include <utility>

#include "wasmtime.hh"

#include "x/cpp/telem/series.h"

#include "arc/cpp/stl/series/state.h"
#include "arc/cpp/stl/stl.h"
#include "arc/cpp/stl/strings/state.h"

namespace arc::stl::series {

inline constexpr const char *MODULE_NAME = "series";

/// @brief returns a trap when index is outside a series of size samples. A negative
/// index counts from the end.
std::optional<wasmtime::Trap> check_index(uint32_t index, size_t size);

/// @brief returns a copy of the str series s with value as the sample at index. A
/// negative index counts from the end. The caller checks the index with check_index.
x::telem::Series
replace_string(const x::telem::Series &s, uint32_t index, const std::string &value);

class Module : public stl::Module {
    std::shared_ptr<State> series_state;
    std::shared_ptr<strings::State> str_state;

public:
    Module(
        std::shared_ptr<State> series_state,
        std::shared_ptr<strings::State> str_state
    ):
        series_state(std::move(series_state)), str_state(std::move(str_state)) {}

    void bind_to(wasmtime::Linker &linker, wasmtime::Store::Context cx) override;

    void clear_cycle() override { this->series_state->clear(); }

    void reset() override { this->series_state->clear(); }
};

}
