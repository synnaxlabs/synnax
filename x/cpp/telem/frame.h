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
#include <limits>
#include <memory>
#include <vector>

#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/series.h"

#include "x/go/telem/pb/frame.pb.h"
#include "x/go/telem/pb/telem.pb.h"

namespace x::telem {
/// @brief the group of a time that names no time group.
constexpr std::uint32_t NO_GROUP = std::numeric_limits<std::uint32_t>::max();

/// @brief the time of one time group in a frame.
struct GroupTime {
    /// @brief the position of the group in the time groups that the writer opened
    /// with. NO_GROUP on a frame from the Core, where the clock of series names it.
    std::uint32_t group = NO_GROUP;
    /// @brief the timestamps of the samples of the group in the frame.
    Series series;
};

/// @brief A frame is a collection of series mapped to their corresponding channel
/// keys.
class Frame {
    /// @brief private copy constructor that deep copies the frame.
    Frame(const Frame &other);

    /// @brief ensures the internal vectors are allocated with at least the given
    /// capacity. No-op if already allocated.
    /// @param size the minimum capacity to reserve.
    void ensure_reserved(size_t size);

public:
    /// @brief the channels in the frame.
    std::unique_ptr<std::vector<std::uint32_t>> channels;
    /// @brief the series in the frame.
    std::unique_ptr<std::vector<Series>> series;
    /// @brief the time of each time group in the frame, by its position in the time
    /// groups of the writer. On a frame read from the Core, the time of each clock
    /// that a series of the frame names. Null until the first time.
    std::unique_ptr<std::vector<GroupTime>> times;
    /// @brief the id of the local writer that published the frame, or 0 for none.
    std::uint64_t writer = 0;
    /// @brief the time group of each series, in the order of channels, or NO_GROUP
    /// for a series with no time. Null on a frame that no local writer published.
    std::unique_ptr<std::vector<std::uint32_t>> groups;

    Frame() = default;

    Frame(Frame &&other) noexcept;

    Frame &operator=(Frame &&other) noexcept;

    /// @brief allocates a frame that can hold the given number of series.
    /// @param size the number of series to allocate space for.
    explicit Frame(size_t size);

    /// @brief constructs a frame with a single channel and series.
    /// @param chan the channel key corresponding to the given series.
    /// @param ser the series to add to the frame.
    Frame(const std::uint32_t &chan, Series &&ser);

    explicit Frame(
        std::unordered_map<std::uint32_t, SampleValue> &data,
        size_t cap = 0
    );

    /// @brief converts the frame to its protobuf representation.
    /// @return the protobuf representation of the frame.
    [[nodiscard]] pb::Frame to_proto() const;

    /// @brief constructs a frame from its protobuf representation.
    /// @param pb the protobuf representation to convert from.
    /// @return a pair containing the frame and any error that occurred.
    static std::pair<Frame, x::errors::Error> from_proto(const pb::Frame &pb);

    /// @brief adds the given series to the frame for the given channel key. When the
    /// frame holds groups, the series has NO_GROUP.
    /// @param chan the channel key to add.
    /// @param ser the series to add for the channel key.
    void emplace(const std::uint32_t &chan, Series &&ser);

    /// @brief adds to times a shallow copy of each series that times other series of
    /// the frame: a series whose key is its own clock, and which another series names
    /// as its clock. The series stays among the channels.
    void add_index_times();

    /// @brief returns a shallow copy of the frame with the channels whose key satisfies
    /// keep, the group of each, and the writer. A time stays while a kept series
    /// belongs to it: by group when the time has one, else by clock.
    /// @param keep returns true for each channel key to keep.
    template<typename Predicate>
    [[nodiscard]] Frame keep(const Predicate &keep) const & {
        Frame out;
        out.writer = this->writer;
        const auto n = this->size();
        out.reserve(n);
        const bool grouped = this->groups != nullptr;
        if (grouped) {
            out.groups = std::make_unique<std::vector<std::uint32_t>>();
            out.groups->reserve(n);
        }
        for (size_t i = 0; i < n; i++) {
            const auto key = this->channels->at(i);
            if (!keep(key)) continue;
            out.channels->push_back(key);
            out.series->push_back(this->series->at(i).shallow_copy());
            if (grouped) out.groups->push_back(this->groups->at(i));
        }
        if (this->times == nullptr) return out;
        out.times = std::make_unique<std::vector<GroupTime>>();
        for (const auto &t: *this->times)
            if (out.timed_by(t))
                out.times->push_back(
                    GroupTime{.group = t.group, .series = t.series.shallow_copy()}
                );
        return out;
    }

