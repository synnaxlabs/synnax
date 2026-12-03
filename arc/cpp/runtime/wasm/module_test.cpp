// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <chrono>
#include <cstdint>
#include <fstream>
#include <limits>
#include <memory>
#include <sstream>
#include <string>
#include <thread>
#include <utility>
#include <vector>

#include "gtest/gtest.h"
#include "wasmtime.hh"

#include "client/cpp/synnax.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"

#include "arc/cpp/runtime/errors/errors.h"
#include "arc/cpp/runtime/testutil/compile.h"
#include "arc/cpp/runtime/wasm/module.h"
#include "arc/cpp/stl/series/state.h"
#include "arc/cpp/stl/stateful/state.h"
#include "arc/cpp/stl/stateful/stateful.h"
#include "arc/cpp/stl/stl.h"
#include "arc/cpp/stl/strings/strings.h"

namespace arc::runtime::wasm {

/// @brief Module::open returns error for empty WASM bytes.
TEST(ModuleOpenTest, ReturnsErrorForEmptyWasmBytes) {
    program::Program mod;
    mod.wasm = {};
    const ModuleConfig cfg{.program = mod};
    const auto [module, err] = Module::open(cfg);
    ASSERT_TRUE(err.matches(x::errors::VALIDATION));
    ASSERT_NE(err.message().find("empty"), std::string::npos);
}

/// @brief Module::open returns error for invalid WASM bytes.
TEST(ModuleOpenTest, ReturnsErrorForInvalidWasmBytes) {
    program::Program mod;
    mod.wasm = {0x00, 0x01, 0x02, 0x03};
    const ModuleConfig cfg{.program = mod};
    const auto [module, err] = Module::open(cfg);
    ASSERT_TRUE(err.matches(x::errors::VALIDATION));
    ASSERT_NE(err.message().find("compile"), std::string::npos);
}

/// @brief Module::open succeeds with valid compiled module.
TEST(ModuleOpenTest, SucceedsWithValidModule) {
    const auto client = new_test_client();
    const auto ch = ASSERT_NIL_P(client.channels.create(
        make_unique_channel_name("input"),
        x::telem::FLOAT32_T,
        true
    ));

    const std::string source = R"(
func double() {val f32} f32 {
    return val * 2
}
)" + ch.name + " -> double()";

    const auto mod = testutil::compile_text(client, source);
    ASSERT_FALSE(mod.wasm.empty());

    const ModuleConfig cfg{.program = mod};
    const auto module = ASSERT_NIL_P(Module::open(cfg));
    ASSERT_NE(module, nullptr);
}

#if defined(__linux__)
namespace {
/// @brief returns the address range of each of the process's memory mappings.
std::vector<std::pair<std::uintptr_t, std::uintptr_t>> mappings() {
    std::ifstream maps("/proc/self/maps");
    std::vector<std::pair<std::uintptr_t, std::uintptr_t>> ranges;
    std::string line;
    while (std::getline(maps, line)) {
        std::uintptr_t start = 0;
        std::uintptr_t end = 0;
        char dash = 0;
        std::istringstream(line) >> std::hex >> start >> dash >> end;
        ranges.emplace_back(start, end);
    }
    return ranges;
}
}

/// @brief it should set aside no large address range for a module, since a Driver that
/// locks its memory counts every reserved byte against RLIMIT_MEMLOCK.
TEST(ModuleOpenTest, ReservesSmallLinearMemory) {
    const auto client = new_test_client();
    const auto ch = ASSERT_NIL_P(client.channels.create(
        make_unique_channel_name("input"),
        x::telem::FLOAT32_T,
        true
    ));
    const auto mod = testutil::compile_text(
        client,
        "func double() {val f32} f32 {\n    return val * 2\n}\n" + ch.name +
            " -> double()"
    );
    constexpr std::uintptr_t LARGE = std::uintptr_t{256} * 1024 * 1024;
    const auto before = mappings();
    const auto module = ASSERT_NIL_P(Module::open({.program = mod}));
    for (const auto &now: mappings()) {
        // ASan's allocator carves its reservations, so old mappings can shrink.
        const auto is_new = std::ranges::none_of(before, [&now](const auto &earlier) {
            return earlier.first <= now.first && now.second <= earlier.second;
        });
        if (is_new) { EXPECT_LT(now.second - now.first, LARGE); }
    }
}
#endif

namespace {
/// @brief captures the store and memory that Module::open hands to host modules.
class MemoryCapture final : public stl::Module {
public:
    wasmtime::Store *store = nullptr;
    wasmtime::Memory *memory = nullptr;

    void set_wasm_context(wasmtime::Store *store, wasmtime::Memory *memory) override {
        this->store = store;
        this->memory = memory;
    }
};
}

/// @brief it should keep a module's memory contents when the memory grows past its
/// reservation and moves.
TEST(ModuleOpenTest, GrowsMemoryPastReservation) {
    const auto client = new_test_client();
    const auto ch = ASSERT_NIL_P(client.channels.create(
        make_unique_channel_name("input"),
        x::telem::FLOAT32_T,
        true
    ));
    const auto mod = testutil::compile_text(
        client,
        "func double() {val f32} f32 {\n    return val * 2\n}\n" + ch.name +
            " -> double()"
    );
    const auto capture = std::make_shared<MemoryCapture>();
    const auto module = ASSERT_NIL_P(
        Module::open({.program = mod, .modules = {capture}})
    );
    auto &store = *capture->store;
    const auto &memory = *capture->memory;
    const auto *base = memory.data(store).data();
    memory.data(store)[100] = 42;
    ASSERT_TRUE(memory.grow(store, 2 * MEMORY_RESERVATION / memory.page_size(store)));
    const auto data = memory.data(store);
    ASSERT_NE(data.data(), base);
    ASSERT_GT(data.size(), 2 * MEMORY_RESERVATION);
    ASSERT_EQ(data[100], 42);
    data[data.size() - 1] = 7;
    ASSERT_EQ(memory.data(store)[data.size() - 1], 7);
}

