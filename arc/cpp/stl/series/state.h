// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <cstddef>
#include <cstdint>
#include <cstring>
#include <string_view>
#include <unordered_map>
#include <utility>

#include "x/cpp/telem/series.h"

namespace arc::stl::series {

/// @brief the most bytes by which the series that a node gives in one cycle can pass
/// the series that it takes.
constexpr size_t MAX_BYTES = size_t{64} << 20;

/// @brief returns a series of data_type that holds a copy of the samples in bytes, one
/// sample of an edge that carries series.
inline x::telem::Series
unpack(const x::telem::DataType &data_type, const std::string_view bytes) {
    if (data_type.is_variable())
        return x::telem::Series::from_bytes(
            data_type,
            bytes.size(),
            {reinterpret_cast<const std::uint8_t *>(bytes.data()), bytes.size()}
        );
    x::telem::Series series(data_type, bytes.size() / data_type.density());
    series.resize(series.cap());
    if (!bytes.empty()) std::memcpy(series.data(), bytes.data(), bytes.size());
    return series;
}

/// Transient handle store for series created during a single execution cycle.
/// Handles are uint32_t keys that WASM code uses to reference series objects.
class State {
    std::unordered_map<uint32_t, x::telem::Series> handles;
    uint32_t counter = 1;
    /// @brief set when a unit conversion stopped at the bounds of its type.
    bool overflowed = false;
    /// @brief set after take_unit_overflow returned true.
    bool reported = false;

public:
    /// @brief records that a unit conversion stopped at the bounds of its type.
    void set_unit_overflow() { this->overflowed = true; }

    /// @brief returns true one time after a unit conversion stopped at the bounds of
    /// its type, however many conversions do.
    [[nodiscard]] bool take_unit_overflow() {
        return this->overflowed && !std::exchange(this->reported, true);
    }

    /// Stores a series and returns its handle.
    uint32_t store(x::telem::Series s) {
        const uint32_t handle = this->counter++;
        this->handles.emplace(handle, std::move(s));
        return handle;
    }

    /// Gets a mutable series by handle. Returns nullptr if not found.
    x::telem::Series *get(uint32_t handle) {
        const auto it = this->handles.find(handle);
        if (it == this->handles.end()) return nullptr;
        return &it->second;
    }

    /// Gets a const series by handle. Returns nullptr if not found.
    [[nodiscard]] const x::telem::Series *get(uint32_t handle) const {
        const auto it = this->handles.find(handle);
        if (it == this->handles.end()) return nullptr;
        return &it->second;
    }

    /// Returns the current point in the handles, for a later release.
    [[nodiscard]] uint32_t mark() const { return this->counter; }

    /// Deletes each handle made since mark, a point after the last clear.
    void release(const uint32_t mark) {
        while (this->counter > mark)
            this->handles.erase(--this->counter);
    }

    /// Clears all transient handles. Called at end of each execution cycle.
    void clear() {
        this->handles.clear();
        this->counter = 1;
    }

    /// Clears all state, so that the next run reports a unit overflow again.
    void reset() {
        this->clear();
        this->overflowed = false;
        this->reported = false;
    }
};

}