    /// @brief keeps the same series as the copying keep, but in place, so it copies
    /// no series.
    /// @param keep returns true for each channel key to keep.
    template<typename Predicate>
    [[nodiscard]] Frame keep(const Predicate &keep) && {
        const auto n = this->size();
        const bool grouped = this->groups != nullptr;
        size_t kept = 0;
        for (size_t i = 0; i < n; i++) {
            const auto key = this->channels->at(i);
            if (!keep(key)) continue;
            if (kept != i) {
                (*this->channels)[kept] = key;
                (*this->series)[kept] = std::move((*this->series)[i]);
                if (grouped) (*this->groups)[kept] = (*this->groups)[i];
            }
            kept++;
        }
        if (n > 0) {
            this->channels->resize(kept);
            this->series->erase(
                this->series->begin() + static_cast<std::ptrdiff_t>(kept),
                this->series->end()
            );
            if (grouped) this->groups->resize(kept);
        }
        if (this->times != nullptr)
            std::erase_if(*this->times, [this](const GroupTime &t) {
                return !this->timed_by(t);
            });
        return std::move(*this);
    }

    /// @brief adds the time of the time group at the given position.
    /// @param group the position of the group in the time groups of the writer.
    /// @param series the timestamps of the samples of the group in the frame.
    void emplace_time(std::uint32_t group, Series &&series);

    /// @brief returns true when a series of the frame belongs to t: by group when t
    /// has one, else by clock.
    [[nodiscard]] bool timed_by(const GroupTime &t) const;

    /// @brief returns the time whose GroupTime::group equals group, or null when the
    /// frame holds no time for the group.
    /// @param group the position of the group in the time groups of the writer. It is
    /// a key into times, not an index.
    [[nodiscard]] const Series *time(std::uint32_t group) const;

    /// @brief returns the time whose GroupTime::group equals group, or null when the
    /// frame holds no time for the group.
    /// @param group the position of the group in the time groups of the writer. It is
    /// a key into times, not an index.
    [[nodiscard]] Series *time(std::uint32_t group);

    /// @brief returns true if the frame has no series.
    [[nodiscard]] bool empty() const;

    /// @brief returns true if the frame holds a time. A frame with no series can hold
    /// one: the Core streams the times of samples that went ahead of their clock in a
    /// later frame of their own.
    [[nodiscard]] bool has_times() const;

    friend std::ostream &operator<<(std::ostream &os, const Frame &f);

    /// @brief returns the sample for the given channel and index.
    template<typename NumericType>
    NumericType at(const std::uint32_t &key, const int &index) const {
        if (this->channels != nullptr && this->series != nullptr)
            for (size_t i = 0; i < this->channels->size(); i++)
                if (this->channels->at(i) == key)
                    return this->series->at(i).at<NumericType>(index);
        throw std::runtime_error("channel not found");
    }

    [[nodiscard]] SampleValue at(const std::uint32_t &key, const int &index) const;

    /// @brief returns the number of series in the frame.
    [[nodiscard]] size_t size() const { return series != nullptr ? series->size() : 0; }

    [[nodiscard]] size_t length() const {
        if (series == nullptr || series->empty()) return 0;
        return series->at(0).size();
    }

    [[nodiscard]] bool contains(const std::uint32_t &key) const {
        if (this->channels == nullptr) return false;
        return std::find(this->channels->begin(), this->channels->end(), key) !=
               this->channels->end();
    }

    /// @brief returns the number of channel-series pairs that the frame can hold
    /// before resizing.
    [[nodiscard]] size_t capacity() const {
        return channels != nullptr ? channels->capacity() : 0;
    }