/// @brief Module::func returns NOT_FOUND for non-existent export.
TEST(ModuleFuncTest, ReturnsNotFoundForMissingExport) {
    const auto client = new_test_client();
    const auto ch = ASSERT_NIL_P(client.channels.create(
        make_unique_channel_name("input"),
        x::telem::FLOAT32_T,
        true
    ));

    const std::string source = R"(
func double() {val f32} f32 {
    return val * 2
}
)" + ch.name + " -> double()";

    const auto prog = testutil::compile_text(client, source);
    const ModuleConfig cfg{.program = prog};
    auto module = ASSERT_NIL_P(Module::open(cfg));

    auto [func, func_err] = module->func("nonexistent");
    ASSERT_TRUE(func_err.matches(x::errors::NOT_FOUND));
}

/// @brief Module::func returns valid function for existing export.
TEST(ModuleFuncTest, ReturnsValidFunctionForExistingExport) {
    const auto client = new_test_client();
    const auto ch = ASSERT_NIL_P(client.channels.create(
        make_unique_channel_name("input"),
        x::telem::FLOAT32_T,
        true
    ));

    const std::string source = R"(
func double() {val f32} f32 {
    return val * 2
}
)" + ch.name + " -> double()";

    const auto program = testutil::compile_text(client, source);
    const ModuleConfig cfg{.program = program};
    const auto mod = ASSERT_NIL_P(Module::open(cfg));
    ASSERT_NIL_P(mod->func("double"));
}

/// @brief Function::call executes and returns results.
TEST(FunctionCallTest, ExecutesFunctionAndReturnsResults) {
    const auto client = new_test_client();
    const auto ch = ASSERT_NIL_P(client.channels.create(
        make_unique_channel_name("input"),
        x::telem::FLOAT32_T,
        true
    ));

    const std::string source = R"(
func double() {val f32} f32 {
    return val * 2
}
)" + ch.name + " -> double()";

    const auto program = testutil::compile_text(client, source);
    const ModuleConfig cfg{.program = program};
    auto module = ASSERT_NIL_P(Module::open(cfg));
    auto func = ASSERT_NIL_P(module->func("double"));

    std::vector<x::telem::SampleValue> params = {5.0f};
    std::vector<Module::Function::Result> results;
    ASSERT_NIL(func.call(params, results));
    ASSERT_EQ(results.size(), 1);
    ASSERT_TRUE(results[0].changed);
    EXPECT_FLOAT_EQ(std::get<float>(results[0].value), 10.0f);
}

const std::string LOOP_BUDGET_SOURCE = R"(
func spin() {
    for {}
}

func count() i64 {
    n := 0
    for n < 100 {
        n = n + 1
    }
    return n
}
)";

/// @brief it should trap a loop that uses the whole loop budget.
TEST(LoopBudgetTest, TrapsALoopThatUsesTheWholeBudget) {
    const auto client = new_test_client();
    const auto program = testutil::compile_text(client, LOOP_BUDGET_SOURCE);
    auto module = ASSERT_NIL_P(Module::open({.program = program, .loop_budget = 1000}));
    auto spin = ASSERT_NIL_P(module->func("spin"));
    std::vector<Module::Function::Result> results;
    module->reset_loop_budget();
    ASSERT_OCCURRED_AS(spin.call({}, results), errors::LOOP_BUDGET);
    ASSERT_TRUE(module->loop_budget_used());
}

/// @brief it should interrupt every later call until resume once a call uses the whole
/// loop budget.
TEST(LoopBudgetTest, InterruptsLaterCallsUntilResume) {
    const auto client = new_test_client();
    const auto program = testutil::compile_text(client, LOOP_BUDGET_SOURCE);
    auto module = ASSERT_NIL_P(Module::open({.program = program, .loop_budget = 1000}));
    auto spin = ASSERT_NIL_P(module->func("spin"));
    auto count = ASSERT_NIL_P(module->func("count"));
    std::vector<Module::Function::Result> results;
    module->reset_loop_budget();
    ASSERT_OCCURRED_AS(spin.call({}, results), errors::LOOP_BUDGET);
    ASSERT_OCCURRED_AS(count.call({}, results), errors::INTERRUPTED);
    module->resume();
    module->reset_loop_budget();
    ASSERT_NIL(count.call({}, results));
    ASSERT_EQ(std::get<int64_t>(results[0].value), 100);
}

/// @brief it should reject a loop budget that is not positive.
TEST(LoopBudgetTest, OpenRejectsANonPositiveBudget) {
    const auto client = new_test_client();
    const auto program = testutil::compile_text(client, LOOP_BUDGET_SOURCE);
    ASSERT_OCCURRED_AS_P(
        Module::open({.program = program, .loop_budget = 0}),
        x::errors::VALIDATION
    );
}

/// @brief it should run a loop that stays under the loop budget.
TEST(LoopBudgetTest, RunsALoopUnderTheBudget) {
    const auto client = new_test_client();
    const auto program = testutil::compile_text(client, LOOP_BUDGET_SOURCE);
    auto module = ASSERT_NIL_P(Module::open({.program = program, .loop_budget = 1000}));
    auto count = ASSERT_NIL_P(module->func("count"));
    std::vector<Module::Function::Result> results;
    module->reset_loop_budget();
    ASSERT_NIL(count.call({}, results));
    ASSERT_EQ(std::get<int64_t>(results[0].value), 100);
    ASSERT_FALSE(module->loop_budget_used());
}

