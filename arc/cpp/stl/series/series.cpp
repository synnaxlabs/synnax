// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <cmath>
#include <cstddef>
#include <cstdint>
#include <cstring>
#include <functional>
#include <limits>
#include <memory>
#include <optional>
#include <string>
#include <type_traits>
#include <utility>
#include <vector>

#include "wasmtime.hh"

#include "x/cpp/telem/convert.h"

#include "arc/cpp/stl/series/series.h"

namespace arc::stl::series {

std::optional<wasmtime::Trap> check_index(const uint32_t index, const size_t size) {
    const auto i = static_cast<int32_t>(index);
    const auto n = static_cast<int64_t>(size);
    if (i >= -n && i < n) return std::nullopt;
    return wasmtime::Trap(
        "index " + std::to_string(i) + " out of bounds for series of size " +
        std::to_string(size)
    );
}

x::telem::Series replace_string(
    const x::telem::Series &s,
    const uint32_t index,
    const std::string &value
) {
    auto samples = s.strings();
    const auto i = static_cast<int32_t>(index);
    const auto from_end = i < 0 ? samples.size() : 0;
    samples[from_end + i] = value;
    return x::telem::Series(samples, s.data_type());
}

namespace {
/// @brief returns bound as an offset into a series of size samples. A negative bound
/// counts from the end, and a bound outside the series stops at the nearer end.
size_t slice_bound(const uint32_t bound, const size_t size) {
    const auto n = static_cast<int64_t>(size);
    auto b = static_cast<int64_t>(static_cast<int32_t>(bound));
    if (b < 0) b += n;
    return static_cast<size_t>(std::clamp<int64_t>(b, 0, n));
}

/// @brief returns a trap when divisor is a zero of the integer type T.
template<typename T>
std::optional<wasmtime::Trap> check_divisor(const T divisor) {
    if constexpr (std::is_integral_v<T>)
        if (divisor == 0) return wasmtime::Trap("integer divide by zero");
    return std::nullopt;
}

/// @brief returns a trap when divisor holds a zero sample of the integer type T.
template<typename T>
std::optional<wasmtime::Trap> check_divisor(const x::telem::Series &divisor) {
    if constexpr (std::is_integral_v<T>)
        for (size_t i = 0; i < divisor.size(); ++i)
            if (auto trap = check_divisor(divisor.at<T>(static_cast<int>(i))))
                return trap;
    return std::nullopt;
}

/// @brief returns a copy of s with fn applied to each sample of type T.
template<typename T, typename Fn>
x::telem::Series map_samples(const x::telem::Series &s, Fn fn) {
    auto result = s.deep_copy();
    for (size_t i = 0; i < s.size(); ++i) {
        const auto idx = static_cast<int>(i);
        result.set(idx, fn(s.at<T>(idx)));
    }
    return result;
}

/// @brief divides each sample of s by divisor. A float divisor of zero follows IEEE
/// 754, which the Series operator rejects. The caller traps an integer zero.
template<typename T>
x::telem::Series divide(const x::telem::Series &s, const T divisor) {
    if constexpr (std::is_floating_point_v<T>)
        return map_samples<T>(s, [divisor](const T a) { return a / divisor; });
    else
        return s / divisor;
}

/// @brief takes the modulo of each sample of s by divisor. A float divisor of zero
/// gives NaN, which the Series operator rejects. The caller traps an integer zero.
template<typename T>
x::telem::Series modulo(const x::telem::Series &s, const T divisor) {
    if constexpr (std::is_floating_point_v<T>)
        return map_samples<T>(s, [divisor](const T a) {
            return std::fmod(a, divisor);
        });
    else
        return s % divisor;
}

/// @brief returns a trap for an index that does not fit in an i32.
wasmtime::Trap index_overflow(const std::string &index) {
    return wasmtime::Trap("index " + index + " out of bounds for an i32 series index");
}

wasmtime::Trap length_mismatch(const std::string &op) {
    return wasmtime::Trap("arc panic: series length mismatch in " + op);
}

/// @brief registers the host functions that apply an operator to two series of one
/// length, or to a series and a value of type T that wasm passes as W. Each name ends
/// in suffix. A missing series gives handle 0.
template<typename T, typename W>
void bind_arithmetic(
    wasmtime::Linker &linker,
    const std::shared_ptr<State> &ss,
    const std::string &suffix
) {
    const auto series_op = [&](const std::string &name, std::string what, auto op) {
        linker
            .func_wrap(
                MODULE_NAME,
                name + suffix,
                [ss, what = std::move(what), op](uint32_t a, uint32_t b)
                    -> wasmtime::Result<uint32_t, wasmtime::Trap> {
                    auto *sa = ss->get(a);
                    auto *sb = ss->get(b);
                    if (sa == nullptr || sb == nullptr) return uint32_t{0};
                    if (sa->size() != sb->size()) return length_mismatch(what);
                    return ss->store(op(*sa, *sb));
                }
            )
            .unwrap();
    };
    const auto scalar_op = [&](const std::string &name, auto op) {
        linker
            .func_wrap(
                MODULE_NAME,
                name + suffix,
                [ss, op](uint32_t handle, W v) -> uint32_t {
                    auto *s = ss->get(handle);
                    if (s == nullptr) return 0;
                    return ss->store(op(*s, static_cast<T>(v)));
                }
            )
            .unwrap();
    };
    const auto reversed_op = [&](const std::string &name, auto op) {
        linker
            .func_wrap(
                MODULE_NAME,
                name + suffix,
                [ss, op](W v, uint32_t handle) -> uint32_t {
                    auto *s = ss->get(handle);
                    if (s == nullptr) return 0;
                    return ss->store(op(static_cast<T>(v), *s));
                }
            )
            .unwrap();
    };
    scalar_op("element_add_", std::plus<>());
    scalar_op("element_mul_", std::multiplies<>());
    scalar_op("element_sub_", std::minus<>());
    scalar_op("compare_gt_scalar_", std::greater<>());
    scalar_op("compare_lt_scalar_", std::less<>());
    scalar_op("compare_ge_scalar_", std::greater_equal<>());
    scalar_op("compare_le_scalar_", std::less_equal<>());
    scalar_op("compare_eq_scalar_", std::equal_to<>());
    scalar_op("compare_ne_scalar_", std::not_equal_to<>());
    reversed_op("element_rsub_", std::minus<>());
    reversed_op("element_radd_", std::plus<>());
    reversed_op("element_rmul_", std::multiplies<>());
    series_op("series_add_", "addition", std::plus<>());
    series_op("series_mul_", "multiplication", std::multiplies<>());
    series_op("series_sub_", "subtraction", std::minus<>());
    series_op("compare_gt_", "comparison", std::greater<>());
    series_op("compare_lt_", "comparison", std::less<>());
    series_op("compare_ge_", "comparison", std::greater_equal<>());
    series_op("compare_le_", "comparison", std::less_equal<>());
    series_op("compare_eq_", "comparison", std::equal_to<>());
    series_op("compare_ne_", "comparison", std::not_equal_to<>());
}

/// @brief registers the product of a series of the integer type T and an f64 factor.
/// Each sample truncates toward zero. One that does not fit wraps, or stops at the
/// bounds of a 64-bit type. A missing series gives handle 0.
template<typename T>
void bind_scale(
    wasmtime::Linker &linker,
    const std::shared_ptr<State> &ss,
    const std::string &suffix
) {
    linker
        .func_wrap(
            MODULE_NAME,
            "scale_" + suffix,
            [ss](uint32_t handle, double factor) -> uint32_t {
                const auto *s = ss->get(handle);
                if (s == nullptr) return 0;
                std::vector<double> scaled(s->size());
                for (size_t i = 0; i < scaled.size(); i++)
                    scaled[i] = static_cast<double>(s->at<T>(static_cast<int>(i))) *
                                factor;
                auto wide = x::telem::saturate(
                    x::telem::Series(scaled),
                    sizeof(T) == sizeof(int64_t) ? s->data_type() : x::telem::INT64_T
                );
                if constexpr (sizeof(T) == sizeof(int64_t))
                    return ss->store(std::move(wide.first));
                else {
                    std::vector<T> out(s->size());
                    for (size_t i = 0; i < out.size(); i++)
                        out[i] = static_cast<T>(
                            wide.first.template at<int64_t>(static_cast<int>(i))
                        );
                    return ss->store(x::telem::Series(out));
                }
            }
        )
        .unwrap();
}

/// @brief orders two integers of type T in two units of one dimension. It never
/// converts a value to a number that T cannot hold.
template<typename T>
class UnitOrder {
    using Limits = std::numeric_limits<T>;
    static constexpr T HALF = Limits::max() / 2 + 1;
    /// @brief 2 to the number of value bits of T, the first number above its range.
    static constexpr double PAST = static_cast<double>(HALF) * 2.0;

