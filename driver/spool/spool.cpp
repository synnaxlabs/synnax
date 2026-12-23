// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <array>
#include <charconv>
#include <cstring>
#include <functional>
#include <map>
#include <optional>
#include <set>
#include <span>
#include <string>
#include <string_view>
#include <system_error>
#include <tuple>
#include <unordered_map>
#include <unordered_set>
#include <utility>
#include <vector>

#ifndef _WIN32
#include <cerrno>

#include <sys/statvfs.h>
#endif

#include "x/cpp/telem/series.h"

#include "driver/spool/spool.h"
#include "driver/spool/spool.pb.h"

namespace driver::spool {
namespace {
/// @brief the record bytes that a buffered segment keeps in memory between two writes
/// to its file.
constexpr std::size_t BUFFER_BYTES = std::size_t{1024} * 1024;
const std::string SEGMENT_EXT = ".seg";
const std::string OFFSET_EXT = ".offset";
const std::string BAD_EXT = ".bad";
/// @brief marks the temp files that a crash in journal file creation can leave.
const std::string TEMP_INFIX = ".tmp.";
constexpr std::uint8_t HEADER_TYPE = 1;
constexpr std::uint8_t FRAME_TYPE = 2;
/// @brief ends a closed segment. Its payload is its own byte position as a u64, so
/// bytes that only look like a record do not end a segment.
constexpr std::uint8_t CLOSE_TYPE = 3;
constexpr std::uint64_t CLOSE_PAYLOAD_SIZE = 8;
constexpr std::uint64_t CLOSE_RECORD_SIZE = journal::RECORD_PREFIX_SIZE +
                                            CLOSE_PAYLOAD_SIZE;

using Types = std::unordered_map<std::uint32_t, x::telem::DataType>;

x::errors::Error fs_error(const std::string &msg, const std::error_code &ec) {
    return x::errors::Error(BASE_ERROR, msg + ": " + ec.message());
}

/// @brief starts the names of the AppleDouble files that macOS writes beside each file
/// on a volume without extended attributes, such as FAT.
const std::string APPLE_DOUBLE_PREFIX = "._";

/// @returns the entries of dir, without AppleDouble files.
std::pair<std::vector<std::filesystem::path>, x::errors::Error>
list(const std::filesystem::path &dir) {
    std::error_code ec;
    std::vector<std::filesystem::path> paths;
    for (std::filesystem::directory_iterator it(dir, ec), end; !ec && it != end;
         it.increment(ec))
        if (!it->path().filename().string().starts_with(APPLE_DOUBLE_PREFIX))
            paths.push_back(it->path());
    if (ec) return {{}, fs_error("failed to list spool directory", ec)};
    return {std::move(paths), x::errors::NIL};
}

/// @returns the key that name holds, or std::nullopt when it is not a key in the form
/// the spool writes, so `007` is not key 7.
std::optional<std::uint64_t> parse_key(const std::string &name) {
    std::uint64_t key = 0;
    const auto [end, ec] = std::from_chars(name.data(), name.data() + name.size(), key);
    if (ec != std::errc() || end != name.data() + name.size()) return std::nullopt;
    if (std::to_string(key) != name) return std::nullopt;
    return key;
}

/// @brief renames path to `<path>.bad`, or to `<path>.bad.<n>` with the lowest n that
/// is free, so a file that an earlier set-aside left never blocks this one.
/// @returns the new path.
std::pair<std::filesystem::path, x::errors::Error>
rename_aside(const std::filesystem::path &path) {
    for (std::uint64_t n = 0;; n++) {
        auto to = path;
        to += BAD_EXT;
        if (n > 0) to += "." + std::to_string(n);
        const auto err = x::fs::rename_new(path, to);
        if (!err) return {std::move(to), x::errors::NIL};
        if (!err.matches(x::fs::EXISTS)) return {{}, err};
    }
}

std::string bytes_of(const x::uuid::UUID &id) {
    return {reinterpret_cast<const char *>(id.data()), x::uuid::UUID::size()};
}

std::pair<x::uuid::UUID, x::errors::Error>
parse_uuid(const std::string &bytes, const std::string &field) {
    if (bytes.size() != x::uuid::UUID::size())
        return {{}, x::errors::Error(CORRUPT, field + " is not a UUID")};
    std::array<std::uint8_t, x::uuid::UUID::size()> arr{};
    std::memcpy(arr.data(), bytes.data(), arr.size());
    return {x::uuid::UUID(arr), x::errors::NIL};
}

/// @returns why the header is not valid, or an empty string when it is.
std::string check(const Header &header) {
    if (header.indexes.size() != header.channels.size())
        return "header has " + std::to_string(header.indexes.size()) + " indexes for " +
               std::to_string(header.channels.size()) + " channels";
    if (header.data_types.size() != header.channels.size())
        return "header has " + std::to_string(header.data_types.size()) +
               " data types for " + std::to_string(header.channels.size()) +
               " channels";
    for (const auto &dt: header.data_types)
        if (!dt.is_variable() && dt.density() == 0)
            return "header has unknown data type " + dt.name();
    const std::set<std::uint32_t> channels(
        header.channels.begin(),
        header.channels.end()
    );
    if (channels.size() != header.channels.size())
        return "header has a duplicate channel";
    for (const auto index: header.indexes)
        if (index != 0 && !channels.contains(index))
            return "header has index " + std::to_string(index) +
                   ", which is not one of its channels";
    std::set<std::uint32_t> grouped;
    for (std::size_t g = 0; g < header.time_groups.size(); g++) {
        if (header.time_groups[g].empty())
            return "header has time group " + std::to_string(g) + " with no channel";
        for (const auto key: header.time_groups[g])
            if (!grouped.insert(key).second)
                return "header has channel " + std::to_string(key) +
                       " in two time groups";
    }
    return "";
}

Types types_of(const Header &header) {
    Types types;
    for (std::size_t i = 0; i < header.channels.size(); i++)
        types.emplace(header.channels[i], header.data_types[i]);
    return types;
}

std::pair<std::string, x::errors::Error> encode_header(const Header &header) {
    if (const auto msg = check(header); !msg.empty())
        return {"", x::errors::Error(BASE_ERROR, msg)};
    pb::Header pb;
    pb.set_cluster(bytes_of(header.cluster));
    for (std::size_t i = 0; i < header.channels.size(); i++) {
        pb.add_channels(header.channels[i]);
        pb.add_indexes(header.indexes[i]);
        pb.add_data_types(header.data_types[i].name());
    }
    auto *subject = pb.mutable_subject();
    subject->set_key(header.subject.key);
    subject->set_name(header.subject.name);
    subject->set_group(header.subject.group);
    pb.set_task(bytes_of(header.task));
    pb.set_rack(header.rack);
    pb.set_created(header.created.nanoseconds());
    pb.set_version(header.version);
    for (const auto &group: header.time_groups)
        pb.add_time_groups()->mutable_keys()->Add(group.begin(), group.end());
    return {pb.SerializeAsString(), x::errors::NIL};
}

std::pair<Header, x::errors::Error> decode_header(const std::string &payload) {
    pb::Header pb;
    if (!pb.ParseFromString(payload))
        return {{}, x::errors::Error(CORRUPT, "header is not valid")};
    Header header{
        .channels = {pb.channels().begin(), pb.channels().end()},
        .indexes = {pb.indexes().begin(), pb.indexes().end()},
        .subject =
            {.key = pb.subject().key(),
             .name = pb.subject().name(),
             .group = pb.subject().group()},
        .rack = pb.rack(),
        .created = x::telem::Timestamp(pb.created()),
        .version = pb.version(),
    };
    for (const auto &dt: pb.data_types())
        header.data_types.emplace_back(dt);
    for (const auto &group: pb.time_groups())
        header.time_groups.emplace_back(group.keys().begin(), group.keys().end());
    auto [cluster, err] = parse_uuid(pb.cluster(), "cluster");
    if (err) return {{}, err};
    header.cluster = cluster;
    auto [task, t_err] = parse_uuid(pb.task(), "task");
    if (t_err) return {{}, t_err};
    header.task = task;
    if (const auto msg = check(header); !msg.empty())
        return {{}, x::errors::Error(CORRUPT, msg)};
    return {std::move(header), x::errors::NIL};
}

// Frames are encoded and decoded by hand in the wire format of pb::Frame, because
// the protobuf messages cost an allocation and a copy per series.
constexpr std::uint8_t VARINT = 0;
constexpr std::uint8_t FIXED64 = 1;
constexpr std::uint8_t LEN = 2;
constexpr std::uint8_t FIXED32 = 5;

std::size_t varint_size(std::uint64_t v) {
    std::size_t n = 1;
    while (v >= 0x80) {
        v >>= 7;
        n++;
    }
    return n;
}

void put_varint(std::string &out, std::uint64_t v) {
    while (v >= 0x80) {
        out.push_back(static_cast<char>((v & 0x7F) | 0x80));
        v >>= 7;
    }
    out.push_back(static_cast<char>(v));
}

void put_tag(std::string &out, const std::uint32_t field, const std::uint8_t type) {
    put_varint(out, field << 3 | type);
}

std::size_t series_size(const x::telem::Series &series) {
    std::size_t size = 0;
    if (const auto bytes = series.byte_size(); bytes > 0)
        size += 1 + varint_size(bytes) + bytes;
    if (const auto a = series.alignment.uint64(); a != 0) size += 1 + varint_size(a);
    for (const auto t: {series.time_range.start, series.time_range.end})
        if (t.nanoseconds() != 0)
            size += 1 + varint_size(static_cast<std::uint64_t>(t.nanoseconds()));
    return size;
}

void put_series(
    std::string &out,
    const std::uint32_t field,
    const x::telem::Series &series
) {
    put_tag(out, field, LEN);
    put_varint(out, series_size(series));
    if (const auto bytes = series.byte_size(); bytes > 0) {
        put_tag(out, 1, LEN);
        put_varint(out, bytes);
        out.append(reinterpret_cast<const char *>(series.data()), bytes);
    }
    if (const auto a = series.alignment.uint64(); a != 0) {
        put_tag(out, 2, VARINT);
        put_varint(out, a);
    }
    std::uint32_t t_field = 3;
    for (const auto t: {series.time_range.start, series.time_range.end}) {
        if (t.nanoseconds() != 0) {
            put_tag(out, t_field, VARINT);
            put_varint(out, static_cast<std::uint64_t>(t.nanoseconds()));
        }
        t_field++;
    }
}

/// @returns the byte size of the GroupTime message of t.
std::size_t time_size(const x::telem::GroupTime &t) {
    const auto s_size = series_size(t.series);
    return (t.group == 0 ? 0 : 1 + varint_size(t.group)) + 1 + varint_size(s_size) +
           s_size;
}

/// @returns why the times of frame do not fit a header with time_groups groups, or an
/// empty string when they fit.
std::string check_times(const x::telem::Frame &frame, const std::size_t time_groups) {
    if (frame.times == nullptr) return "";
    std::set<std::uint32_t> seen;
    for (const auto &t: *frame.times) {
        if (t.group == x::telem::NO_GROUP || t.group >= time_groups)
            return "time of group " +
                   (t.group == x::telem::NO_GROUP ? std::string("none")
                                                  : std::to_string(t.group)) +
                   " is not a time group of the header";
        if (!seen.insert(t.group).second)
            return "frame has two times of group " + std::to_string(t.group);
        const auto dt = t.series.data_type();
        if (dt != x::telem::TIMESTAMP_T && dt != x::telem::INT64_T)
            return "time of group " + std::to_string(t.group) + " has data type " +
                   dt.name() + ", not timestamp";
    }
    return "";
}

std::pair<std::string, x::errors::Error> encode_frame(
    const x::telem::Frame &frame,
    const std::vector<std::uint32_t> &dropped,
    const Types &types,
    const std::size_t time_groups
) {
    const auto n = frame.channels == nullptr ? 0 : frame.channels->size();
    if (const auto msg = check_times(frame, time_groups); !msg.empty())
        return {"", x::errors::Error(MISMATCH, msg)};
    const auto times = frame.times == nullptr ? 0 : frame.times->size();
    std::size_t keys_size = 0;
    std::size_t dropped_size = 0;
    std::size_t size = 0;
    for (std::size_t i = 0; i < times; i++) {
        const auto t_size = time_size(frame.times->at(i));
        size += 1 + varint_size(t_size) + t_size;
    }
    for (const auto key: dropped) {
        if (!types.contains(key))
            return {
                "",
                x::errors::Error(
                    MISMATCH,
                    "dropped channel " + std::to_string(key) + " is not in the header"
                )
            };
        if (n > 0 && std::ranges::find(*frame.channels, key) != frame.channels->end())
            return {
                "",
                x::errors::Error(
                    MISMATCH,
                    "dropped channel " + std::to_string(key) + " is in the frame"
                )
            };
        dropped_size += varint_size(key);
    }
    for (std::size_t i = 0; i < n; i++) {
        const auto key = frame.channels->at(i);
        const auto &series = frame.series->at(i);
        const auto it = types.find(key);
        if (it == types.end())
            return {
                "",
                x::errors::Error(
                    MISMATCH,
                    "channel " + std::to_string(key) + " is not in the header"
                )
            };
        if (series.data_type() != it->second)
            return {
                "",
                x::errors::Error(
                    MISMATCH,
                    "channel " + std::to_string(key) + " has data type " +
                        series.data_type().name() + ", not " + it->second.name()
                )
            };
        keys_size += varint_size(key);
        const auto s_size = series_size(series);
        size += 1 + varint_size(s_size) + s_size;
    }
    std::string out;
    if (n == 0 && dropped.empty() && times == 0) return {out, x::errors::NIL};
    out.reserve(
        1 + varint_size(keys_size) + keys_size + size +
        (dropped.empty() ? 0 : 1 + varint_size(dropped_size) + dropped_size)
    );
    put_tag(out, 1, LEN);
    put_varint(out, keys_size);
    for (std::size_t i = 0; i < n; i++)
        put_varint(out, frame.channels->at(i));
    for (std::size_t i = 0; i < n; i++)
        put_series(out, 2, frame.series->at(i));
    if (!dropped.empty()) {
        put_tag(out, 3, LEN);
        put_varint(out, dropped_size);
        for (const auto key: dropped)
            put_varint(out, key);
    }
    for (std::size_t i = 0; i < times; i++) {
        const auto &t = frame.times->at(i);
        put_tag(out, 4, LEN);
        put_varint(out, time_size(t));
        if (t.group != 0) {
            put_tag(out, 1, VARINT);
            put_varint(out, t.group);
        }
        put_series(out, 2, t.series);
    }
    return {std::move(out), x::errors::NIL};
}

/// @returns true when data holds whole samples of the data type.
bool whole_samples(const std::string_view data, const x::telem::DataType &dt) {
    if (!dt.is_variable()) return data.size() % dt.density() == 0;
    const auto *ptr = reinterpret_cast<const std::byte *>(data.data());
    for (std::size_t left = data.size(); left > 0;) {
        if (left < ::VARIABLE_LENGTH_PREFIX_SIZE) return false;
        const auto len = ::read_u32_le(ptr);
        left -= ::VARIABLE_LENGTH_PREFIX_SIZE;
        if (len > left) return false;
        left -= len;
        ptr += ::VARIABLE_LENGTH_PREFIX_SIZE + len;
    }
    return true;
}

/// @brief reads the protobuf wire format of one message.
class WireReader {
    const char *ptr;
    const char *end;

public:
    explicit WireReader(const std::string_view data):
        ptr(data.data()), end(data.data() + data.size()) {}