/// @brief it should give the guest its whole loop budget again on reset.
TEST(LoopBudgetTest, ResetGivesTheWholeBudgetAgain) {
    const auto client = new_test_client();
    const auto program = testutil::compile_text(client, LOOP_BUDGET_SOURCE);
    auto module = ASSERT_NIL_P(Module::open({.program = program, .loop_budget = 150}));
    auto count = ASSERT_NIL_P(module->func("count"));
    std::vector<Module::Function::Result> results;
    for (int i = 0; i < 3; i++) {
        module->reset_loop_budget();
        ASSERT_NIL(count.call({}, results));
    }
}

/// @brief it should reject a module that does not export the loop budget global.
TEST(LoopBudgetTest, OpenRejectsAModuleWithoutTheBudgetGlobal) {
    program::Program prog;
    // An empty module that exports only its memory.
    prog.wasm = {
        0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00, // magic and version
        0x05, 0x03, 0x01, 0x00, 0x01, // memory section: one memory of one page
        0x07, 0x0a, 0x01, 0x06, 'm',  'e',  'm',  'o',  'r', 'y', 0x02, 0x00, // export
    };
    ASSERT_OCCURRED_AS_P(Module::open({.program = prog}), x::errors::VALIDATION);
}

/// @brief it should stop a running call with INTERRUPTED, fail later calls the same
/// way, and run calls again after resume.
TEST(FunctionCallTest, InterruptStopsRunningCall) {
    const auto client = new_test_client();
    const auto program = testutil::compile_text(client, R"(
func spin() i32 {
    val i32 := 0
    for { val = val + 1 }
    return val
}
func one() i32 { return 1 }
)");
    auto module = ASSERT_NIL_P(Module::open({.program = program}));
    auto spin = ASSERT_NIL_P(module->func("spin"));
    std::thread interrupter([&] {
        std::this_thread::sleep_for(std::chrono::milliseconds(50));
        module->interrupt();
    });
    std::vector<Module::Function::Result> results;
    const auto err = spin.call({}, results);
    interrupter.join();
    ASSERT_OCCURRED_AS(err, errors::INTERRUPTED);
    auto one = ASSERT_NIL_P(module->func("one"));
    ASSERT_OCCURRED_AS(one.call({}, results), errors::INTERRUPTED);
    module->resume();
    ASSERT_NIL(one.call({}, results));
    EXPECT_EQ(std::get<int32_t>(results[0].value), 1);
}

/// @brief it should decode a float input value stored as text.
TEST(FunctionCallTest, DecodesFloatInputStoredAsText) {
    const auto client = new_test_client();
    const auto program = testutil::compile_text(
        client,
        "func add(limit f64) {val f64} f64 {\n    return val + limit\n}\n"
    );
    auto module = ASSERT_NIL_P(Module::open({.program = program}));
    arc::types::Param limit;
    limit.name = "limit";
    limit.type = arc::types::Type{.kind = arc::types::Kind::F64};
    limit.value = "-Infinity";
    arc::types::Param val;
    val.name = "val";
    val.type = arc::types::Type{.kind = arc::types::Kind::F64};
    auto func = ASSERT_NIL_P(module->func("add", {limit, val}));
    std::vector<x::telem::SampleValue> params = {0.0, 1.5};
    std::vector<Module::Function::Result> results;
    ASSERT_NIL(func.call(params, results));
    ASSERT_EQ(results.size(), 1);
    EXPECT_EQ(
        std::get<double>(results[0].value),
        -std::numeric_limits<double>::infinity()
    );
}

/// @brief it should keep a string input value that reads like a float as text.
TEST(FunctionCallTest, KeepsStringInputThatReadsLikeAFloat) {
    const auto client = new_test_client();
    const auto program = testutil::compile_text(
        client,
        "func label(tag str) {val f64} str {\n    return tag\n}\n"
    );
    const auto strings = std::make_shared<stl::strings::State>();
    auto module = ASSERT_NIL_P(Module::open({.program = program, .strings = strings}));
    arc::types::Param tag;
    tag.name = "tag";
    tag.type = arc::types::Type{.kind = arc::types::Kind::String};
    tag.value = "NaN";
    arc::types::Param val;
    val.name = "val";
    val.type = arc::types::Type{.kind = arc::types::Kind::F64};
    auto func = ASSERT_NIL_P(module->func("label", {tag, val}));
    std::vector<x::telem::SampleValue> params = {static_cast<int32_t>(0), 1.5};
    std::vector<Module::Function::Result> results;
    ASSERT_NIL(func.call(params, results));
    ASSERT_EQ(results.size(), 1);
    const auto handle = static_cast<uint32_t>(std::get<int32_t>(results[0].value));
    EXPECT_EQ(strings->get(handle), "NaN");
}

/// @brief sample_to_wasm converts integer types correctly.
TEST(SampleToWasmTest, ConvertsIntegerTypes) {
    const auto i32_val = sample_to_wasm(
        x::telem::SampleValue(static_cast<int32_t>(42))
    );
    EXPECT_EQ(i32_val.i32(), 42);

    const auto i64_val = sample_to_wasm(
        x::telem::SampleValue(static_cast<int64_t>(123456789))
    );
    EXPECT_EQ(i64_val.i64(), 123456789);

    const auto u8_val = sample_to_wasm(
        x::telem::SampleValue(static_cast<uint8_t>(255))
    );
    EXPECT_EQ(i32_val.i32(), 42);

    const auto u64_val = sample_to_wasm(
        x::telem::SampleValue(static_cast<uint64_t>(999))
    );
    EXPECT_EQ(u64_val.i64(), 999);
}

/// @brief sample_to_wasm converts float types correctly.
TEST(SampleToWasmTest, ConvertsFloatTypes) {
    const auto f32_val = sample_to_wasm(x::telem::SampleValue(3.14f));
    EXPECT_FLOAT_EQ(f32_val.f32(), 3.14f);

    const auto f64_val = sample_to_wasm(x::telem::SampleValue(2.71828));
    EXPECT_DOUBLE_EQ(f64_val.f64(), 2.71828);
}