    double factor;
    bool whole;
    /// @brief a whole factor in T, and the bounds of the values that it can multiply.
    T multiplier = 0, lower = 0, upper = 0;

public:
    /// @param factor converts the larger unit to the smaller one.
    explicit UnitOrder(const double factor):
        factor(factor), whole(factor == std::trunc(factor)) {
        // 2^64 and larger factors fit only 0.
        if (!this->whole || factor >= 0x1p64) return;
        const auto divisor = static_cast<uint64_t>(factor);
        const auto largest = static_cast<uint64_t>(Limits::max());
        this->multiplier = static_cast<T>(divisor);
        this->upper = static_cast<T>(largest / divisor);
        if constexpr (std::is_signed_v<T>)
            this->lower = static_cast<T>(uint64_t{0} - (largest + 1) / divisor);
    }

    /// @returns -1, 0, or 1 for a value in the larger unit that is less than, equal to,
    /// or greater than a value in the smaller unit.
    [[nodiscard]] int8_t compare(T larger, const T smaller) const {
        if (this->whole) {
            if (larger > this->upper) return 1;
            if (larger < this->lower) return -1;
            larger = static_cast<T>(
                static_cast<uint64_t>(larger) * static_cast<uint64_t>(this->multiplier)
            );
        } else {
            const auto scaled = std::trunc(static_cast<double>(larger) * this->factor);
            if (scaled >= PAST) return 1;
            if (scaled < static_cast<double>(Limits::min())) return -1;
            larger = static_cast<T>(scaled);
        }
        return static_cast<int8_t>((larger > smaller) - (larger < smaller));
    }