    [[nodiscard]] bool done() const { return this->ptr == this->end; }

    bool varint(std::uint64_t &v) {
        v = 0;
        for (int shift = 0; shift < 64; shift += 7) {
            if (this->ptr == this->end) return false;
            const auto b = static_cast<std::uint8_t>(*this->ptr++);
            v |= static_cast<std::uint64_t>(b & 0x7F) << shift;
            if ((b & 0x80) == 0) return true;
        }
        return false;
    }

    bool bytes(std::string_view &v) {
        std::uint64_t len = 0;
        if (!this->varint(len)) return false;
        if (std::cmp_greater(len, this->end - this->ptr)) return false;
        v = std::string_view(this->ptr, len);
        this->ptr += len;
        return true;
    }

    /// @brief skips a field of the wire type.
    bool skip(const std::uint8_t type) {
        std::uint64_t ignored = 0;
        std::string_view ignored_bytes;
        std::size_t width = 0;
        switch (type) {
            case VARINT:
                return this->varint(ignored);
            case LEN:
                return this->bytes(ignored_bytes);
            case FIXED64:
                width = 8;
                break;
            case FIXED32:
                width = 4;
                break;
            default:
                return false;
        }
        if (std::cmp_greater(width, this->end - this->ptr)) return false;
        this->ptr += width;
        return true;
    }
};

struct WireSeries {
    std::string_view data;
    std::uint64_t alignment = 0;
    std::int64_t start = 0;
    std::int64_t end = 0;
};

bool decode_series(const std::string_view payload, WireSeries &series) {
    WireReader r(payload);
    while (!r.done()) {
        std::uint64_t tag = 0;
        if (!r.varint(tag)) return false;
        const auto field = tag >> 3;
        const auto type = static_cast<std::uint8_t>(tag & 7);
        std::uint64_t v = 0;
        if (field == 1 && type == LEN) {
            if (!r.bytes(series.data)) return false;
        } else if (field >= 2 && field <= 4 && type == VARINT) {
            if (!r.varint(v)) return false;
            if (field == 2) series.alignment = v;
            if (field == 3) series.start = static_cast<std::int64_t>(v);
            if (field == 4) series.end = static_cast<std::int64_t>(v);
        } else if (!r.skip(type))
            return false;
    }
    return true;
}

/// @brief reads a repeated uint32 field, packed or not, into keys.
bool read_keys(
    WireReader &r,
    const std::uint8_t type,
    std::vector<std::uint32_t> &keys
) {
    std::uint64_t v = 0;
    if (type == VARINT) {
        if (!r.varint(v)) return false;
        keys.push_back(static_cast<std::uint32_t>(v));
        return true;
    }
    std::string_view bytes;
    if (!r.bytes(bytes)) return false;
    WireReader packed(bytes);
    while (!packed.done()) {
        if (!packed.varint(v)) return false;
        keys.push_back(static_cast<std::uint32_t>(v));
    }
    return true;
}

struct WireTime {
    std::uint64_t group = 0;
    WireSeries series;
};

bool decode_time(const std::string_view payload, WireTime &t) {
    WireReader r(payload);
    while (!r.done()) {
        std::uint64_t tag = 0;
        if (!r.varint(tag)) return false;
        const auto field = tag >> 3;
        const auto type = static_cast<std::uint8_t>(tag & 7);
        std::string_view bytes;
        if (field == 1 && type == VARINT) {
            if (!r.varint(t.group)) return false;
        } else if (field == 2 && type == LEN) {
            if (!r.bytes(bytes)) return false;
            t.series = WireSeries{};
            if (!decode_series(bytes, t.series)) return false;
        } else if (!r.skip(type))
            return false;
    }
    return true;
}

x::telem::Series fixed_series(const WireSeries &s, const x::telem::DataType &dt) {
    const auto count = s.data.size() / dt.density();
    x::telem::Series series(dt, count);
    series.write(reinterpret_cast<const std::uint8_t *>(s.data.data()), count);
    series.alignment = x::telem::Alignment(s.alignment);
    series.time_range = {x::telem::Timestamp(s.start), x::telem::Timestamp(s.end)};
    return series;
}

/// @brief decodes a frame, and sets dropped to the channels that the authority filter
/// dropped from it.
/// @param group_keys the time group of each channel in a time group of the header.
/// @param time_groups the number of time groups of the header.
std::pair<x::telem::Frame, x::errors::Error> decode_frame(
    const std::string &payload,
    const Types &types,
    const std::unordered_map<std::uint32_t, std::uint32_t> &group_keys,
    const std::size_t time_groups,
    std::vector<std::uint32_t> &dropped
) {
    dropped.clear();
    const auto invalid = [] {
        return std::pair{
            x::telem::Frame(),
            x::errors::Error(CORRUPT, "frame is not valid")
        };
    };
    std::vector<std::uint32_t> keys;
    std::vector<WireSeries> wire;
    std::vector<WireTime> wire_times;
    WireReader r(payload);
    while (!r.done()) {
        std::uint64_t tag = 0;
        if (!r.varint(tag)) return invalid();
        const auto field = tag >> 3;
        const auto type = static_cast<std::uint8_t>(tag & 7);
        std::string_view bytes;
        if ((field == 1 || field == 3) && (type == VARINT || type == LEN)) {
            if (!read_keys(r, type, field == 1 ? keys : dropped)) return invalid();
        } else if (field == 2 && type == LEN) {
            if (!r.bytes(bytes)) return invalid();
            if (!decode_series(bytes, wire.emplace_back())) return invalid();
        } else if (field == 4 && type == LEN) {
            if (!r.bytes(bytes)) return invalid();
            if (!decode_time(bytes, wire_times.emplace_back())) return invalid();
        } else if (!r.skip(type))
            return invalid();
    }
    if (keys.size() != wire.size())
        return {
            x::telem::Frame(),
            x::errors::Error(CORRUPT, "frame has a series count mismatch")
        };
    for (const auto key: dropped)
        if (!types.contains(key))
            return {
                x::telem::Frame(),
                x::errors::Error(
                    CORRUPT,
                    "dropped channel " + std::to_string(key) + " is not in the header"
                )
            };
    x::telem::Frame frame(keys.size());
    for (std::size_t i = 0; i < keys.size(); i++) {
        const auto key = keys[i];
        const auto &s = wire[i];
        const auto it = types.find(key);
        if (it == types.end())
            return {
                x::telem::Frame(),
                x::errors::Error(
                    CORRUPT,
                    "frame channel " + std::to_string(key) + " is not in the header"
                )
            };
        const auto &dt = it->second;
        if (!whole_samples(s.data, dt))
            return {
                x::telem::Frame(),
                x::errors::Error(
                    CORRUPT,
                    "series of channel " + std::to_string(key) +
                        " is not whole samples of " + dt.name()
                )
            };
        if (dt.is_variable()) {
            // Series has no public constructor from raw variable-length samples.
            x::telem::pb::Series pb;
            pb.set_data_type(dt.name());
            pb.set_data(s.data);
            pb.set_alignment(s.alignment);
            pb.mutable_time_range()->set_start(s.start);
            pb.mutable_time_range()->set_end(s.end);
            auto [series, err] = x::telem::Series::from_proto(pb);
            if (err) return {x::telem::Frame(), err};
            frame.emplace(key, std::move(series));
            continue;
        }
        frame.emplace(key, fixed_series(s, dt));
    }
    std::set<std::uint64_t> seen;
    for (const auto &t: wire_times) {
        if (t.group >= time_groups)
            return {
                x::telem::Frame(),
                x::errors::Error(
                    CORRUPT,
                    "time of group " + std::to_string(t.group) +
                        " is not a time group of the header"
                )
            };
        if (!seen.insert(t.group).second)
            return {
                x::telem::Frame(),
                x::errors::Error(
                    CORRUPT,
                    "frame has two times of group " + std::to_string(t.group)
                )
            };
        if (!whole_samples(t.series.data, x::telem::TIMESTAMP_T))
            return {
                x::telem::Frame(),
                x::errors::Error(
                    CORRUPT,
                    "time of group " + std::to_string(t.group) +
                        " is not whole timestamps"
                )
            };
        frame.emplace_time(
            static_cast<std::uint32_t>(t.group),
            fixed_series(t.series, x::telem::TIMESTAMP_T)
        );
    }
    if (time_groups > 0) {
        frame.groups = std::make_unique<std::vector<std::uint32_t>>();
        frame.groups->reserve(keys.size());
        for (const auto key: keys) {
            const auto it = group_keys.find(key);
            frame.groups->push_back(
                it == group_keys.end() ? x::telem::NO_GROUP : it->second
            );
        }
    }
    return {std::move(frame), x::errors::NIL};
}

std::pair<std::unique_ptr<journal::Reader>, x::errors::Error> open_segment(
    const std::filesystem::path &path,
    const std::uint64_t pos = 0,
    const std::optional<std::uint64_t> end = std::nullopt
) {
    return journal::Reader::open(
        {.path = path,
         .magic = SEGMENT_MAGIC,
         .types = {HEADER_TYPE, FRAME_TYPE, CLOSE_TYPE},
         .pos = pos,
         .end = end}
    );
}

journal::Record close_record(const std::uint64_t pos) {
    std::string payload(CLOSE_PAYLOAD_SIZE, '\0');
    for (std::size_t i = 0; i < CLOSE_PAYLOAD_SIZE; i++)
        payload[i] = static_cast<char>(pos >> (8 * i));
    return {.type = CLOSE_TYPE, .payload = std::move(payload)};
}

/// @returns the byte position of the close record that ends the first size bytes of the
/// segment at path, or std::nullopt when they do not end with one. An error when the
/// read fails, not when the bytes fail their checks.
std::pair<std::optional<std::uint64_t>, x::errors::Error>
close_pos(const std::filesystem::path &path, const std::uint64_t size) {
    if (size < journal::HEADER_SIZE + CLOSE_RECORD_SIZE) return {std::nullopt, {}};
    const auto pos = size - CLOSE_RECORD_SIZE;
    auto [file, err] = open_segment(path, pos, size);
    if (!err) {
        auto [record, r_err] = file->next();
        if (!r_err && record && record->type == CLOSE_TYPE &&
            record->payload == close_record(pos).payload)
            return {pos, x::errors::NIL};
        err = r_err;
    }
    if (err && !is_bad(err)) return {std::nullopt, err};
    return {std::nullopt, x::errors::NIL};
}

/// @brief reads the first record of a segment.
/// @returns std::nullopt when a crash left the segment without a header.
std::pair<std::optional<Header>, x::errors::Error> read_header(journal::Reader &file) {
    auto [record, err] = file.next();
    if (err || !record) return {std::nullopt, err};
    if (record->type != HEADER_TYPE)
        return {
            std::nullopt,
            x::errors::Error(CORRUPT, "segment does not start with a header")
        };
    auto [header, h_err] = decode_header(record->payload);
    if (h_err) return {std::nullopt, h_err};
    return {std::move(header), x::errors::NIL};
}
}

namespace {
/// @returns INVALID_CONFIG when a setting of cfg is out of its range.
x::errors::Error validate(const Config &cfg) {
    const auto invalid = [](const std::string &msg) {
        return x::errors::Error(INVALID_CONFIG, msg);
    };
    if (cfg.dir.empty()) return invalid("dir must not be empty");
    if (cfg.cap == 0) return invalid("cap must be more than 0");
    if (cfg.sync_bytes == 0) return invalid("sync_bytes must be more than 0");
    if (cfg.segment_bytes == 0) return invalid("segment_bytes must be more than 0");
    if (cfg.sync_interval <= x::telem::TimeSpan(0))
        return invalid("sync_interval must be more than 0");
    if (cfg.max_payload == 0 || cfg.max_payload > journal::MAX_PAYLOAD)
        return invalid(
            "max_payload must be from 1 to " + std::to_string(journal::MAX_PAYLOAD)
        );
    if (!cfg.available) return invalid("available must be set");
    if (!cfg.on_create) return invalid("on_create must be set");
    if (!cfg.on_sync) return invalid("on_sync must be set");
    return x::errors::NIL;
}
}

bool is_bad(const x::errors::Error &err) {
    return err.matches(
        {CORRUPT,
         journal::CORRUPT,
         journal::UNKNOWN_MAGIC,
         journal::UNKNOWN_VERSION,
         journal::OLD_VERSION,
         journal::UNKNOWN_FLAG,
         journal::UNKNOWN_TYPE}
    );
}

namespace {
/// @returns the time group of each channel of header, by key.
std::unordered_map<std::uint32_t, std::uint32_t> groups_by_key(const Header &header) {
    std::unordered_map<std::uint32_t, std::uint32_t> out;
    for (std::size_t g = 0; g < header.time_groups.size(); g++)
        for (const auto key: header.time_groups[g])
            out.emplace(key, static_cast<std::uint32_t>(g));
    return out;
}

std::set<std::uint32_t> index_channels(const Header &header) {
    std::set<std::uint32_t> indexes;
    for (std::size_t i = 0; i < header.channels.size(); i++)
        if (header.indexes[i] == header.channels[i]) indexes.insert(header.channels[i]);
    return indexes;
}

/// @brief calls visit with each time series of fr: each time of a time group, and each
/// series of an index channel.
template<typename Visit>
void each_time(const Header &header, const x::telem::Frame &fr, const Visit &visit) {
    if (fr.times != nullptr)
        for (const auto &t: *fr.times)
            if (!t.series.empty()) visit(t.series);
    const auto indexes = index_channels(header);
    if (indexes.empty()) return;
    for (std::size_t i = 0; i < fr.size(); i++)
        if (indexes.contains(fr.channels->at(i)) && !fr.series->at(i).empty())
            visit(fr.series->at(i));
}
}

std::optional<x::telem::Timestamp>
first_timestamp(const Header &header, const x::telem::Frame &fr) {
    std::optional<x::telem::Timestamp> first;
    each_time(header, fr, [&](const x::telem::Series &series) {
        const auto ts = x::telem::Timestamp(series.at<std::int64_t>(0));
        if (!first || ts < *first) first = ts;
    });
    if (first) return first;
    std::optional<x::telem::Timestamp> range_start;
    for (std::size_t i = 0; i < fr.size(); i++) {
        const auto start = fr.series->at(i).time_range.start;
        if (start != x::telem::Timestamp(0) && (!range_start || start < *range_start))
            range_start = start;
    }
    return range_start;
}

std::optional<x::telem::Timestamp>
end_timestamp(const Header &header, const x::telem::Frame &fr) {
    std::optional<x::telem::Timestamp> last;
    each_time(header, fr, [&](const x::telem::Series &series) {
        const auto ts = x::telem::Timestamp(series.at<std::int64_t>(-1) + 1);
        if (!last || ts > *last) last = ts;
    });
    if (last) return last;
    std::optional<x::telem::Timestamp> range_end;
    for (std::size_t i = 0; i < fr.size(); i++) {
        const auto end = fr.series->at(i).time_range.end;
        if (end != x::telem::Timestamp(0) && (!range_end || end > *range_end))
            range_end = end;
    }
    return range_end;
}

Header subset(const Header &header, const std::function<bool(std::uint32_t)> &gone) {
    Header out = header;
    out.channels.clear();
    out.indexes.clear();
    out.data_types.clear();
    out.time_groups.clear();
    std::set<std::uint32_t> kept;
    for (std::size_t i = 0; i < header.channels.size(); i++) {
        const auto index = header.indexes[i];
        if (gone(header.channels[i]) || (index != 0 && gone(index))) continue;
        out.channels.push_back(header.channels[i]);
        out.indexes.push_back(index);
        out.data_types.push_back(header.data_types[i]);
        kept.insert(header.channels[i]);
    }
    for (const auto &group: header.time_groups) {
        std::vector<std::uint32_t> keys;
        for (const auto key: group)
            if (kept.contains(key)) keys.push_back(key);
        if (!keys.empty()) out.time_groups.push_back(std::move(keys));
    }
    return out;
}

Header present(const Header &header, const std::vector<std::uint32_t> &dropped) {
    if (dropped.empty()) return header;
    return subset(header, [&](const std::uint32_t key) {
        return std::ranges::binary_search(dropped, key);
    });
}

std::vector<std::uint32_t> group_map(const Header &from, const Header &to) {
    const auto to_keys = groups_by_key(to);
    std::vector<std::uint32_t> map(from.time_groups.size(), x::telem::NO_GROUP);
    for (std::size_t g = 0; g < from.time_groups.size(); g++)
        for (const auto key: from.time_groups[g])
            if (const auto it = to_keys.find(key); it != to_keys.end()) {
                map[g] = it->second;
                break;
            }
    return map;
}

x::telem::Frame
remap(const x::telem::Frame &fr, const std::vector<std::uint32_t> &map) {
    auto out = fr.shallow_copy();
    const auto move = [&](const std::uint32_t group) {
        return group < map.size() ? map[group] : x::telem::NO_GROUP;
    };
    if (out.groups != nullptr)
        for (auto &g: *out.groups)
            g = move(g);
    if (out.times != nullptr) {
        std::erase_if(*out.times, [&](const x::telem::GroupTime &t) {
            return move(t.group) == x::telem::NO_GROUP;
        });
        for (auto &t: *out.times)
            t.group = move(t.group);
    }
    return out;
}

std::vector<std::vector<std::uint32_t>> group_indexes(
    const std::vector<std::vector<std::uint32_t>> &time_groups,
    const std::function<std::uint32_t(std::uint32_t)> &index_of
) {
    std::vector<std::vector<std::uint32_t>> indexes(time_groups.size());
    for (std::size_t g = 0; g < time_groups.size(); g++)
        for (const auto key: time_groups[g]) {
            const auto index = index_of(key);
            if (index != 0 && std::ranges::find(indexes[g], index) == indexes[g].end())
                indexes[g].push_back(index);
        }
    return indexes;
}

std::vector<GroupIndex> missing_indexes(
    const std::vector<std::uint32_t> &channels,
    const std::vector<std::vector<std::uint32_t>> &indexes
) {
    std::unordered_set<std::uint32_t> held(channels.begin(), channels.end());
    std::vector<GroupIndex> missing;
    for (std::size_t g = 0; g < indexes.size(); g++)
        for (const auto index: indexes[g])
            if (held.insert(index).second)
                missing.push_back(
                    {.group = static_cast<std::uint32_t>(g), .index = index}
                );
    return missing;
}

x::telem::Frame place_times(
    const x::telem::Frame &fr,
    const std::vector<std::vector<std::uint32_t>> &indexes
) {
    const auto times = fr.times == nullptr ? 0 : fr.times->size();
    x::telem::Frame out(fr.size() + times);
    for (std::size_t i = 0; i < fr.size(); i++)
        out.emplace(fr.channels->at(i), fr.series->at(i).shallow_copy());
    if (times == 0) return out;
    for (const auto &time: *fr.times) {
        if (time.group >= indexes.size() || indexes[time.group].empty()) {
            out.emplace_time(time.group, time.series.shallow_copy());
            continue;
        }
        for (const auto index: indexes[time.group])
            if (!out.contains(index)) out.emplace(index, time.series.shallow_copy());
    }
    return out;
}

namespace {
ChannelTime channel_time(const std::uint32_t channel, const x::telem::Series &times) {
    return {
        .channel = channel,
        .first = x::telem::Timestamp(times.at<std::int64_t>(0)),
        .last = x::telem::Timestamp(times.at<std::int64_t>(-1)),
    };
}

/// @returns the samples of series from from to to.
x::telem::Series
slice(const x::telem::Series &series, const std::size_t from, const std::size_t to) {
    if (from == 0 && to >= series.size()) return series.shallow_copy();
    const auto &type = series.data_type();
    if (type.is_variable()) {
        const auto all = series.strings();
        const auto end = std::min(to, all.size());
        return x::telem::Series(
            std::vector<std::string>(
                all.begin() + static_cast<std::ptrdiff_t>(std::min(from, end)),
                all.begin() + static_cast<std::ptrdiff_t>(end)
            ),
            type
        );
    }
    const auto end = std::min(to, series.size());
    const auto begin = std::min(from, end);
    x::telem::Series out(type, end - begin);
    out.write(
        reinterpret_cast<const std::uint8_t *>(series.data()) + begin * type.density(),
        end - begin
    );
    return out;
}

/// @brief the series of a frame that share one clock.
struct ClockSeries {
    const x::telem::Series *time = nullptr;
    std::vector<std::uint32_t> channels;
    std::vector<std::size_t> positions;
    std::set<std::uint32_t> groups;

