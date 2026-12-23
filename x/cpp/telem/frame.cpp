// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <memory>
#include <utility>
#include <vector>

#include "x/cpp/telem/frame.h"
#include "x/cpp/telem/series.h"

namespace x::telem {
Frame::Frame(const size_t size):
    channels(std::make_unique<std::vector<uint32_t>>()),
    series(std::make_unique<std::vector<Series>>()) {
    this->series->reserve(size);
    this->channels->reserve(size);
}

Frame::Frame(const std::uint32_t &chan, Series &&ser):
    channels(std::make_unique<std::vector<uint32_t>>(1, chan)),
    series(std::make_unique<std::vector<Series>>()) {
    this->series->reserve(1);
    this->series->emplace_back(std::move(ser));
}

Frame::Frame(std::unordered_map<std::uint32_t, SampleValue> &data, size_t cap):
    channels(std::make_unique<std::vector<std::uint32_t>>()),
    series(std::make_unique<std::vector<Series>>()) {
    cap = std::max(cap, data.size());
    this->series->reserve(cap);
    this->channels->reserve(cap);
    for (auto &[key, value]: data) {
        this->channels->push_back(key);
        this->series->emplace_back(Series(value));
    }
}

void Frame::ensure_reserved(const size_t size) {
    if (this->channels == nullptr || this->series == nullptr) this->reserve(size);
}

void Frame::emplace(const std::uint32_t &chan, Series &&ser) {
    this->ensure_reserved(1);
    this->channels->push_back(chan);
    this->series->push_back(std::move(ser));
    if (this->groups != nullptr) this->groups->push_back(NO_GROUP);
}

void Frame::add_index_times() {
    const auto n = this->size();
    if (n < 2) return;
    // A frame holds few clocks, so a scan per index beats a set.
    for (size_t i = 0; i < n; i++) {
        const auto key = this->channels->at(i);
        const auto &ser = this->series->at(i);
        if (ser.clock != key) continue;
        bool named = false;
        for (size_t j = 0; j < n && !named; j++)
            named = j != i && this->series->at(j).clock == key &&
                    this->channels->at(j) != key;
        if (!named) continue;
        if (this->times == nullptr)
            this->times = std::make_unique<std::vector<GroupTime>>();
        this->times->push_back(GroupTime{.series = ser.shallow_copy()});
    }
}

bool Frame::timed_by(const GroupTime &t) const {
    const auto n = this->size();
    if (t.group != NO_GROUP) {
        if (this->groups == nullptr) return n > 0;
        return std::ranges::find(*this->groups, t.group) != this->groups->end();
    }
    for (size_t i = 0; i < n; i++)
        if (this->series->at(i).clock == t.series.clock) return true;
    return false;
}

void Frame::emplace_time(const std::uint32_t group, Series &&series) {
    if (this->times == nullptr)
        this->times = std::make_unique<std::vector<GroupTime>>();
    this->times->push_back(GroupTime{.group = group, .series = std::move(series)});
}

const Series *Frame::time(const std::uint32_t group) const {
    if (this->times == nullptr) return nullptr;
    for (const auto &t: *this->times)
        if (t.group == group) return &t.series;
    return nullptr;
}

Series *Frame::time(const std::uint32_t group) {
    return const_cast<Series *>(std::as_const(*this).time(group));
}

bool Frame::empty() const {
    return this->series == nullptr || this->series->empty();
}

bool Frame::has_times() const {
    return this->times != nullptr && !this->times->empty();
}

SampleValue Frame::at(const std::uint32_t &key, const int &index) const {
    if (this->channels != nullptr && this->series != nullptr)
        for (size_t i = 0; i < this->channels->size(); i++)
            if (this->channels->at(i) == key) return this->series->at(i).at(index);
    throw std::runtime_error("channel not found");
}

void Frame::clear() const {
    if (this->channels != nullptr) this->channels->clear();
    if (this->series != nullptr) this->series->clear();
    if (this->times != nullptr) this->times->clear();
    if (this->groups != nullptr) this->groups->clear();
}

void Frame::reserve(const size_t &size) {
    if (this->channels == nullptr)
        this->channels = std::make_unique<std::vector<std::uint32_t>>();
    if (this->series == nullptr) this->series = std::make_unique<std::vector<Series>>();
    this->channels->reserve(size);
    this->series->reserve(size);
}

Frame Frame::deep_copy() const {
    return Frame(*this);
}

Frame Frame::shallow_copy(const std::size_t room) const {
    Frame f;
    f.writer = this->writer;
    if (this->groups != nullptr) {
        f.groups = std::make_unique<std::vector<std::uint32_t>>();
        f.groups->reserve(this->groups->size() + room);
        f.groups->assign(this->groups->begin(), this->groups->end());
    }
    if (this->channels != nullptr) {
        f.channels = std::make_unique<std::vector<std::uint32_t>>();
        f.channels->reserve(this->channels->size() + room);
        f.channels->assign(this->channels->begin(), this->channels->end());
    }
    if (this->series != nullptr) {
        f.series = std::make_unique<std::vector<Series>>();
        f.series->reserve(this->series->size() + room);
        for (const auto &ser: *this->series)
            f.series->emplace_back(ser.shallow_copy());
    }
    if (this->times != nullptr) {
        f.times = std::make_unique<std::vector<GroupTime>>();
        f.times->reserve(this->times->size());
        for (const auto &t: *this->times)
            f.times->push_back(
                GroupTime{.group = t.group, .series = t.series.shallow_copy()}
            );
    }
    return f;
}

Frame::Frame(const Frame &other):
    channels(std::make_unique<std::vector<std::uint32_t>>()),
    series(std::make_unique<std::vector<Series>>()),
    writer(other.writer) {
    if (other.groups != nullptr)
        this->groups = std::make_unique<std::vector<std::uint32_t>>(*other.groups);
    if (other.channels != nullptr) *this->channels = *other.channels;
    if (other.series != nullptr) {
        this->series->reserve(other.series->size());
        for (const auto &ser: *other.series)
            this->series->emplace_back(ser.deep_copy());
    }
    if (other.times != nullptr) {
        this->times = std::make_unique<std::vector<GroupTime>>();
        this->times->reserve(other.times->size());
        for (const auto &t: *other.times)
            this->times->push_back(
                GroupTime{.group = t.group, .series = t.series.deep_copy()}
            );
    }
}

Frame::Frame(Frame &&other) noexcept:
    channels(std::move(other.channels)),
    series(std::move(other.series)),
    times(std::move(other.times)),
    writer(other.writer),
    groups(std::move(other.groups)) {}

Frame &Frame::operator=(Frame &&other) noexcept {
    if (this != &other) {
        channels = std::move(other.channels);
        series = std::move(other.series);
        times = std::move(other.times);
        writer = other.writer;
        groups = std::move(other.groups);
    }
    return *this;
}

std::ostream &operator<<(std::ostream &os, const Frame &f) {
    os << "Frame{" << std::endl;
    if (f.channels != nullptr && f.series != nullptr)
        for (size_t i = 0; i < f.channels->size(); i++)
            os << " " << f.channels->at(i) << ": " << f.series->at(i) << ", "
               << std::endl;
    if (f.times != nullptr)
        for (const auto &t: *f.times)
            os << " time " << t.group << ": " << t.series << ", " << std::endl;
    os << "}";
    return os;
}
}
