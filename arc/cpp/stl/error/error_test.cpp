// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <string>

#include "gtest/gtest.h"
#include "wasmtime.hh"

#include "arc/cpp/runtime/errors/errors.h"
#include "arc/cpp/stl/error/error.h"

namespace arc::stl::error {
const std::string_view PANIC_WAT = R"wat(
(module
  (import "error" "panic" (func $panic (param i32 i32)))
  (memory (export "memory") 1)
  (data (i32.const 0) "test error message")
  (func (export "trigger_panic")
    (call $panic (i32.const 0) (i32.const 18)))
  (func (export "trigger_oob_panic")
    (call $panic (i32.const 65530) (i32.const 100)))
  (func (export "trigger_wrapped_panic")
    (call $panic (i32.const 0xFFFFFF00) (i32.const 0x200)))
)
)wat";

namespace {
/// @returns the error that the module reports when the Wasm export with name panics.
/// The module gets the memory of the program only when with_memory is true.
x::errors::Error panic(const std::string &name, const bool with_memory = true) {
    x::errors::Error captured;
    Module mod([&](const x::errors::Error &err) { captured = err; });
    wasmtime::Engine engine;
    wasmtime::Store store(engine);
    wasmtime::Linker linker(engine);
    mod.bind_to(linker, store);
    auto wasm_mod = wasmtime::Module::compile(engine, PANIC_WAT).unwrap();
    auto instance = linker.instantiate(store, wasm_mod).unwrap();
    auto memory = std::get<wasmtime::Memory>(instance.get(store, "memory").value());
    if (with_memory) mod.set_wasm_context(&store, &memory);
    auto trigger = std::get<wasmtime::Func>(instance.get(store, name).value());
    (void) trigger.call(store, {});
    return captured;
}
}

TEST(ErrorModule, PanicInvokesHandlerWithCorrectMessage) {
    const auto captured = panic("trigger_panic");
    EXPECT_TRUE(captured.matches(runtime::errors::WASM_PANIC));
    EXPECT_NE(
        captured.data().find("The program panicked: test error message"),
        std::string::npos
    );
}

TEST(ErrorModule, PanicReportsOutOfBoundsForInvalidPointer) {
    const auto captured = panic("trigger_oob_panic");
    EXPECT_TRUE(captured.matches(runtime::errors::WASM_PANIC));
    EXPECT_NE(captured.data().find("unreadable message"), std::string::npos);
}

/// @brief it should report an unreadable message when the end of the message is past
/// the last 32-bit address.
TEST(ErrorModule, PanicReportsOutOfBoundsForAnEndPastTheAddressSpace) {
    const auto captured = panic("trigger_wrapped_panic");
    EXPECT_TRUE(captured.matches(runtime::errors::WASM_PANIC));
    EXPECT_NE(captured.data().find("unreadable message"), std::string::npos);
}

TEST(ErrorModule, PanicBeforeSetWasmContextReportsNoMemory) {
    const auto captured = panic("trigger_panic", false);
    EXPECT_TRUE(captured.matches(runtime::errors::WASM_PANIC));
    EXPECT_NE(
        captured.data().find("before its memory was available"),
        std::string::npos
    );
}
}
