// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <fstream>
#include <memory>
#include <string>
#include <vector>

#include "gtest/gtest.h"
#include "nlohmann/json.hpp"
#include "wasmtime.hh"

#include "arc/cpp/runtime/errors/errors.h"
#include "arc/cpp/stl/channels/channels.h"
#include "arc/cpp/stl/error/error.h"
#include "arc/cpp/stl/math/math.h"
#include "arc/cpp/stl/series/series.h"
#include "arc/cpp/stl/stateful/stateful.h"
#include "arc/cpp/stl/strings/strings.h"
#include "arc/cpp/stl/time/time.h"

namespace arc::runtime {
/// @returns the modules of the runtime that hold host functions.
std::vector<std::shared_ptr<stl::Module>> host_modules() {
    const auto strs = std::make_shared<stl::strings::State>();
    const auto series = std::make_shared<stl::series::State>();
    const auto channels = std::make_shared<stl::channels::State>(
        std::vector<stl::channels::Digest>{},
        std::vector<stl::channels::Group>{}
    );
    return {
        std::make_shared<stl::channels::Module>(channels, series, strs),
        std::make_shared<stl::stateful::Module>(
            std::make_shared<stl::stateful::Variables>(),
            series,
            strs
        ),
        std::make_shared<stl::series::Module>(series, strs),
        std::make_shared<stl::strings::Module>(strs),
        std::make_shared<stl::math::Module>(),
        std::make_shared<stl::time::Module>(
            strs,
            channels,
            [](const std::string &, const std::string &) {}
        ),
        std::make_shared<stl::error::Module>(errors::noop_handler),
    };
}

/// @brief it should link each host function that the compiler can call. A Go spec keeps
/// the file current.
TEST(HostFunctionsTest, LinksEachFunctionThatTheCompilerCalls) {
    const std::string path = "arc/testdata/host_functions.json";
    std::ifstream file(path);
    ASSERT_TRUE(file.is_open()) << path;
    const auto modules = nlohmann::json::parse(file);
    ASSERT_FALSE(modules.empty());

    wasmtime::Engine engine;
    wasmtime::Store store(engine);
    wasmtime::Linker linker(engine);
    for (const auto &m: host_modules())
        m->bind_to(linker, store);

    for (const auto &[module, functions]: modules.items())
        for (const auto &[name, signature]: functions.items()) {
            const auto wat = "(module (import \"" + module + "\" \"" + name +
                             "\" (func " + signature.get<std::string>() + ")))";
            auto guest = wasmtime::Module::compile(engine, wat);
            ASSERT_TRUE(static_cast<bool>(guest)) << guest.err_ref().message();
            const auto linked = linker.instantiate(store, guest.ok_ref());
            if (!linked)
                ADD_FAILURE() << module << "." << name << ": "
                              << linked.err_ref().message();
        }
}
}