/// @brief sample_to_wasm converts timestamp correctly.
TEST(SampleToWasmTest, ConvertsTimestamp) {
    const x::telem::TimeStamp ts(1000000000);
    const auto val = sample_to_wasm(x::telem::SampleValue(ts));
    EXPECT_EQ(val.i64(), 1000000000);
}

/// @brief sample_from_wasm converts integer types correctly.
TEST(SampleFromWasmTest, ConvertsIntegerTypes) {
    wasmtime::Val i32_wasm(static_cast<int32_t>(42));
    const auto i32_sample = sample_from_wasm(
        i32_wasm,
        arc::types::Type{.kind = arc::types::Kind::I32}
    );
    EXPECT_EQ(std::get<int32_t>(i32_sample), 42);

    wasmtime::Val i64_wasm(static_cast<int64_t>(123456789));
    const auto i64_sample = sample_from_wasm(
        i64_wasm,
        arc::types::Type{.kind = arc::types::Kind::I64}
    );
    EXPECT_EQ(std::get<int64_t>(i64_sample), 123456789);

    wasmtime::Val u8_wasm(static_cast<int32_t>(255));
    const auto u8_sample = sample_from_wasm(
        u8_wasm,
        arc::types::Type{.kind = arc::types::Kind::U8}
    );
    EXPECT_EQ(std::get<uint8_t>(u8_sample), 255);

    wasmtime::Val u64_wasm(static_cast<int64_t>(999));
    const auto u64_sample = sample_from_wasm(
        u64_wasm,
        arc::types::Type{.kind = arc::types::Kind::U64}
    );
    EXPECT_EQ(std::get<uint64_t>(u64_sample), 999);
}

/// @brief sample_from_wasm converts float types correctly.
TEST(SampleFromWasmTest, ConvertsFloatTypes) {
    wasmtime::Val f32_wasm(3.14f);
    const auto f32_sample = sample_from_wasm(
        f32_wasm,
        arc::types::Type{.kind = arc::types::Kind::F32}
    );
    EXPECT_FLOAT_EQ(std::get<float>(f32_sample), 3.14f);

    wasmtime::Val f64_wasm(2.71828);
    const auto f64_sample = sample_from_wasm(
        f64_wasm,
        arc::types::Type{.kind = arc::types::Kind::F64}
    );
    EXPECT_DOUBLE_EQ(std::get<double>(f64_sample), 2.71828);
}

/// @brief sample_from_wasm converts timestamp correctly.
TEST(SampleFromWasmTest, ConvertsTimestamp) {
    wasmtime::Val ts_wasm(static_cast<int64_t>(1000000000));
    arc::types::Dimensions dims{.time = 1};
    arc::types::Unit ns_unit{.dimensions = dims, .scale = 1.0, .name = "ns"};
    arc::types::Type ts_type{.kind = arc::types::Kind::I64, .unit = ns_unit};
    const auto ts_sample = sample_from_wasm(ts_wasm, ts_type);
    EXPECT_EQ(std::get<x::telem::TimeStamp>(ts_sample).nanoseconds(), 1000000000);
}

/// @brief sample_from_bits converts integer types correctly.
TEST(SampleFromBitsTest, ConvertsIntegerTypes) {
    const auto i32_sample = sample_from_bits(
        42,
        arc::types::Type{.kind = arc::types::Kind::I32}
    );
    EXPECT_EQ(std::get<int32_t>(i32_sample), 42);

    const auto i64_sample = sample_from_bits(
        123456789,
        arc::types::Type{.kind = arc::types::Kind::I64}
    );
    EXPECT_EQ(std::get<int64_t>(i64_sample), 123456789);

    const auto u8_sample = sample_from_bits(
        255,
        arc::types::Type{.kind = arc::types::Kind::U8}
    );
    EXPECT_EQ(std::get<uint8_t>(u8_sample), 255);

    const auto u64_sample = sample_from_bits(
        999,
        arc::types::Type{.kind = arc::types::Kind::U64}
    );
    EXPECT_EQ(std::get<uint64_t>(u64_sample), 999);
}

/// @brief sample_from_bits converts float types correctly via bit reinterpretation.
TEST(SampleFromBitsTest, ConvertsFloatTypes) {
    float f32_val = 3.14f;
    uint32_t f32_bits = 0;
    memcpy(&f32_bits, &f32_val, sizeof(float));
    const auto f32_sample = sample_from_bits(
        f32_bits,
        arc::types::Type{.kind = arc::types::Kind::F32}
    );
    EXPECT_FLOAT_EQ(std::get<float>(f32_sample), 3.14f);

    double f64_val = 2.71828;
    uint64_t f64_bits = 0;
    memcpy(&f64_bits, &f64_val, sizeof(double));
    const auto f64_sample = sample_from_bits(
        f64_bits,
        arc::types::Type{.kind = arc::types::Kind::F64}
    );
    EXPECT_DOUBLE_EQ(std::get<double>(f64_sample), 2.71828);
}

/// @brief sample_from_bits handles timestamp special case.
TEST(SampleFromBitsTest, HandlesTimestamp) {
    arc::types::Dimensions dims{.time = 1};
    arc::types::Unit ns_unit{.dimensions = dims, .scale = 1.0, .name = "ns"};
    arc::types::Type ts_type{.kind = arc::types::Kind::I64, .unit = ns_unit};
    const auto ts_sample = sample_from_bits(1000000000, ts_type);
    EXPECT_EQ(std::get<x::telem::TimeStamp>(ts_sample).nanoseconds(), 1000000000);
}

/// @brief sample_from_bits treats Kind::String as an i32 handle.
TEST(SampleFromBitsTest, HandlesStringAsI32Handle) {
    const auto sample = sample_from_bits(
        42,
        arc::types::Type{.kind = arc::types::Kind::String}
    );
    EXPECT_EQ(std::get<int32_t>(sample), 42);
}

