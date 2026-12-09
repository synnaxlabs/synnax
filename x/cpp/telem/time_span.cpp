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
#include <cmath>
#include <cstdint>
#include <limits>
#include <optional>
#include <string>
#include <string_view>
#include <system_error>
#include <utility>

#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/time_span.h"

namespace x::telem {
namespace {
struct Unit {
    std::string_view name;
    std::int64_t span;
};

constexpr std::int64_t SECOND = details::SECOND;
constexpr std::int64_t DAY = details::DAY;
constexpr std::int64_t YEAR = 365 * DAY;
constexpr std::int64_t MONTH = 30 * DAY;
constexpr std::int64_t MEGASECOND = 1'000'000 * SECOND;

// Lowercase names, matched in any case. The TypeScript TimeSpan.parse holds the same
// table.
constexpr auto UNITS = std::to_array<Unit>({
    {"y", YEAR},
    {"yr", YEAR},
    {"yrs", YEAR},
    {"year", YEAR},
    {"years", YEAR},
    {"mo", MONTH},
    {"mos", MONTH},
    {"month", MONTH},
    {"months", MONTH},
    {"w", 7 * DAY},
    {"wk", 7 * DAY},
    {"wks", 7 * DAY},
    {"week", 7 * DAY},
    {"weeks", 7 * DAY},
    {"d", DAY},
    {"day", DAY},
    {"days", DAY},
    {"h", details::HOUR},
    {"hr", details::HOUR},
    {"hrs", details::HOUR},
    {"hour", details::HOUR},
    {"hours", details::HOUR},
    {"m", details::MINUTE},
    {"min", details::MINUTE},
    {"mins", details::MINUTE},
    {"minute", details::MINUTE},
    {"minutes", details::MINUTE},
    {"s", SECOND},
    {"sec", SECOND},
    {"secs", SECOND},
    {"second", SECOND},
    {"seconds", SECOND},
    {"ms", details::MILLISECOND},
    {"msec", details::MILLISECOND},
    {"msecs", details::MILLISECOND},
    {"millisecond", details::MILLISECOND},
    {"milliseconds", details::MILLISECOND},
    // The Greek mu is the SI prefix; the micro sign is its compatibility form.
    {"\xCE\xBCs", details::MICROSECOND},
    {"\xC2\xB5s", details::MICROSECOND},
    {"us", details::MICROSECOND},
    {"usec", details::MICROSECOND},
    {"usecs", details::MICROSECOND},
    {"microsecond", details::MICROSECOND},
    {"microseconds", details::MICROSECOND},
    {"ns", details::NANOSECOND},
    {"nsec", details::NANOSECOND},
    {"nsecs", details::NANOSECOND},
    {"nanosecond", details::NANOSECOND},
    {"nanoseconds", details::NANOSECOND},
    {"decade", 10 * YEAR},
    {"decades", 10 * YEAR},
    {"lustrum", 5 * YEAR},
    {"lustra", 5 * YEAR},
    {"lustrums", 5 * YEAR},
    {"olympiad", 4 * YEAR},
    {"olympiads", 4 * YEAR},
    {"semester", 6 * MONTH},
    {"semesters", 6 * MONTH},
    {"fortnight", 14 * DAY},
    {"fortnights", 14 * DAY},
    {"decaday", 10 * DAY},
    {"decadays", 10 * DAY},
    {"deciday", 8640 * SECOND},
    {"decidays", 8640 * SECOND},
    {"centiday", 864 * SECOND},
    {"centidays", 864 * SECOND},
    {"moment", 90 * SECOND},
    {"moments", 90 * SECOND},
    {"milliday", 86400 * details::MILLISECOND},
    {"millidays", 86400 * details::MILLISECOND},
    {"microfortnight", 1209600 * details::MICROSECOND},
    {"microfortnights", 1209600 * details::MICROSECOND},
    {"megasecond", MEGASECOND},
    {"megaseconds", MEGASECOND},
    {"ks", 1000 * SECOND},
    {"kilosecond", 1000 * SECOND},
    {"kiloseconds", 1000 * SECOND},
    {"hs", 100 * SECOND},
    {"hectosecond", 100 * SECOND},
    {"hectoseconds", 100 * SECOND},
    {"das", 10 * SECOND},
    {"decasecond", 10 * SECOND},
    {"decaseconds", 10 * SECOND},
    {"ds", 100 * details::MILLISECOND},
    {"decisecond", 100 * details::MILLISECOND},
    {"deciseconds", 100 * details::MILLISECOND},
    {"cs", 10 * details::MILLISECOND},
    {"centisecond", 10 * details::MILLISECOND},
    {"centiseconds", 10 * details::MILLISECOND},
    {"shake", 10 * details::NANOSECOND},
    {"shakes", 10 * details::NANOSECOND},
});

// Matched in exact case, since in lowercase it is the millisecond.
constexpr std::string_view MEGASECOND_SYMBOL = "Ms";

// Digits past this count change a span by less than a nanosecond.
constexpr std::size_t MAX_FRACTION_DIGITS = 18;

// The UTF-8 bytes of the spaces that the TypeScript \s matches past ASCII. Hex escapes
// keep the bytes under MSVC, which encodes a \u escape in the code page.
constexpr auto UNICODE_SPACES = std::to_array<std::string_view>({
    "\xC2\xA0",     "\xE1\x9A\x80", "\xE2\x80\x80", "\xE2\x80\x81", "\xE2\x80\x82",
    "\xE2\x80\x83", "\xE2\x80\x84", "\xE2\x80\x85", "\xE2\x80\x86", "\xE2\x80\x87",
    "\xE2\x80\x88", "\xE2\x80\x89", "\xE2\x80\x8A", "\xE2\x80\xA8", "\xE2\x80\xA9",
    "\xE2\x80\xAF", "\xE2\x81\x9F", "\xE3\x80\x80", "\xEF\xBB\xBF",
});

bool is_ascii_space(const char c) {
    return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v';
}

/// @returns the byte length of the space that starts text, or 0 when none does.
std::size_t leading_space(const std::string_view text) {
    if (!text.empty() && is_ascii_space(text.front())) return 1;
    for (const auto &space: UNICODE_SPACES)
        if (text.starts_with(space)) return space.size();
    return 0;
}

/// @returns the byte length of the space that ends text, or 0 when none does.
std::size_t trailing_space(const std::string_view text) {
    if (!text.empty() && is_ascii_space(text.back())) return 1;
    for (const auto &space: UNICODE_SPACES)
        if (text.ends_with(space)) return space.size();
    return 0;
}

std::size_t skip_spaces(const std::string_view text, std::size_t pos) {
    while (const auto n = leading_space(text.substr(pos)))
        pos += n;
    return pos;
}

bool is_digit(const char c) {
    return c >= '0' && c <= '9';
}

char to_lower(const char c) {
    if (c >= 'A' && c <= 'Z') return static_cast<char>(c - 'A' + 'a');
    return c;
}

std::string_view trim(std::string_view text) {
    while (const auto n = leading_space(text))
        text.remove_prefix(n);
    while (const auto n = trailing_space(text))
        text.remove_suffix(n);
    return text;
}

std::size_t count_digits(const std::string_view text, const std::size_t pos) {
    std::size_t end = pos;
    while (end < text.size() && is_digit(text[end]))
        ++end;
    return end - pos;
}

std::optional<std::int64_t> to_int(const std::string_view digits) {
    std::int64_t value = 0;
    const auto *end = digits.data() + digits.size();
    const auto [ptr, ec] = std::from_chars(digits.data(), end, value);
    if (ec != std::errc{} || ptr != end) return std::nullopt;
    return value;
}

std::optional<std::int64_t> mult(const std::int64_t a, const std::int64_t b) {
    if (b != 0 && a > std::numeric_limits<std::int64_t>::max() / b) return std::nullopt;
    return a * b;
}

std::optional<std::int64_t> add(const std::int64_t a, const std::int64_t b) {
    if (a > std::numeric_limits<std::int64_t>::max() - b) return std::nullopt;
    return a + b;
}

std::optional<std::int64_t> scale(
    const std::string_view whole,
    std::string_view fraction,
    const std::int64_t span
) {
    std::int64_t total = 0;
    if (!whole.empty()) {
        const auto amount = to_int(whole);
        if (!amount) return std::nullopt;
        const auto product = mult(*amount, span);
        if (!product) return std::nullopt;
        total = *product;
    }
    if (fraction.empty()) return total;
    fraction = fraction.substr(0, MAX_FRACTION_DIGITS);
    const auto numerator = to_int(fraction);
    if (!numerator) return std::nullopt;
    const auto part = std::llround(
        static_cast<long double>(*numerator) * static_cast<long double>(span) /
        std::pow(10.0L, static_cast<long double>(fraction.size()))
    );
    return add(total, part);
}

std::optional<Unit> match_unit(const std::string_view text) {
    std::optional<Unit> best;
    for (const auto &unit: UNITS) {
        if (unit.name.size() > text.size()) continue;
        if (best && unit.name.size() <= best->name.size()) continue;
        if (std::ranges::equal(
                text.substr(0, unit.name.size()),
                unit.name,
                [](const char a, const char b) { return to_lower(a) == b; }
            ))
            best = unit;
    }
    if (best && text.starts_with(MEGASECOND_SYMBOL) && best->name.size() == 2)
        return Unit{MEGASECOND_SYMBOL, MEGASECOND};
    return best;
}

std::optional<std::int64_t> parse_clock_component(
    const std::string_view text,
    std::size_t &pos,
    const std::size_t max_digits
) {
    const auto n = count_digits(text, pos);
    if (n == 0 || n > max_digits) return std::nullopt;
    const auto value = to_int(text.substr(pos, n));
    pos += n;
    return value;
}

/// @returns the span of text in clock form, or nullopt when text is not a clock.
std::optional<std::int64_t> parse_clock(const std::string_view text) {
    std::size_t pos = 0;
    const auto hours = parse_clock_component(
        text,
        pos,
        std::numeric_limits<std::size_t>::max()
    );
    if (!hours || pos >= text.size() || text[pos] != ':') return std::nullopt;
    ++pos;
    const auto minutes = parse_clock_component(text, pos, 2);
    if (!minutes) return std::nullopt;
    std::int64_t seconds = 0;
    std::int64_t nanoseconds = 0;
    if (pos < text.size()) {
        if (text[pos] != ':') return std::nullopt;
        ++pos;
        const auto s = parse_clock_component(text, pos, 2);
        if (!s) return std::nullopt;
        seconds = *s;
        if (pos < text.size()) {
            if (text[pos] != '.') return std::nullopt;
            ++pos;
            const auto start = pos;
            const auto fraction = parse_clock_component(text, pos, 9);
            if (!fraction) return std::nullopt;
            nanoseconds = *fraction;
            for (auto i = pos - start; i < 9; ++i)
                nanoseconds *= 10;
        }
    }
    if (pos != text.size()) return std::nullopt;
    const auto h = mult(*hours, details::HOUR);
    if (!h) return std::nullopt;
    const auto rest = *minutes * details::MINUTE + seconds * SECOND + nanoseconds;
    return add(*h, rest);
}

std::optional<std::int64_t> parse_unit_run(const std::string_view text) {
    std::int64_t total = 0;
    std::size_t pos = 0;
    while (pos < text.size()) {
        const auto whole_len = count_digits(text, pos);
        const auto whole = text.substr(pos, whole_len);
        pos += whole_len;
        std::string_view fraction;
        if (pos + 1 < text.size() && text[pos] == '.' && is_digit(text[pos + 1])) {
            const auto fraction_len = count_digits(text, pos + 1);
            fraction = text.substr(pos + 1, fraction_len);
            pos += 1 + fraction_len;
        }
        if (whole.empty() && fraction.empty()) return std::nullopt;
        pos = skip_spaces(text, pos);
        const auto unit = match_unit(text.substr(pos));
        if (!unit) return std::nullopt;
        pos += unit->name.size();
        pos = skip_spaces(text, pos);
        const auto span = scale(whole, fraction, unit->span);
        if (!span) return std::nullopt;
        const auto sum = add(total, *span);
        if (!sum) return std::nullopt;
        total = *sum;
    }
    return total;
}
}

std::pair<TimeSpan, errors::Error> TimeSpan::parse(std::string_view text) {
    text = trim(text);
    if (!text.empty()) {
        if (const auto clock = parse_clock(text))
            return {TimeSpan(*clock), errors::NIL};
        if (const auto run = parse_unit_run(text)) return {TimeSpan(*run), errors::NIL};
    }
    return {
        TimeSpan(),
        errors::Error(
            errors::VALIDATION,
            R"(invalid time span ")" + std::string(text) +
                R"(": expected units such as "1h 30m" or a clock such as "1:30")"
        ),
    };
}
}
