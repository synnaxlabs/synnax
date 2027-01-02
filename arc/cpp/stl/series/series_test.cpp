// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cmath>
#include <cstdint>
#include <limits>
#include <memory>
#include <sstream>
#include <stdexcept>
#include <string>
#include <utility>
#include <vector>

#include "gtest/gtest.h"
#include "wasmtime.hh"

#include "arc/cpp/stl/series/series.h"
#include "arc/cpp/stl/series/state.h"
#include "arc/cpp/stl/strings/state.h"

namespace arc::stl::series {

const char *wasm_type_str(const std::string &suffix) {
    if (suffix == "f32") return "f32";
    if (suffix == "f64") return "f64";
    if (suffix == "u64" || suffix == "i64") return "i64";
    return "i32";
}

bool is_float(const std::string &suffix) {
    return suffix == "f32" || suffix == "f64";
}

/// @brief builds a WAT module that imports series functions and exports a function
/// that calls each one.
class Wat {
    std::ostringstream imports;
    std::ostringstream exports;

public:
    /// @brief imports the series function name as local, and exports local, which
    /// passes its params to it.
    void forward(
        const std::string &name,
        const std::string &local,
        const std::vector<std::string> &params,
        const std::string &result
    ) {
        std::ostringstream sig;
        sig << "(param";
        for (const auto &param: params)
            sig << " " << param;
        sig << ") (result " << result << ")";
        this->imports << R"(  (import "series" ")" << name << "\" (func $" << local
                      << " " << sig.str() << "))\n";
        this->exports << "  (func (export \"" << local << "\") " << sig.str() << "\n"
                      << "    (call $" << local;
        for (size_t i = 0; i < params.size(); i++)
            this->exports << " (local.get " << i << ")";
        this->exports << "))\n";
    }

    /// @brief forwards each op of the given type suffix.
    void forward_each(
        const std::vector<std::string> &ops,
        const std::string &suffix,
        const std::vector<std::string> &params
    ) {
        for (const auto &op: ops)
            this->forward(op + "_" + suffix, op, params, "i32");
    }

    [[nodiscard]] std::string str() const {
        return "(module\n" + this->imports.str() + this->exports.str() + ")";
    }
};

/// @returns a module that forwards create_empty and set_element, and index unless
/// with_index is false.
Wat core_module(const std::string &suffix, const bool with_index = true) {
    const std::string wt = wasm_type_str(suffix);
    Wat w;
    w.forward("create_empty_" + suffix, "create_empty", {"i32"}, "i32");
    w.forward("set_element_" + suffix, "set_element", {"i32", "i32", wt}, "i32");
    if (with_index) w.forward("index_" + suffix, "index", {"i32", "i32"}, wt);
    return w;
}

std::string build_core_wat(const std::string &suffix) {
    return core_module(suffix).str();
}

std::string build_element_ops_wat(const std::string &suffix) {
    const std::string wt = wasm_type_str(suffix);
    auto w = core_module(suffix);
    w.forward_each(
        {"element_add", "element_mul", "element_sub", "element_div", "element_mod"},
        suffix,
        {"i32", wt}
    );
    std::vector<std::string> rops = {
        "element_radd",
        "element_rmul",
        "element_rsub",
        "element_rdiv",
    };
    if (!is_float(suffix)) rops.emplace_back("element_rmod");
    w.forward_each(rops, suffix, {wt, "i32"});
    return w.str();
}

std::string build_series_ops_wat(const std::string &suffix) {
    auto w = core_module(suffix);
    std::vector<std::string> ops =
        {"series_add", "series_mul", "series_sub", "series_div"};
    if (!is_float(suffix)) ops.emplace_back("series_mod");
    w.forward_each(ops, suffix, {"i32", "i32"});
    return w.str();
}

std::string build_compare_wat(const std::string &suffix) {
    const std::string wt = wasm_type_str(suffix);
    auto w = core_module(suffix, false);
    w.forward_each(
        {"compare_gt",
         "compare_lt",
         "compare_ge",
         "compare_le",
         "compare_eq",
         "compare_ne"},
        suffix,
        {"i32", "i32"}
    );
    w.forward_each(
        {"compare_gt_scalar",
         "compare_lt_scalar",
         "compare_ge_scalar",
         "compare_le_scalar",
         "compare_eq_scalar",
         "compare_ne_scalar"},
        suffix,
        {"i32", wt}
    );
    w.forward("index_u8", "index_u8", {"i32", "i32"}, "i32");
    return w.str();
}

struct Fixture {
    std::shared_ptr<State> state;
    std::shared_ptr<strings::State> strs;
    Module mod;
    wasmtime::Engine engine;
    wasmtime::Store store;
    wasmtime::Linker linker;
    wasmtime::Instance instance;

    explicit Fixture(const std::string &wat):
        state(std::make_shared<State>()),
        strs(std::make_shared<strings::State>()),
        mod(state, strs),
        store(engine),
        linker(engine),
        instance(setup(wat)) {}

    wasmtime::Func get(const std::string &name) {
        return std::get<wasmtime::Func>(instance.get(store, name).value());
    }

    /// @brief calls the exported function name with args, and fails the spec on a
    /// trap.
    std::vector<wasmtime::Val>
    call(const std::string &name, const std::vector<wasmtime::Val> &args) {
        return this->get(name).call(this->store, args).unwrap();
    }

private:
    wasmtime::Instance setup(const std::string &wat) {
        mod.bind_to(linker, store);
        auto wasm_mod = wasmtime::Module::compile(engine, wat).unwrap();
        return linker.instantiate(store, wasm_mod).unwrap();
    }
};

/// @brief asserts that result is a failure with text in its message.
void expect_failure(
    const wasmtime::TrapResult<std::vector<wasmtime::Val>> &result,
    const std::string &text
) {
    ASSERT_FALSE(static_cast<bool>(result));
    const auto message = result.err_ref().message();
    EXPECT_NE(message.find(text), std::string::npos) << message;
}

////////////////////// Chunk 1: create_empty, set_element, index //////////////////////