    /// @brief clears the frame of all channels, series, and times, making it empty
    /// for reuse.
    void clear() const;

    /// @brief reserves the given number of series in the frame.
    void reserve(const size_t &size);

    /// @brief deep copies the frame, all of its series, and their data. This
    /// function must be used explicitly (instead of through a copy constructor) to
    /// avoid unintentional deep copies.
    [[nodiscard]] Frame deep_copy() const;

    /// @brief returns a shallow copy where each Series shares the underlying data
    /// buffer via copy-on-write. Much cheaper than deep_copy() for read-only use.
    /// @param room the number of series past the size of the frame that the copy
    /// holds room for, so that later emplaces do not grow it.
    [[nodiscard]] Frame shallow_copy(std::size_t room = 0) const;

    /// @brief implements iterator support for the frame, allowing the caller to
    /// traverse the channel keys and series in the frame.
    struct Iterator {
        using iterator_category = std::forward_iterator_tag;
        using value_type = std::pair<std::uint32_t, Series &>;
        using difference_type = std::ptrdiff_t;
        using pointer = value_type *;
        using reference = value_type &;

        Iterator(
            std::vector<std::uint32_t> &channels_ref,
            std::vector<Series> &series_ref,
            const size_t pos
        ):
            channels(&channels_ref), series(&series_ref), pos(pos) {}

        value_type operator*() const { return {channels->at(pos), series->at(pos)}; }

        Iterator &operator++() {
            pos++;
            return *this;
        }

        bool operator!=(const Iterator &other) const { return pos != other.pos; }

        bool operator==(const Iterator &other) const { return pos == other.pos; }

    private:
        // Pointers, not references, keep the iterator CopyAssignable, as a forward
        // iterator must be. The iterator is valid only while its Frame exists.
        std::vector<std::uint32_t> *channels;
        std::vector<Series> *series;
        size_t pos;
    };

    [[nodiscard]] Iterator begin() const {
        if (this->channels == nullptr || this->series == nullptr)
            return {empty_channels, empty_series, 0};
        return {*this->channels, *this->series, 0};
    }

    [[nodiscard]] Iterator end() const {
        if (this->channels == nullptr || this->series == nullptr)
            return {empty_channels, empty_series, 0};
        return {*this->channels, *this->series, this->channels->size()};
    }

private:
    static inline std::vector<std::uint32_t> empty_channels{};
    static inline std::vector<Series> empty_series{};
};

inline pb::Frame Frame::to_proto() const {
    pb::Frame pb;
    if (this->channels != nullptr && this->series != nullptr) {
        pb.mutable_keys()->Add(this->channels->begin(), this->channels->end());
        pb.mutable_series()->Reserve(static_cast<int>(this->series->size()));
        for (const auto &ser: *this->series)
            *pb.add_series() = ser.to_proto();
    }
    if (this->times == nullptr) return pb;
    for (const auto &t: *this->times) {
        // A time by group travels only under the clock that a writer's open gives it.
        if (t.group != NO_GROUP)
            throw std::runtime_error("a frame that holds time by group needs a writer");
        if (this->contains(t.series.clock)) continue;
        pb.add_keys(t.series.clock);
        *pb.add_series() = t.series.to_proto();
    }
    return pb;
}

inline std::pair<Frame, x::errors::Error> Frame::from_proto(const pb::Frame &pb) {
    Frame cpp;
    cpp.channels = std::make_unique<std::vector<std::uint32_t>>(
        pb.keys().begin(),
        pb.keys().end()
    );
    cpp.series = std::make_unique<std::vector<Series>>();
    cpp.series->reserve(pb.series_size());
    for (const auto &ser_pb: pb.series()) {
        auto [ser, err] = Series::from_proto(ser_pb);
        if (err) return std::make_pair(Frame{}, err);
        cpp.series->emplace_back(std::move(ser));
    }
    cpp.add_index_times();
    return std::make_pair(std::move(cpp), x::errors::NIL);
}

};
