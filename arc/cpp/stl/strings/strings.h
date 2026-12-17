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
#include <charconv>
#include <cmath>
#include <cstdint>
#include <cstdio>
#include <iterator>
#include <limits>
#include <memory>
#include <string>
#include <utility>

#include "wasmtime.hh"

#include "x/cpp/strings/strings.h"

#include "arc/cpp/stl/stl.h"
#include "arc/cpp/stl/strings/state.h"

namespace arc::stl::strings {

inline constexpr const char *MODULE_NAME = "strings";

/// Formats v as the shortest round-trippable decimal, matching Go's
/// strconv.FormatFloat(v, 'g', -1, bitSize). v must be finite.
template<typename T>
std::string format_float_general(T v) {
    char buf[32];
    const auto [end, ec] = std::to_chars(
        buf,
        std::end(buf),
        v,
        std::chars_format::general
    );
    if (ec != std::errc{}) return "";
    return {buf, end};
}

/// Applies Go's # flag to an unsigned %g body: the body keeps a decimal point and gets
/// trailing zeros up to the given count of significant digits.
inline std::string sharp_general(const std::string &body, int digits) {
    const size_t exp = body.find_first_of("eE");
    std::string num = body.substr(0, exp);
    const std::string tail = exp == std::string::npos ? "" : body.substr(exp);
    bool has_point = false;
    bool seen_nonzero = false;
    for (const char c: num) {
        if (c == '.') {
            has_point = true;
            continue;
        }
        if (c != '0') seen_nonzero = true;
        if (seen_nonzero) --digits;
    }
    if (!has_point) {
        if (num == "0") --digits;
        num += '.';
    }
    if (digits > 0) num.append(digits, '0');
    return num + tail;
}

/// Parsed Go-style format spec ([flags][width][.precision][verb]).
struct FormatSpec {
    bool alt = false;
    bool plus = false;
    bool minus = false;
    bool space = false;
    bool zero = false;
    int width = -1;
    int precision = -1;
    char verb = '\0';
};

inline FormatSpec parse_format_spec(const std::string &s) {
    FormatSpec f;
    size_t i = 0;
    bool flags_done = false;
    while (i < s.size() && !flags_done) {
        switch (s[i]) {
            case '#':
                f.alt = true;
                ++i;
                break;
            case '+':
                f.plus = true;
                ++i;
                break;
            case '-':
                f.minus = true;
                ++i;
                break;
            case ' ':
                f.space = true;
                ++i;
                break;
            case '0':
                f.zero = true;
                ++i;
                break;
            default:
                flags_done = true;
                break;
        }
    }
    if (i < s.size() && s[i] >= '0' && s[i] <= '9') {
        f.width = 0;
        while (i < s.size() && s[i] >= '0' && s[i] <= '9') {
            f.width = f.width * 10 + (s[i] - '0');
            ++i;
        }
    }
    if (i < s.size() && s[i] == '.') {
        ++i;
        f.precision = 0;
        while (i < s.size() && s[i] >= '0' && s[i] <= '9') {
            f.precision = f.precision * 10 + (s[i] - '0');
            ++i;
        }
    }
    if (i < s.size()) f.verb = s[i];
    return f;
}

/// Encodes a Unicode code point as UTF-8. Mirrors Go's behavior: invalid
/// code points (negative, > U+10FFFF, or surrogates) become U+FFFD.
inline std::string utf8_encode(int64_t cp) {
    std::string out;
    if (cp < 0 || cp > 0x10FFFF || (cp >= 0xD800 && cp <= 0xDFFF)) {
        out += "\xEF\xBF\xBD";
        return out;
    }
    if (cp < 0x80) {
        out += static_cast<char>(cp);
    } else if (cp < 0x800) {
        out += static_cast<char>(0xC0 | (cp >> 6));
        out += static_cast<char>(0x80 | (cp & 0x3F));
    } else if (cp < 0x10000) {
        out += static_cast<char>(0xE0 | (cp >> 12));
        out += static_cast<char>(0x80 | ((cp >> 6) & 0x3F));
        out += static_cast<char>(0x80 | (cp & 0x3F));
    } else {
        out += static_cast<char>(0xF0 | (cp >> 18));
        out += static_cast<char>(0x80 | ((cp >> 12) & 0x3F));
        out += static_cast<char>(0x80 | ((cp >> 6) & 0x3F));
        out += static_cast<char>(0x80 | (cp & 0x3F));
    }
    return out;
}

/// A rune decoded from UTF-8 text. An invalid byte decodes to U+FFFD with a size of
/// 1, as Go's utf8.DecodeRuneInString does.
struct DecodedRune {
    int32_t cp;
    size_t size;
    bool valid;
};

/// Decodes the rune at byte i of s with Go's UTF-8 rules, which reject overlong forms,
/// surrogates, and code points above U+10FFFF.
inline DecodedRune utf8_decode(const std::string &s, size_t i) {
    constexpr DecodedRune invalid{0xFFFD, 1, false};
    const auto b0 = static_cast<unsigned char>(s[i]);
    if (b0 < 0x80) return {b0, 1, true};
    size_t size = 0;
    unsigned char lo = 0x80;
    unsigned char hi = 0xBF;
    int32_t cp = 0;
    if (b0 >= 0xC2 && b0 <= 0xDF) {
        size = 2;
        cp = b0 & 0x1F;
    } else if (b0 >= 0xE0 && b0 <= 0xEF) {
        size = 3;
        cp = b0 & 0x0F;
        if (b0 == 0xE0) lo = 0xA0;
        if (b0 == 0xED) hi = 0x9F;
    } else if (b0 >= 0xF0 && b0 <= 0xF4) {
        size = 4;
        cp = b0 & 0x07;
        if (b0 == 0xF0) lo = 0x90;
        if (b0 == 0xF4) hi = 0x8F;
    } else {
        return invalid;
    }
    if (i + size > s.size()) return invalid;
    for (size_t k = 1; k < size; ++k) {
        const auto b = static_cast<unsigned char>(s[i + k]);
        if (b < lo || b > hi) return invalid;
        lo = 0x80;
        hi = 0xBF;
        cp = (cp << 6) | (b & 0x3F);
    }
    return {cp, size, true};
}

/// Counts the runes in s. Each invalid byte counts as one rune, as in Go.
inline int utf8_rune_count(const std::string &s) {
    int count = 0;
    for (size_t i = 0; i < s.size(); i += utf8_decode(s, i).size)
        ++count;
    return count;
}

/// Returns the byte prefix of s covering the first n runes. Used for Go-style
/// precision truncation on %s and %q, which counts runes, not bytes.
inline std::string utf8_truncate(const std::string &s, int n) {
    if (n <= 0) return "";
    int count = 0;
    for (size_t i = 0; i < s.size(); i += utf8_decode(s, i).size)
        if (count++ == n) return s.substr(0, i);
    return s;
}

/// Converts an unsigned magnitude to a string in the given base (2, 8, 10, 16).
inline std::string convert_base(uint64_t v, int base, bool upper) {
    if (v == 0) return "0";
    const char *digits = upper ? "0123456789ABCDEF" : "0123456789abcdef";
    std::string out;
    while (v) {
        out.insert(out.begin(), digits[v % static_cast<uint64_t>(base)]);
        v /= static_cast<uint64_t>(base);
    }
    return out;
}

/// Pads and assembles a formatted value (sign + prefix + body) to the
/// requested width. Honors the `-` and `0` flags per Go semantics.
inline std::string apply_width(
    const std::string &sign,
    const std::string &prefix,
    const std::string &body,
    const FormatSpec &f
) {
    const int sz = static_cast<int>(sign.size() + prefix.size() + body.size());
    if (f.width <= 0 || sz >= f.width) return sign + prefix + body;
    const int pad = f.width - sz;
    if (f.minus) return sign + prefix + body + std::string(pad, ' ');
    // Zero flag is suppressed when precision is explicitly set (Go behavior).
    if (f.zero && f.precision < 0) return sign + prefix + std::string(pad, '0') + body;
    return std::string(pad, ' ') + sign + prefix + body;
}

/// Pads body to the spec width as Go's fmt does for %c, %s, %q, and string %x: width
/// counts runes, and the 0 flag pads on the left with zeros.
inline std::string pad_runes(const std::string &body, const FormatSpec &f) {
    const int pad = f.width - utf8_rune_count(body);
    if (pad <= 0) return body;
    if (f.minus) return body + std::string(pad, ' ');
    return std::string(pad, f.zero ? '0' : ' ') + body;
}

/// Formats an integer value to match Go's fmt.Sprintf("%"+spec, v). When
/// is_signed is false, value is reinterpreted as uint64_t.
inline std::string
format_int_value(const std::string &spec_str, int64_t value, bool is_signed) {
    if (spec_str.empty())
        return is_signed ? std::to_string(value)
                         : std::to_string(static_cast<uint64_t>(value));
    const FormatSpec f = parse_format_spec(spec_str);
    const bool neg = is_signed && value < 0;
    uint64_t abs_v = 0;
    if (is_signed) {
        if (value == std::numeric_limits<int64_t>::min())
            abs_v = static_cast<uint64_t>(std::numeric_limits<int64_t>::max()) + 1;
        else
            abs_v = static_cast<uint64_t>(neg ? -value : value);
    } else {
        abs_v = static_cast<uint64_t>(value);
    }
    std::string sign;
    if (neg)
        sign = "-";
    else if (f.plus)
        sign = "+";
    else if (f.space)
        sign = " ";

    std::string prefix;
    std::string body;
    int base = 10;
    bool upper = false;
    std::string alt_prefix;
    bool alt_applies = false;
    switch (f.verb) {
        case 'd':
            break;
        case 'b':
            base = 2;
            alt_prefix = "0b";
            alt_applies = true;
            break;
        case 'o':
            base = 8;
            alt_prefix = "0";
            alt_applies = true;
            break;
        case 'O':
            base = 8;
            prefix = "0o";
            break;
        case 'x':
            base = 16;
            alt_prefix = "0x";
            alt_applies = true;
            break;
        case 'X':
            base = 16;
            upper = true;
            alt_prefix = "0X";
            alt_applies = true;
            break;
        case 'c':
            return pad_runes(utf8_encode(value), f);
        case 'q': {
            // %q on a rune mirrors Go's strconv.QuoteRune: wrap in single
            // quotes and escape control chars / DEL; printable code points
            // pass through as UTF-8. A value that is not a valid rune quotes as
            // U+FFFD.
            const int64_t r = value < 0 || value > 0x10FFFF ||
                                      (value >= 0xD800 && value <= 0xDFFF)
                                ? 0xFFFD
                                : value;
            std::string body_q = "'";
            bool special = true;
            switch (r) {
                case '\\':
                    body_q += "\\\\";
                    break;
                case '\'':
                    body_q += "\\'";
                    break;
                case '\a':
                    body_q += "\\a";
                    break;
                case '\b':
                    body_q += "\\b";
                    break;
                case '\f':
                    body_q += "\\f";
                    break;
                case '\n':
                    body_q += "\\n";
                    break;
                case '\r':
                    body_q += "\\r";
                    break;
                case '\t':
                    body_q += "\\t";
                    break;
                case '\v':
                    body_q += "\\v";
                    break;
                default:
                    special = false;
                    break;
            }
            if (!special) {
                if (r >= 0x20 && r < 0x7F) {
                    body_q += static_cast<char>(r);
                } else if (r < 0x80) {
                    char buf[8];
                    std::snprintf(buf, sizeof(buf), "\\x%02x", static_cast<int>(r));
                    body_q += buf;
                } else if (!f.plus) {
                    body_q += utf8_encode(r);
                } else {
                    char buf[16];
                    if (r < 0x10000)
                        std::snprintf(
                            buf,
                            sizeof(buf),
                            "\\u%04x",
                            static_cast<unsigned>(r)
                        );
                    else
                        std::snprintf(
                            buf,
                            sizeof(buf),
                            "\\U%08x",
                            static_cast<unsigned>(r)
                        );
                    body_q += buf;
                }
            }
            body_q += '\'';
            return pad_runes(body_q, f);
        }
        case 'U': {
            std::string hex = convert_base(abs_v, 16, true);
            if (hex.size() < 4) hex = std::string(4 - hex.size(), '0') + hex;
            return apply_width("", "U+", hex, f);
        }
        default: {
            std::string raw = is_signed ? std::to_string(value)
                                        : std::to_string(static_cast<uint64_t>(value));
            return "%!" + std::string(1, f.verb) + "(int=" + raw + ")";
        }
    }
    // Go writes only the padding for a zero value with a precision of zero.
    if (f.precision == 0 && abs_v == 0) return std::string(std::max(f.width, 0), ' ');
    // Go zero-pads the digits to the width less the sign, so a prefix widens the
    // result.
    int digits = f.precision;
    if (digits < 0 && f.zero && !f.minus && f.width > 0)
        digits = sign.empty() ? f.width : f.width - 1;
    body = convert_base(abs_v, base, upper);
    if (std::cmp_less(body.size(), digits))
        body = std::string(digits - body.size(), '0') + body;
    // The octal # prefix is a single 0, which Go adds only when the digits do not
    // already start with one.
    if (f.alt && alt_applies && (f.verb != 'o' || body[0] != '0')) prefix = alt_prefix;
    if (f.verb == 'O' && f.alt && body[0] != '0') prefix += '0';
    FormatSpec g = f;
    g.zero = false;
    return apply_width(sign, prefix, body, g);
}

/// Formats a float value to match Go's fmt.Sprintf("%"+spec, v). Delegates finite
/// values to snprintf. NaN uses Go's capitalization, and an infinity is written as
/// Infinity, signed only when negative or when spec asks for a sign.
template<typename T>
std::string format_float_value(const std::string &spec_str, T v) {
    if (spec_str.empty()) return x::strings::format_float(v);
    const FormatSpec f = parse_format_spec(spec_str);
    if (std::isnan(v)) {
        FormatSpec g = f;
        g.zero = false;
        std::string sign;
        if (f.plus)
            sign = "+";
        else if (f.space)
            sign = " ";
        return apply_width(sign, "", "NaN", g);
    }
    if (std::isinf(v)) {
        std::string sign;
        if (v > 0 && f.plus)
            sign = "+";
        else if (v > 0 && f.space)
            sign = " ";
        FormatSpec g = f;
        g.zero = false;
        return apply_width(sign, "", x::strings::format_float(v), g);
    }
    // Go's %g/%G with default precision uses shortest roundtrip. C's snprintf
    // defaults to 6 significant digits, so route those cases through
    // format_float_general() which uses std::to_chars(general).
    if ((f.verb == 'g' || f.verb == 'G') && f.precision < 0) {
        std::string body = format_float_general(v);
        if (f.verb == 'G')
            for (auto &c: body)
                if (c == 'e') {
                    c = 'E';
                    break;
                }
        std::string sign;
        if (!body.empty() && (body[0] == '-' || body[0] == '+')) {
            sign = body.substr(0, 1);
            body = body.substr(1);
        } else if (f.plus) {
            sign = "+";
        } else if (f.space) {
            sign = " ";
        }
        if (f.alt) body = sharp_general(body, 6);
        return apply_width(sign, "", body, f);
    }
    const int prec = f.precision >= 0 ? f.precision : 6;
    const char *fmt = nullptr;
    switch (f.verb) {
        case 'f':
            fmt = f.alt ? "%#.*f" : "%.*f";
            break;
        case 'F':
            fmt = f.alt ? "%#.*F" : "%.*F";
            break;
        case 'e':
            fmt = f.alt ? "%#.*e" : "%.*e";
            break;
        case 'E':
            fmt = f.alt ? "%#.*E" : "%.*E";
            break;
        // glibc drops the zeros of %#g when rounding adds a digit, so sharp_general
        // applies the # flag below.
        case 'g':
            fmt = "%.*g";
            break;
        case 'G':
            fmt = "%.*G";
            break;
        default:
            return "";
    }
    const auto d = static_cast<double>(v);
    const int n = std::snprintf(nullptr, 0, fmt, prec, d);
    if (n < 0) return "";
    std::string body(static_cast<size_t>(n) + 1, '\0');
    std::snprintf(body.data(), body.size(), fmt, prec, d);
    body.resize(static_cast<size_t>(n));
    std::string sign;
    if (!body.empty() && (body[0] == '-' || body[0] == '+')) {
        sign = body.substr(0, 1);
        body = body.substr(1);
    } else if (f.plus) {
        sign = "+";
    } else if (f.space) {
        sign = " ";
    }
    if (f.alt && (f.verb == 'g' || f.verb == 'G')) body = sharp_general(body, prec);
    FormatSpec g = f;
    g.precision = -1;
    return apply_width(sign, "", body, g);
}

/// Quotes a string with Go's strconv.Quote semantics, or strconv.QuoteToASCII when
/// ascii_only is set. Invalid UTF-8 bytes become \x escapes. Valid non-ASCII runes pass
/// through unless ascii_only is set.
inline std::string go_quote(const std::string &s, bool ascii_only = false) {
    std::string out;
    out.reserve(s.size() + 2);
    out += '"';
    char buf[16];
    for (size_t i = 0; i < s.size();) {
        const auto [cp, size, valid] = utf8_decode(s, i);
        const auto byte = static_cast<unsigned char>(s[i]);
        i += size;
        if (!valid) {
            std::snprintf(buf, sizeof(buf), "\\x%02x", byte);
            out += buf;
            continue;
        }
        switch (cp) {
            case '\\':
                out += "\\\\";
                continue;
            case '"':
                out += "\\\"";
                continue;
            case '\a':
                out += "\\a";
                continue;
            case '\b':
                out += "\\b";
                continue;
            case '\f':
                out += "\\f";
                continue;
            case '\n':
                out += "\\n";
                continue;
            case '\r':
                out += "\\r";
                continue;
            case '\t':
                out += "\\t";
                continue;
            case '\v':
                out += "\\v";
                continue;
            default:
                break;
        }
        if (cp < 0x20 || cp == 0x7F)
            std::snprintf(buf, sizeof(buf), "\\x%02x", static_cast<unsigned>(cp));
        else if (cp < 0x80 || !ascii_only) {
            out.append(s, i - size, size);
            continue;
        } else if (cp < 0x10000)
            std::snprintf(buf, sizeof(buf), "\\u%04x", static_cast<unsigned>(cp));
        else
            std::snprintf(buf, sizeof(buf), "\\U%08x", static_cast<unsigned>(cp));
        out += buf;
    }
    out += '"';
    return out;
}

/// Reports whether Go's strconv.CanBackquote accepts s: valid UTF-8 with no control
/// characters other than tab, no backquote, and no byte order mark.
inline bool can_backquote(const std::string &s) {
    for (size_t i = 0; i < s.size();) {
        const auto [cp, size, valid] = utf8_decode(s, i);
        i += size;
        if (!valid || cp == 0xFEFF || cp == '`' || cp == 0x7F) return false;
        if (cp < 0x20 && cp != '\t') return false;
    }
    return true;
}

inline std::string format_str_value(const std::string &spec_str, const std::string &v) {
    if (spec_str.empty()) return v;
    const FormatSpec f = parse_format_spec(spec_str);
    // Precision for %s and %q truncates the input by runes (Go semantics).
    // Precision is ignored for %x/%X, matching Go.
    std::string truncated = v;
    if (f.precision >= 0 && (f.verb == 's' || f.verb == 'q'))
        truncated = utf8_truncate(v, f.precision);
    std::string body;
    switch (f.verb) {
        case 's':
            body = truncated;
            break;
        case 'q':
            if (f.alt && can_backquote(truncated))
                body = "`" + truncated + "`";
            else
                body = go_quote(truncated, f.plus);
            break;
        case 'x':
        case 'X': {
            const bool upper = f.verb == 'X';
            const char *digits = upper ? "0123456789ABCDEF" : "0123456789abcdef";
            body.reserve(truncated.size() * 2);
            for (const unsigned char c: truncated) {
                body += digits[c >> 4];
                body += digits[c & 0xF];
            }
            break;
        }
        default:
            return "%!" + std::string(1, f.verb) + "(string=" + v + ")";
    }
    return pad_runes(body, f);
}

class Module : public stl::Module {
    std::shared_ptr<State> str_state;
    wasmtime::Store *store = nullptr;
    wasmtime::Memory *memory = nullptr;

