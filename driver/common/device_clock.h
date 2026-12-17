// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <algorithm>
#include <cstddef>
#include <optional>
#include <string>
#include <utility>

#include "x/cpp/telem/series.h"
#include "x/cpp/telem/telem.h"

namespace driver::common {
/// @brief gives rising stamps to the samples of one index channel whose time comes from
/// a device. While the device time does not advance, the clock of the Driver spaces the
/// samples.
class DeviceClock {
    /// @brief how far the stamps may be ahead of the device time before it is stalled.
    static inline const auto MAX_AHEAD = 10 * x::telem::SECOND;
    /// @brief the last stamp.
    x::telem::Timestamp last;
    /// @brief the last device time that was a stamp as it is.
    x::telem::Timestamp followed;
    /// @brief the arrival time of the last sample, or nothing before the first one.
    std::optional<x::telem::Timestamp> arrived;
    /// @brief the bytes of the last read.
    std::string read;
    bool behind = false;

public:
    /// @brief adds the samples of s to read, the bytes of one read for repeats.
    static void append(std::string &read, const x::telem::Series &s) {
        const std::size_t size = s.byte_size();
        read.append(reinterpret_cast<const char *>(&size), sizeof(size));
        read.append(reinterpret_cast<const char *>(s.data()), size);
    }

    /// @returns true when read, the time and the values of every channel on the index,
    /// is equal to the read of the last call, so it holds no new sample. Takes read
    /// when it is not.
    bool repeats(std::string &read) {
        if (read == this->read) return true;
        std::swap(read, this->read);
        return false;
    }

    /// @param device the time that the device gave the next sample.
    /// @param arrival when the Driver got it.
    /// @returns the stamp of the sample, which is after every earlier stamp: device
    /// when it is, and otherwise the last stamp plus the time since the last arrival,
    /// or half of that time when the device time went back, so that it can catch up.
    x::telem::Timestamp
    stamp(const x::telem::Timestamp device, const x::telem::Timestamp arrival) {
        if (!this->arrived.has_value() || device > this->last)
            this->last = this->followed = device;
        else {
            auto passed = arrival - *this->arrived;
            if (device != this->followed) passed = passed / 2;
            this->last = this->last + std::max(x::telem::NANOSECOND, passed);
        }
        this->arrived = arrival;
        this->behind = device < this->last - MAX_AHEAD;
        return this->last;
    }

    /// @returns true when the last stamp is more than 10 s ahead of its device time.
    [[nodiscard]] bool stalled() const { return this->behind; }
};
}
