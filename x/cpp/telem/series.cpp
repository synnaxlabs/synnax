// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "x/cpp/telem/series.h"

namespace x::telem {

pb::Series Series::to_proto() const {
    pb::Series pb;
    auto [tr, err] = this->time_range.to_proto();
    *pb.mutable_time_range() = tr;
    pb.set_data_type(this->type.name());
    pb.set_data(this->buffer.get(), byte_size());
    pb.set_alignment(this->alignment.uint64());
    pb.set_alignment_multiple(this->alignment_multiple);
    pb.set_clock(this->clock);
    pb.set_unit_key(this->unit_key);
    return pb;
}

std::pair<Series, x::errors::Error> Series::from_proto(const pb::Series &pb) {
    auto [tr, err] = TimeRange::from_proto(pb.time_range());
    return {Series(pb, tr), err};
}

void Series::copy_buffer() const {
    auto exclusive = alloc(this->byte_cap());
    memcpy(exclusive.get(), this->buffer.get(), this->byte_size());
    this->buffer = std::move(exclusive);
}

void Series::throw_out_of_bounds(const int index) const {
    throw std::runtime_error(
        "index " + std::to_string(index) + " out of bounds for series of size " +
        std::to_string(this->size())
    );
}

void Series::throw_density_mismatch(const size_t size) const {
    throw std::runtime_error(
        "cannot access a " + std::to_string(size) +
        " byte sample on a series of type " + this->data_type().name() + " (" +
        std::to_string(this->data_type().density()) + " bytes)"
    );
}
}