TEST(SampleToWasmTypedTest, ConvertsF64) {
    arc::types::Type type{.kind = arc::types::Kind::F64};
    const auto result = sample_to_wasm(x::telem::SampleValue(3.14), type);
    EXPECT_DOUBLE_EQ(result.f64(), 3.14);
}

TEST(SampleToWasmTypedTest, ConvertsF32) {
    arc::types::Type type{.kind = arc::types::Kind::F32};
    const auto result = sample_to_wasm(x::telem::SampleValue(3.14), type);
    EXPECT_FLOAT_EQ(result.f32(), 3.14f);
}

TEST(SampleToWasmTypedTest, ConvertsI64) {
    arc::types::Type type{.kind = arc::types::Kind::I64};
    const auto result = sample_to_wasm(x::telem::SampleValue(123456789.0), type);
    EXPECT_EQ(result.i64(), 123456789);
}

TEST(SampleToWasmTypedTest, ConvertsU64) {
    arc::types::Type type{.kind = arc::types::Kind::U64};
    const auto result = sample_to_wasm(x::telem::SampleValue(999.0), type);
    EXPECT_EQ(result.i64(), 999);
}

/// @brief it should keep every bit of an i64 above 2^53.
TEST(SampleToWasmTypedTest, KeepsI64AboveDoublePrecision) {
    arc::types::Type type{.kind = arc::types::Kind::I64};
    const int64_t big = 9007199254740993;
    const auto result = sample_to_wasm(x::telem::SampleValue(big), type);
    EXPECT_EQ(result.i64(), big);
}

/// @brief it should keep every bit of a u64 above 2^53.
TEST(SampleToWasmTypedTest, KeepsU64AboveDoublePrecision) {
    arc::types::Type type{.kind = arc::types::Kind::U64};
    const uint64_t big = 18446744073709551615ULL;
    const auto result = sample_to_wasm(x::telem::SampleValue(big), type);
    EXPECT_EQ(static_cast<uint64_t>(result.i64()), big);
}

/// @brief it should keep the bit pattern of a u32 above INT32_MAX.
TEST(SampleToWasmTypedTest, KeepsU32AboveI32Max) {
    arc::types::Type type{.kind = arc::types::Kind::U32};
    const uint32_t big = 4000000000U;
    const auto result = sample_to_wasm(x::telem::SampleValue(big), type);
    EXPECT_EQ(static_cast<uint32_t>(result.i32()), big);
}

TEST(SampleToWasmTypedTest, ConvertsI32Default) {
    arc::types::Type type{.kind = arc::types::Kind::I32};
    const auto result = sample_to_wasm(x::telem::SampleValue(42.0), type);
    EXPECT_EQ(result.i32(), 42);
}

TEST(JsonToWasmTest, ConvertsF64) {
    x::json::json val = 3.14;
    arc::types::Type type{.kind = arc::types::Kind::F64};
    const auto result = json_to_wasm(val, type);
    EXPECT_DOUBLE_EQ(result.f64(), 3.14);
}

TEST(JsonToWasmTest, ConvertsF32) {
    x::json::json val = 3.14;
    arc::types::Type type{.kind = arc::types::Kind::F32};
    const auto result = json_to_wasm(val, type);
    EXPECT_FLOAT_EQ(result.f32(), 3.14f);
}

TEST(JsonToWasmTest, ConvertsI64) {
    x::json::json val = 123456789;
    arc::types::Type type{.kind = arc::types::Kind::I64};
    const auto result = json_to_wasm(val, type);
    EXPECT_EQ(result.i64(), 123456789);
}

TEST(JsonToWasmTest, ConvertsU64) {
    x::json::json val = 999;
    arc::types::Type type{.kind = arc::types::Kind::U64};
    const auto result = json_to_wasm(val, type);
    EXPECT_EQ(result.i64(), 999);
}

TEST(JsonToWasmTest, ConvertsI32Default) {
    x::json::json val = 42;
    arc::types::Type type{.kind = arc::types::Kind::I32};
    const auto result = json_to_wasm(val, type);
    EXPECT_EQ(result.i32(), 42);
}

TEST(JsonToWasmTest, ReturnsZeroForNull) {
    x::json::json val = nullptr;
    arc::types::Type type{.kind = arc::types::Kind::I32};
    const auto result = json_to_wasm(val, type);
    EXPECT_EQ(result.i32(), 0);
}

TEST(SampleToWasmTypedTest, ConvertsBool) {
    arc::types::Type type{.kind = arc::types::Kind::Bool};
    const auto true_val = sample_to_wasm(
        x::telem::SampleValue(static_cast<uint8_t>(1)),
        type
    );
    EXPECT_EQ(true_val.i32(), 1);
    const auto false_val = sample_to_wasm(
        x::telem::SampleValue(static_cast<uint8_t>(0)),
        type
    );
    EXPECT_EQ(false_val.i32(), 0);
}

TEST(SampleToWasmTypedTest, NormalizesNonzeroBool) {
    arc::types::Type type{.kind = arc::types::Kind::Bool};
    const auto result = sample_to_wasm(x::telem::SampleValue(42.0), type);
    EXPECT_EQ(result.i32(), 1);
}

TEST(SampleFromWasmTest, ConvertsBool) {
    arc::types::Type type{.kind = arc::types::Kind::Bool};
    wasmtime::Val true_wasm(static_cast<int32_t>(1));
    EXPECT_EQ(std::get<uint8_t>(sample_from_wasm(true_wasm, type)), 1);
    wasmtime::Val nonzero_wasm(static_cast<int32_t>(42));
    EXPECT_EQ(std::get<uint8_t>(sample_from_wasm(nonzero_wasm, type)), 1);
    wasmtime::Val false_wasm(static_cast<int32_t>(0));
    EXPECT_EQ(std::get<uint8_t>(sample_from_wasm(false_wasm, type)), 0);
}

