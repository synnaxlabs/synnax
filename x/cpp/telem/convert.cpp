// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <array>
#include <cstdint>
#include <cstring>
#include <stdexcept>
#include <string>
#include <vector>

#include "x/cpp/telem/convert.h"
#include "x/cpp/uuid/uuid.h"

namespace x::telem {
namespace {
/// @brief the length of the canonical text of a uuid.
constexpr std::size_t UUID_TEXT_SIZE = 36;

bool is_text(const DataType &dt) {
    return dt == STRING_T || dt == JSON_T;
}

/// @brief returns out with the alignment, time range, and clock of s.
Series keep_fields(Series out, const Series &s) {
    out.alignment = s.alignment;
    out.time_range = s.time_range;
    out.clock = s.clock;
    return out;
}

/// @brief reports whether text is the canonical text of a uuid: 36 characters with a
/// hyphen at 8, 13, 18, and 23.
bool canonical_uuid(const std::string &text) {
    if (text.size() != UUID_TEXT_SIZE) return false;
    for (const auto i: {8, 13, 18, 23})
        if (text[i] != '-') return false;
    return true;
}

std::pair<Series, errors::Error> uuids_of_text(const Series &s) {
    const auto texts = s.strings();
    Series out(UUID_T, texts.size());
    for (const auto &text: texts) {
        auto [id, err] = uuid::UUID::parse(text);
        if (err || !canonical_uuid(text))
            return {
                Series(UUID_T, 0),
                errors::Error(
                    CONVERSION_ERROR,
                    "value \"" + text + "\" of a string series is not a uuid"
                )
            };
        out.write(id.data(), 1);
    }
    return {keep_fields(std::move(out), s), errors::NIL};
}

Series uuid_text(const Series &s) {
    std::vector<std::string> texts;
    texts.reserve(s.size());
    for (std::size_t i = 0; i < s.size(); i++)
        texts.push_back(s.at<uuid::UUID>(static_cast<int>(i)).to_string());
    return keep_fields(Series(texts, STRING_T), s);
}

/// @brief calls f with T, the type that convert converts each sample to for dt, and
/// Stored, the C++ type of each sample of dt.
/// @returns false, without a call, when dt is not a number type.
template<typename F>
bool with_target(const DataType &dt, const F &f) {
    if (dt == BOOLEAN_T) {
        f.template operator()<bool, std::uint8_t>();
        return true;
    }
    return details::with_number(dt, [&]<typename T>() {
        f.template operator()<T, T>();
    });
}
}

Series sample_at(const Series &s, const int i) {
    const auto &dt = s.data_type();
    Series out(dt, 1);
    if (dt.is_variable()) {
        out.write(s.at<std::string>(i));
        return out;
    }
    const auto n = static_cast<int>(s.size());
    const auto at = i < 0 ? n + i : i;
    if (at < 0 || at >= n)
        throw std::runtime_error(
            "index " + std::to_string(i) + " out of bounds for series of size " +
            std::to_string(n)
        );
    out.write(
        reinterpret_cast<const std::uint8_t *>(s.data()) +
            (static_cast<std::size_t>(at) * dt.density()),
        1
    );
    return out;
}

std::pair<Series, errors::Error> convert(const Series &s, const DataType &dt) {
    const auto &from = s.data_type();
    if (from == dt) return {s.shallow_copy(), errors::NIL};
    if (from == UUID_T && dt == STRING_T) return {uuid_text(s), errors::NIL};
    if (is_text(from) && is_text(dt))
        return {keep_fields(Series(s.strings(), dt), s), errors::NIL};
    if (from == STRING_T && dt == UUID_T) return uuids_of_text(s);
    std::pair<Series, errors::Error> out{
        Series(dt, 0),
        details::not_convertible(from, dt),
    };
    details::with_number(from, [&]<typename S>() {
        with_target(dt, [&]<typename T, typename Stored>() {
            const auto n = s.size();
            std::vector<Stored> data(n);
            for (std::size_t i = 0; i < n; i++) {
                const auto [v, err] = details::sample_as<T>(
                    s.at<S>(static_cast<int>(i)),
                    from
                );
                if (err) {
                    out.second = err;
                    return;
                }
                data[i] = static_cast<Stored>(v);
            }
            out = {keep_fields(Series(data.data(), n, dt), s), errors::NIL};
        });
    });
    return out;
}
}