    /// @returns v in the smaller unit, or the bound of T that it is past, and whether
    /// it fits.
    [[nodiscard]] std::pair<T, bool> convert(const T v) const {
        if (this->whole) {
            if (v > this->upper) return {Limits::max(), false};
            if (v < this->lower) return {Limits::min(), false};
            return {
                static_cast<T>(
                    static_cast<uint64_t>(v) * static_cast<uint64_t>(this->multiplier)
                ),
                true
            };
        }
        const auto scaled = std::trunc(static_cast<double>(v) * this->factor);
        if (scaled >= PAST) return {Limits::max(), false};
        if (scaled < static_cast<double>(Limits::min())) return {Limits::min(), false};
        return {static_cast<T>(scaled), true};
    }
};

/// @brief returns an i8 series of size samples that holds the order of each left value
/// against its right value. A step of 0 repeats the first value of a side. At most one
/// factor is not 1.
template<typename T>
x::telem::Series order_samples(
    const size_t size,
    const T *left,
    const T *right,
    size_t left_step,
    size_t right_step,
    const double left_factor,
    const double right_factor
) {
    const bool swapped = right_factor != 1;
    if (swapped) {
        std::swap(left, right);
        std::swap(left_step, right_step);
    }
    const UnitOrder<T> order(swapped ? right_factor : left_factor);
    const auto sign = static_cast<int8_t>(swapped ? -1 : 1);
    std::vector<int8_t> out(size);
    for (size_t i = 0; i < size; i++)
        out[i] = static_cast<int8_t>(
            sign * order.compare(left[i * left_step], right[i * right_step])
        );
    return x::telem::Series(out);
}

/// @brief returns the samples of s, which has the data type of T.
template<typename T>
const T *samples_of(const x::telem::Series &s) {
    return reinterpret_cast<const T *>(s.data());
}

/// @brief registers the conversion of an integer series to a smaller unit. A sample
/// that does not fit stops at the bounds of T. A missing series gives handle 0.
template<typename T>
void bind_bounded(
    wasmtime::Linker &linker,
    const std::shared_ptr<State> &ss,
    const std::string &suffix
) {
    linker
        .func_wrap(
            MODULE_NAME,
            "convert_" + suffix,
            [ss](uint32_t handle, double factor) -> uint32_t {
                const auto *s = ss->get(handle);
                if (s == nullptr) return 0;
                const UnitOrder<T> order(factor);
                const T *samples = samples_of<T>(*s);
                std::vector<T> out(s->size());
                bool all_fit = true;
                for (size_t i = 0; i < out.size(); i++) {
                    const auto [converted, fits] = order.convert(samples[i]);
                    out[i] = converted;
                    all_fit = all_fit && fits;
                }
                if (!all_fit) ss->set_unit_overflow();
                return ss->store(x::telem::Series(out));
            }
        )
        .unwrap();
}

/// @brief registers the order of an integer series against a series or a scalar in
/// another unit. Each side has the factor that converts it to the smaller unit. A
/// missing series gives handle 0.
template<typename T>
void bind_order(
    wasmtime::Linker &linker,
    const std::shared_ptr<State> &ss,
    const std::string &suffix
) {
    using W = WasmType<T>::type;
    linker
        .func_wrap(
            MODULE_NAME,
            "order_" + suffix,
            [ss](uint32_t a, uint32_t b, double left_factor, double right_factor)
                -> wasmtime::Result<uint32_t, wasmtime::Trap> {
                const auto *sa = ss->get(a);
                const auto *sb = ss->get(b);
                if (sa == nullptr || sb == nullptr) return uint32_t{0};
                if (sa->size() != sb->size()) return length_mismatch("comparison");
                return ss->store(
                    order_samples<T>(
                        sa->size(),
                        samples_of<T>(*sa),
                        samples_of<T>(*sb),
                        1,
                        1,
                        left_factor,
                        right_factor
                    )
                );
            }
        )
        .unwrap();
    linker
        .func_wrap(
            MODULE_NAME,
            "order_scalar_" + suffix,
            [ss](uint32_t handle, W value, double left_factor, double right_factor)
                -> uint32_t {
                const auto *s = ss->get(handle);
                if (s == nullptr) return 0;
                const auto scalar = static_cast<T>(value);
                return ss->store(
                    order_samples<T>(
                        s->size(),
                        samples_of<T>(*s),
                        &scalar,
                        1,
                        0,
                        left_factor,
                        right_factor
                    )
                );
            }
        )
        .unwrap();
}

/// @brief one side of a calculation with integers of type T in two units.
template<typename T>
class UnitOperand {
    const T *samples;
    size_t step;
    double factor;
    bool whole;
    uint64_t bits;

    /// @returns the low 64 bits, in two's complement, of the whole number in v. It
    /// ignores a fraction.
    static uint64_t low_bits(const double v) {
        if (std::abs(v) < 0x1p63) return static_cast<uint64_t>(static_cast<int64_t>(v));
        const auto remainder = std::fmod(v, 0x1p64);
        if (remainder < 0) return uint64_t{0} - static_cast<uint64_t>(-remainder);
        return static_cast<uint64_t>(remainder);
    }

public:
    /// @param samples the samples, or one scalar for a step of 0.
    /// @param step 1 for a series, and 0 for a scalar.
    /// @param factor converts a sample to the smaller unit.
    UnitOperand(const T *samples, const size_t step, const double factor):
        samples(samples),
        step(step),
        factor(factor),
        whole(factor == std::trunc(factor)),
        bits(low_bits(factor)) {}

