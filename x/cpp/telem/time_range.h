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

#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/telem/timestamp.h"

#include "x/go/telem/pb/telem.pb.h"

namespace x::telem {
class TimeRange {
public:
    TimeStamp start;
    TimeStamp end;

    TimeRange() = default;

    /// @brief constructs a TimeRange from the given start and end timestamps.
    TimeRange(const TimeStamp start, const TimeStamp end): start(start), end(end) {}

    TimeRange(const std::int64_t start, const std::int64_t end):
        start(start), end(end) {}

    /// @brief returns true if the given timestamp is within the range, start
    /// inclusive, end exclusive.
    [[nodiscard]] bool contains(const TimeStamp time) const {
        return start <= time && time < end;
    }

    /// @brief returns true if the TimeRange contains the given TimeRange. If the
    /// two time ranges are equal, returns true. In this case, the two time ranges
    /// contain each other.
    [[nodiscard]] bool contains(const TimeRange tr) const {
        return tr.start >= start && tr.end <= end;
    }

    bool operator==(const TimeRange &other) const {
        return start == other.start && end == other.end;
    }

    bool operator!=(const TimeRange &other) const {
        return start != other.start || end != other.end;
    }

    /// @brief parses a TimeRange from JSON.
    static TimeRange parse(x::json::Parser parser);

    /// @brief converts the TimeRange to JSON.
    [[nodiscard]] x::json::json to_json() const;

    /// @brief converts the TimeRange to protobuf representation.
    [[nodiscard]] std::pair<pb::TimeRange, x::errors::Error> to_proto() const;

    /// @brief constructs a TimeRange from protobuf representation.
    static std::pair<TimeRange, x::errors::Error> from_proto(const pb::TimeRange &pb);
};

inline TimeRange TimeRange::parse(x::json::Parser parser) {
    return {parser.field<TimeStamp>("start"), parser.field<TimeStamp>("end")};
}

inline x::json::json TimeRange::to_json() const {
    return {{"start", this->start.nanoseconds()}, {"end", this->end.nanoseconds()}};
}

inline std::pair<pb::TimeRange, x::errors::Error> TimeRange::to_proto() const {
    pb::TimeRange pb;
    pb.set_start(this->start.to_proto());
    pb.set_end(this->end.to_proto());
    return {pb, x::errors::NIL};
}

inline std::pair<TimeRange, x::errors::Error>
TimeRange::from_proto(const pb::TimeRange &pb) {
    TimeRange cpp{};
    cpp.start = TimeStamp::from_proto(pb.start());
    cpp.end = TimeStamp::from_proto(pb.end());
    return {cpp, x::errors::NIL};
}
}