TEST(SampleFromBitsTest, ConvertsBool) {
    arc::types::Type type{.kind = arc::types::Kind::Bool};
    EXPECT_EQ(std::get<uint8_t>(sample_from_bits(1, type)), 1);
    EXPECT_EQ(std::get<uint8_t>(sample_from_bits(42, type)), 1);
    EXPECT_EQ(std::get<uint8_t>(sample_from_bits(0, type)), 0);
}

TEST(JsonToWasmTest, ConvertsBoolTrue) {
    x::json::json val = true;
    arc::types::Type type{.kind = arc::types::Kind::Bool};
    const auto result = json_to_wasm(val, type);
    EXPECT_EQ(result.i32(), 1);
}

TEST(JsonToWasmTest, ConvertsBoolFalse) {
    x::json::json val = false;
    arc::types::Type type{.kind = arc::types::Kind::Bool};
    const auto result = json_to_wasm(val, type);
    EXPECT_EQ(result.i32(), 0);
}

/// @brief a function and the module that holds it.
struct Opened {
    std::shared_ptr<Module> mod;
    Module::Function func;
};

/// @brief opens the function name of func_def, which takes two i32 triggers.
Opened open_pair(
    const std::string &func_def,
    const std::string &name,
    const std::uint32_t batch_capacity = DEFAULT_BATCH_CAPACITY,
    const std::int64_t loop_budget = DEFAULT_LOOP_BUDGET
) {
    const auto client = new_test_client();
    auto mod = ASSERT_NIL_P(
        Module::open({
            .program = testutil::compile_text(client, func_def),
            .loop_budget = loop_budget,
            .batch_capacity = batch_capacity,
        })
    );
    auto func = ASSERT_NIL_P(mod->func(name));
    return {std::move(mod), std::move(func)};
}

/// @brief returns the samples of the function over a and b, one call at a time.
std::vector<int32_t> call_each(
    Module::Function &func,
    const x::telem::Series &a,
    const x::telem::Series &b,
    const size_t count
) {
    std::vector<int32_t> out;
    out.reserve(count);
    std::vector<Module::Function::Result> results;
    for (size_t i = 0; i < count; i++) {
        const std::vector<x::telem::SampleValue> params{
            a.at(static_cast<int>(i % a.size())),
            b.at(static_cast<int>(i % b.size())),
        };
        EXPECT_NIL(func.call(params, results));
        out.push_back(std::get<int32_t>(results[0].value));
    }
    return out;
}

/// @brief it should repeat a shorter input across the batch, as it does sample by
/// sample.
TEST(BatchTest, RepeatsAShorterInput) {
    auto [mod, func] = open_pair(
        "func diff() {a i32, b i32} i32 { return a * 10 - b }",
        "diff"
    );
    const auto a = x::telem::Series(std::vector<int32_t>{1, 2, 3, 4, 5});
    std::vector<x::telem::Series> shorter;
    shorter.emplace_back(static_cast<int32_t>(7));
    shorter.emplace_back(std::vector<int32_t>{7, -3});
    for (const auto &b: shorter) {
        auto out = x::telem::Series(x::telem::INT32_T, 5);
        out.resize(5);
        ASSERT_TRUE(ASSERT_NIL_P(func.batch()->call({&a, &b}, 5, out)));
        EXPECT_EQ(out.values<int32_t>(), call_each(func, a, b, 5));
    }
}

/// @brief it should not run a batch over a series whose bits differ from the
/// conversion of one sample at a time.
TEST(BatchTest, RefusesASeriesOfAnotherKind) {
    auto [mod, func] = open_pair(
        "func sum() {a i32, b i32} i32 { return a + b }",
        "sum"
    );
    const auto a = x::telem::Series(std::vector<float>{1, 2});
    const auto b = x::telem::Series(std::vector<int32_t>{1, 2});
    auto out = x::telem::Series(x::telem::INT32_T, 2);
    out.resize(2);
    EXPECT_FALSE(ASSERT_NIL_P(func.batch()->call({&a, &b}, 2, out)));
}

/// @brief it should run a series longer than the batch capacity in slices that give
/// the samples of one call at a time.
TEST(BatchTest, RunsALongSeriesInSlices) {
    auto [mod, func] = open_pair(
        "func diff() {a i32, b i32} i32 { return a * 10 - b }",
        "diff",
        256
    );
    std::vector<int32_t> values(100);
    for (size_t i = 0; i < values.size(); i++)
        values[i] = static_cast<int32_t>(i) - 50;
    const auto a = x::telem::Series(values);
    const auto b = x::telem::Series(std::vector<int32_t>{7, -3, 11});
    auto out = x::telem::Series(x::telem::INT32_T, 100);
    out.resize(100);
    ASSERT_TRUE(ASSERT_NIL_P(func.batch()->call({&a, &b}, 100, out)));
    EXPECT_EQ(out.values<int32_t>(), call_each(func, a, b, 100));
}

/// @brief it should not run a batch when one sample does not fit the capacity.
TEST(BatchTest, RefusesACapacityBelowOneSample) {
    auto [mod, func] = open_pair(
        "func sum() {a i32, b i32} i32 { return a + b }",
        "sum",
        16
    );
    const auto a = x::telem::Series(std::vector<int32_t>{1, 2});
    const auto b = x::telem::Series(std::vector<int32_t>{3, 4});
    auto out = x::telem::Series(x::telem::INT32_T, 2);
    out.resize(2);
    EXPECT_FALSE(ASSERT_NIL_P(func.batch()->call({&a, &b}, 2, out)));
}