    /// Reads `len` bytes at `ptr` from WASM memory. Returns empty string if
    /// memory has not been bound or the read would be out of bounds.
    [[nodiscard]] std::string read_memory_string(uint32_t ptr, uint32_t len) const {
        if (!this->memory || !this->store) return "";
        const auto mem_span = this->memory->data(*this->store);
        if (static_cast<size_t>(ptr) + len > mem_span.size()) return "";
        return {reinterpret_cast<const char *>(mem_span.data() + ptr), len};
    }

public:
    explicit Module(std::shared_ptr<State> str_state):
        str_state(std::move(str_state)) {}

    void bind_to(wasmtime::Linker &linker, wasmtime::Store::Context cx) override {
        // SAFETY: raw `this` capture is safe because wasm::Module owns this
        // stl::Module via cfg.modules (shared_ptr), and Store/Memory are
        // stable members of the heap-pinned wasm::Module.
        auto *self = this;
        auto ss = this->str_state;
        linker
            .func_wrap(
                MODULE_NAME,
                "from_literal",
                [self, ss](uint32_t ptr, uint32_t len) -> uint32_t {
                    if (!self->memory || !self->store) {
                        std::fprintf(
                            stderr,
                            "ERROR: string_from_literal called but no memory or "
                            "store available\n"
                        );
                        return 0;
                    }
                    const auto mem_span = self->memory->data(*self->store);
                    const uint8_t *mem_data = mem_span.data();
                    if (const size_t mem_size = mem_span.size(); ptr + len > mem_size) {
                        std::fprintf(
                            stderr,
                            "ERROR: string_from_literal ptr=%u len=%u exceeds "
                            "memory size=%zu\n",
                            ptr,
                            len,
                            mem_size
                        );
                        return 0;
                    }
                    return ss->from_memory(mem_data + ptr, len);
                }
            )
            .unwrap();
        linker
            .func_wrap(
                MODULE_NAME,
                "concat",
                [ss](uint32_t h1, uint32_t h2) -> uint32_t {
                    const std::string s1 = ss->get(h1);
                    const std::string s2 = ss->get(h2);
                    if (s1.empty() && s2.empty()) return 0;
                    return ss->create(s1 + s2);
                }
            )
            .unwrap();
        linker
            .func_wrap(
                MODULE_NAME,
                "equal",
                [ss](uint32_t h1, uint32_t h2) -> uint32_t {
                    if (!ss->exists(h1) || !ss->exists(h2)) return 0;
                    return ss->get(h1) == ss->get(h2) ? 1 : 0;
                }
            )
            .unwrap();
        linker
            .func_wrap(
                MODULE_NAME,
                "len",
                [ss](uint32_t handle) -> uint64_t {
                    return static_cast<uint64_t>(ss->get(handle).length());
                }
            )
            .unwrap();
        linker
            .func_wrap(
                MODULE_NAME,
                "from_i32",
                [ss](int32_t v) -> uint32_t { return ss->create(std::to_string(v)); }
            )
            .unwrap();
        linker
            .func_wrap(
                MODULE_NAME,
                "from_u32",
                [ss](uint32_t v) -> uint32_t { return ss->create(std::to_string(v)); }
            )
            .unwrap();
        linker
            .func_wrap(
                MODULE_NAME,
                "from_i64",
                [ss](int64_t v) -> uint32_t { return ss->create(std::to_string(v)); }
            )
            .unwrap();
        linker
            .func_wrap(
                MODULE_NAME,
                "from_u64",
                [ss](uint64_t v) -> uint32_t { return ss->create(std::to_string(v)); }
            )
            .unwrap();
        linker
            .func_wrap(
                MODULE_NAME,
                "from_f32",
                [ss](float v) -> uint32_t {
                    return ss->create(x::strings::format_float(v));
                }
            )
            .unwrap();
        linker
            .func_wrap(
                MODULE_NAME,
                "from_f64",
                [ss](double v) -> uint32_t {
                    return ss->create(x::strings::format_float(v));
                }
            )
            .unwrap();
        linker
            .func_wrap(
                MODULE_NAME,
                "from_bool",
                [ss](int32_t v) -> uint32_t {
                    return ss->create(v != 0 ? "true" : "false");
                }
            )
            .unwrap();
        linker
            .func_wrap(
                MODULE_NAME,
                "format_i32",
                [self, ss](int32_t v, uint32_t ptr, uint32_t len) -> uint32_t {
                    const std::string spec = self->read_memory_string(ptr, len);
                    return ss->create(
                        format_int_value(spec, static_cast<int64_t>(v), true)
                    );
                }
            )
            .unwrap();
        linker
            .func_wrap(
                MODULE_NAME,
                "format_u32",
                [self, ss](uint32_t v, uint32_t ptr, uint32_t len) -> uint32_t {
                    const std::string spec = self->read_memory_string(ptr, len);
                    return ss->create(
                        format_int_value(spec, static_cast<int64_t>(v), false)
                    );
                }
            )
            .unwrap();
        linker
            .func_wrap(
                MODULE_NAME,
                "format_i64",
                [self, ss](int64_t v, uint32_t ptr, uint32_t len) -> uint32_t {
                    const std::string spec = self->read_memory_string(ptr, len);
                    return ss->create(format_int_value(spec, v, true));
                }
            )
            .unwrap();
        linker
            .func_wrap(
                MODULE_NAME,
                "format_u64",
                [self, ss](uint64_t v, uint32_t ptr, uint32_t len) -> uint32_t {
                    const std::string spec = self->read_memory_string(ptr, len);
                    return ss->create(
                        format_int_value(spec, static_cast<int64_t>(v), false)
                    );
                }
            )
            .unwrap();
        linker
            .func_wrap(
                MODULE_NAME,
                "format_f32",
                [self, ss](float v, uint32_t ptr, uint32_t len) -> uint32_t {
                    const std::string spec = self->read_memory_string(ptr, len);
                    return ss->create(format_float_value(spec, v));
                }
            )
            .unwrap();
        linker
            .func_wrap(
                MODULE_NAME,
                "format_f64",
                [self, ss](double v, uint32_t ptr, uint32_t len) -> uint32_t {
                    const std::string spec = self->read_memory_string(ptr, len);
                    return ss->create(format_float_value(spec, v));
                }
            )
            .unwrap();
        linker
            .func_wrap(
                MODULE_NAME,
                "format_str",
                [self, ss](uint32_t handle, uint32_t ptr, uint32_t len) -> uint32_t {
                    const std::string spec = self->read_memory_string(ptr, len);
                    return ss->create(format_str_value(spec, ss->get(handle)));
                }
            )
            .unwrap();
    }

    void set_wasm_context(wasmtime::Store *store, wasmtime::Memory *memory) override {
        this->store = store;
        this->memory = memory;
    }
};

}