    /// @returns the sample i in the smaller unit: its low 64 bits, and a value near it.
    [[nodiscard]] std::pair<uint64_t, double> at(const size_t i) const {
        const T v = this->samples[i * this->step];
        const auto estimate = static_cast<double>(v) * this->factor;
        if (this->whole) return {static_cast<uint64_t>(v) * this->bits, estimate};
        const auto truncated = std::trunc(estimate);
        return {low_bits(truncated), truncated};
    }
};

/// @brief calculates op for size samples. A result that does not fit stops at the
/// bounds of T.
///
/// A result is exact when its low 64 bits are near its double value, because a wrapped
/// one is at least 2^64 away. That is more than the error of the double.
/// @param op is a function object such as std::plus<>.
/// @returns the results, and whether all of them fit.
template<typename T, typename Op>
std::pair<x::telem::Series, bool> calculate_samples(
    const Op op,
    const size_t size,
    const UnitOperand<T> &left,
    const UnitOperand<T> &right
) {
    using Limits = std::numeric_limits<T>;
    using Wide = std::conditional_t<std::is_same_v<T, uint64_t>, uint64_t, int64_t>;
    constexpr double MIDDLE = std::is_same_v<T, uint64_t> ? 0x1p63 : 0.0;
    std::vector<T> out(size);
    bool all_fit = true;
    for (size_t i = 0; i < size; i++) {
        const auto [left_bits, left_near] = left.at(i);
        const auto [right_bits, right_near] = right.at(i);
        const uint64_t bits = op(left_bits, right_bits);
        const double estimate = op(left_near, right_near);
        const auto wrapped = static_cast<double>(static_cast<Wide>(bits));
        out[i] = static_cast<T>(bits);
        if (std::abs(estimate - wrapped) < 0x1p63 &&
            static_cast<uint64_t>(out[i]) == bits)
            continue;
        out[i] = estimate < MIDDLE ? Limits::min() : Limits::max();
        all_fit = false;
    }
    return {x::telem::Series(out), all_fit};
}

/// @brief registers op for an integer series and a series or a scalar in another unit.
/// Each side has the factor that converts it to the smaller unit. A scalar is an i64. A
/// missing series gives handle 0.
template<typename T, typename Op>
void bind_calculation(
    wasmtime::Linker &linker,
    const std::shared_ptr<State> &ss,
    const std::string &name,
    const std::string &what,
    const Op op
) {
    const auto store = [ss, op](
                           const size_t size,
                           const UnitOperand<T> &left,
                           const UnitOperand<T> &right
                       ) {
        auto [result, all_fit] = calculate_samples<T>(op, size, left, right);
        if (!all_fit) ss->set_unit_overflow();
        return ss->store(std::move(result));
    };
    linker
        .func_wrap(
            MODULE_NAME,
            "unit_series_" + name,
            [ss,
             what,
             store](uint32_t a, uint32_t b, double left_factor, double right_factor)
                -> wasmtime::Result<uint32_t, wasmtime::Trap> {
                const auto *sa = ss->get(a);
                const auto *sb = ss->get(b);
                if (sa == nullptr || sb == nullptr) return uint32_t{0};
                if (sa->size() != sb->size()) return length_mismatch(what);
                return store(
                    sa->size(),
                    UnitOperand<T>(samples_of<T>(*sa), 1, left_factor),
                    UnitOperand<T>(samples_of<T>(*sb), 1, right_factor)
                );
            }
        )
        .unwrap();
    linker
        .func_wrap(
            MODULE_NAME,
            "unit_element_" + name,
            [ss, store](
                uint32_t handle,
                int64_t value,
                double left_factor,
                double right_factor
            ) -> uint32_t {
                const auto *s = ss->get(handle);
                if (s == nullptr) return 0;
                const auto scalar = static_cast<T>(value);
                return store(
                    s->size(),
                    UnitOperand<T>(samples_of<T>(*s), 1, left_factor),
                    UnitOperand<T>(&scalar, 0, right_factor)
                );
            }
        )
        .unwrap();
    linker
        .func_wrap(
            MODULE_NAME,
            "unit_element_r" + name,
            [ss, store](
                int64_t value,
                uint32_t handle,
                double left_factor,
                double right_factor
            ) -> uint32_t {
                const auto *s = ss->get(handle);
                if (s == nullptr) return 0;
                const auto scalar = static_cast<T>(value);
                return store(
                    s->size(),
                    UnitOperand<T>(&scalar, 0, left_factor),
                    UnitOperand<T>(samples_of<T>(*s), 1, right_factor)
                );
            }
        )
        .unwrap();
}

/// @brief registers +, -, and * for an integer series and an operand in another unit.
template<typename T>
void bind_calculations(
    wasmtime::Linker &linker,
    const std::shared_ptr<State> &ss,
    const std::string &suffix
) {
    bind_calculation<T>(linker, ss, "add_" + suffix, "addition", std::plus<>());
    bind_calculation<T>(linker, ss, "sub_" + suffix, "subtraction", std::minus<>());
    bind_calculation<T>(
        linker,
        ss,
        "mul_" + suffix,
        "multiplication",
        std::multiplies<>()
    );
}

/// @brief registers a conversion of each sample from one integer type to another, which
/// wraps. A missing series gives handle 0.
template<typename From, typename To>
void bind_convert(
    wasmtime::Linker &linker,
    const std::shared_ptr<State> &ss,
    const std::string &name
) {
    linker
        .func_wrap(
            MODULE_NAME,
            name,
            [ss](uint32_t handle) -> uint32_t {
                const auto *s = ss->get(handle);
                if (s == nullptr) return 0;
                const auto *samples = samples_of<From>(*s);
                const std::vector<To> out(samples, samples + s->size());
                return ss->store(x::telem::Series(out));
            }
        )
        .unwrap();
}

/// @brief registers the conversions of a series of T to an i64 series and back.
template<typename T>
void bind_widen(
    wasmtime::Linker &linker,
    const std::shared_ptr<State> &ss,
    const std::string &suffix
) {
    bind_convert<T, int64_t>(linker, ss, "widen_" + suffix);
    bind_convert<int64_t, T>(linker, ss, "narrow_" + suffix);
}

/// @brief returns the series that holds op of each sample of the str series s.
template<typename Op>
x::telem::Series map_strings(const x::telem::Series &s, Op op) {
    using R = std::invoke_result_t<Op, const std::string &>;
    std::vector<std::conditional_t<std::is_same_v<R, bool>, uint8_t, R>> out;
    out.reserve(s.size());
    for (const auto &sample: s.strings())
        out.push_back(op(sample));
    if constexpr (std::is_same_v<R, bool>)
        return x::telem::Series(out, x::telem::BOOLEAN_T);
    else
        return x::telem::Series(out);
}

/// @brief registers the element access of a str series. A str value crosses as a handle
/// of strs.
void bind_str_elements(
    wasmtime::Linker &linker,
    const std::shared_ptr<State> &ss,
    const std::shared_ptr<strings::State> &strs
) {
    linker
        .func_wrap(
            MODULE_NAME,
            "create_empty_str",
            [ss](uint32_t length) -> uint32_t {
                return ss->store(x::telem::Series(std::vector<std::string>(length)));
            }
        )
        .unwrap();
    linker
        .func_wrap(
            MODULE_NAME,
            "set_element_str",
            [ss, strs](uint32_t handle, uint32_t index, uint32_t value)
                -> wasmtime::Result<uint32_t, wasmtime::Trap> {
                auto *s = ss->get(handle);
                if (s == nullptr || !strs->exists(value)) return handle;
                if (auto trap = check_index(index, s->size())) return std::move(*trap);
                *s = replace_string(*s, index, strs->get(value));
                return handle;
            }
        )
        .unwrap();
    linker
        .func_wrap(
            MODULE_NAME,
            "index_str",
            [ss, strs](uint32_t handle, uint32_t index)
                -> wasmtime::Result<uint32_t, wasmtime::Trap> {
                const auto *s = ss->get(handle);
                if (s == nullptr) return uint32_t{0};
                if (auto trap = check_index(index, s->size())) return std::move(*trap);
                return strs->create(s->at<std::string>(static_cast<int>(index)));
            }
        )
        .unwrap();
}

/// @brief registers the concatenation and the equality of a str series with a str
/// series or a str scalar.
void bind_str_operators(
    wasmtime::Linker &linker,
    const std::shared_ptr<State> &ss,
    const std::shared_ptr<strings::State> &strs
) {
    const auto series_op = [&](const std::string &name, std::string what, auto op) {
        linker
            .func_wrap(
                MODULE_NAME,
                name,
                [ss, what = std::move(what), op](uint32_t a, uint32_t b)
                    -> wasmtime::Result<uint32_t, wasmtime::Trap> {
                    const auto *sa = ss->get(a);
                    const auto *sb = ss->get(b);
                    if (sa == nullptr || sb == nullptr) return uint32_t{0};
                    if (sa->size() != sb->size()) return length_mismatch(what);
                    const auto right = sb->strings();
                    size_t i = 0;
                    return ss->store(map_strings(*sa, [&](const std::string &left) {
                        return op(left, right[i++]);
                    }));
                }
            )
            .unwrap();
    };
    const auto scalar_op = [&](const std::string &name, auto op) {
        linker
            .func_wrap(
                MODULE_NAME,
                name,
                [ss, strs, op](uint32_t handle, uint32_t scalar) -> uint32_t {
                    const auto *s = ss->get(handle);
                    if (s == nullptr || !strs->exists(scalar)) return 0;
                    const auto v = strs->get(scalar);
                    return ss->store(map_strings(*s, [&](const std::string &sample) {
                        return op(sample, v);
                    }));
                }
            )
            .unwrap();
    };
    series_op("series_add_str", "addition", std::plus<>());
    series_op("compare_eq_str", "comparison", std::equal_to<>());
    series_op("compare_ne_str", "comparison", std::not_equal_to<>());
    scalar_op("element_add_str", std::plus<>());
    scalar_op("compare_eq_scalar_str", std::equal_to<>());
    scalar_op("compare_ne_scalar_str", std::not_equal_to<>());
    linker
        .func_wrap(
            MODULE_NAME,
            "element_radd_str",
            [ss, strs](uint32_t scalar, uint32_t handle) -> uint32_t {
                const auto *s = ss->get(handle);
                if (s == nullptr || !strs->exists(scalar)) return 0;
                const auto v = strs->get(scalar);
                return ss->store(map_strings(*s, [&](const std::string &sample) {
                    return v + sample;
                }));
            }
        )
        .unwrap();
}
}

// NOLINTNEXTLINE(readability-function-size): one binding macro per host function.
void Module::bind_to(wasmtime::Linker &linker, wasmtime::Store::Context cx) {
    auto ss = this->series_state;

// BIND_CREATE_EMPTY registers create_empty_<suffix>, the allocator shared by
// every series element type.
#define BIND_CREATE_EMPTY(suffix, data_type_const)                                     \
    linker                                                                             \
        .func_wrap(                                                                    \
            MODULE_NAME,                                                               \
            "create_empty_" #suffix,                                                   \
            [ss](uint32_t length) -> uint32_t {                                        \
                auto s = x::telem::Series(                                             \
                    data_type_const,                                                   \
                    static_cast<size_t>(length)                                        \
                );                                                                     \
                s.resize(length);                                                      \
                return ss->store(std::move(s));                                        \
            }                                                                          \
        )                                                                              \
        .unwrap();

#define BIND_SERIES_OPS(suffix, cpptype, data_type_const)                              \
    {                                                                                  \
        using W = typename WasmType<cpptype>::type;                                    \
        BIND_CREATE_EMPTY(suffix, data_type_const)                                     \
        linker                                                                         \
            .func_wrap(                                                                \
                MODULE_NAME,                                                           \
                "set_element_" #suffix,                                                \
                [ss](uint32_t handle, uint32_t index, W value)                         \
                    -> wasmtime::Result<uint32_t, wasmtime::Trap> {                    \
                    auto *s = ss->get(handle);                                         \
                    if (s == nullptr) return handle;                                   \
                    if (auto trap = check_index(index, s->size()))                     \
                        return std::move(*trap);                                       \
                    s->set(static_cast<int>(index), static_cast<cpptype>(value));      \
                    return handle;                                                     \
                }                                                                      \
            )                                                                          \
            .unwrap();                                                                 \
        linker                                                                         \
            .func_wrap(                                                                \
                MODULE_NAME,                                                           \
                "index_" #suffix,                                                      \
                [ss](uint32_t handle, uint32_t index)                                  \
                    -> wasmtime::Result<W, wasmtime::Trap> {                           \
                    auto *s = ss->get(handle);                                         \
                    if (s == nullptr) return W{};                                      \
                    if (auto trap = check_index(index, s->size()))                     \
                        return std::move(*trap);                                       \
                    return static_cast<W>(s->at<cpptype>(static_cast<int>(index)));    \
                }                                                                      \
            )                                                                          \
            .unwrap();                                                                 \
        bind_arithmetic<cpptype, W>(linker, ss, #suffix);                              \
        linker                                                                         \
            .func_wrap(                                                                \
                MODULE_NAME,                                                           \
                "element_div_" #suffix,                                                \
                [ss](uint32_t handle, W v)                                             \
                    -> wasmtime::Result<uint32_t, wasmtime::Trap> {                    \
                    auto *s = ss->get(handle);                                         \
                    if (s == nullptr) return uint32_t{0};                              \
                    if (auto trap = check_divisor(static_cast<cpptype>(v)))            \
                        return std::move(*trap);                                       \
                    auto result = divide(*s, static_cast<cpptype>(v));                 \
                    return ss->store(std::move(result));                               \
                }                                                                      \
            )                                                                          \
            .unwrap();                                                                 \
        linker                                                                         \
            .func_wrap(                                                                \
                MODULE_NAME,                                                           \
                "element_mod_" #suffix,                                                \
                [ss](uint32_t handle, W v)                                             \
                    -> wasmtime::Result<uint32_t, wasmtime::Trap> {                    \
                    auto *s = ss->get(handle);                                         \
                    if (s == nullptr) return uint32_t{0};                              \
                    if (auto trap = check_divisor(static_cast<cpptype>(v)))            \
                        return std::move(*trap);                                       \
                    auto result = modulo(*s, static_cast<cpptype>(v));                 \
                    return ss->store(std::move(result));                               \
                }                                                                      \
            )                                                                          \
            .unwrap();                                                                 \
        linker                                                                         \
            .func_wrap(                                                                \
                MODULE_NAME,                                                           \
                "element_rdiv_" #suffix,                                               \
                [ss](W v, uint32_t handle)                                             \
                    -> wasmtime::Result<uint32_t, wasmtime::Trap> {                    \
                    auto *s = ss->get(handle);                                         \
                    if (s == nullptr) return uint32_t{0};                              \
                    if (auto trap = check_divisor<cpptype>(*s))                        \
                        return std::move(*trap);                                       \
                    auto result = static_cast<cpptype>(v) / *s;                        \
                    return ss->store(std::move(result));                               \
                }                                                                      \
            )                                                                          \
            .unwrap();                                                                 \
        linker                                                                         \
            .func_wrap(                                                                \
                MODULE_NAME,                                                           \
                "element_rmod_" #suffix,                                               \
                [ss](W v, uint32_t handle)                                             \
                    -> wasmtime::Result<uint32_t, wasmtime::Trap> {                    \
                    auto *s = ss->get(handle);                                         \
                    if (s == nullptr) return uint32_t{0};                              \
                    if (auto trap = check_divisor<cpptype>(*s))                        \
                        return std::move(*trap);                                       \
                    auto result = static_cast<cpptype>(v) % *s;                        \
                    return ss->store(std::move(result));                               \
                }                                                                      \
            )                                                                          \
            .unwrap();                                                                 \
        linker                                                                         \
            .func_wrap(                                                                \
                MODULE_NAME,                                                           \
                "series_div_" #suffix,                                                 \
                [ss](uint32_t a, uint32_t b)                                           \
                    -> wasmtime::Result<uint32_t, wasmtime::Trap> {                    \
                    auto *sa = ss->get(a);                                             \
                    auto *sb = ss->get(b);                                             \
                    if (sa == nullptr || sb == nullptr) return uint32_t{0};            \
                    if (sa->size() != sb->size()) return length_mismatch("division");  \
                    if (auto trap = check_divisor<cpptype>(*sb))                       \
                        return std::move(*trap);                                       \
                    auto result = *sa / *sb;                                           \
                    return ss->store(std::move(result));                               \
                }                                                                      \
            )                                                                          \
            .unwrap();                                                                 \
        linker                                                                         \
            .func_wrap(                                                                \
                MODULE_NAME,                                                           \
                "series_mod_" #suffix,                                                 \
                [ss](uint32_t a, uint32_t b)                                           \
                    -> wasmtime::Result<uint32_t, wasmtime::Trap> {                    \
                    auto *sa = ss->get(a);                                             \
                    auto *sb = ss->get(b);                                             \
                    if (sa == nullptr || sb == nullptr) return uint32_t{0};            \
                    if (sa->size() != sb->size()) return length_mismatch("modulo");    \
                    if (auto trap = check_divisor<cpptype>(*sb))                       \
                        return std::move(*trap);                                       \
                    auto result = *sa % *sb;                                           \
                    return ss->store(std::move(result));                               \
                }                                                                      \
            )                                                                          \
            .unwrap();                                                                 \
    }

    BIND_SERIES_OPS(u8, uint8_t, x::telem::UINT8_T)
    BIND_SERIES_OPS(u16, uint16_t, x::telem::UINT16_T)
    BIND_SERIES_OPS(u32, uint32_t, x::telem::UINT32_T)
    BIND_SERIES_OPS(u64, uint64_t, x::telem::UINT64_T)
    BIND_SERIES_OPS(i8, int8_t, x::telem::INT8_T)
    BIND_SERIES_OPS(i16, int16_t, x::telem::INT16_T)
    BIND_SERIES_OPS(i32, int32_t, x::telem::INT32_T)
    BIND_SERIES_OPS(i64, int64_t, x::telem::INT64_T)
    BIND_SERIES_OPS(f32, float, x::telem::FLOAT32_T)
    BIND_SERIES_OPS(f64, double, x::telem::FLOAT64_T)

#undef BIND_SERIES_OPS

    bind_scale<uint8_t>(linker, ss, "u8");
    bind_scale<uint16_t>(linker, ss, "u16");
    bind_scale<uint32_t>(linker, ss, "u32");
    bind_scale<uint64_t>(linker, ss, "u64");
    bind_scale<int8_t>(linker, ss, "i8");
    bind_scale<int16_t>(linker, ss, "i16");
    bind_scale<int32_t>(linker, ss, "i32");
    bind_scale<int64_t>(linker, ss, "i64");

    bind_bounded<uint8_t>(linker, ss, "u8");
    bind_bounded<uint16_t>(linker, ss, "u16");
    bind_bounded<uint32_t>(linker, ss, "u32");
    bind_bounded<uint64_t>(linker, ss, "u64");
    bind_bounded<int8_t>(linker, ss, "i8");
    bind_bounded<int16_t>(linker, ss, "i16");
    bind_bounded<int32_t>(linker, ss, "i32");
    bind_bounded<int64_t>(linker, ss, "i64");
    linker.func_wrap(MODULE_NAME, "unit_overflow", [ss] { ss->set_unit_overflow(); })
        .unwrap();

    bind_order<uint8_t>(linker, ss, "u8");
    bind_order<uint16_t>(linker, ss, "u16");
    bind_order<uint32_t>(linker, ss, "u32");
    bind_order<uint64_t>(linker, ss, "u64");
    bind_order<int8_t>(linker, ss, "i8");
    bind_order<int16_t>(linker, ss, "i16");
    bind_order<int32_t>(linker, ss, "i32");
    bind_order<int64_t>(linker, ss, "i64");

    bind_calculations<uint8_t>(linker, ss, "u8");
    bind_calculations<uint16_t>(linker, ss, "u16");
    bind_calculations<uint32_t>(linker, ss, "u32");
    bind_calculations<uint64_t>(linker, ss, "u64");
    bind_calculations<int8_t>(linker, ss, "i8");
    bind_calculations<int16_t>(linker, ss, "i16");
    bind_calculations<int32_t>(linker, ss, "i32");
    bind_calculations<int64_t>(linker, ss, "i64");

    bind_widen<uint8_t>(linker, ss, "u8");
    bind_widen<uint16_t>(linker, ss, "u16");
    bind_widen<uint32_t>(linker, ss, "u32");
    bind_widen<int8_t>(linker, ss, "i8");
    bind_widen<int16_t>(linker, ss, "i16");
    bind_widen<int32_t>(linker, ss, "i32");

    bind_str_elements(linker, ss, this->str_state);
    bind_str_operators(linker, ss, this->str_state);

    // Registers the series operations valid on a bool series: allocation,
    // element access, indexing, logic, and equality. Bool series arise from
    // element-wise comparisons and support no arithmetic.
    BIND_CREATE_EMPTY(bool, x::telem::BOOLEAN_T)
    linker
        .func_wrap(
            MODULE_NAME,
            "set_element_bool",
            [ss](uint32_t handle, uint32_t index, uint32_t value)
                -> wasmtime::Result<uint32_t, wasmtime::Trap> {
                auto *s = ss->get(handle);
                if (s == nullptr) return handle;
                if (auto trap = check_index(index, s->size())) return std::move(*trap);
                s->set(
                    static_cast<int>(index),
                    static_cast<uint8_t>(value != 0 ? 1 : 0)
                );
                return handle;
            }
        )
        .unwrap();
    linker
        .func_wrap(
            MODULE_NAME,
            "index_bool",
            [ss](uint32_t handle, uint32_t index)
                -> wasmtime::Result<uint32_t, wasmtime::Trap> {
                auto *s = ss->get(handle);
                if (s == nullptr) return uint32_t{0};
                if (auto trap = check_index(index, s->size())) return std::move(*trap);
                return static_cast<uint32_t>(
                    s->at<uint8_t>(static_cast<int>(index)) != 0
                );
            }
        )
        .unwrap();
    linker
        .func_wrap(
            MODULE_NAME,
            "and",
            [ss](uint32_t a, uint32_t b) -> wasmtime::Result<uint32_t, wasmtime::Trap> {
                auto *sa = ss->get(a);
                auto *sb = ss->get(b);
                if (sa == nullptr || sb == nullptr) return uint32_t{0};
                if (sa->size() != sb->size())
                    return length_mismatch("logical operation");
                auto result = sa->logical_and(*sb);
                return ss->store(std::move(result));
            }
        )
        .unwrap();
    linker
        .func_wrap(
            MODULE_NAME,
            "or",
            [ss](uint32_t a, uint32_t b) -> wasmtime::Result<uint32_t, wasmtime::Trap> {
                auto *sa = ss->get(a);
                auto *sb = ss->get(b);
                if (sa == nullptr || sb == nullptr) return uint32_t{0};
                if (sa->size() != sb->size())
                    return length_mismatch("logical operation");
                auto result = sa->logical_or(*sb);
                return ss->store(std::move(result));
            }
        )
        .unwrap();
    linker
        .func_wrap(
            MODULE_NAME,
            "and_scalar",
            [ss](uint32_t handle, uint32_t scalar) -> uint32_t {
                auto *s = ss->get(handle);
                if (s == nullptr) return 0;
                auto result = s->logical_and(scalar != 0);
                return ss->store(std::move(result));
            }
        )
        .unwrap();
    linker
        .func_wrap(
            MODULE_NAME,
            "or_scalar",
            [ss](uint32_t handle, uint32_t scalar) -> uint32_t {
                auto *s = ss->get(handle);
                if (s == nullptr) return 0;
                auto result = s->logical_or(scalar != 0);
                return ss->store(std::move(result));
            }
        )
        .unwrap();
    linker
        .func_wrap(
            MODULE_NAME,
            "compare_eq_bool",
            [ss](uint32_t a, uint32_t b) -> wasmtime::Result<uint32_t, wasmtime::Trap> {
                auto *sa = ss->get(a);
                auto *sb = ss->get(b);
                if (sa == nullptr || sb == nullptr) return uint32_t{0};
                if (sa->size() != sb->size()) return length_mismatch("comparison");
                auto result = *sa == *sb;
                return ss->store(std::move(result));
            }
        )
        .unwrap();
    linker
        .func_wrap(
            MODULE_NAME,
            "compare_ne_bool",
            [ss](uint32_t a, uint32_t b) -> wasmtime::Result<uint32_t, wasmtime::Trap> {
                auto *sa = ss->get(a);
                auto *sb = ss->get(b);
                if (sa == nullptr || sb == nullptr) return uint32_t{0};
                if (sa->size() != sb->size()) return length_mismatch("comparison");
                auto result = *sa != *sb;
                return ss->store(std::move(result));
            }
        )
        .unwrap();
    linker
        .func_wrap(
            MODULE_NAME,
            "compare_eq_scalar_bool",
            [ss](uint32_t handle, uint32_t scalar) -> uint32_t {
                auto *s = ss->get(handle);
                if (s == nullptr) return 0;
                auto result = *s == static_cast<uint8_t>(scalar != 0 ? 1 : 0);
                return ss->store(std::move(result));
            }
        )
        .unwrap();
    linker
        .func_wrap(
            MODULE_NAME,
            "compare_ne_scalar_bool",
            [ss](uint32_t handle, uint32_t scalar) -> uint32_t {
                auto *s = ss->get(handle);
                if (s == nullptr) return 0;
                auto result = *s != static_cast<uint8_t>(scalar != 0 ? 1 : 0);
                return ss->store(std::move(result));
            }
        )
        .unwrap();

#undef BIND_CREATE_EMPTY

#define BIND_NEGATE(suffix)                                                            \
    linker                                                                             \
        .func_wrap(                                                                    \
            MODULE_NAME,                                                               \
            "negate_" #suffix,                                                         \
            [ss](uint32_t handle) -> uint32_t {                                        \
                auto *s = ss->get(handle);                                             \
                if (s == nullptr) return 0;                                            \
                auto result = -*s;                                                     \
                return ss->store(std::move(result));                                   \
            }                                                                          \
        )                                                                              \
        .unwrap();

    BIND_NEGATE(i8)
    BIND_NEGATE(i16)
    BIND_NEGATE(i32)
    BIND_NEGATE(i64)
    BIND_NEGATE(f32)
    BIND_NEGATE(f64)

#undef BIND_NEGATE

    linker
        .func_wrap(
            MODULE_NAME,
            "not",
            [ss](uint32_t handle) -> uint32_t {
                auto *s = ss->get(handle);
                if (s == nullptr) return 0;
                auto result = s->logical_not();
                return ss->store(std::move(result));
            }
        )
        .unwrap();
    linker
        .func_wrap(
            MODULE_NAME,
            "len",
            [ss](uint32_t handle) -> int64_t {
                const auto *s = ss->get(handle);
                if (s == nullptr) return 0;
                return static_cast<int64_t>(s->size());
            }
        )
        .unwrap();
    linker
        .func_wrap(
            MODULE_NAME,
            "index_from_i64",
            [](int64_t index) -> wasmtime::Result<uint32_t, wasmtime::Trap> {
                if (index < INT32_MIN || index > INT32_MAX)
                    return index_overflow(std::to_string(index));
                return static_cast<uint32_t>(index);
            }
        )
        .unwrap();
    linker
        .func_wrap(
            MODULE_NAME,
            "index_from_u64",
            [](uint64_t index) -> wasmtime::Result<uint32_t, wasmtime::Trap> {
                if (index > static_cast<uint64_t>(INT32_MAX))
                    return index_overflow(std::to_string(index));
                return static_cast<uint32_t>(index);
            }
        )
        .unwrap();
    linker
        .func_wrap(
            MODULE_NAME,
            "slice",
            [ss](uint32_t handle, uint32_t start, uint32_t end) -> uint32_t {
                const auto *src = ss->get(handle);
                if (src == nullptr) return 0;
                const auto first = slice_bound(start, src->size());
                const auto last = slice_bound(end, src->size());
                if (first >= last)
                    return ss->store(x::telem::Series(src->data_type(), 0));
                if (src->data_type() == x::telem::STRING_T) {
                    const auto samples = src->strings();
                    return ss->store(
                        x::telem::Series(
                            std::vector(
                                samples.begin() + static_cast<std::ptrdiff_t>(first),
                                samples.begin() + static_cast<std::ptrdiff_t>(last)
                            )
                        )
                    );
                }
                const auto slice_len = last - first;
                auto sliced = x::telem::Series(src->data_type(), slice_len);
                const auto density = src->data_type().density();
                std::memcpy(
                    sliced.data(),
                    src->data() + first * density,
                    slice_len * density
                );
                sliced.resize(slice_len);
                return ss->store(std::move(sliced));
            }
        )
        .unwrap();
}

}