/// @brief it should stop a batch that runs while the module is interrupted.
TEST(BatchTest, StopsWhenInterrupted) {
    auto [mod, func] = open_pair(
        "func sum() {a i32, b i32} i32 { return a + b }",
        "sum"
    );
    const auto a = x::telem::Series(std::vector<int32_t>{1, 2, 3});
    const auto b = x::telem::Series(std::vector<int32_t>{4, 5, 6});
    auto out = x::telem::Series(x::telem::INT32_T, 3);
    out.resize(3);
    mod->interrupt();
    ASSERT_OCCURRED_AS_P(func.batch()->call({&a, &b}, 3, out), errors::INTERRUPTED);
}

/// @brief it should stop a batch that uses the whole loop budget.
TEST(BatchTest, StopsAtTheLoopBudget) {
    auto [mod, func] = open_pair(
        "func sum() {a i32, b i32} i32 { return a + b }",
        "sum",
        DEFAULT_BATCH_CAPACITY,
        10
    );
    std::vector<int32_t> values(100, 1);
    const auto a = x::telem::Series(values);
    const auto b = x::telem::Series(values);
    auto out = x::telem::Series(x::telem::INT32_T, 100);
    out.resize(100);
    mod->reset_loop_budget();
    ASSERT_OCCURRED_AS_P(func.batch()->call({&a, &b}, 100, out), errors::LOOP_BUDGET);
}

/// @brief an add function and a running sum, which keeps state across calls.
constexpr auto SHARED_FUNCS = R"(
func add() {a f64, b f64} f64 { return a + b }
func sum() {a f64, b f64} f64 {
    total f64 $= 0.0
    total = total + a * b
    return total
}
)";

/// @brief a module of SHARED_FUNCS whose guest memory a test can grow and measure.
struct Shared {
    std::shared_ptr<MemoryCapture> capture;
    std::shared_ptr<stl::stateful::Variables> vars;
    std::shared_ptr<Module> mod;

    [[nodiscard]] uint64_t memory_size() const {
        return this->capture->memory->data(*this->capture->store).size();
    }

    /// @brief grows guest memory until it can grow by no more than free pages.
    void fill(const uint64_t free) const {
        auto &store = *this->capture->store;
        auto &memory = *this->capture->memory;
        const auto max = memory.type(store)->max().value();
        ASSERT_TRUE(memory.grow(store, max - free - memory.size(store)));
    }

    /// @brief returns the samples of the node key over a and b, one call at a time.
    std::vector<double> each(
        Module::Function &func,
        const std::string &key,
        const x::telem::Series &a,
        const x::telem::Series &b
    ) const {
        this->vars->set_current_node_key(key);
        std::vector<double> out;
        std::vector<Module::Function::Result> results;
        for (size_t i = 0; i < std::max(a.size(), b.size()); i++) {
            EXPECT_NIL(func.call(
                {a.at(static_cast<int>(i % a.size())),
                 b.at(static_cast<int>(i % b.size()))},
                results
            ));
            out.push_back(std::get<double>(results[0].value));
        }
        return out;
    }

    /// @brief returns the samples of the node key over a and b in one batch, or one
    /// sample at a time when the batch does not run, as a node does.
    std::vector<double>
    run(Module::Function &func,
        const std::string &key,
        const x::telem::Series &a,
        const x::telem::Series &b) const {
        this->vars->set_current_node_key(key);
        const auto count = std::max(a.size(), b.size());
        auto out = x::telem::Series(x::telem::FLOAT64_T, count);
        out.resize(count);
        if (ASSERT_NIL_P(func.batch()->call({&a, &b}, count, out)))
            return out.values<double>();
        return this->each(func, key, a, b);
    }
};

Shared open_shared(const std::uint32_t batch_capacity = DEFAULT_BATCH_CAPACITY) {
    const auto client = new_test_client();
    auto capture = std::make_shared<MemoryCapture>();
    auto vars = std::make_shared<stl::stateful::Variables>();
    auto strings = std::make_shared<stl::strings::State>();
    auto mod = ASSERT_NIL_P(
        Module::open({
            .program = testutil::compile_text(client, SHARED_FUNCS),
            .modules =
                {capture,
                 std::make_shared<stl::stateful::Module>(
                     vars,
                     std::make_shared<stl::series::State>(),
                     strings
                 )},
            .strings = strings,
            .batch_capacity = batch_capacity,
        })
    );
    return {std::move(capture), std::move(vars), std::move(mod)};
}

/// @brief returns count samples that start at offset and rise by step.
x::telem::Series ramp(const size_t count, const double step, const double offset) {
    std::vector<double> values(count);
    for (size_t i = 0; i < count; i++)
        values[i] = offset + (step * static_cast<double>(i));
    return x::telem::Series(values);
}