#define TEST_CREATE_EMPTY(suffix, wasm_val_type)                                       \
    TEST(SeriesModule, CreateEmpty_##suffix) {                                         \
        Fixture f(build_core_wat(#suffix));                                            \
        auto result = f.call("create_empty", {wasmtime::Val(int32_t{3})});             \
        EXPECT_GT(result[0].i32(), 0);                                                 \
        auto *s = f.state->get(result[0].i32());                                       \
        ASSERT_NE(s, nullptr);                                                         \
        EXPECT_EQ(s->size(), 3);                                                       \
    }

#define TEST_SET_AND_INDEX(suffix, wasm_val_type, make_val, get_val, cpp_val)          \
    TEST(SeriesModule, SetElementAndIndex_##suffix) {                                  \
        Fixture f(build_core_wat(#suffix));                                            \
        auto create = f.get("create_empty");                                           \
        auto handle_r = create.call(f.store, {wasmtime::Val(int32_t{2})}).unwrap();    \
        auto h = handle_r[0].i32();                                                    \
        auto set = f.get("set_element");                                               \
        (void) set                                                                     \
            .call(                                                                     \
                f.store,                                                               \
                {wasmtime::Val(h), wasmtime::Val(int32_t{0}), wasmtime::Val(make_val)} \
            )                                                                          \
            .unwrap();                                                                 \
        auto idx = f.get("index");                                                     \
        auto val_r = idx.call(f.store, {wasmtime::Val(h), wasmtime::Val(int32_t{0})})  \
                         .unwrap();                                                    \
        EXPECT_EQ(val_r[0].get_val(), cpp_val);                                        \
    }

#define TEST_INDEX_NULL_HANDLE(suffix, get_val)                                        \
    TEST(SeriesModule, IndexNullHandle_##suffix) {                                     \
        Fixture f(build_core_wat(#suffix));                                            \
        auto idx = f.get("index");                                                     \
        auto val_r = idx.call(                                                         \
                            f.store,                                                   \
                            {wasmtime::Val(int32_t{999}), wasmtime::Val(int32_t{0})}   \
        )                                                                              \
                         .unwrap();                                                    \
        EXPECT_EQ(val_r[0].get_val(), 0);                                              \
    }

#define TEST_INDEX_NEGATIVE(suffix, make_val, get_val, cpp_val)                        \
    TEST(SeriesModule, IndexNegativeCountsFromEnd_##suffix) {                          \
        Fixture f(build_core_wat(#suffix));                                            \
        auto handle_r = f.call("create_empty", {wasmtime::Val(int32_t{3})});           \
        auto h = handle_r[0].i32();                                                    \
        (void) f.call(                                                                 \
            "set_element",                                                             \
            {wasmtime::Val(h), wasmtime::Val(int32_t{-1}), wasmtime::Val(make_val)}    \
        );                                                                             \
        for (const int32_t index: {2, -1}) {                                           \
            auto val_r = f.call("index", {wasmtime::Val(h), wasmtime::Val(index)});    \
            EXPECT_EQ(val_r[0].get_val(), cpp_val);                                    \
        }                                                                              \
    }

#define TEST_INDEX_OUT_OF_BOUNDS(suffix, make_val)                                     \
    TEST(SeriesModule, IndexOutOfBoundsTraps_##suffix) {                               \
        Fixture f(build_core_wat(#suffix));                                            \
        auto handle_r = f.call("create_empty", {wasmtime::Val(int32_t{3})});           \
        auto h = handle_r[0].i32();                                                    \
        for (const int32_t index: {3, -4})                                             \
            expect_failure(                                                            \
                f.get("index")                                                         \
                    .call(f.store, {wasmtime::Val(h), wasmtime::Val(index)}),          \
                "index " + std::to_string(index) +                                     \
                    " out of bounds for series of size 3"                              \
            );                                                                         \
    }                                                                                  \
    TEST(SeriesModule, SetElementOutOfBoundsTraps_##suffix) {                          \
        Fixture f(build_core_wat(#suffix));                                            \
        auto handle_r = f.call("create_empty", {wasmtime::Val(int32_t{3})});           \
        auto h = handle_r[0].i32();                                                    \
        for (const int32_t index: {3, -4})                                             \
            expect_failure(                                                            \
                f.get("set_element")                                                   \
                    .call(                                                             \
                        f.store,                                                       \
                        {wasmtime::Val(h),                                             \
                         wasmtime::Val(index),                                         \
                         wasmtime::Val(make_val)}                                      \
                    ),                                                                 \
                "index " + std::to_string(index) +                                     \
                    " out of bounds for series of size 3"                              \
            );                                                                         \
    }

TEST_CREATE_EMPTY(u8, i32)
TEST_CREATE_EMPTY(u16, i32)
TEST_CREATE_EMPTY(u32, i32)
TEST_CREATE_EMPTY(u64, i64)
TEST_CREATE_EMPTY(i8, i32)
TEST_CREATE_EMPTY(i16, i32)
TEST_CREATE_EMPTY(i32, i32)
TEST_CREATE_EMPTY(i64, i64)
TEST_CREATE_EMPTY(f32, f32)
TEST_CREATE_EMPTY(f64, f64)
TEST_CREATE_EMPTY(bool, i32)

TEST_SET_AND_INDEX(u8, i32, int32_t{42}, i32, 42)
TEST_SET_AND_INDEX(u16, i32, int32_t{1000}, i32, 1000)
TEST_SET_AND_INDEX(u32, i32, int32_t{70000}, i32, 70000)
TEST_SET_AND_INDEX(u64, i64, int64_t{100000}, i64, 100000)
TEST_SET_AND_INDEX(i8, i32, int32_t{-5}, i32, -5)
TEST_SET_AND_INDEX(i16, i32, int32_t{-300}, i32, -300)
TEST_SET_AND_INDEX(i32, i32, int32_t{-70000}, i32, -70000)
TEST_SET_AND_INDEX(i64, i64, int64_t{-100000}, i64, -100000)
TEST_SET_AND_INDEX(f32, f32, float{3.14f}, f32, 3.14f)
TEST_SET_AND_INDEX(f64, f64, double{2.718}, f64, 2.718)
TEST_SET_AND_INDEX(bool, i32, int32_t{1}, i32, 1)

TEST_INDEX_NULL_HANDLE(u8, i32)
TEST_INDEX_NULL_HANDLE(u16, i32)
TEST_INDEX_NULL_HANDLE(u32, i32)
TEST_INDEX_NULL_HANDLE(u64, i64)
TEST_INDEX_NULL_HANDLE(i8, i32)
TEST_INDEX_NULL_HANDLE(i16, i32)
TEST_INDEX_NULL_HANDLE(i32, i32)
TEST_INDEX_NULL_HANDLE(i64, i64)
TEST_INDEX_NULL_HANDLE(f32, f32)
TEST_INDEX_NULL_HANDLE(f64, f64)
TEST_INDEX_NULL_HANDLE(bool, i32)

TEST_INDEX_NEGATIVE(u8, int32_t{42}, i32, 42)
TEST_INDEX_NEGATIVE(u16, int32_t{1000}, i32, 1000)
TEST_INDEX_NEGATIVE(u32, int32_t{70000}, i32, 70000)
TEST_INDEX_NEGATIVE(u64, int64_t{100000}, i64, 100000)
TEST_INDEX_NEGATIVE(i8, int32_t{-5}, i32, -5)
TEST_INDEX_NEGATIVE(i16, int32_t{-300}, i32, -300)
TEST_INDEX_NEGATIVE(i32, int32_t{-70000}, i32, -70000)
TEST_INDEX_NEGATIVE(i64, int64_t{-100000}, i64, -100000)
TEST_INDEX_NEGATIVE(f32, float{3.14f}, f32, 3.14f)
TEST_INDEX_NEGATIVE(f64, double{2.718}, f64, 2.718)
TEST_INDEX_NEGATIVE(bool, int32_t{1}, i32, 1)

TEST_INDEX_OUT_OF_BOUNDS(u8, int32_t{42})
TEST_INDEX_OUT_OF_BOUNDS(u16, int32_t{1000})
TEST_INDEX_OUT_OF_BOUNDS(u32, int32_t{70000})
TEST_INDEX_OUT_OF_BOUNDS(u64, int64_t{100000})
TEST_INDEX_OUT_OF_BOUNDS(i8, int32_t{-5})
TEST_INDEX_OUT_OF_BOUNDS(i16, int32_t{-300})
TEST_INDEX_OUT_OF_BOUNDS(i32, int32_t{-70000})
TEST_INDEX_OUT_OF_BOUNDS(i64, int64_t{-100000})
TEST_INDEX_OUT_OF_BOUNDS(f32, float{3.14f})
TEST_INDEX_OUT_OF_BOUNDS(f64, double{2.718})
TEST_INDEX_OUT_OF_BOUNDS(bool, int32_t{1})

#undef TEST_CREATE_EMPTY
#undef TEST_SET_AND_INDEX
#undef TEST_INDEX_NULL_HANDLE
#undef TEST_INDEX_NEGATIVE
#undef TEST_INDEX_OUT_OF_BOUNDS

////////////////////// Chunk 2: element ops (add/sub/mul/div/mod + reverse) ////////////

wasmtime::Val make_wasm_val(const std::string &suffix, double v) {
    if (suffix == "f32") return wasmtime::Val(static_cast<float>(v));
    if (suffix == "f64") return wasmtime::Val(v);
    if (suffix == "u64" || suffix == "i64")
        return wasmtime::Val(static_cast<int64_t>(v));
    return wasmtime::Val(static_cast<int32_t>(v));
}

#define SETUP_ELEMENT_FIXTURE(suffix, v1, v2)                                          \
    Fixture f(build_element_ops_wat(#suffix));                                         \
    auto h_r = f.call("create_empty", {wasmtime::Val(int32_t{2})});                    \
    auto h = h_r[0].i32();                                                             \
    (void) f.call(                                                                     \
        "set_element",                                                                 \
        {wasmtime::Val(h), wasmtime::Val(int32_t{0}), make_wasm_val(#suffix, v1)}      \
    );                                                                                 \
    (void) f.call(                                                                     \
        "set_element",                                                                 \
        {wasmtime::Val(h), wasmtime::Val(int32_t{1}), make_wasm_val(#suffix, v2)}      \
    );

#define TEST_ELEMENT_OP(suffix, op_name, scalar, expected, get_val)                    \
    TEST(SeriesModule, op_name##_##suffix) {                                           \
        SETUP_ELEMENT_FIXTURE(suffix, 10, 20)                                          \
        auto result = f.get(#op_name)                                                  \
                          .call(                                                       \
                              f.store,                                                 \
                              {wasmtime::Val(h), make_wasm_val(#suffix, scalar)}       \
                          )                                                            \
                          .unwrap();                                                   \
        auto rh = result[0].i32();                                                     \
        EXPECT_GT(rh, 0);                                                              \
        auto val = f.call("index", {wasmtime::Val(rh), wasmtime::Val(int32_t{0})});    \
        EXPECT_EQ(val[0].get_val(), expected);                                         \
    }

#define TEST_ELEMENT_OP_NULL(suffix, op_name)                                          \
    TEST(SeriesModule, op_name##NullHandle_##suffix) {                                 \
        Fixture f(build_element_ops_wat(#suffix));                                     \
        auto result = f.get(#op_name)                                                  \
                          .call(                                                       \
                              f.store,                                                 \
                              {wasmtime::Val(int32_t{999}), make_wasm_val(#suffix, 5)} \
                          )                                                            \
                          .unwrap();                                                   \
        EXPECT_EQ(result[0].i32(), 0);                                                 \
    }

#define TEST_REVERSE_OP(suffix, op_name, scalar, expected, get_val)                    \
    TEST(SeriesModule, op_name##_##suffix) {                                           \
        SETUP_ELEMENT_FIXTURE(suffix, 10, 20)                                          \
        auto result = f.get(#op_name)                                                  \
                          .call(                                                       \
                              f.store,                                                 \
                              {make_wasm_val(#suffix, scalar), wasmtime::Val(h)}       \
                          )                                                            \
                          .unwrap();                                                   \
        auto rh = result[0].i32();                                                     \
        EXPECT_GT(rh, 0);                                                              \
        auto val = f.call("index", {wasmtime::Val(rh), wasmtime::Val(int32_t{0})});    \
        EXPECT_EQ(val[0].get_val(), expected);                                         \
    }

#define TEST_REVERSE_OP_NULL(suffix, op_name)                                          \
    TEST(SeriesModule, op_name##NullHandle_##suffix) {                                 \
        Fixture f(build_element_ops_wat(#suffix));                                     \
        auto result = f.get(#op_name)                                                  \
                          .call(                                                       \
                              f.store,                                                 \
                              {make_wasm_val(#suffix, 5), wasmtime::Val(int32_t{999})} \
                          )                                                            \
                          .unwrap();                                                   \
        EXPECT_EQ(result[0].i32(), 0);                                                 \
    }

#define TEST_ELEMENT_FLOAT_ZERO_DIVISOR(suffix, cpptype)                               \
    TEST(SeriesModule, element_divByZeroGivesInfinity_##suffix) {                      \
        SETUP_ELEMENT_FIXTURE(suffix, 10, -20)                                         \
        auto result = f.call(                                                          \
            "element_div",                                                             \
            {wasmtime::Val(h), make_wasm_val(#suffix, 0)}                              \
        );                                                                             \
        const auto *s = f.state->get(static_cast<uint32_t>(result[0].i32()));          \
        ASSERT_NE(s, nullptr);                                                         \
        ASSERT_EQ(s->size(), 2);                                                       \
        EXPECT_EQ(s->at<cpptype>(0), std::numeric_limits<cpptype>::infinity());        \
        EXPECT_EQ(s->at<cpptype>(1), -std::numeric_limits<cpptype>::infinity());       \
    }                                                                                  \
    TEST(SeriesModule, element_modByZeroGivesNaN_##suffix) {                           \
        SETUP_ELEMENT_FIXTURE(suffix, 10, -20)                                         \
        auto result = f.call(                                                          \
            "element_mod",                                                             \
            {wasmtime::Val(h), make_wasm_val(#suffix, 0)}                              \
        );                                                                             \
        const auto *s = f.state->get(static_cast<uint32_t>(result[0].i32()));          \
        ASSERT_NE(s, nullptr);                                                         \
        ASSERT_EQ(s->size(), 2);                                                       \
        EXPECT_TRUE(std::isnan(s->at<cpptype>(0)));                                    \
        EXPECT_TRUE(std::isnan(s->at<cpptype>(1)));                                    \
    }

#define TEST_ELEMENT_ZERO_DIVISOR_TRAPS(suffix, op_name)                               \
    TEST(SeriesModule, op_name##ZeroScalarTraps_##suffix) {                            \
        SETUP_ELEMENT_FIXTURE(suffix, 10, 20)                                          \
        expect_failure(                                                                \
            f.get(#op_name)                                                            \
                .call(f.store, {wasmtime::Val(h), make_wasm_val(#suffix, 0)}),         \
            "integer divide by zero"                                                   \
        );                                                                             \
    }

#define TEST_REVERSE_ZERO_DIVISOR_TRAPS(suffix, op_name)                               \
    TEST(SeriesModule, op_name##ZeroElementTraps_##suffix) {                           \
        SETUP_ELEMENT_FIXTURE(suffix, 10, 0)                                           \
        expect_failure(                                                                \
            f.get(#op_name)                                                            \
                .call(f.store, {make_wasm_val(#suffix, 5), wasmtime::Val(h)}),         \
            "integer divide by zero"                                                   \
        );                                                                             \
    }

#define ALL_ELEMENT_TESTS(suffix, get_val)                                             \
    TEST_ELEMENT_OP(suffix, element_add, 5, 15, get_val)                               \
    TEST_ELEMENT_OP(suffix, element_sub, 3, 7, get_val)                                \
    TEST_ELEMENT_OP(suffix, element_mul, 2, 20, get_val)                               \
    TEST_ELEMENT_OP(suffix, element_div, 2, 5, get_val)                                \
    TEST_ELEMENT_OP(suffix, element_mod, 3, 1, get_val)                                \
    TEST_ELEMENT_OP_NULL(suffix, element_add)                                          \
    TEST_ELEMENT_OP_NULL(suffix, element_sub)                                          \
    TEST_ELEMENT_OP_NULL(suffix, element_mul)                                          \
    TEST_ELEMENT_OP_NULL(suffix, element_div)                                          \
    TEST_ELEMENT_OP_NULL(suffix, element_mod)                                          \
    TEST_REVERSE_OP(suffix, element_radd, 5, 15, get_val)                              \
    TEST_REVERSE_OP(suffix, element_rsub, 30, 20, get_val)                             \
    TEST_REVERSE_OP(suffix, element_rmul, 2, 20, get_val)                              \
    TEST_REVERSE_OP(suffix, element_rdiv, 100, 10, get_val)                            \
    TEST_REVERSE_OP_NULL(suffix, element_radd)                                         \
    TEST_REVERSE_OP_NULL(suffix, element_rsub)                                         \
    TEST_REVERSE_OP_NULL(suffix, element_rmul)                                         \
    TEST_REVERSE_OP_NULL(suffix, element_rdiv)

#define ALL_ELEMENT_TESTS_INT(suffix, get_val)                                         \
    ALL_ELEMENT_TESTS(suffix, get_val)                                                 \
    TEST_REVERSE_OP(suffix, element_rmod, 23, 3, get_val)                              \
    TEST_REVERSE_OP_NULL(suffix, element_rmod)                                         \
    TEST_ELEMENT_ZERO_DIVISOR_TRAPS(suffix, element_div)                               \
    TEST_ELEMENT_ZERO_DIVISOR_TRAPS(suffix, element_mod)                               \
    TEST_REVERSE_ZERO_DIVISOR_TRAPS(suffix, element_rdiv)                              \
    TEST_REVERSE_ZERO_DIVISOR_TRAPS(suffix, element_rmod)

ALL_ELEMENT_TESTS_INT(u8, i32)
ALL_ELEMENT_TESTS_INT(u16, i32)
ALL_ELEMENT_TESTS_INT(u32, i32)
ALL_ELEMENT_TESTS_INT(u64, i64)
ALL_ELEMENT_TESTS_INT(i8, i32)
ALL_ELEMENT_TESTS_INT(i16, i32)
ALL_ELEMENT_TESTS_INT(i32, i32)
ALL_ELEMENT_TESTS_INT(i64, i64)
ALL_ELEMENT_TESTS(f32, f32)
ALL_ELEMENT_TESTS(f64, f64)
TEST_ELEMENT_FLOAT_ZERO_DIVISOR(f32, float)
TEST_ELEMENT_FLOAT_ZERO_DIVISOR(f64, double)

#define TEST_ELEMENT_SIGNED_OVERFLOW(suffix, cpptype, get_val)                         \
    TEST(SeriesModule, element_divSignedMinByNegativeOneWraps_##suffix) {              \
        constexpr auto min = std::numeric_limits<cpptype>::min();                      \
        SETUP_ELEMENT_FIXTURE(suffix, static_cast<double>(min), 4)                     \
        auto rh = f.call(                                                              \
                       "element_div",                                                  \
                       {wasmtime::Val(h), make_wasm_val(#suffix, -1)}                  \
        )[0]                                                                           \
                      .i32();                                                          \
        auto val = f.call("index", {wasmtime::Val(rh), wasmtime::Val(int32_t{0})});    \
        EXPECT_EQ(val[0].get_val(), min);                                              \
    }                                                                                  \
    TEST(SeriesModule, element_modSignedMinByNegativeOneIsZero_##suffix) {             \
        constexpr auto min = std::numeric_limits<cpptype>::min();                      \
        SETUP_ELEMENT_FIXTURE(suffix, static_cast<double>(min), 4)                     \
        auto rh = f.call(                                                              \
                       "element_mod",                                                  \
                       {wasmtime::Val(h), make_wasm_val(#suffix, -1)}                  \
        )[0]                                                                           \
                      .i32();                                                          \
        auto val = f.call("index", {wasmtime::Val(rh), wasmtime::Val(int32_t{0})});    \
        EXPECT_EQ(val[0].get_val(), 0);                                                \
    }                                                                                  \
    TEST(SeriesModule, element_rdivSignedMinByNegativeOneWraps_##suffix) {             \
        constexpr auto min = std::numeric_limits<cpptype>::min();                      \
        SETUP_ELEMENT_FIXTURE(suffix, -1, 1)                                           \
        auto rh = f.call(                                                              \
                       "element_rdiv",                                                 \
                       {make_wasm_val(#suffix, static_cast<double>(min)),              \
                        wasmtime::Val(h)}                                              \
        )[0]                                                                           \
                      .i32();                                                          \
        auto val = f.call("index", {wasmtime::Val(rh), wasmtime::Val(int32_t{0})});    \
        EXPECT_EQ(val[0].get_val(), min);                                              \
    }                                                                                  \
    TEST(SeriesModule, element_rmodSignedMinByNegativeOneIsZero_##suffix) {            \
        constexpr auto min = std::numeric_limits<cpptype>::min();                      \
        SETUP_ELEMENT_FIXTURE(suffix, -1, 1)                                           \
        auto rh = f.call(                                                              \
                       "element_rmod",                                                 \
                       {make_wasm_val(#suffix, static_cast<double>(min)),              \
                        wasmtime::Val(h)}                                              \
        )[0]                                                                           \
                      .i32();                                                          \
        auto val = f.call("index", {wasmtime::Val(rh), wasmtime::Val(int32_t{0})});    \
        EXPECT_EQ(val[0].get_val(), 0);                                                \
    }

TEST_ELEMENT_SIGNED_OVERFLOW(i32, int32_t, i32)
TEST_ELEMENT_SIGNED_OVERFLOW(i64, int64_t, i64)

#undef SETUP_ELEMENT_FIXTURE
#undef TEST_ELEMENT_OP
#undef TEST_ELEMENT_OP_NULL
#undef TEST_REVERSE_OP
#undef TEST_REVERSE_OP_NULL
#undef TEST_REVERSE_ZERO_DIVISOR_TRAPS
#undef TEST_ELEMENT_ZERO_DIVISOR_TRAPS
#undef TEST_ELEMENT_SIGNED_OVERFLOW
#undef TEST_ELEMENT_FLOAT_ZERO_DIVISOR
#undef ALL_ELEMENT_TESTS
#undef ALL_ELEMENT_TESTS_INT

////////////////////// Chunk 3: series-vs-series ops //////////////////////////////////

#define SETUP_TWO_SERIES(suffix, a0, a1, b0, b1)                                       \
    Fixture f(build_series_ops_wat(#suffix));                                          \
    auto ha_r = f.call("create_empty", {wasmtime::Val(int32_t{2})});                   \
    auto ha = ha_r[0].i32();                                                           \
    (void) f.call(                                                                     \
        "set_element",                                                                 \
        {wasmtime::Val(ha), wasmtime::Val(int32_t{0}), make_wasm_val(#suffix, a0)}     \
    );                                                                                 \
    (void) f.call(                                                                     \
        "set_element",                                                                 \
        {wasmtime::Val(ha), wasmtime::Val(int32_t{1}), make_wasm_val(#suffix, a1)}     \
    );                                                                                 \
    auto hb_r = f.call("create_empty", {wasmtime::Val(int32_t{2})});                   \
    auto hb = hb_r[0].i32();                                                           \
    (void) f.call(                                                                     \
        "set_element",                                                                 \
        {wasmtime::Val(hb), wasmtime::Val(int32_t{0}), make_wasm_val(#suffix, b0)}     \
    );                                                                                 \
    (void) f.call(                                                                     \
        "set_element",                                                                 \
        {wasmtime::Val(hb), wasmtime::Val(int32_t{1}), make_wasm_val(#suffix, b1)}     \
    );

#define TEST_SERIES_OP(suffix, op_name, a0, a1, b0, b1, exp0, get_val)                 \
    TEST(SeriesModule, op_name##_##suffix) {                                           \
        SETUP_TWO_SERIES(suffix, a0, a1, b0, b1)                                       \
        auto result = f.get(#op_name)                                                  \
                          .call(f.store, {wasmtime::Val(ha), wasmtime::Val(hb)})       \
                          .unwrap();                                                   \
        auto rh = result[0].i32();                                                     \
        EXPECT_GT(rh, 0);                                                              \
        auto val = f.call("index", {wasmtime::Val(rh), wasmtime::Val(int32_t{0})});    \
        EXPECT_EQ(val[0].get_val(), exp0);                                             \
    }

#define TEST_SERIES_OP_NULL(suffix, op_name)                                           \
    TEST(SeriesModule, op_name##NullHandle_##suffix) {                                 \
        Fixture f(build_series_ops_wat(#suffix));                                      \
        auto result = f.get(#op_name)                                                  \
                          .call(                                                       \
                              f.store,                                                 \
                              {wasmtime::Val(int32_t{999}),                            \
                               wasmtime::Val(int32_t{998})}                            \
                          )                                                            \
                          .unwrap();                                                   \
        EXPECT_EQ(result[0].i32(), 0);                                                 \
    }

#define TEST_SERIES_ZERO_DIVISOR_TRAPS(suffix, op_name)                                \
    TEST(SeriesModule, op_name##ZeroElementTraps_##suffix) {                           \
        SETUP_TWO_SERIES(suffix, 10, 20, 2, 0)                                         \
        expect_failure(                                                                \
            f.get(#op_name).call(f.store, {wasmtime::Val(ha), wasmtime::Val(hb)}),     \
            "integer divide by zero"                                                   \
        );                                                                             \
    }

#define ALL_SERIES_OPS(suffix, get_val)                                                \
    TEST_SERIES_OP(suffix, series_add, 10, 20, 3, 4, 13, get_val)                      \
    TEST_SERIES_OP(suffix, series_sub, 10, 20, 3, 4, 7, get_val)                       \
    TEST_SERIES_OP(suffix, series_mul, 10, 20, 3, 4, 30, get_val)                      \
    TEST_SERIES_OP(suffix, series_div, 10, 20, 2, 4, 5, get_val)                       \
    TEST_SERIES_OP_NULL(suffix, series_add)                                            \
    TEST_SERIES_OP_NULL(suffix, series_sub)                                            \
    TEST_SERIES_OP_NULL(suffix, series_mul)                                            \
    TEST_SERIES_OP_NULL(suffix, series_div)

#define ALL_SERIES_OPS_INT(suffix, get_val)                                            \
    ALL_SERIES_OPS(suffix, get_val)                                                    \
    TEST_SERIES_OP(suffix, series_mod, 10, 20, 3, 7, 1, get_val)                       \
    TEST_SERIES_OP_NULL(suffix, series_mod)                                            \
    TEST_SERIES_ZERO_DIVISOR_TRAPS(suffix, series_div)                                 \
    TEST_SERIES_ZERO_DIVISOR_TRAPS(suffix, series_mod)

ALL_SERIES_OPS_INT(u8, i32)
ALL_SERIES_OPS_INT(u16, i32)
ALL_SERIES_OPS_INT(u32, i32)
ALL_SERIES_OPS_INT(u64, i64)
ALL_SERIES_OPS_INT(i8, i32)
ALL_SERIES_OPS_INT(i16, i32)
ALL_SERIES_OPS_INT(i32, i32)
ALL_SERIES_OPS_INT(i64, i64)
ALL_SERIES_OPS(f32, f32)
ALL_SERIES_OPS(f64, f64)

#define TEST_SERIES_SIGNED_OVERFLOW(suffix, cpptype, get_val)                          \
    TEST(SeriesModule, series_divSignedMinByNegativeOneWraps_##suffix) {               \
        constexpr auto min = std::numeric_limits<cpptype>::min();                      \
        SETUP_TWO_SERIES(suffix, static_cast<double>(min), 4, -1, 2)                   \
        auto rh = f.call("series_div", {wasmtime::Val(ha), wasmtime::Val(hb)})[0]      \
                      .i32();                                                          \
        auto val = f.call("index", {wasmtime::Val(rh), wasmtime::Val(int32_t{0})});    \
        EXPECT_EQ(val[0].get_val(), min);                                              \
    }                                                                                  \
    TEST(SeriesModule, series_modSignedMinByNegativeOneIsZero_##suffix) {              \
        constexpr auto min = std::numeric_limits<cpptype>::min();                      \
        SETUP_TWO_SERIES(suffix, static_cast<double>(min), 4, -1, 2)                   \
        auto rh = f.call("series_mod", {wasmtime::Val(ha), wasmtime::Val(hb)})[0]      \
                      .i32();                                                          \
        auto val = f.call("index", {wasmtime::Val(rh), wasmtime::Val(int32_t{0})});    \
        EXPECT_EQ(val[0].get_val(), 0);                                                \
    }

TEST_SERIES_SIGNED_OVERFLOW(i32, int32_t, i32)
TEST_SERIES_SIGNED_OVERFLOW(i64, int64_t, i64)

#undef SETUP_TWO_SERIES
#undef TEST_SERIES_OP
#undef TEST_SERIES_OP_NULL
#undef TEST_SERIES_ZERO_DIVISOR_TRAPS
#undef TEST_SERIES_SIGNED_OVERFLOW
#undef ALL_SERIES_OPS
#undef ALL_SERIES_OPS_INT

////////////////////// Chunk 4: comparisons (series and scalar) ////////////////////////

/// @brief checks that the handle holds a one-element boolean series equal to expected.
void expect_boolean_result(Fixture &f, const int32_t handle, const int32_t expected) {
    EXPECT_GT(handle, 0);
    EXPECT_EQ(f.state->get(handle)->data_type(), x::telem::BOOLEAN_T);
    auto val = f.call("index_u8", {wasmtime::Val(handle), wasmtime::Val(int32_t{0})});
    EXPECT_EQ(val[0].i32(), expected);
}

/// @brief compares two one-element series with the wasm op and checks the boolean
/// result.
void expect_compare(
    const std::string &suffix,
    const std::string &op,
    const double a,
    const double b,
    const int32_t expected
) {
    Fixture f(build_compare_wat(suffix));
    auto ha = f.call("create_empty", {wasmtime::Val(int32_t{1})});
    (void) f.call(
        "set_element",
        {wasmtime::Val(ha[0].i32()),
         wasmtime::Val(int32_t{0}),
         make_wasm_val(suffix, a)}
    );
    auto hb = f.call("create_empty", {wasmtime::Val(int32_t{1})});
    (void) f.call(
        "set_element",
        {wasmtime::Val(hb[0].i32()),
         wasmtime::Val(int32_t{0}),
         make_wasm_val(suffix, b)}
    );
    auto result = f.get(op)
                      .call(
                          f.store,
                          {wasmtime::Val(ha[0].i32()), wasmtime::Val(hb[0].i32())}
                      )
                      .unwrap();
    expect_boolean_result(f, result[0].i32(), expected);
}

/// @brief compares a one-element series with a scalar with the wasm op and checks the
/// boolean result.
void expect_scalar_compare(
    const std::string &suffix,
    const std::string &op,
    const double a,
    const double scalar,
    const int32_t expected
) {
    Fixture f(build_compare_wat(suffix));
    auto ha = f.call("create_empty", {wasmtime::Val(int32_t{1})});
    (void) f.call(
        "set_element",
        {wasmtime::Val(ha[0].i32()),
         wasmtime::Val(int32_t{0}),
         make_wasm_val(suffix, a)}
    );
    auto result = f.get(op)
                      .call(
                          f.store,
                          {wasmtime::Val(ha[0].i32()), make_wasm_val(suffix, scalar)}
                      )
                      .unwrap();
    expect_boolean_result(f, result[0].i32(), expected);
}

#define TEST_CMP_NULL(suffix, op_name)                                                 \
    TEST(SeriesModule, op_name##NullHandle_##suffix) {                                 \
        Fixture f(build_compare_wat(#suffix));                                         \
        auto result = f.get(#op_name)                                                  \
                          .call(                                                       \
                              f.store,                                                 \
                              {wasmtime::Val(int32_t{999}),                            \
                               wasmtime::Val(int32_t{998})}                            \
                          )                                                            \
                          .unwrap();                                                   \
        EXPECT_EQ(result[0].i32(), 0);                                                 \
    }

#define TEST_SCMP_NULL(suffix, op_name)                                                \
    TEST(SeriesModule, op_name##NullHandle_##suffix) {                                 \
        Fixture f(build_compare_wat(#suffix));                                         \
        auto result = f.get(#op_name)                                                  \
                          .call(                                                       \
                              f.store,                                                 \
                              {wasmtime::Val(int32_t{999}), make_wasm_val(#suffix, 5)} \
                          )                                                            \
                          .unwrap();                                                   \
        EXPECT_EQ(result[0].i32(), 0);                                                 \
    }

#define TEST_CMP_TRUE(suffix, op_name, a, b)                                           \
    TEST(SeriesModule, op_name##True_##suffix) {                                       \
        expect_compare(#suffix, #op_name, a, b, 1);                                    \
    }

#define TEST_CMP_FALSE(suffix, op_name, a, b)                                          \
    TEST(SeriesModule, op_name##False_##suffix) {                                      \
        expect_compare(#suffix, #op_name, a, b, 0);                                    \
    }

#define TEST_SCMP_TRUE(suffix, op_name, a, scalar)                                     \
    TEST(SeriesModule, op_name##True_##suffix) {                                       \
        expect_scalar_compare(#suffix, #op_name, a, scalar, 1);                        \
    }

#define TEST_SCMP_FALSE(suffix, op_name, a, scalar)                                    \
    TEST(SeriesModule, op_name##False_##suffix) {                                      \
        expect_scalar_compare(#suffix, #op_name, a, scalar, 0);                        \
    }

#define ALL_CMP_TESTS(suffix)                                                          \
    TEST_CMP_TRUE(suffix, compare_gt, 10, 5)                                           \
    TEST_CMP_FALSE(suffix, compare_gt, 5, 10)                                          \
    TEST_CMP_TRUE(suffix, compare_lt, 5, 10)                                           \
    TEST_CMP_FALSE(suffix, compare_lt, 10, 5)                                          \
    TEST_CMP_TRUE(suffix, compare_ge, 10, 10)                                          \
    TEST_CMP_FALSE(suffix, compare_ge, 5, 10)                                          \
    TEST_CMP_TRUE(suffix, compare_le, 10, 10)                                          \
    TEST_CMP_FALSE(suffix, compare_le, 10, 5)                                          \
    TEST_CMP_TRUE(suffix, compare_eq, 7, 7)                                            \
    TEST_CMP_FALSE(suffix, compare_eq, 7, 8)                                           \
    TEST_CMP_TRUE(suffix, compare_ne, 7, 8)                                            \
    TEST_CMP_FALSE(suffix, compare_ne, 7, 7)                                           \
    TEST_CMP_NULL(suffix, compare_gt)                                                  \
    TEST_CMP_NULL(suffix, compare_lt)                                                  \
    TEST_CMP_NULL(suffix, compare_ge)                                                  \
    TEST_CMP_NULL(suffix, compare_le)                                                  \
    TEST_CMP_NULL(suffix, compare_eq)                                                  \
    TEST_CMP_NULL(suffix, compare_ne)                                                  \
    TEST_SCMP_TRUE(suffix, compare_gt_scalar, 10, 5)                                   \
    TEST_SCMP_FALSE(suffix, compare_gt_scalar, 5, 10)                                  \
    TEST_SCMP_TRUE(suffix, compare_lt_scalar, 5, 10)                                   \
    TEST_SCMP_FALSE(suffix, compare_lt_scalar, 10, 5)                                  \
    TEST_SCMP_TRUE(suffix, compare_ge_scalar, 10, 10)                                  \
    TEST_SCMP_FALSE(suffix, compare_ge_scalar, 5, 10)                                  \
    TEST_SCMP_TRUE(suffix, compare_le_scalar, 10, 10)                                  \
    TEST_SCMP_FALSE(suffix, compare_le_scalar, 10, 5)                                  \
    TEST_SCMP_TRUE(suffix, compare_eq_scalar, 7, 7)                                    \
    TEST_SCMP_FALSE(suffix, compare_eq_scalar, 7, 8)                                   \
    TEST_SCMP_TRUE(suffix, compare_ne_scalar, 7, 8)                                    \
    TEST_SCMP_FALSE(suffix, compare_ne_scalar, 7, 7)                                   \
    TEST_SCMP_NULL(suffix, compare_gt_scalar)                                          \
    TEST_SCMP_NULL(suffix, compare_lt_scalar)                                          \
    TEST_SCMP_NULL(suffix, compare_ge_scalar)                                          \
    TEST_SCMP_NULL(suffix, compare_le_scalar)                                          \
    TEST_SCMP_NULL(suffix, compare_eq_scalar)                                          \
    TEST_SCMP_NULL(suffix, compare_ne_scalar)

ALL_CMP_TESTS(u8)
ALL_CMP_TESTS(u16)
ALL_CMP_TESTS(u32)
ALL_CMP_TESTS(u64)
ALL_CMP_TESTS(i8)
ALL_CMP_TESTS(i16)
ALL_CMP_TESTS(i32)
ALL_CMP_TESTS(i64)
ALL_CMP_TESTS(f32)
ALL_CMP_TESTS(f64)

#undef TEST_CMP_TRUE
#undef TEST_CMP_FALSE
#undef TEST_CMP_NULL
#undef TEST_SCMP_TRUE
#undef TEST_SCMP_FALSE
#undef TEST_SCMP_NULL
#undef ALL_CMP_TESTS

////////////////////// Chunk 5: negate, not, len, slice ///////////////////////////

std::string build_negate_wat(const std::string &suffix) {
    auto w = core_module(suffix);
    w.forward("negate_" + suffix, "negate", {"i32"}, "i32");
    return w.str();
}

#define TEST_NEGATE(suffix, val, expected, get_val)                                    \
    TEST(SeriesModule, Negate_##suffix) {                                              \
        Fixture f(build_negate_wat(#suffix));                                          \
        auto h_r = f.call("create_empty", {wasmtime::Val(int32_t{1})});                \
        auto h = h_r[0].i32();                                                         \
        (void) f.call(                                                                 \
            "set_element",                                                             \
            {wasmtime::Val(h), wasmtime::Val(int32_t{0}), make_wasm_val(#suffix, val)} \
        );                                                                             \
        auto result = f.call("negate", {wasmtime::Val(h)});                            \
        auto rh = result[0].i32();                                                     \
        EXPECT_GT(rh, 0);                                                              \
        auto v = f.call("index", {wasmtime::Val(rh), wasmtime::Val(int32_t{0})});      \
        EXPECT_EQ(v[0].get_val(), expected);                                           \
    }

#define TEST_NEGATE_NULL(suffix)                                                       \
    TEST(SeriesModule, NegateNullHandle_##suffix) {                                    \
        Fixture f(build_negate_wat(#suffix));                                          \
        auto result = f.call("negate", {wasmtime::Val(int32_t{999})});                 \
        EXPECT_EQ(result[0].i32(), 0);                                                 \
    }

TEST_NEGATE(i8, 5, -5, i32)
TEST_NEGATE(i16, 300, -300, i32)
TEST_NEGATE(i32, 70000, -70000, i32)
TEST_NEGATE(i64, 100000, -100000, i64)
TEST_NEGATE(f32, 3.14, -3.14f, f32)
TEST_NEGATE(f64, 2.718, -2.718, f64)

TEST_NEGATE_NULL(i8)
TEST_NEGATE_NULL(i16)
TEST_NEGATE_NULL(i32)
TEST_NEGATE_NULL(i64)
TEST_NEGATE_NULL(f32)
TEST_NEGATE_NULL(f64)

#undef TEST_NEGATE
#undef TEST_NEGATE_NULL

/// @brief scales a series of samples in the data type dt, and returns the result.
x::telem::Series
scale(const std::string &suffix, const x::telem::Series &samples, const double factor) {
    Wat w;
    w.forward("scale_" + suffix, "scale", {"i32", "f64"}, "i32");
    Fixture f(w.str());
    const auto h = static_cast<int32_t>(f.state->store(samples.deep_copy()));
    const auto result = f.call("scale", {wasmtime::Val(h), wasmtime::Val(factor)});
    return f.state->get(result[0].i32())->deep_copy();
}

/// @brief it should truncate each product toward zero and stop at the bounds of the
/// type.
template<typename T>
void expect_scaled(
    const std::string &suffix,
    const std::vector<T> &samples,
    const double factor,
    const std::vector<T> &expected
) {
    const auto got = scale(suffix, x::telem::Series(samples), factor);
    EXPECT_EQ(got.data_type(), x::telem::DataType::infer<T>());
    EXPECT_EQ(got.values<T>(), expected) << suffix;
}

/// @brief it should truncate a signed product toward zero.
TEST(SeriesModule, ScaleTruncatesTowardZero) {
    expect_scaled<int8_t>("i8", {3, -3}, 1.5, {4, -4});
    expect_scaled<int16_t>("i16", {3, -3}, 1.5, {4, -4});
    expect_scaled<int32_t>("i32", {3, -3}, 1.5, {4, -4});
    expect_scaled<int64_t>("i64", {3, -3}, 1.5, {4, -4});
    expect_scaled<uint8_t>("u8", {3, 0}, 1.5, {4, 0});
    expect_scaled<uint16_t>("u16", {3, 0}, 1.5, {4, 0});
    expect_scaled<uint32_t>("u32", {3, 0}, 1.5, {4, 0});
    expect_scaled<uint64_t>("u64", {3, 0}, 1.5, {4, 0});
}

/// @brief it should wrap a product that does not fit a type narrower than 64 bits.
TEST(SeriesModule, ScaleWrapsNarrowTypes) {
    expect_scaled<int8_t>("i8", {100, -100}, 6.9, {-78, 78});
    expect_scaled<int16_t>("i16", {5, -5}, 6894.8, {-31062, 31062});
    expect_scaled<int32_t>("i32", {3, -3}, 1e9 + 0.5, {-1294967295, 1294967295});
    expect_scaled<uint8_t>("u8", {100}, 6.9, {178});
    expect_scaled<uint16_t>("u16", {10}, 6894.8, {3412});
    expect_scaled<uint32_t>("u32", {5}, 1e9 + 0.5, {705032706});
}

/// @brief it should stop a product that does not fit a 64-bit type at the nearest
/// bound.
TEST(SeriesModule, ScaleStopsAtTheBoundsOf64Bits) {
    expect_scaled<int64_t>("i64", {1, -1}, 1e30, {INT64_MAX, INT64_MIN});
    expect_scaled<uint64_t>("u64", {1}, 1e30, {UINT64_MAX});
}

/// @brief it should give an empty series for an empty series.
TEST(SeriesModule, ScaleEmptySeries) {
    expect_scaled<int64_t>("i64", {}, 1.5, {});
}

/// @brief it should return handle 0 for a missing series.
TEST(SeriesModule, ScaleNullHandle) {
    Wat w;
    w.forward("scale_i64", "scale", {"i32", "f64"}, "i32");
    Fixture f(w.str());
    const auto result = f.call(
        "scale",
        {wasmtime::Val(int32_t{999}), wasmtime::Val(1.5)}
    );
    EXPECT_EQ(result[0].i32(), 0);
}

/// @brief it should stop each sample at the bounds of its type and record the overflow.
template<typename T>
void expect_converted(
    const std::string &suffix,
    const std::vector<T> &samples,
    const double factor,
    const std::vector<T> &expected,
    const bool overflows = true
) {
    Wat w;
    w.forward("convert_" + suffix, "convert", {"i32", "f64"}, "i32");
    Fixture f(w.str());
    const auto h = static_cast<int32_t>(f.state->store(x::telem::Series(samples)));
    const auto result = f.call("convert", {wasmtime::Val(h), wasmtime::Val(factor)});
    EXPECT_EQ(f.state->get(result[0].i32())->values<T>(), expected) << suffix;
    EXPECT_EQ(f.state->take_unit_overflow(), overflows) << suffix;
}

/// @brief it should stop a sample past a bound of its type for each integer type.
TEST(SeriesModule, ConvertStopsAtTheBounds) {
    expect_converted<int8_t>("i8", {2, 3, -3}, 60, {120, 127, -128});
    expect_converted<int16_t>("i16", {5, -5}, 6894.8, {INT16_MAX, INT16_MIN});
    expect_converted<int32_t>("i32", {3, -3}, 1e9, {INT32_MAX, INT32_MIN});
    expect_converted<int64_t>("i64", {INT64_MAX, -2}, 1000, {INT64_MAX, -2000});
    expect_converted<int64_t>("i64", {1, 0, -1}, 1e21, {INT64_MAX, 0, INT64_MIN});
    expect_converted<uint8_t>("u8", {4, 5}, 60, {240, 255});
    expect_converted<uint16_t>("u16", {10}, 6894.8, {UINT16_MAX});
    expect_converted<uint32_t>("u32", {5}, 1e9, {UINT32_MAX});
    expect_converted<uint64_t>("u64", {UINT64_MAX}, 1.5, {UINT64_MAX});
}

/// @brief it should record no overflow when each sample fits.
TEST(SeriesModule, ConvertSamplesThatFit) {
    expect_converted<int64_t>("i64", {3, -3}, 1.5, {4, -4}, false);
    expect_converted<int64_t>("i64", {}, 60, {}, false);
}

/// @brief it should return handle 0 for a missing series.
TEST(SeriesModule, ConvertNullHandle) {
    Wat w;
    w.forward("convert_i64", "convert", {"i32", "f64"}, "i32");
    Fixture f(w.str());
    const auto result = f.call(
        "convert",
        {wasmtime::Val(int32_t{999}), wasmtime::Val(1.5)}
    );
    EXPECT_EQ(result[0].i32(), 0);
}

/// @brief expects op of the series left and right, which stops only a result that does
/// not fit, and records it.
template<typename T>
void expect_calculated(
    const std::string &op,
    const std::vector<T> &left,
    const std::vector<T> &right,
    const double left_factor,
    const double right_factor,
    const std::vector<T> &expected,
    const bool overflows
) {
    Wat w;
    w.forward("unit_series_" + op, "calculate", {"i32", "i32", "f64", "f64"}, "i32");
    Fixture f(w.str());
    const auto a = static_cast<int32_t>(f.state->store(x::telem::Series(left)));
    const auto b = static_cast<int32_t>(f.state->store(x::telem::Series(right)));
    const auto result = f.call(
        "calculate",
        {wasmtime::Val(a),
         wasmtime::Val(b),
         wasmtime::Val(left_factor),
         wasmtime::Val(right_factor)}
    );
    EXPECT_EQ(f.state->get(result[0].i32())->values<T>(), expected) << op;
    EXPECT_EQ(f.state->take_unit_overflow(), overflows) << op;
}

/// @brief it should stop a result of two units at the bounds of each integer type.
TEST(SeriesModule, CalculationStopsAtTheBounds) {
    expect_calculated<int8_t>(
        "add_i8",
        {3, -3, 1},
        {1, 1, 1},
        60,
        1,
        {127, -128, 61},
        true
    );
    expect_calculated<int16_t>("sub_i16", {1}, {10}, 1, 6000, {INT16_MIN}, true);
    expect_calculated<int32_t>(
        "mul_i32",
        {INT32_MAX, 2},
        {INT32_MAX, -3},
        1e9,
        1,
        {INT32_MAX, INT32_MIN},
        true
    );
    expect_calculated<int64_t>(
        "add_i64",
        {0},
        {9223372036854776},
        1,
        1000,
        {INT64_MAX},
        true
    );
    expect_calculated<int64_t>(
        "sub_i64",
        {0, 0},
        {1, 0},
        1,
        1e21,
        {INT64_MIN, 0},
        true
    );
    expect_calculated<uint8_t>("sub_u8", {1, 100}, {1, 1}, 1, 60, {0, 40}, true);
    expect_calculated<uint16_t>("add_u16", {100}, {0}, 1000, 1, {UINT16_MAX}, true);
    expect_calculated<uint32_t>("add_u32", {5}, {0}, 1e9, 1, {UINT32_MAX}, true);
    expect_calculated<uint64_t>(
        "sub_u64",
        {18446744073709551000U},
        {18446744073709552U},
        1,
        1000,
        {0},
        true
    );
    expect_calculated<uint64_t>(
        "add_u64",
        {UINT64_MAX},
        {1},
        1,
        1000,
        {UINT64_MAX},
        true
    );
}

/// @brief it should give the exact result when it fits, also when an operand does not.
TEST(SeriesModule, CalculationThatFits) {
    expect_calculated<int8_t>("add_i8", {-100}, {3}, 1, 60, {80}, false);
    expect_calculated<int64_t>(
        "add_i64",
        {-1000},
        {9223372036854776},
        1,
        1000,
        {9223372036854775000},
        false
    );
    expect_calculated<int64_t>("add_i64", {}, {}, 60, 1, {}, false);
}

/// @brief it should truncate an operand by a factor that is not whole, and stop a
/// result that does not fit.
TEST(SeriesModule, CalculationByAFactorThatIsNotWhole) {
    expect_calculated<int64_t>(
        "add_i64",
        {5, -5, INT64_MAX},
        {1, 1, 1},
        6894.757293168,
        1,
        {34474, -34472, INT64_MAX},
        true
    );
    expect_calculated<int64_t>(
        "sub_i64",
        {0},
        {INT64_MAX},
        1,
        6894.757293168,
        {INT64_MIN},
        true
    );
}

/// @brief it should calculate with a scalar on each side of a series.
TEST(SeriesModule, CalculationWithAScalar) {
    Wat w;
    w.forward("unit_element_sub_i8", "sub", {"i32", "i64", "f64", "f64"}, "i32");
    w.forward("unit_element_rsub_i8", "rsub", {"i64", "i32", "f64", "f64"}, "i32");
    Fixture f(w.str());
    const wasmtime::Val minutes(
        static_cast<int32_t>(
            f.state->store(x::telem::Series(std::vector<int8_t>{1, 3}))
        )
    );
    const wasmtime::Val scalar(int64_t{-10});
    const wasmtime::Val one(1.0);
    const wasmtime::Val sixty(60.0);
    const auto left = f.call("sub", {minutes, scalar, sixty, one})[0].i32();
    EXPECT_EQ(f.state->get(left)->values<int8_t>(), (std::vector<int8_t>{70, 127}));
    const auto right = f.call("rsub", {scalar, minutes, one, sixty})[0].i32();
    EXPECT_EQ(f.state->get(right)->values<int8_t>(), (std::vector<int8_t>{-70, -128}));
}

/// @brief it should trap for two series that differ in length.
TEST(SeriesModule, CalculationLengthMismatch) {
    Wat w;
    w.forward("unit_series_add_i8", "add", {"i32", "i32", "f64", "f64"}, "i32");
    Fixture f(w.str());
    const auto a = static_cast<int32_t>(
        f.state->store(x::telem::Series(std::vector<int8_t>{1, 2}))
    );
    const auto b = static_cast<int32_t>(
        f.state->store(x::telem::Series(std::vector<int8_t>{1}))
    );
    const std::vector<wasmtime::Val> args{
        wasmtime::Val(a),
        wasmtime::Val(b),
        wasmtime::Val(60.0),
        wasmtime::Val(1.0)
    };
    expect_failure(
        f.get("add").call(f.store, args),
        "arc panic: series length mismatch in addition"
    );
}

/// @brief it should return handle 0 for a missing series.
TEST(SeriesModule, CalculationNullHandle) {
    Wat w;
    w.forward("unit_series_add_i8", "add", {"i32", "i32", "f64", "f64"}, "i32");
    w.forward("unit_element_add_i8", "element", {"i32", "i64", "f64", "f64"}, "i32");
    w.forward("unit_element_radd_i8", "reversed", {"i64", "i32", "f64", "f64"}, "i32");
    Fixture f(w.str());
    const wasmtime::Val missing(int32_t{999});
    const wasmtime::Val scalar(int64_t{1});
    const wasmtime::Val factor(1.0);
    EXPECT_EQ(f.call("add", {missing, missing, factor, factor})[0].i32(), 0);
    EXPECT_EQ(f.call("element", {missing, scalar, factor, factor})[0].i32(), 0);
    EXPECT_EQ(f.call("reversed", {scalar, missing, factor, factor})[0].i32(), 0);
}

/// @brief orders left against the series right, and returns the i8 result.
template<typename T>
std::vector<int8_t> order(
    const std::string &suffix,
    const std::vector<T> &left,
    const std::vector<T> &right,
    const double left_factor,
    const double right_factor
) {
    Wat w;
    w.forward("order_" + suffix, "order", {"i32", "i32", "f64", "f64"}, "i32");
    Fixture f(w.str());
    const auto a = static_cast<int32_t>(f.state->store(x::telem::Series(left)));
    const auto b = static_cast<int32_t>(f.state->store(x::telem::Series(right)));
    const auto result = f.call(
        "order",
        {wasmtime::Val(a),
         wasmtime::Val(b),
         wasmtime::Val(left_factor),
         wasmtime::Val(right_factor)}
    );
    return f.state->get(result[0].i32())->values<int8_t>();
}

/// @brief orders left against the scalar right, and returns the i8 result.
template<typename T>
std::vector<int8_t> order_scalar(
    const std::string &suffix,
    const std::vector<T> &left,
    const T right,
    const double left_factor,
    const double right_factor
) {
    constexpr bool WIDE = sizeof(T) == sizeof(int64_t);
    Wat w;
    w.forward(
        "order_scalar_" + suffix,
        "order",
        {"i32", WIDE ? "i64" : "i32", "f64", "f64"},
        "i32"
    );
    Fixture f(w.str());
    const auto a = static_cast<int32_t>(f.state->store(x::telem::Series(left)));
    const auto scalar = WIDE ? wasmtime::Val(static_cast<int64_t>(right))
                             : wasmtime::Val(static_cast<int32_t>(right));
    const auto result = f.call(
        "order",
        {wasmtime::Val(a),
         scalar,
         wasmtime::Val(left_factor),
         wasmtime::Val(right_factor)}
    );
    return f.state->get(result[0].i32())->values<int8_t>();
}

/// @brief it should give one order for a value on each side, in a series and as a
/// scalar.
template<typename T>
void expect_order(
    const std::string &suffix,
    const T larger,
    const double factor,
    const T smaller,
    const int8_t expected
) {
    const std::vector<int8_t> forward{expected};
    const std::vector<int8_t> mirrored{static_cast<int8_t>(-expected)};
    const std::vector<T> a{larger};
    const std::vector<T> b{smaller};
    EXPECT_EQ(order<T>(suffix, a, b, factor, 1), forward) << suffix;
    EXPECT_EQ(order<T>(suffix, b, a, 1, factor), mirrored) << suffix;
    EXPECT_EQ(order_scalar<T>(suffix, a, smaller, factor, 1), forward) << suffix;
    EXPECT_EQ(order_scalar<T>(suffix, b, larger, 1, factor), mirrored) << suffix;
}

/// @brief it should order a value that a whole factor takes past its type.
TEST(SeriesModule, OrderByWholeFactor) {
    expect_order<int8_t>("i8", 3, 60, 100, 1);
    expect_order<int8_t>("i8", -3, 60, -100, -1);
    expect_order<int8_t>("i8", 2, 60, 120, 0);
    expect_order<int8_t>("i8", -1, 128, -128, 0);
    expect_order<int8_t>("i8", 0, 1e9, -1, 1);
    expect_order<uint8_t>("u8", 5, 60, 44, 1);
    expect_order<uint8_t>("u8", 0, 1e21, 0, 0);
    expect_order<int16_t>("i16", 10, 60000, 1000, 1);
    expect_order<uint16_t>("u16", 3, 60000, 50000, 1);
    expect_order<int32_t>("i32", 2000000000, 1e21, 1, 1);
    expect_order<uint32_t>("u32", 3, 6e10, 3906340864, 1);
    expect_order<int64_t>("i64", INT64_MAX, 1000, -1000, 1);
    expect_order<int64_t>("i64", INT64_MIN, 1000, 0, -1);
    expect_order<int64_t>("i64", 9223372036854775, 1000, 9223372036854775001, -1);
    expect_order<int64_t>("i64", 1, 1e21, INT64_MAX, 1);
    expect_order<uint64_t>("u64", 18446744073709552, 1000, 384, 1);
    expect_order<uint64_t>("u64", 1, 1e19, 10000000000000000000U, 0);
}

/// @brief it should truncate a product toward zero for a factor that is not whole.
TEST(SeriesModule, OrderByFactorThatIsNotWhole) {
    expect_order<int8_t>("i8", 100, 6.9, 100, 1);
    expect_order<int8_t>("i8", -100, 6.9, -100, -1);
    expect_order<int8_t>("i8", -3, 1.5, -4, 0);
    expect_order<uint8_t>("u8", 100, 6.9, 178, 1);
    expect_order<int16_t>("i16", 5, 6894.8, -31062, 1);
    expect_order<uint16_t>("u16", 10, 6894.8, 3412, 1);
    expect_order<int32_t>("i32", 3, 1e9 + 0.5, -1294967295, 1);
    expect_order<uint32_t>("u32", 5, 1e9 + 0.5, 705032706, 1);
    expect_order<int64_t>("i64", INT64_MAX, 6894.8, INT64_MAX, 1);
    expect_order<int64_t>("i64", INT64_MIN, 6894.8, INT64_MIN, -1);
    expect_order<uint64_t>("u64", UINT64_MAX, 6894.8, UINT64_MAX, 1);
}

/// @brief it should order each sample of a series, and none of an empty one.
TEST(SeriesModule, OrderEachSample) {
    const std::vector<int8_t> each{-1, 0, 1};
    EXPECT_EQ(order<int8_t>("i8", {1, 2, 3}, {61, 120, 127}, 60, 1), each);
    EXPECT_EQ(order_scalar<int8_t>("i8", {1, 2, 3}, 120, 60, 1), each);
    EXPECT_TRUE(order<int8_t>("i8", {}, {}, 60, 1).empty());
    EXPECT_TRUE(order_scalar<int8_t>("i8", {}, 1, 60, 1).empty());
}

/// @brief it should trap for two series that differ in length.
TEST(SeriesModule, OrderLengthMismatch) {
    Wat w;
    w.forward("order_i8", "order", {"i32", "i32", "f64", "f64"}, "i32");
    Fixture f(w.str());
    const auto a = static_cast<int32_t>(
        f.state->store(x::telem::Series(std::vector<int8_t>{1, 2}))
    );
    const auto b = static_cast<int32_t>(
        f.state->store(x::telem::Series(std::vector<int8_t>{1}))
    );
    const std::vector<wasmtime::Val> args{
        wasmtime::Val(a),
        wasmtime::Val(b),
        wasmtime::Val(60.0),
        wasmtime::Val(1.0)
    };
    expect_failure(
        f.get("order").call(f.store, args),
        "arc panic: series length mismatch in comparison"
    );
}

/// @brief it should return handle 0 for a missing series.
TEST(SeriesModule, OrderAndWidenNullHandle) {
    Wat w;
    w.forward("order_i8", "order", {"i32", "i32", "f64", "f64"}, "i32");
    w.forward("order_scalar_i8", "order_scalar", {"i32", "i32", "f64", "f64"}, "i32");
    w.forward("widen_i8", "widen", {"i32"}, "i32");
    Fixture f(w.str());
    const wasmtime::Val missing(int32_t{999});
    const wasmtime::Val factor(1.0);
    EXPECT_EQ(f.call("order", {missing, missing, factor, factor})[0].i32(), 0);
    EXPECT_EQ(f.call("order_scalar", {missing, missing, factor, factor})[0].i32(), 0);
    EXPECT_EQ(f.call("widen", {missing})[0].i32(), 0);
}

/// @brief it should keep each sample in i64, and wrap an i64 that the type cannot hold.
template<typename T>
void expect_widened(
    const std::string &suffix,
    const std::vector<T> &samples,
    const std::vector<int64_t> &widened,
    const std::vector<int64_t> &wide,
    const std::vector<T> &narrowed
) {
    Wat w;
    w.forward("widen_" + suffix, "widen", {"i32"}, "i32");
    w.forward("narrow_" + suffix, "narrow", {"i32"}, "i32");
    Fixture f(w.str());
    const auto convert = [&](const std::string &name, const x::telem::Series &s) {
        const auto h = static_cast<int32_t>(f.state->store(s.deep_copy()));
        const auto result = f.call(name, {wasmtime::Val(h)});
        return f.state->get(result[0].i32())->deep_copy();
    };
    const x::telem::Series up = convert("widen", x::telem::Series(samples));
    EXPECT_EQ(up.data_type(), x::telem::INT64_T);
    EXPECT_EQ(up.values<int64_t>(), widened) << suffix;
    const x::telem::Series down = convert("narrow", x::telem::Series(wide));
    EXPECT_EQ(down.data_type(), x::telem::DataType::infer<T>());
    EXPECT_EQ(down.values<T>(), narrowed) << suffix;
}

/// @brief it should widen each integer type to i64 and narrow it back with a wrap.
TEST(SeriesModule, WidenAndNarrow) {
    expect_widened<int8_t>("i8", {-128, 127}, {-128, 127}, {180, -180}, {-76, 76});
    expect_widened<int16_t>("i16", {-32768}, {-32768}, {40000}, {-25536});
    expect_widened<int32_t>(
        "i32",
        {INT32_MIN},
        {INT32_MIN},
        {6000000000},
        {1705032704}
    );
    expect_widened<uint8_t>("u8", {255}, {255}, {300, -1}, {44, 255});
    expect_widened<uint16_t>("u16", {65535}, {65535}, {70000}, {4464});
    expect_widened<uint32_t>("u32", {UINT32_MAX}, {4294967295}, {-1}, {UINT32_MAX});
}

const std::string_view MISC_WAT = R"wat(
(module
  (import "series" "create_empty_u8" (func $create_empty_u8 (param i32) (result i32)))
  (import "series" "set_element_u8" (func $set_element_u8 (param i32 i32 i32) (result i32)))
  (import "series" "index_u8" (func $index_u8 (param i32 i32) (result i32)))
  (import "series" "create_empty_bool" (func $create_empty_bool (param i32) (result i32)))
  (import "series" "set_element_bool" (func $set_element_bool (param i32 i32 i32) (result i32)))
  (import "series" "index_bool" (func $index_bool (param i32 i32) (result i32)))
  (import "series" "not" (func $not (param i32) (result i32)))
  (import "series" "len" (func $len (param i32) (result i64)))
  (import "series" "slice" (func $slice (param i32 i32 i32) (result i32)))
  (import "series" "index_from_i64" (func $index_from_i64 (param i64) (result i32)))
  (import "series" "index_from_u64" (func $index_from_u64 (param i64) (result i32)))
  (import "series" "create_empty_i32" (func $create_empty_i32 (param i32) (result i32)))
  (import "series" "set_element_i32" (func $set_element_i32 (param i32 i32 i32) (result i32)))
  (import "series" "index_i32" (func $index_i32 (param i32 i32) (result i32)))

  (func (export "create_empty_u8") (param i32) (result i32)
    (call $create_empty_u8 (local.get 0)))
  (func (export "set_element_u8") (param i32 i32 i32) (result i32)
    (call $set_element_u8 (local.get 0) (local.get 1) (local.get 2)))
  (func (export "index_u8") (param i32 i32) (result i32)
    (call $index_u8 (local.get 0) (local.get 1)))
  (func (export "create_empty_bool") (param i32) (result i32)
    (call $create_empty_bool (local.get 0)))
  (func (export "set_element_bool") (param i32 i32 i32) (result i32)
    (call $set_element_bool (local.get 0) (local.get 1) (local.get 2)))
  (func (export "index_bool") (param i32 i32) (result i32)
    (call $index_bool (local.get 0) (local.get 1)))
  (func (export "not") (param i32) (result i32)
    (call $not (local.get 0)))
  (func (export "len") (param i32) (result i64)
    (call $len (local.get 0)))
  (func (export "slice") (param i32 i32 i32) (result i32)
    (call $slice (local.get 0) (local.get 1) (local.get 2)))
  (func (export "index_from_i64") (param i64) (result i32)
    (call $index_from_i64 (local.get 0)))
  (func (export "index_from_u64") (param i64) (result i32)
    (call $index_from_u64 (local.get 0)))
  (func (export "create_empty_i32") (param i32) (result i32)
    (call $create_empty_i32 (local.get 0)))
  (func (export "set_element_i32") (param i32 i32 i32) (result i32)
    (call $set_element_i32 (local.get 0) (local.get 1) (local.get 2)))
  (func (export "index_i32") (param i32 i32) (result i32)
    (call $index_i32 (local.get 0) (local.get 1)))
)
)wat";

int32_t make_bool_series(Fixture &f, const std::vector<int32_t> &values) {
    auto h_r = f.call(
        "create_empty_bool",
        {wasmtime::Val(static_cast<int32_t>(values.size()))}
    );
    auto h = h_r[0].i32();
    for (size_t i = 0; i < values.size(); i++)
        (void) f.call(
            "set_element_bool",
            {wasmtime::Val(h),
             wasmtime::Val(static_cast<int32_t>(i)),
             wasmtime::Val(values[i])}
        );
    return h;
}

int32_t index_bool(Fixture &f, int32_t handle, int32_t index) {
    return f.call("index_bool", {wasmtime::Val(handle), wasmtime::Val(index)})[0].i32();
}

TEST(SeriesModule, NotBoolInvertsBooleanSeries) {
    Fixture f{std::string(MISC_WAT)};
    auto h = make_bool_series(f, {1, 0});
    auto result = f.call("not", {wasmtime::Val(h)});
    auto rh = result[0].i32();
    EXPECT_GT(rh, 0);
    EXPECT_EQ(f.state->get(rh)->data_type(), x::telem::BOOLEAN_T);
    EXPECT_EQ(index_bool(f, rh, 0), 0);
    EXPECT_EQ(index_bool(f, rh, 1), 1);
}

TEST(SeriesModule, NotBoolNullHandleReturnsZero) {
    Fixture f{std::string(MISC_WAT)};
    auto result = f.call("not", {wasmtime::Val(int32_t{999})});
    EXPECT_EQ(result[0].i32(), 0);
}

TEST(SeriesModule, SetElementBoolNormalizesNonzero) {
    Fixture f{std::string(MISC_WAT)};
    auto h = make_bool_series(f, {0});
    (void) f.call(
        "set_element_bool",
        {wasmtime::Val(h), wasmtime::Val(int32_t{0}), wasmtime::Val(int32_t{42})}
    );
    EXPECT_EQ(index_bool(f, h, 0), 1);
}

const std::string_view BOOL_OPS_WAT = R"wat(
(module
  (import "series" "create_empty_bool" (func $create_empty_bool (param i32) (result i32)))
  (import "series" "set_element_bool" (func $set_element_bool (param i32 i32 i32) (result i32)))
  (import "series" "index_bool" (func $index_bool (param i32 i32) (result i32)))
  (import "series" "and" (func $and (param i32 i32) (result i32)))
  (import "series" "or" (func $or (param i32 i32) (result i32)))
  (import "series" "and_scalar" (func $and_scalar (param i32 i32) (result i32)))
  (import "series" "or_scalar" (func $or_scalar (param i32 i32) (result i32)))

  (func (export "create_empty_bool") (param i32) (result i32)
    (call $create_empty_bool (local.get 0)))
  (func (export "set_element_bool") (param i32 i32 i32) (result i32)
    (call $set_element_bool (local.get 0) (local.get 1) (local.get 2)))
  (func (export "index_bool") (param i32 i32) (result i32)
    (call $index_bool (local.get 0) (local.get 1)))
  (func (export "and") (param i32 i32) (result i32)
    (call $and (local.get 0) (local.get 1)))
  (func (export "or") (param i32 i32) (result i32)
    (call $or (local.get 0) (local.get 1)))
  (func (export "and_scalar") (param i32 i32) (result i32)
    (call $and_scalar (local.get 0) (local.get 1)))
  (func (export "or_scalar") (param i32 i32) (result i32)
    (call $or_scalar (local.get 0) (local.get 1)))
)
)wat";

TEST(SeriesModule, AndBoolTruthTable) {
    Fixture f{std::string(BOOL_OPS_WAT)};
    auto ha = make_bool_series(f, {1, 1, 0, 0});
    auto hb = make_bool_series(f, {1, 0, 1, 0});
    auto result = f.call("and", {wasmtime::Val(ha), wasmtime::Val(hb)});
    auto rh = result[0].i32();
    EXPECT_GT(rh, 0);
    EXPECT_EQ(f.state->get(rh)->data_type(), x::telem::BOOLEAN_T);
    EXPECT_EQ(f.state->get(rh)->size(), 4);
    EXPECT_EQ(index_bool(f, rh, 0), 1);
    EXPECT_EQ(index_bool(f, rh, 1), 0);
    EXPECT_EQ(index_bool(f, rh, 2), 0);
    EXPECT_EQ(index_bool(f, rh, 3), 0);
}

TEST(SeriesModule, OrBoolTruthTable) {
    Fixture f{std::string(BOOL_OPS_WAT)};
    auto ha = make_bool_series(f, {1, 1, 0, 0});
    auto hb = make_bool_series(f, {1, 0, 1, 0});
    auto result = f.call("or", {wasmtime::Val(ha), wasmtime::Val(hb)});
    auto rh = result[0].i32();
    EXPECT_GT(rh, 0);
    EXPECT_EQ(f.state->get(rh)->data_type(), x::telem::BOOLEAN_T);
    EXPECT_EQ(index_bool(f, rh, 0), 1);
    EXPECT_EQ(index_bool(f, rh, 1), 1);
    EXPECT_EQ(index_bool(f, rh, 2), 1);
    EXPECT_EQ(index_bool(f, rh, 3), 0);
}

/// @brief it should trap for a logical and of two series of different lengths.
TEST(SeriesModule, AndBoolLengthMismatchTraps) {
    Fixture f{std::string(BOOL_OPS_WAT)};
    auto ha = make_bool_series(f, {1, 1, 1, 1, 1});
    auto hb = make_bool_series(f, {1, 0});
    expect_failure(
        f.get("and").call(f.store, {wasmtime::Val(ha), wasmtime::Val(hb)}),
        "arc panic: series length mismatch in logical operation"
    );
}

/// @brief it should trap for a logical or of two series of different lengths.
TEST(SeriesModule, OrBoolLengthMismatchTraps) {
    Fixture f{std::string(BOOL_OPS_WAT)};
    auto ha = make_bool_series(f, {1, 0});
    auto hb = make_bool_series(f, {0, 0, 0, 0, 0});
    expect_failure(
        f.get("or").call(f.store, {wasmtime::Val(ha), wasmtime::Val(hb)}),
        "arc panic: series length mismatch in logical operation"
    );
}

TEST(SeriesModule, AndScalarBoolTrueIsIdentity) {
    Fixture f{std::string(BOOL_OPS_WAT)};
    auto h = make_bool_series(f, {1, 0, 1});
    auto result = f.call("and_scalar", {wasmtime::Val(h), wasmtime::Val(int32_t{1})});
    auto rh = result[0].i32();
    EXPECT_EQ(f.state->get(rh)->data_type(), x::telem::BOOLEAN_T);
    EXPECT_EQ(f.state->get(rh)->size(), 3);
    EXPECT_EQ(index_bool(f, rh, 0), 1);
    EXPECT_EQ(index_bool(f, rh, 1), 0);
    EXPECT_EQ(index_bool(f, rh, 2), 1);
}

TEST(SeriesModule, AndScalarBoolFalseZeroes) {
    Fixture f{std::string(BOOL_OPS_WAT)};
    auto h = make_bool_series(f, {1, 0, 1});
    auto result = f.call("and_scalar", {wasmtime::Val(h), wasmtime::Val(int32_t{0})});
    auto rh = result[0].i32();
    EXPECT_EQ(index_bool(f, rh, 0), 0);
    EXPECT_EQ(index_bool(f, rh, 1), 0);
    EXPECT_EQ(index_bool(f, rh, 2), 0);
}

TEST(SeriesModule, OrScalarBoolTrueFills) {
    Fixture f{std::string(BOOL_OPS_WAT)};
    auto h = make_bool_series(f, {1, 0, 1});
    auto result = f.call("or_scalar", {wasmtime::Val(h), wasmtime::Val(int32_t{1})});
    auto rh = result[0].i32();
    EXPECT_EQ(index_bool(f, rh, 0), 1);
    EXPECT_EQ(index_bool(f, rh, 1), 1);
    EXPECT_EQ(index_bool(f, rh, 2), 1);
}

TEST(SeriesModule, OrScalarBoolFalseIsIdentity) {
    Fixture f{std::string(BOOL_OPS_WAT)};
    auto h = make_bool_series(f, {1, 0, 1});
    auto result = f.get("or_scalar")
                      .call(f.store, {wasmtime::Val(h), wasmtime::Val(int32_t{0})})
                      .unwrap();
    auto rh = result[0].i32();
    EXPECT_EQ(f.state->get(rh)->data_type(), x::telem::BOOLEAN_T);
    EXPECT_EQ(index_bool(f, rh, 0), 1);
    EXPECT_EQ(index_bool(f, rh, 1), 0);
    EXPECT_EQ(index_bool(f, rh, 2), 1);
}

TEST(SeriesModule, AndBoolNullHandleReturnsZero) {
    Fixture f{std::string(BOOL_OPS_WAT)};
    auto result = f.get("and")
                      .call(
                          f.store,
                          {wasmtime::Val(int32_t{999}), wasmtime::Val(int32_t{998})}
                      )
                      .unwrap();
    EXPECT_EQ(result[0].i32(), 0);
}

TEST(SeriesModule, OrBoolNullHandleReturnsZero) {
    Fixture f{std::string(BOOL_OPS_WAT)};
    auto result = f.get("or")
                      .call(
                          f.store,
                          {wasmtime::Val(int32_t{999}), wasmtime::Val(int32_t{998})}
                      )
                      .unwrap();
    EXPECT_EQ(result[0].i32(), 0);
}

TEST(SeriesModule, AndScalarBoolNullHandleReturnsZero) {
    Fixture f{std::string(BOOL_OPS_WAT)};
    auto result = f.get("and_scalar")
                      .call(
                          f.store,
                          {wasmtime::Val(int32_t{999}), wasmtime::Val(int32_t{1})}
                      )
                      .unwrap();
    EXPECT_EQ(result[0].i32(), 0);
}

TEST(SeriesModule, OrScalarBoolNullHandleReturnsZero) {
    Fixture f{std::string(BOOL_OPS_WAT)};
    auto result = f.get("or_scalar")
                      .call(
                          f.store,
                          {wasmtime::Val(int32_t{999}), wasmtime::Val(int32_t{1})}
                      )
                      .unwrap();
    EXPECT_EQ(result[0].i32(), 0);
}

const std::string_view BOOL_EQUALITY_WAT = R"wat(
(module
  (import "series" "create_empty_bool" (func $create_empty_bool (param i32) (result i32)))
  (import "series" "set_element_bool" (func $set_element_bool (param i32 i32 i32) (result i32)))
  (import "series" "index_bool" (func $index_bool (param i32 i32) (result i32)))
  (import "series" "compare_eq_bool" (func $eq (param i32 i32) (result i32)))
  (import "series" "compare_ne_bool" (func $ne (param i32 i32) (result i32)))
  (import "series" "compare_eq_scalar_bool" (func $eq_scalar (param i32 i32) (result i32)))
  (import "series" "compare_ne_scalar_bool" (func $ne_scalar (param i32 i32) (result i32)))

  (func (export "create_empty_bool") (param i32) (result i32)
    (call $create_empty_bool (local.get 0)))
  (func (export "set_element_bool") (param i32 i32 i32) (result i32)
    (call $set_element_bool (local.get 0) (local.get 1) (local.get 2)))
  (func (export "index_bool") (param i32 i32) (result i32)
    (call $index_bool (local.get 0) (local.get 1)))
  (func (export "compare_eq_bool") (param i32 i32) (result i32)
    (call $eq (local.get 0) (local.get 1)))
  (func (export "compare_ne_bool") (param i32 i32) (result i32)
    (call $ne (local.get 0) (local.get 1)))
  (func (export "compare_eq_scalar_bool") (param i32 i32) (result i32)
    (call $eq_scalar (local.get 0) (local.get 1)))
  (func (export "compare_ne_scalar_bool") (param i32 i32) (result i32)
    (call $ne_scalar (local.get 0) (local.get 1)))
)
)wat";

/// @brief checks that the handle holds a bool series equal to expected.
void expect_bool_series(
    Fixture &f,
    const int32_t handle,
    const std::vector<int32_t> &expected
) {
    ASSERT_GT(handle, 0);
    EXPECT_EQ(f.state->get(handle)->data_type(), x::telem::BOOLEAN_T);
    ASSERT_EQ(f.state->get(handle)->size(), expected.size());
    for (size_t i = 0; i < expected.size(); i++)
        EXPECT_EQ(index_bool(f, handle, static_cast<int32_t>(i)), expected[i]);
}

/// @brief it should compare two bool series element by element for equality.
TEST(SeriesModule, CompareEqBool) {
    Fixture f{std::string(BOOL_EQUALITY_WAT)};
    auto ha = make_bool_series(f, {0, 0, 1, 1});
    auto hb = make_bool_series(f, {0, 1, 0, 1});
    auto result = f.get("compare_eq_bool")
                      .call(f.store, {wasmtime::Val(ha), wasmtime::Val(hb)})
                      .unwrap();
    expect_bool_series(f, result[0].i32(), {1, 0, 0, 1});
}

/// @brief it should compare two bool series element by element for inequality.
TEST(SeriesModule, CompareNeBool) {
    Fixture f{std::string(BOOL_EQUALITY_WAT)};
    auto ha = make_bool_series(f, {0, 0, 1, 1});
    auto hb = make_bool_series(f, {0, 1, 0, 1});
    auto result = f.get("compare_ne_bool")
                      .call(f.store, {wasmtime::Val(ha), wasmtime::Val(hb)})
                      .unwrap();
    expect_bool_series(f, result[0].i32(), {0, 1, 1, 0});
}

/// @brief it should trap for an equality of two bool series of different lengths.
TEST(SeriesModule, CompareEqBoolLengthMismatchTraps) {
    Fixture f{std::string(BOOL_EQUALITY_WAT)};
    auto ha = make_bool_series(f, {1, 0, 1});
    auto hb = make_bool_series(f, {1, 0});
    expect_failure(
        f.get("compare_eq_bool").call(f.store, {wasmtime::Val(ha), wasmtime::Val(hb)}),
        "arc panic: series length mismatch in comparison"
    );
}

/// @brief it should compare each element of a bool series with a bool scalar.
TEST(SeriesModule, CompareScalarBool) {
    Fixture f{std::string(BOOL_EQUALITY_WAT)};
    auto h = make_bool_series(f, {0, 1});
    const auto call = [&](const std::string &fn, const int32_t scalar) {
        return f.get(fn)
            .call(f.store, {wasmtime::Val(h), wasmtime::Val(scalar)})
            .unwrap()[0]
            .i32();
    };
    expect_bool_series(f, call("compare_eq_scalar_bool", 1), {0, 1});
    expect_bool_series(f, call("compare_eq_scalar_bool", 0), {1, 0});
    expect_bool_series(f, call("compare_eq_scalar_bool", 42), {0, 1});
    expect_bool_series(f, call("compare_ne_scalar_bool", 1), {1, 0});
    expect_bool_series(f, call("compare_ne_scalar_bool", 0), {0, 1});
}

/// @brief it should return 0 for a bool equality on a handle that does not exist.
TEST(SeriesModule, CompareBoolNullHandleReturnsZero) {
    Fixture f{std::string(BOOL_EQUALITY_WAT)};
    for (const auto *fn:
         {"compare_eq_bool",
          "compare_ne_bool",
          "compare_eq_scalar_bool",
          "compare_ne_scalar_bool"}) {
        auto result = f.get(fn)
                          .call(
                              f.store,
                              {wasmtime::Val(int32_t{999}), wasmtime::Val(int32_t{998})}
                          )
                          .unwrap();
        EXPECT_EQ(result[0].i32(), 0) << fn;
    }
}

TEST(SeriesModule, LenReturnsSeriesLength) {
    Fixture f{std::string(MISC_WAT)};
    auto h_r = f.get("create_empty_u8")
                   .call(f.store, {wasmtime::Val(int32_t{5})})
                   .unwrap();
    auto h = h_r[0].i32();
    auto result = f.get("len").call(f.store, {wasmtime::Val(h)}).unwrap();
    EXPECT_EQ(result[0].i64(), 5);
}

TEST(SeriesModule, LenNullHandleReturnsZero) {
    Fixture f{std::string(MISC_WAT)};
    auto result = f.get("len").call(f.store, {wasmtime::Val(int32_t{999})}).unwrap();
    EXPECT_EQ(result[0].i64(), 0);
}

/// @brief it should return an index that fits in an i32.
TEST(SeriesModule, IndexFromReturnsIndexInRange) {
    Fixture f{std::string(MISC_WAT)};
    for (const int64_t index:
         {int64_t{0}, int64_t{-1}, int64_t{INT32_MAX}, int64_t{INT32_MIN}}) {
        auto result = f.get("index_from_i64")
                          .call(f.store, {wasmtime::Val(index)})
                          .unwrap();
        EXPECT_EQ(result[0].i32(), static_cast<int32_t>(index));
    }
    auto result = f.get("index_from_u64")
                      .call(f.store, {wasmtime::Val(int64_t{INT32_MAX})})
                      .unwrap();
    EXPECT_EQ(result[0].i32(), INT32_MAX);
}

/// @brief it should trap for an i64 index that does not fit in an i32.
TEST(SeriesModule, IndexFromI64OutOfRangeTraps) {
    Fixture f{std::string(MISC_WAT)};
    for (const int64_t index: {int64_t{INT32_MAX} + 1, int64_t{INT32_MIN} - 1})
        expect_failure(
            f.get("index_from_i64").call(f.store, {wasmtime::Val(index)}),
            "index " + std::to_string(index) + " out of bounds for an i32 series index"
        );
}

/// @brief it should read a u64 index as unsigned and trap when it does not fit.
TEST(SeriesModule, IndexFromU64OutOfRangeTraps) {
    Fixture f{std::string(MISC_WAT)};
    expect_failure(
        f.get("index_from_u64").call(f.store, {wasmtime::Val(int64_t{-1})}),
        "index 18446744073709551615 out of bounds for an i32 series index"
    );
    expect_failure(
        f.get("index_from_u64").call(f.store, {wasmtime::Val(int64_t{INT32_MAX} + 1)}),
        "index 2147483648 out of bounds for an i32 series index"
    );
}

/// @brief it should trap for arithmetic on two series of different lengths.
TEST(SeriesModule, SeriesOpLengthMismatchTraps) {
    Fixture f(build_series_ops_wat("i32"));
    auto ha_r = f.get("create_empty")
                    .call(f.store, {wasmtime::Val(int32_t{2})})
                    .unwrap();
    auto hb_r = f.get("create_empty")
                    .call(f.store, {wasmtime::Val(int32_t{3})})
                    .unwrap();
    const std::vector<std::pair<std::string, std::string>> ops = {
        {"series_add", "addition"},
        {"series_sub", "subtraction"},
        {"series_mul", "multiplication"},
        {"series_div", "division"},
        {"series_mod", "modulo"},
    };
    for (const auto &[name, op]: ops)
        expect_failure(
            f.get(name).call(
                f.store,
                {wasmtime::Val(ha_r[0].i32()), wasmtime::Val(hb_r[0].i32())}
            ),
            "arc panic: series length mismatch in " + op
        );
}

/// @brief it should trap for a comparison of two series of different lengths.
TEST(SeriesModule, CompareLengthMismatchTraps) {
    Fixture f(build_compare_wat("i32"));
    auto ha_r = f.get("create_empty")
                    .call(f.store, {wasmtime::Val(int32_t{2})})
                    .unwrap();
    auto hb_r = f.get("create_empty")
                    .call(f.store, {wasmtime::Val(int32_t{3})})
                    .unwrap();
    for (const std::string name:
         {"compare_gt",
          "compare_lt",
          "compare_ge",
          "compare_le",
          "compare_eq",
          "compare_ne"})
        expect_failure(
            f.get(name).call(
                f.store,
                {wasmtime::Val(ha_r[0].i32()), wasmtime::Val(hb_r[0].i32())}
            ),
            "arc panic: series length mismatch in comparison"
        );
}

/// @brief returns the handle of a new series of 10, 20, 30, 40.
int32_t create_four(Fixture &f) {
    auto h_r = f.get("create_empty_i32")
                   .call(f.store, {wasmtime::Val(int32_t{4})})
                   .unwrap();
    auto h = h_r[0].i32();
    for (int32_t i = 0; i < 4; i++) {
        (void) f.get("set_element_i32")
            .call(
                f.store,
                {wasmtime::Val(h),
                 wasmtime::Val(i),
                 wasmtime::Val(int32_t{(i + 1) * 10})}
            )
            .unwrap();
    }
    return h;
}

/// @brief returns the handle of the slice of the series h from start to end.
int32_t slice(Fixture &f, const int32_t h, const int32_t start, const int32_t end) {
    return f.get("slice")
        .call(f.store, {wasmtime::Val(h), wasmtime::Val(start), wasmtime::Val(end)})
        .unwrap()[0]
        .i32();
}

TEST(SeriesModule, SliceExtractsSubrange) {
    Fixture f{std::string(MISC_WAT)};
    auto rh = slice(f, create_four(f), 1, 3);
    EXPECT_GT(rh, 0);
    auto *s = f.state->get(rh);
    ASSERT_NE(s, nullptr);
    EXPECT_EQ(s->size(), 2);
    auto v0 = f.get("index_i32")
                  .call(f.store, {wasmtime::Val(rh), wasmtime::Val(int32_t{0})})
                  .unwrap();
    auto v1 = f.get("index_i32")
                  .call(f.store, {wasmtime::Val(rh), wasmtime::Val(int32_t{1})})
                  .unwrap();
    EXPECT_EQ(v0[0].i32(), 20);
    EXPECT_EQ(v1[0].i32(), 30);
}

TEST(SeriesModule, SliceNullHandleReturnsZero) {
    Fixture f{std::string(MISC_WAT)};
    EXPECT_EQ(slice(f, 999, 0, 1), 0);
}

/// @brief slices a series of 10, 20, 30, 40 from start to end and returns the values of
/// the result.
std::vector<int32_t> slice_of_four(Fixture &f, const int32_t start, const int32_t end) {
    const auto *s = f.state->get(slice(f, create_four(f), start, end));
    if (s == nullptr) throw std::runtime_error("slice returned no series");
    std::vector<int32_t> values;
    values.reserve(s->size());
    for (size_t i = 0; i < s->size(); i++)
        values.push_back(s->at<int32_t>(static_cast<int>(i)));
    return values;
}

/// @brief it should stop a slice at the length for an open end or an end past it.
TEST(SeriesModule, SliceEndPastLengthStopsAtLength) {
    Fixture f{std::string(MISC_WAT)};
    EXPECT_EQ(slice_of_four(f, 2, INT32_MAX), (std::vector<int32_t>{30, 40}));
    EXPECT_EQ(slice_of_four(f, 2, 10), (std::vector<int32_t>{30, 40}));
}

/// @brief it should count a negative slice bound from the end.
TEST(SeriesModule, SliceNegativeBoundCountsFromTheEnd) {
    Fixture f{std::string(MISC_WAT)};
    EXPECT_EQ(slice_of_four(f, 0, -1), (std::vector<int32_t>{10, 20, 30}));
    EXPECT_EQ(slice_of_four(f, -2, INT32_MAX), (std::vector<int32_t>{30, 40}));
    EXPECT_EQ(slice_of_four(f, -3, -1), (std::vector<int32_t>{20, 30}));
}

/// @brief it should stop a negative slice bound before the series at the start.
TEST(SeriesModule, SliceNegativeBoundBeforeSeriesStopsAtStart) {
    Fixture f{std::string(MISC_WAT)};
    EXPECT_EQ(slice_of_four(f, -10, 2), (std::vector<int32_t>{10, 20}));
    EXPECT_TRUE(slice_of_four(f, 0, -10).empty());
}

/// @brief it should give an empty series when the start is past the length.
TEST(SeriesModule, SliceStartPastLengthGivesEmptySeries) {
    Fixture f{std::string(MISC_WAT)};
    EXPECT_TRUE(slice_of_four(f, 4, INT32_MAX).empty());
}

/// @brief it should give a slice its own data.
TEST(SeriesModule, SliceHasItsOwnData) {
    Fixture f{std::string(MISC_WAT)};
    const auto h = create_four(f);
    auto sliced = slice(f, h, 1, 3);
    (void) f.get("set_element_i32")
        .call(
            f.store,
            {wasmtime::Val(sliced),
             wasmtime::Val(int32_t{0}),
             wasmtime::Val(int32_t{9})}
        )
        .unwrap();
    (void) f.get("set_element_i32")
        .call(
            f.store,
            {wasmtime::Val(h), wasmtime::Val(int32_t{2}), wasmtime::Val(int32_t{7})}
        )
        .unwrap();
    EXPECT_EQ(f.state->get(h)->at<int32_t>(1), 20);
    EXPECT_EQ(f.state->get(sliced)->at<int32_t>(1), 30);
}

/// @brief it should return an empty series when the start is not before the end.
TEST(SeriesModule, SliceStartGEEndReturnsEmptySeries) {
    Fixture f{std::string(MISC_WAT)};
    auto h_r = f.get("create_empty_i32")
                   .call(f.store, {wasmtime::Val(int32_t{3})})
                   .unwrap();
    auto h = h_r[0].i32();
    auto result = f.get("slice")
                      .call(
                          f.store,
                          {wasmtime::Val(h),
                           wasmtime::Val(int32_t{2}),
                           wasmtime::Val(int32_t{1})}
                      )
                      .unwrap();
    const auto *s = f.state->get(result[0].i32());
    ASSERT_NE(s, nullptr);
    EXPECT_EQ(s->data_type(), x::telem::INT32_T);
    EXPECT_EQ(s->size(), 0);
}

/// @returns a module that forwards each operation of a str series.
std::string build_str_wat() {
    auto w = core_module("str");
    w.forward_each(
        {"series_add",
         "element_add",
         "element_radd",
         "compare_eq",
         "compare_ne",
         "compare_eq_scalar",
         "compare_ne_scalar"},
        "str",
        {"i32", "i32"}
    );
    w.forward("len", "len", {"i32"}, "i64");
    w.forward("slice", "slice", {"i32", "i32", "i32"}, "i32");
    return w.str();
}

struct StrFixture : Fixture {
    StrFixture(): Fixture(build_str_wat()) {}

    [[nodiscard]] int32_t store_strs(const std::vector<std::string> &samples) const {
        return static_cast<int32_t>(this->state->store(x::telem::Series(samples)));
    }

    [[nodiscard]] int32_t str(const std::string &value) const {
        return static_cast<int32_t>(this->strs->create(value));
    }

    /// @brief calls the exported function name with args and returns its handle.
    int32_t run(const std::string &name, const std::vector<int32_t> &args) {
        return this->call(name, std::vector<wasmtime::Val>(args.begin(), args.end()))[0]
            .i32();
    }

    wasmtime::TrapResult<std::vector<wasmtime::Val>>
    try_run(const std::string &name, const std::vector<int32_t> &args) {
        return this->get(name).call(
            this->store,
            std::vector<wasmtime::Val>(args.begin(), args.end())
        );
    }

    [[nodiscard]] std::vector<std::string> read(const int32_t handle) const {
        return this->state->get(static_cast<uint32_t>(handle))->strings();
    }

    [[nodiscard]] std::vector<uint8_t> read_mask(const int32_t handle) const {
        const auto *s = this->state->get(static_cast<uint32_t>(handle));
        EXPECT_EQ(s->data_type(), x::telem::BOOLEAN_T);
        return s->values<uint8_t>();
    }
};

using Strs = std::vector<std::string>;
using Mask = std::vector<uint8_t>;

constexpr int32_t UNKNOWN_HANDLE = 9999;

/// @brief it should create a str series of empty strings, with a handle of its own.
TEST(SeriesModule, CreateEmpty_str) {
    StrFixture f;
    const auto h = f.run("create_empty", {3});
    EXPECT_EQ(f.read(h), Strs({"", "", ""}));
    EXPECT_EQ(f.call("len", {wasmtime::Val(h)})[0].i64(), 3);
    const auto empty = f.run("create_empty", {0});
    EXPECT_NE(empty, h);
    EXPECT_TRUE(f.read(empty).empty());
}

/// @brief it should replace one sample of a str series.
TEST(SeriesModule, SetElement_str) {
    StrFixture f;
    const auto h = f.store_strs({"a", "bb", "ccc"});
    EXPECT_EQ(f.run("set_element", {h, 0, f.str("long")}), h);
    EXPECT_EQ(f.run("set_element", {h, -1, f.str("")}), h);
    EXPECT_EQ(f.read(h), Strs({"long", "bb", ""}));
}

/// @brief it should ignore a write with an unknown series or string.
TEST(SeriesModule, SetElementUnknownHandle_str) {
    StrFixture f;
    const auto h = f.store_strs({"a"});
    EXPECT_EQ(f.run("set_element", {h, 0, UNKNOWN_HANDLE}), h);
    EXPECT_EQ(f.read(h), Strs({"a"}));
    EXPECT_EQ(f.run("set_element", {UNKNOWN_HANDLE, 0, f.str("b")}), UNKNOWN_HANDLE);
}

/// @brief it should return a handle of a sample of a str series.
TEST(SeriesModule, Index_str) {
    StrFixture f;
    const auto h = f.store_strs({"a", "", "日本"});
    EXPECT_EQ(f.strs->get(f.run("index", {h, 0})), "a");
    EXPECT_EQ(f.run("index", {h, 1}), 0);
    EXPECT_EQ(f.strs->get(f.run("index", {h, -1})), "日本");
    EXPECT_EQ(f.run("index", {UNKNOWN_HANDLE, 0}), 0);
}

/// @brief it should trap for an index outside a str series.
TEST(SeriesModule, IndexOutOfBounds_str) {
    StrFixture f;
    const auto h = f.store_strs({"a", "b"});
    expect_failure(
        f.try_run("index", {h, 2}),
        "index 2 out of bounds for series of size 2"
    );
    expect_failure(
        f.try_run("set_element", {h, -3, f.str("c")}),
        "index -3 out of bounds for series of size 2"
    );
}

/// @brief it should slice a str series by samples, not bytes.
TEST(SeriesModule, Slice_str) {
    StrFixture f;
    const auto h = f.store_strs({"a", "bb", "", "ccc"});
    EXPECT_EQ(f.read(f.run("slice", {h, 1, 3})), Strs({"bb", ""}));
    EXPECT_EQ(f.read(f.run("slice", {h, -1, 99})), Strs({"ccc"}));
    const auto *empty = f.state->get(f.run("slice", {h, 2, 1}));
    ASSERT_NE(empty, nullptr);
    EXPECT_EQ(empty->data_type(), x::telem::STRING_T);
    EXPECT_EQ(empty->size(), 0);
}

/// @brief it should concatenate a str series with a series or a scalar.
TEST(SeriesModule, Add_str) {
    StrFixture f;
    const auto h = f.store_strs({"a", ""});
    const auto other = f.store_strs({"x", "yy"});
    EXPECT_EQ(f.read(f.run("series_add", {h, other})), Strs({"ax", "yy"}));
    EXPECT_EQ(f.read(f.run("element_add", {h, f.str("-")})), Strs({"a-", "-"}));
    EXPECT_EQ(f.read(f.run("element_radd", {f.str("-"), h})), Strs({"-a", "-"}));
}

/// @brief it should compare a str series with a series or a scalar.
TEST(SeriesModule, Compare_str) {
    StrFixture f;
    const auto h = f.store_strs({"a", "b"});
    const auto other = f.store_strs({"a", "a"});
    const auto scalar = f.str("a");
    EXPECT_EQ(f.read_mask(f.run("compare_eq", {h, other})), Mask({1, 0}));
    EXPECT_EQ(f.read_mask(f.run("compare_ne", {h, other})), Mask({0, 1}));
    EXPECT_EQ(f.read_mask(f.run("compare_eq_scalar", {h, scalar})), Mask({1, 0}));
    EXPECT_EQ(f.read_mask(f.run("compare_ne_scalar", {h, scalar})), Mask({0, 1}));
}

/// @brief it should trap when two str series differ in length.
TEST(SeriesModule, LengthMismatch_str) {
    StrFixture f;
    const auto h = f.store_strs({"a", "b"});
    const auto other = f.store_strs({"a"});
    expect_failure(
        f.try_run("series_add", {h, other}),
        "arc panic: series length mismatch in addition"
    );
    for (const auto *op: {"compare_eq", "compare_ne"})
        expect_failure(
            f.try_run(op, {h, other}),
            "arc panic: series length mismatch in comparison"
        );
}

/// @brief it should return handle 0 for an operand with an unknown handle.
TEST(SeriesModule, OperatorsUnknownHandle_str) {
    StrFixture f;
    const auto h = f.store_strs({"a"});
    for (const auto *op:
         {"series_add",
          "element_add",
          "element_radd",
          "compare_eq",
          "compare_ne",
          "compare_eq_scalar",
          "compare_ne_scalar"}) {
        EXPECT_EQ(f.run(op, {h, UNKNOWN_HANDLE}), 0) << op;
        EXPECT_EQ(f.run(op, {UNKNOWN_HANDLE, h}), 0) << op;
    }
}

}