    [[nodiscard]] x::telem::Timestamp time_at(const std::size_t i) const {
        return x::telem::Timestamp(this->time->at<std::int64_t>(static_cast<int>(i)));
    }

    /// @returns the samples from from to to of the series in fr, the frame that holds
    /// them, with the time of each group.
    [[nodiscard]] x::telem::Frame samples(
        const x::telem::Frame &fr,
        const std::size_t from,
        const std::size_t to
    ) const {
        x::telem::Frame out(this->positions.size());
        for (const auto p: this->positions)
            out.emplace(fr.channels->at(p), slice(fr.series->at(p), from, to));
        for (const auto group: this->groups)
            if (const auto *t = fr.time(group); t != nullptr)
                out.emplace_time(group, slice(*t, from, to));
        return out;
    }
};

/// @brief finds the clock of each channel of the frames of one segment.
class Clocks {
    std::unordered_map<std::uint32_t, std::uint32_t> groups;
    std::unordered_map<std::uint32_t, std::uint32_t> indexes;

public:
    explicit Clocks(const Header &header): groups(groups_by_key(header)) {
        for (std::size_t i = 0; i < header.channels.size(); i++)
            this->indexes.emplace(header.channels[i], header.indexes[i]);
    }

    /// @returns the series of fr by clock, without the channels that have no time.
    /// @param clock_of returns the clock of a channel whose index is not in fr.
    [[nodiscard]] std::map<std::uint32_t, ClockSeries>
    of(const x::telem::Frame &fr,
       const std::function<std::uint32_t(std::uint32_t)> &clock_of) const {
        // The index channels that fr holds, which time their channels.
        std::unordered_map<std::uint32_t, const x::telem::Series *> times;
        for (std::size_t i = 0; i < fr.size(); i++) {
            const auto key = fr.channels->at(i);
            const auto index = this->indexes.find(key);
            if (index != this->indexes.end() && index->second == key)
                times.emplace(key, &fr.series->at(i));
        }
        std::map<std::uint32_t, ClockSeries> out;
        for (std::size_t i = 0; i < fr.size(); i++) {
            const auto key = fr.channels->at(i);
            const auto index = this->indexes.find(key);
            const auto group = this->groups.find(key);
            const bool grouped = group != this->groups.end();
            const auto held = index == this->indexes.end() ? times.end()
                                                           : times.find(index->second);
            const auto clock = held == times.end() ? clock_of(key) : held->first;
            const x::telem::Series *time = nullptr;
            if (held != times.end())
                time = held->second;
            else if (grouped)
                time = fr.time(group->second);
            if (time == nullptr || time->empty() || fr.series->at(i).empty()) continue;
            auto &series = out[clock];
            series.time = time;
            series.channels.push_back(key);
            series.positions.push_back(i);
            if (grouped) series.groups.insert(group->second);
        }
        for (auto &[clock, series]: out)
            std::ranges::sort(series.channels);
        return out;
    }
};
}

std::vector<ChannelTime> frame_times(const Header &header, const x::telem::Frame &fr) {
    std::vector<ChannelTime> out;
    for (std::size_t i = 0; i < fr.size(); i++) {
        const auto &series = fr.series->at(i);
        if (series.empty() || series.data_type() != x::telem::TIMESTAMP_T) continue;
        const auto key = fr.channels->at(i);
        const auto pos = static_cast<std::size_t>(
            std::ranges::find(header.channels, key) - header.channels.begin()
        );
        if (pos < header.indexes.size() && header.indexes[pos] == key)
            out.push_back(channel_time(key, series));
    }
    if (fr.times == nullptr || fr.channels == nullptr) return out;
    // A frame can have many channels, so a search of a sorted copy beats a scan.
    auto channels = *fr.channels;
    std::ranges::sort(channels);
    for (const auto &t: *fr.times) {
        if (t.group >= header.time_groups.size() || t.series.empty()) continue;
        auto time = channel_time(0, t.series);
        for (const auto key: header.time_groups[t.group]) {
            if (!std::ranges::binary_search(channels, key)) continue;
            time.channel = key;
            out.push_back(time);
        }
    }
    return out;
}

bool MissingRun::writes(const std::uint32_t channel) const {
    return channel == this->clock ||
           std::ranges::binary_search(this->channels, channel);
}

std::uint32_t HeldTimes::clock_of(const std::uint32_t channel) const {
    const auto index = this->index_of(channel);
    return index == 0 ? channel : index;
}

std::pair<HeldTimes, x::errors::Error> HeldTimes::read(
    const std::vector<std::vector<ChannelTime>> &frames,
    std::function<std::uint32_t(std::uint32_t)> index_of,
    const std::function<std::pair<std::vector<x::telem::Timestamp>, x::errors::Error>(
        std::uint32_t channel,
        x::telem::TimeRange bounds
    )> &read
) {
    HeldTimes out;
    out.index_of = std::move(index_of);
    std::map<std::uint32_t, x::telem::TimeRange> bounds;
    for (const auto &times: frames)
        for (const auto &t: times) {
            const x::telem::TimeRange span{t.first, t.last + x::telem::TimeSpan(1)};
            const auto [it, added] = bounds.try_emplace(out.clock_of(t.channel), span);
            if (added) continue;
            it->second.start = std::min(it->second.start, span.start);
            it->second.end = std::max(it->second.end, span.end);
        }
    for (const auto &[clock, range]: bounds) {
        auto [found, err] = read(clock, range);
        if (err) return {HeldTimes(), err};
        out.stored[clock] = std::move(found);
    }
    return {std::move(out), x::errors::NIL};
}

HeldPart HeldTimes::part(const std::vector<ChannelTime> &times) const {
    bool all = !times.empty();
    bool some = false;
    for (const auto &t: times) {
        const auto it = this->stored.find(this->clock_of(t.channel));
        if (it == this->stored.end()) {
            all = false;
            continue;
        }
        const auto &held = it->second;
        const auto first = std::ranges::lower_bound(held, t.first);
        some = some || (first != held.end() && *first <= t.last);
        all = all && first != held.end() && *first == t.first &&
              std::ranges::binary_search(held, t.last);
    }
    if (all) return HeldPart::ALL;
    return some ? HeldPart::SOME : HeldPart::NONE;
}

std::vector<MissingRun> HeldTimes::missing(
    const Header &header,
    const std::vector<x::telem::Frame> &frames,
    const std::size_t from,
    const std::size_t to
) const {
    const Clocks clocks(header);
    // The last run of each clock, and the number of stored samples before it.
    struct Last {
        std::size_t run = 0;
        std::size_t before = 0;
    };
    std::unordered_map<std::uint32_t, Last> last;
    std::vector<MissingRun> runs;
    const auto add = [&](const std::uint32_t clock,
                         const ClockSeries &series,
                         const std::size_t before,
                         MissingRun::Part part) {
        const auto it = last.find(clock);
        if (it == last.end() || it->second.before != before ||
            runs[it->second.run].channels != series.channels) {
            last[clock] = {.run = runs.size(), .before = before};
            runs.push_back({.clock = clock, .channels = series.channels, .parts = {}});
        }
        runs[last[clock].run].parts.push_back(std::move(part));
    };
    const std::vector<x::telem::Timestamp> none;
    for (std::size_t f = from; f < to; f++) {
        const auto by_clock = clocks.of(frames[f], [this](const std::uint32_t key) {
            return this->clock_of(key);
        });
        for (const auto &[clock, series]: by_clock) {
            const auto found = this->stored.find(clock);
            const auto &held = found == this->stored.end() ? none : found->second;
            const auto count = series.time->size();
            for (std::size_t i = 0; i < count;) {
                const auto start = series.time_at(i);
                const auto next = std::ranges::lower_bound(held, start);
                if (next != held.end() && *next == start) {
                    i++;
                    continue;
                }
                auto end = i + 1;
                while (end < count &&
                       (next == held.end() || series.time_at(end) < *next))
                    end++;
                add(clock,
                    series,
                    static_cast<std::size_t>(next - held.begin()),
                    {.frame = f,
                     .start = start,
                     .samples = series.samples(frames[f], i, end)});
                i = end;
            }
        }
    }
    return runs;
}

std::pair<std::set<std::size_t>, x::errors::Error> write_missing(
    std::vector<MissingRun> runs,
    const std::function<std::pair<bool, x::errors::Error>(
        const MissingRun &run,
        std::span<MissingRun::Part> parts
    )> &write
) {
    std::set<std::size_t> lost;
    for (auto &run: runs) {
        const std::span<MissingRun::Part> parts(run.parts);
        const auto [stored, err] = write(run, parts);
        if (err) return {{}, err};
        if (stored) continue;
        for (std::size_t i = 0; i < parts.size(); i++) {
            // A run of one part is the write that the Core refused.
            if (parts.size() > 1) {
                const auto [alone, a_err] = write(run, parts.subspan(i, 1));
                if (a_err) return {{}, a_err};
                if (alone) continue;
            }
            lost.insert(parts[i].frame);
        }
    }
    return {std::move(lost), x::errors::NIL};
}

std::set<std::uint32_t>
orphans(const Header &header, const std::vector<std::uint32_t> &dropped) {
    std::set<std::uint32_t> out;
    for (std::size_t i = 0; i < header.channels.size(); i++)
        if (std::ranges::binary_search(dropped, header.indexes[i]) &&
            !std::ranges::binary_search(dropped, header.channels[i]))
            out.insert(header.channels[i]);
    return out;
}

std::uint64_t strip(const std::set<std::uint32_t> &orphaned, x::telem::Frame &fr) {
    if (orphaned.empty()) return 0;
    std::uint64_t removed = 0;
    bool any = false;
    for (std::size_t i = 0; i < fr.size(); i++)
        if (orphaned.contains(fr.channels->at(i))) {
            removed += fr.series->at(i).size();
            any = true;
        }
    if (!any) return 0;
    fr = fr.keep([&](const std::uint32_t key) { return !orphaned.contains(key); });
    return removed;
}

std::pair<std::uint64_t, x::errors::Error>
disk_available(const std::filesystem::path &dir) {
#ifdef _WIN32
    std::error_code ec;
    const auto info = std::filesystem::space(dir, ec);
    if (ec) return {0, fs_error("failed to get free disk space", ec)};
    return {info.available, x::errors::NIL};
#else
    // libc++ space() reports a full HFS+ volume as UINTMAX_MAX bytes free.
    struct statvfs info{};
    if (statvfs(dir.c_str(), &info) != 0)
        return {
            0,
            fs_error(
                "failed to get free disk space",
                std::error_code(errno, std::generic_category())
            )
        };
    return {static_cast<std::uint64_t>(info.f_bavail) * info.f_frsize, x::errors::NIL};
#endif
}

Writer::Writer(
    Spool &spool,
    Header header,
    std::string header_payload,
    const std::uint64_t key,
    const bool held,
    const bool buffered,
    const Order::Owner owner
):
    spool(spool),
    header(std::move(header)),
    types(types_of(this->header)),
    header_payload(std::move(header_payload)),
    key(key),
    held(held),
    buffered(buffered),
    owner(owner) {}

void Writer::mark(const x::telem::Frame &frame) {
    const auto &channels = *frame.channels;
    if (std::ranges::all_of(channels, [this](const std::uint32_t ch) {
            return this->marked.contains(ch);
        }))
        return;
    const auto time = first_timestamp(this->header, frame);
    if (!time) return;
    for (const auto ch: channels)
        if (this->marked.insert(ch).second)
            this->spool.segment_order.mark_segment(this->key, this->owner, ch, *time);
}

Writer::~Writer() {
    this->close();
}

x::errors::Error Writer::close() {
    if (this->closed) return x::errors::NIL;
    this->closed = true;
    if (this->size == 0) return this->end_err;
    return this->end_segment();
}

x::errors::Error Writer::end_segment() {
    // The frames reach the disk before the close record, so a power loss cannot keep
    // the close record and lose frames before it. The journal refuses the close record
    // after it fails, and then readers keep the crash rules.
    auto err = this->file->sync();
    if (err) {
        // Only a failed write of the buffer loses frames. After a failed disk sync,
        // the frames are in the file, and readers keep the crash rules.
        this->drop_unflushed();
        if (this->size == 0) {
            this->file.reset();
            this->spool.segment_order.remove_segment(this->key);
            if (const auto rm_err = x::fs::remove(this->spool.segment_path(this->key)))
                err = x::errors::Error(
                    err,
                    err.data() + ", then failed to remove the segment: " + rm_err.data()
                );
            return err;
        }
    }
    if (!err) err = this->file->write(close_record(this->file->pos()));
    if (const auto c_err = this->file->close(); !err) err = c_err;
    this->file.reset();
    this->spool.close(this->key, this->size + CLOSE_RECORD_SIZE, this->held);
    this->ended.push_back(this->key);
    this->size = 0;
    this->unflushed = 0;
    return err;
}

const std::vector<std::uint64_t> &Writer::segments() const {
    return this->ended;
}

std::uint64_t Writer::lost() const {
    return this->lost_frames;
}

x::errors::Error
Writer::write(const x::telem::Frame &frame, const std::vector<std::uint32_t> &dropped) {
    const auto err = this->put(frame, dropped);
    if (this->kept)
        if (const auto e = end_timestamp(this->header, frame))
            this->newest_end = std::max(this->newest_end.value_or(*e), *e);
    return err;
}

x::errors::Error
Writer::put(const x::telem::Frame &frame, const std::vector<std::uint32_t> &dropped) {
    this->kept = false;
    if (this->closed) return x::errors::Error(BASE_ERROR, "writer is closed");
    if (this->failed) {
        ++this->spool.refused_count;
        return this->failed;
    }
    if (this->refused) {
        ++this->spool.refused_count;
        return FULL;
    }
    auto [payload, err] = encode_frame(
        frame,
        dropped,
        this->types,
        this->header.time_groups.size()
    );
    if (err) return err;
    std::uint64_t bytes = journal::RECORD_PREFIX_SIZE + payload.size();
    const bool rollover = this->size > 0 && this->size + bytes + CLOSE_RECORD_SIZE >
                                                this->spool.cfg.segment_bytes;
    const bool fresh = this->size == 0 || rollover;
    if (fresh)
        bytes += journal::HEADER_SIZE + journal::RECORD_PREFIX_SIZE +
                 this->header_payload.size();
    const auto marker = fresh ? CLOSE_RECORD_SIZE : 0;
    std::string limit;
    if (payload.size() > this->spool.cfg.max_payload)
        limit = "max_payload of " + std::to_string(this->spool.cfg.max_payload);
    else if (bytes + marker > this->spool.cfg.cap)
        limit = "cap of " + std::to_string(this->spool.cfg.cap);
    if (!limit.empty()) {
        this->failed = x::errors::Error(
            TOO_LARGE,
            "frame of " + std::to_string(payload.size()) +
                " bytes is larger than the " + limit + " bytes"
        );
        ++this->spool.refused_count;
        return this->failed;
    }
    if (rollover) {
        if (const auto e_err = this->end_segment()) {
            this->failed = e_err;
            this->end_err = e_err;
            ++this->spool.refused_count;
            return this->failed;
        }
        this->key = this->spool.take_key();
        this->marked.clear();
    }
    if (const auto r_err = this->spool.reserve(bytes + marker)) {
        if (r_err.matches(FULL))
            this->refused = true;
        else
            this->failed = r_err;
        ++this->spool.refused_count;
        return r_err;
    }
    if (this->size == 0) {
        auto [file, o_err] = journal::Writer::open({
            .path = this->spool.segment_path(this->key),
            .magic = SEGMENT_MAGIC,
            // A buffered segment syncs only when it ends, so its writes never wait
            // on the disk.
            .sync_interval = this->buffered ? x::telem::HOUR
                                            : this->spool.cfg.sync_interval,
            .sync_bytes = this->buffered ? this->spool.cfg.segment_bytes
                                         : this->spool.cfg.sync_bytes,
            .max_payload = this->spool.cfg.max_payload,
            .buffer_bytes = this->buffered ? BUFFER_BYTES : 0,
            .on_create = this->spool.cfg.on_create,
            .disk = this->spool.cfg.disk,
            .on_sync = this->spool.cfg.on_sync,
        });
        if (o_err) return this->fail(o_err, bytes, marker);
        this->file = std::move(file);
        if (const auto w_err = this->file->write(
                {.type = HEADER_TYPE, .payload = this->header_payload}
            ))
            return this->fail(w_err, bytes, marker);
    }
    if (const auto w_err = this->file->write(
            {.type = FRAME_TYPE, .payload = std::move(payload)}
        )) {
        const auto f_err = this->fail(w_err, bytes, marker);
        if (this->kept) this->mark(frame);
        return f_err;
    }
    this->size += bytes;
    this->unflushed = this->file->buffered() == 0 ? 0 : this->unflushed + 1;
    this->mark(frame);
    this->kept = true;
    return x::errors::NIL;
}

x::errors::Error Writer::sync_if_due() {
    if (this->failed || this->file == nullptr) return this->failed;
    return this->synced(this->file->sync_if_due());
}

x::errors::Error Writer::sync() {
    if (this->failed || this->file == nullptr) return this->failed;
    return this->synced(this->file->sync());
}

x::errors::Error Writer::synced(const x::errors::Error &err) {
    if (!err) {
        if (this->file->buffered() == 0) this->unflushed = 0;
        return x::errors::NIL;
    }
    this->failed = err;
    this->drop_unflushed();
    if (this->size > 0) return this->failed;
    return this->remove_segment();
}

void Writer::drop_unflushed() {
    const auto pos = this->file->pos();
    if (pos >= this->size) return;
    this->spool.refused_count += this->unflushed;
    this->lost_frames += this->unflushed;
    this->unflushed = 0;
    const auto first_frame = journal::HEADER_SIZE + journal::RECORD_PREFIX_SIZE +
                             this->header_payload.size();
    if (pos > first_frame) {
        this->spool.release(this->size - pos);
        this->size = pos;
        return;
    }
    this->spool.release(this->size + CLOSE_RECORD_SIZE);
    this->size = 0;
}

x::telem::TimeSpan Writer::sync_interval() const {
    return this->spool.cfg.sync_interval;
}

x::errors::Error Writer::fail(
    const x::errors::Error &err,
    const std::uint64_t reserved,
    const std::uint64_t marker
) {
    this->failed = err;
    if (this->file != nullptr) this->drop_unflushed();
    // The journal appends a record before it syncs, so after a failed sync the frame is
    // in the segment.
    const auto end = this->size + reserved;
    if (this->file != nullptr && this->file->pos() == end) {
        this->size = end;
        this->kept = true;
        return this->failed;
    }
    this->spool.release(reserved + marker);
    ++this->spool.refused_count;
    if (this->size > 0) return this->failed;
    return this->remove_segment();
}

x::errors::Error Writer::remove_segment() {
    // A segment without frames is useless to readers.
    this->file.reset();
    this->spool.segment_order.remove_segment(this->key);
    if (const auto rm_err = x::fs::remove(this->spool.segment_path(this->key)))
        this->failed = x::errors::Error(
            rm_err,
            this->failed.message() +
                ", then failed to remove the segment: " + rm_err.data()
        );
    return this->failed;
}

Reader::Reader(Spool &spool, const std::uint64_t key): spool(spool), key(key) {}

Reader::~Reader() {
    if (!this->counted) return;
    std::lock_guard lock(this->spool.mu);
    const auto it = this->spool.readers.find(this->key);
    if (--it->second == 0) this->spool.readers.erase(it);
}

std::pair<std::optional<x::telem::Frame>, x::errors::Error> Reader::read() {
    if (this->failed) return {std::nullopt, this->failed};
    if (this->file == nullptr) return {std::nullopt, x::errors::NIL};
    auto [record, err] = this->file->next();
    if (err) {
        this->failed = err;
        return {std::nullopt, err};
    }
    if (!record) {
        this->spool.count_cut(this->key, this->file->cut());
        // Closed, so the spool can remove the segment on Windows.
        this->file.reset();
        return {std::nullopt, x::errors::NIL};
    }
    if (record->type == HEADER_TYPE) {
        this->failed = x::errors::Error(CORRUPT, "segment has a second header");
        return {std::nullopt, this->failed};
    }
    if (record->type == CLOSE_TYPE) {
        this->failed = x::errors::Error(CORRUPT, "segment has frames after its end");
        return {std::nullopt, this->failed};
    }
    auto [frame, d_err] = decode_frame(
        record->payload,
        this->types,
        this->group_keys,
        this->header.time_groups.size(),
        this->dropped_keys
    );
    if (d_err) {
        this->failed = d_err;
        return {std::nullopt, d_err};
    }
    this->pos = this->file->pos();
    return {std::move(frame), x::errors::NIL};
}

x::errors::Error Reader::commit() {
    return this->commit(this->pos);
}

const std::vector<std::uint32_t> &Reader::dropped() const {
    return this->dropped_keys;
}

std::uint64_t Reader::offset() const {
    return this->pos;
}

void Reader::mark_sent() {
    std::lock_guard lock(this->spool.mu);
    auto &mark = this->spool.sent[this->key];
    mark = std::max(mark, this->pos);
}

bool Reader::sent(const std::uint64_t end) const {
    std::lock_guard lock(this->spool.mu);
    const auto it = this->spool.sent.find(this->key);
    return it != this->spool.sent.end() && end <= it->second;
}

void Reader::clear_sent() {
    std::lock_guard lock(this->spool.mu);
    this->spool.sent.erase(this->key);
}

x::errors::Error Reader::commit(const std::uint64_t offset) {
    std::lock_guard lock(this->spool.offset_mu);
    if (!this->spool.is_closed(this->key))
        return x::errors::Error(
            BASE_ERROR,
            "segment " + std::to_string(this->key) + " is removed"
        );
    auto [file, err] = this->spool.offset_file(this->key);
    if (err) return err;
    return file->commit({.segment = this->key, .pos = offset});
}

Spool::Spool(Config cfg, std::unique_ptr<x::fs::Lock> lock):
    cfg(std::move(cfg)), lock(std::move(lock)) {}

std::pair<std::unique_ptr<Spool>, x::errors::Error> Spool::open(Config cfg) {
    if (const auto err = validate(cfg)) return {nullptr, err};
    std::error_code ec;
    std::filesystem::create_directories(cfg.dir, ec);
    if (ec) return {nullptr, fs_error("failed to create spool directory", ec)};
    auto [lock, l_err] = x::fs::Lock::open(cfg.dir, cfg.on_create);
    if (l_err) return {nullptr, l_err};
    auto spool = std::unique_ptr<Spool>(new Spool(std::move(cfg), std::move(lock)));
    if (const auto err = spool->remove_temp_files()) return {nullptr, err};
    auto [paths, ls_err] = list(spool->cfg.dir);
    if (ls_err) return {nullptr, ls_err};
    std::vector<std::uint64_t> keys;
    for (const auto &path: paths) {
        // Keys of set-aside segments stay taken, so a new segment never collides.
        const auto name = path.filename().string();
        if (const auto i = name.find(SEGMENT_EXT + BAD_EXT); i != std::string::npos) {
            if (const auto key = parse_key(name.substr(0, i)))
                spool->next_key = std::max(spool->next_key, *key + 1);
            continue;
        }
        if (path.extension() != SEGMENT_EXT) continue;
        const auto stem = path.stem().string();
        if (const auto key = parse_key(stem)) {
            keys.push_back(*key);
            continue;
        }
        const auto cause = x::errors::Error(CORRUPT, "invalid segment name " + stem);
        if (const auto err = spool->set_aside_files(path, cause)) return {nullptr, err};
    }
    for (const auto key: keys) {
        const auto path = spool->segment_path(key);
        auto size = std::filesystem::file_size(path, ec);
        if (ec) return {nullptr, fs_error("failed to stat segment", ec)};
        // Damage anywhere in a closed segment, also in its header, is CORRUPT.
        const auto [end, c_err] = close_pos(path, size);
        if (c_err) return {nullptr, c_err};
        auto [file, err] = open_segment(path, 0, end);
        std::optional<Header> header;
        if (!err) std::tie(header, err) = read_header(*file);
        if (is_bad(err)) {
            file.reset();
            if (const auto s_err = spool->set_aside_files(path, err))
                return {nullptr, s_err};
            continue;
        }
        if (err) return {nullptr, err};
        if (!header) {
            spool->cut_count += file->cut();
            file.reset();
            if (const auto rm_err = spool->remove_files(key)) return {nullptr, rm_err};
            continue;
        }
        file.reset();
        if (!end) {
            if (const auto r_err = spool->recover(path)) {
                if (!is_bad(r_err)) return {nullptr, r_err};
                if (const auto s_err = spool->set_aside_files(path, r_err))
                    return {nullptr, s_err};
                continue;
            }
            size = std::filesystem::file_size(path, ec);
            if (ec) return {nullptr, fs_error("failed to stat segment", ec)};
        }
        spool->used += size;
        spool->closed[key] = size;
    }
    for (const auto key: keys)
        spool->next_key = std::max(spool->next_key, key + 1);
    if (const auto err = spool->remove_orphan_offsets()) return {nullptr, err};
    for (const auto key: keys)
        spool->mark(key);
    return {std::move(spool), x::errors::NIL};
}

void Spool::mark(const std::uint64_t key) {
    // The drainer sets aside a segment that it cannot read.
    auto [reader, err] = this->open_peek_reader(key);
    if (err) return;
    const auto [fr, r_err] = reader->read();
    if (r_err || !fr) return;
    const auto time = first_timestamp(reader->header, *fr);
    if (!time) return;
    for (const auto ch: reader->header.channels)
        this->segment_order.mark_segment(key, Order::DRAINER, ch, *time);
}

x::errors::Error Spool::recover(const std::filesystem::path &path) {
    // Cuts a torn tail and syncs the rest, so a reader never commits past bytes that a
    // power loss can still take.
    auto [file, err] = journal::Writer::open({
        .path = path,
        .magic = SEGMENT_MAGIC,
        .sync_interval = this->cfg.sync_interval,
        .sync_bytes = this->cfg.sync_bytes,
        .max_payload = this->cfg.max_payload,
        .on_create = this->cfg.on_create,
        .disk = this->cfg.disk,
        .on_sync = this->cfg.on_sync,
    });
    if (err) return err;
    this->cut_count += file->cut();
    // A crash can cut the tail back to a close record.
    const auto [end, c_err] = close_pos(path, file->pos());
    if (c_err) return c_err;
    if (!end)
        if (err = file->write(close_record(file->pos())); err) return err;
    return file->close();
}

std::filesystem::path Spool::segment_path(const std::uint64_t key) const {
    return this->cfg.dir / (std::to_string(key) + SEGMENT_EXT);
}

std::filesystem::path Spool::offset_path(const std::uint64_t key) const {
    return this->cfg.dir / (std::to_string(key) + OFFSET_EXT);
}

std::pair<journal::OffsetFile *, x::errors::Error>
Spool::offset_file(const std::uint64_t key) {
    if (const auto it = this->offsets.find(key); it != this->offsets.end())
        return {it->second.get(), x::errors::NIL};
    auto [file, err] = journal::OffsetFile::open(
        this->offset_path(key),
        OFFSET_MAGIC,
        this->cfg.on_create,
        this->cfg.disk
    );
    if (err) return {nullptr, err};
    return {
        this->offsets.emplace(key, std::move(file)).first->second.get(),
        x::errors::NIL
    };
}

x::errors::Error Spool::reserve(const std::uint64_t bytes) {
    std::lock_guard lock(this->mu);
    if (this->unchecked + bytes > this->cfg.space_check_bytes ||
        this->used + bytes > this->limit) {
        const auto [available, err] = this->cfg.available(this->cfg.dir);
        if (err) return err;
        const auto spare = available > this->cfg.min_free
                             ? available - this->cfg.min_free
                             : 0;
        this->limit = std::min(this->cfg.cap, this->used + spare);
        this->unchecked = 0;
    }
    if (this->used + bytes > this->limit) return FULL;
    this->used += bytes;
    this->unchecked += bytes;
    return x::errors::NIL;
}

void Spool::release(const std::uint64_t bytes) {
    std::lock_guard lock(this->mu);
    this->used -= bytes;
}

void Spool::close(const std::uint64_t key, const std::uint64_t size, const bool held) {
    std::lock_guard lock(this->mu);
    this->closed[key] = size;
    if (held) this->held.insert(key);
}

void Spool::share(const std::uint64_t key) {
    {
        std::lock_guard lock(this->mu);
        this->held.erase(key);
    }
    this->segment_order.give(key, Order::DRAINER);
}

std::vector<std::uint64_t> Spool::claim(
    const std::function<bool(const Header &)> &match,
    const Order::Owner owner
) {
    std::vector<std::uint64_t> claimed;
    for (const auto key: this->segments()) {
        const auto [header, err] = this->segment_header(key);
        // The drainer handles a segment that cannot open.
        if (err || !header || !match(*header)) continue;
        std::lock_guard lock(this->mu);
        if (!this->closed.contains(key) || this->held.contains(key) ||
            this->readers.contains(key))
            continue;
        this->held.insert(key);
        claimed.push_back(key);
    }
    for (const auto key: claimed)
        this->segment_order.give(key, owner);
    return claimed;
}

x::errors::Error Spool::remove_files(const std::uint64_t key) {
    if (const auto err = this->cfg.disk.remove(this->segment_path(key))) return err;
    return this->cfg.disk.remove(this->offset_path(key));
}

x::errors::Error Spool::set_aside_files(
    const std::filesystem::path &segment,
    const x::errors::Error &cause,
    const std::optional<std::uint64_t> key
) {
    auto [bad_path, err] = rename_aside(segment);
    if (err) return err;
    auto offset = segment;
    offset.replace_extension(OFFSET_EXT);
    std::error_code ec;
    const auto found = std::filesystem::exists(offset, ec);
    if (ec)
        err = fs_error("failed to stat read offset", ec);
    else if (found)
        err = rename_aside(offset).second;
    if (!err) err = this->cfg.disk.sync_dir(this->cfg.dir);
    if (key) this->segment_order.remove_segment(*key);
    std::lock_guard lock(this->mu);
    if (key) this->forget_locked(*key);
    this->bad.push_back({.path = std::move(bad_path), .cause = cause});
    return err;
}

x::errors::Error Spool::remove_temp_files() const {
    auto [paths, err] = list(this->cfg.dir);
    if (err) return err;
    for (const auto &path: paths)
        if (path.filename().string().contains(TEMP_INFIX))
            if (const auto rm_err = x::fs::remove(path)) return rm_err;
    return x::errors::NIL;
}

x::errors::Error Spool::remove_orphan_offsets() const {
    auto [paths, err] = list(this->cfg.dir);
    if (err) return err;
    for (const auto &path: paths) {
        if (path.extension() != OFFSET_EXT) continue;
        auto segment = path;
        segment.replace_extension(SEGMENT_EXT);
        std::error_code ec;
        const auto found = std::filesystem::exists(segment, ec);
        if (ec) return fs_error("failed to stat segment", ec);
        if (found) continue;
        if (const auto rm_err = x::fs::remove(path)) return rm_err;
    }
    return x::errors::NIL;
}

std::pair<std::unique_ptr<Writer>, x::errors::Error> Spool::open_writer(
    Header header,
    const bool held,
    const bool buffered,
    const Order::Owner owner
) {
    auto [payload, err] = encode_header(header);
    if (err) return {nullptr, err};
    if (payload.size() > this->cfg.max_payload)
        return {
            nullptr,
            x::errors::Error(
                TOO_LARGE,
                "header of " + std::to_string(payload.size()) +
                    " bytes is larger than the max_payload of " +
                    std::to_string(this->cfg.max_payload) + " bytes"
            )
        };
    return {
        std::unique_ptr<Writer>(new Writer(
            *this,
            std::move(header),
            std::move(payload),
            this->take_key(),
            held,
            buffered,
            owner
        )),
        x::errors::NIL,
    };
}

std::uint64_t Spool::take_key() {
    std::lock_guard lock(this->mu);
    return this->next_key++;
}

std::vector<std::uint64_t> Spool::segments() const {
    std::lock_guard lock(this->mu);
    std::vector<std::uint64_t> keys;
    keys.reserve(this->closed.size());
    for (const auto &[key, _]: this->closed)
        if (!this->held.contains(key)) keys.push_back(key);
    return keys;
}

std::pair<std::unique_ptr<Reader>, x::errors::Error>
Spool::open_reader(const std::uint64_t key) {
    return this->open_reader(key, false);
}

std::pair<std::unique_ptr<Reader>, x::errors::Error>
Spool::open_shared_reader(const std::uint64_t key) {
    return this->open_reader(key, true);
}

std::pair<std::unique_ptr<Reader>, x::errors::Error>
Spool::open_peek_reader(const std::uint64_t key) {
    return this->open_reader(key, true, false);
}

std::pair<std::unique_ptr<Reader>, x::errors::Error>
Spool::open_reader(const std::uint64_t key, const bool shared, const bool counted) {
    // A remove between the open of the segment and the read of its offset would send
    // committed frames again.
    std::unique_lock offset_lock(this->offset_mu);
    if (!this->is_closed(key))
        return {
            nullptr,
            x::errors::Error(
                NOT_FOUND,
                "segment " + std::to_string(key) + " is not closed"
            )
        };
    const auto path = this->segment_path(key);
    std::error_code ec;
    const auto size = std::filesystem::file_size(path, ec);
    if (ec) return {nullptr, fs_error("failed to stat segment", ec)};
    // A segment that a failed writer left without a close record keeps the crash rules.
    const auto [end, c_err] = close_pos(path, size);
    if (c_err) return {nullptr, c_err};
    auto [file, err] = open_segment(path, 0, end);
    if (err) return {nullptr, err};
    auto [header, h_err] = read_header(*file);
    if (h_err) return {nullptr, h_err};
    if (!header) return {nullptr, x::errors::Error(CORRUPT, "segment has no header")};
    {
        std::lock_guard lock(this->mu);
        if (shared && this->held.contains(key))
            return {
                nullptr,
                x::errors::Error(HELD, "segment " + std::to_string(key) + " is held")
            };
        if (counted) this->readers[key]++;
    }
    auto reader = std::unique_ptr<Reader>(new Reader(*this, key));
    reader->counted = counted;
    reader->types = types_of(*header);
    reader->group_keys = groups_by_key(*header);
    reader->header = std::move(*header);
    reader->pos = file->pos();
    auto [offset_file, o_err] = this->offset_file(key);
    if (o_err) return {nullptr, o_err};
    const auto offset = offset_file->offset();
    offset_lock.unlock();
    if (offset) {
        if (offset->segment != key)
            return {
                nullptr,
                x::errors::Error(
                    CORRUPT,
                    "read offset is for segment " + std::to_string(offset->segment)
                )
            };
        if (offset->pos < reader->pos)
            return {nullptr, x::errors::Error(CORRUPT, "read offset is in the header")};
        reader->pos = offset->pos;
        // A reader that committed the last frame reached the close record, also one
        // that recover wrote.
        if (end && offset->pos >= *end) return {std::move(reader), x::errors::NIL};
        std::tie(file, err) = open_segment(path, offset->pos, end);
        if (err) return {nullptr, err};
    }
    reader->file = std::move(file);
    return {std::move(reader), x::errors::NIL};
}

std::pair<std::optional<Header>, x::errors::Error>
Spool::segment_header(const std::uint64_t key) const {
    auto [file, err] = open_segment(this->segment_path(key));
    if (err) return {std::nullopt, err};
    return read_header(*file);
}

bool Spool::is_closed(const std::uint64_t key) const {
    std::lock_guard lock(this->mu);
    return this->closed.contains(key);
}

x::errors::Error Spool::remove(const std::uint64_t key) {
    std::lock_guard lock(this->offset_mu);
    if (!this->is_closed(key))
        return x::errors::Error(
            BASE_ERROR,
            "segment " + std::to_string(key) + " is not closed"
        );
    // The Core holds the frames of the segment, so they no longer hold back other
    // writers, also when the removal fails.
    this->segment_order.remove_segment(key);
    // Windows removes the name of a file only once every handle to it closes.
    this->offsets.erase(key);
    const auto err = this->remove_files(key);
    if (err && this->has_file(key)) return err;
    this->forget(key);
    return err;
}

bool Spool::has_file(const std::uint64_t key) const {
    std::error_code ec;
    return std::filesystem::exists(this->segment_path(key), ec) || ec;
}

void Spool::forget(const std::uint64_t key) {
    this->segment_order.remove_segment(key);
    std::lock_guard lock(this->mu);
    this->forget_locked(key);
}

void Spool::forget_locked(const std::uint64_t key) {
    const auto it = this->closed.find(key);
    if (it == this->closed.end()) return;
    this->used -= it->second;
    this->closed.erase(it);
    this->held.erase(key);
    this->cut_segments.erase(key);
    this->sent.erase(key);
}

x::errors::Error
Spool::set_aside(const std::uint64_t key, const x::errors::Error &cause) {
    std::lock_guard lock(this->offset_mu);
    if (!this->is_closed(key))
        return x::errors::Error(
            BASE_ERROR,
            "segment " + std::to_string(key) + " is not closed"
        );
    this->offsets.erase(key);
    const auto err = this->set_aside_files(this->segment_path(key), cause, key);
    if (err && this->has_file(key)) return err;
    this->forget(key);
    return err;
}

std::vector<BadSegment> Spool::bad_segments() const {
    std::lock_guard lock(this->mu);
    return this->bad;
}

void Spool::count_cut(const std::uint64_t key, const std::uint64_t bytes) {
    std::lock_guard lock(this->mu);
    if (this->cut_segments.insert(key).second) this->cut_count += bytes;
}

std::uint64_t Spool::refused() const {
    return this->refused_count.load();
}

std::uint64_t Spool::cut() const {
    return this->cut_count.load();
}
}