/// @brief it should hold the growth of many nodes over large series to one capacity.
TEST(BatchTest, SharesOneRegionAcrossNodes) {
    auto shared = open_shared();
    std::vector<Module::Function> funcs;
    funcs.reserve(8);
    for (int i = 0; i < 8; i++)
        funcs.push_back(ASSERT_NIL_P(shared.mod->func("add")));
    const auto a = ramp(100'000, 1, 0);
    const auto b = x::telem::Series(0.5);
    const auto before = shared.memory_size();
    for (size_t i = 0; i < funcs.size(); i++)
        EXPECT_EQ(
            shared.run(funcs[i], "add" + std::to_string(i), a, b),
            ramp(100'000, 1, 0.5).values<double>()
        );
    const auto grown = shared.memory_size() - before;
    EXPECT_GT(grown, 0);
    EXPECT_LE(grown, DEFAULT_BATCH_CAPACITY);
}

/// @brief it should reuse the region for a node that needs less than the last one.
TEST(BatchTest, ReusesTheRegionForASmallerNode) {
    auto shared = open_shared();
    auto large = ASSERT_NIL_P(shared.mod->func("add"));
    auto small = ASSERT_NIL_P(shared.mod->func("add"));
    const auto b = x::telem::Series(0.5);
    shared.run(large, "large", ramp(100'000, 1, 0), b);
    const auto grown = shared.memory_size();
    EXPECT_EQ(
        shared.run(small, "small", ramp(5, 1, 0), b),
        ramp(5, 1, 0.5).values<double>()
    );
    EXPECT_EQ(shared.memory_size(), grown);
}

/// @brief it should give each node that shares the region the samples of one call at a
/// time, with a running sum carried across cycles.
TEST(BatchTest, SharedRegionMatchesSampleBySample) {
    auto shared = open_shared(200);
    auto single = open_shared();
    const std::vector<std::pair<std::string, std::string>> nodes{
        {"sum", "sum"},
        {"add", "add"},
        {"sum2", "sum"},
        {"add2", "add"},
    };
    std::vector<Module::Function> batched;
    std::vector<Module::Function> each;
    for (const auto &[key, fn]: nodes) {
        batched.push_back(ASSERT_NIL_P(shared.mod->func(fn)));
        each.push_back(ASSERT_NIL_P(single.mod->func(fn)));
    }
    size_t start = 0;
    for (const size_t count: {10, 257}) {
        const auto shift = static_cast<double>(start);
        const auto a = ramp(count, 0.5, (0.5 * shift) - 3);
        const auto b = ramp(count, 1, shift + 0.25);
        for (size_t i = 0; i < nodes.size(); i++)
            EXPECT_EQ(
                shared.run(batched[i], nodes[i].first, a, b),
                single.each(each[i], nodes[i].first, a, b)
            ) << nodes[i].first;
        start += count;
    }
}

/// @brief it should grow the region in place as the series of a node grows.
TEST(BatchTest, GrowsTheRegionInPlace) {
    auto shared = open_shared();
    auto func = ASSERT_NIL_P(shared.mod->func("add"));
    const auto before = shared.memory_size();
    for (const size_t count: {1'000, 100'000})
        EXPECT_EQ(
            shared.run(func, "add", ramp(count, 1, 0), x::telem::Series(0.5)),
            ramp(count, 1, 0.5).values<double>()
        );
    EXPECT_LE(shared.memory_size() - before, DEFAULT_BATCH_CAPACITY);
}

/// @brief it should run one sample at a time when guest memory cannot hold the
/// region, and give the same samples.
TEST(BatchTest, FallsBackWhenGuestMemoryIsFull) {
    const std::vector<std::pair<uint64_t, std::vector<size_t>>> cases{
        {0, {1'000}},
        {1, {1'000, 100'000}},
    };
    for (const auto &[free, counts]: cases) {
        auto shared = open_shared();
        auto func = ASSERT_NIL_P(shared.mod->func("add"));
        shared.fill(free);
        const auto full = shared.memory_size() + (free * 65536);
        for (const auto count: counts)
            EXPECT_EQ(
                shared.run(func, "add", ramp(count, 1, 0), x::telem::Series(0.5)),
                ramp(count, 1, 0.5).values<double>()
            ) << free
              << " " << count;
        EXPECT_LE(shared.memory_size(), full);
    }
}

/// @brief it should report an arg of the wrong kind as an error, as the checked call
/// does.
TEST(FunctionCallTest, ReportsAnArgOfTheWrongKind) {
    auto [mod, func] = open_pair(
        "func sum() {a i32, b i32} i32 { return a + b }",
        "sum"
    );
    std::vector<Module::Function::Result> results;
    ASSERT_OCCURRED_AS(
        func.call({1.5F, static_cast<int32_t>(2)}, results),
        errors::WASM_TRAP
    );
}

/// @brief it should give every sample type the kind and bits that sample_to_wasm
/// gives it.
TEST(RawTest, SampleToRawMatchesSampleToWasm) {
    const std::vector<x::telem::SampleValue> values = {
        -2.5,
        3.5F,
        int64_t{-7},
        int32_t{-5},
        int16_t{-3},
        int8_t{-1},
        uint64_t{9},
        uint32_t{200},
        uint16_t{300},
        uint8_t{255},
        x::telem::TimeStamp(42),
        std::string("a"),
    };
    for (const auto &value: values) {
        const auto [raw, kind] = sample_to_raw(value);
        const auto val = sample_to_wasm(value);
        EXPECT_EQ(kind, val.kind());
        EXPECT_EQ(raw_bits(raw, kind), wasm_bits(val));
    }
}

/// @brief it should keep the bits of a guest value of every numeric kind.
TEST(RawTest, WasmToRawKeepsTheBits) {
    const std::vector<wasmtime::Val> values = {
        wasmtime::Val(int32_t{-3}),
        wasmtime::Val(int64_t{-4}),
        wasmtime::Val(1.25F),
        wasmtime::Val(-2.5),
    };
    for (const auto &val: values)
        EXPECT_EQ(raw_bits(wasm_to_raw(val), val.kind()), wasm_bits(val));
}

/// @brief it should give the kind of each numeric guest type, and V128 for others.
TEST(RawTest, KindOfNamesNumericTypes) {
    EXPECT_EQ(kind_of(wasmtime::ValType::i32()), wasmtime::ValKind::I32);
    EXPECT_EQ(kind_of(wasmtime::ValType::i64()), wasmtime::ValKind::I64);
    EXPECT_EQ(kind_of(wasmtime::ValType::f32()), wasmtime::ValKind::F32);
    EXPECT_EQ(kind_of(wasmtime::ValType::f64()), wasmtime::ValKind::F64);
    EXPECT_EQ(kind_of(wasmtime::ValType::v128()), wasmtime::ValKind::V128);
    EXPECT_EQ(raw_bits(wasmtime_val_raw_t{}, wasmtime::ValKind::V128), uint64_t{0});
}
}
