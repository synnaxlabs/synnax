// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <memory>
#include <string>

#include "gtest/gtest.h"

#include "x/cpp/testutil/testutil.h"

#include "arc/cpp/runtime/node/node.h"
#include "arc/cpp/stl/testutil/testutil.h"
#include "driver/arc/program/program.h"

namespace driver::arc::program {
namespace {
::arc::runtime::node::Context make_context() {
    return ::arc::runtime::node::Context{
        .cycle =
            {.elapsed = x::telem::TimeSpan(0),
             .reason = ::arc::runtime::node::RunReason::TimerTick},
        .mark_changed = [](size_t) {},
        .mark_self_changed = [] {},
        .set_deadline = [](x::telem::TimeSpan, x::telem::TimeSpan) {},
        .report_error = [](const x::errors::Error &) {},
    };
}

::arc::types::Param str_input(const std::string &name) {
    ::arc::types::Param p;
    p.name = name;
    p.type = ::arc::types::Type{.kind = ::arc::types::Kind::String};
    return p;
}

::arc::stl::testutil::NodeSpec exit_spec() {
    ::arc::stl::testutil::NodeSpec spec;
    spec.type = "exit";
    spec.inputs.push_back(str_input("message"));
    spec.inputs.push_back(str_input("variant"));
    return spec;
}
}

/// @brief it should name the program module and handle only exit.
TEST(ProgramModuleTest, HandlesExit) {
    const Module module(std::make_shared<ExitState>());
    EXPECT_EQ(module.module_name(), "program");
    EXPECT_TRUE(module.handles("exit"));
    EXPECT_FALSE(module.handles("set"));
}

/// @brief it should record the first exit that a program asks for.
TEST(ProgramModuleTest, RecordsFirstExit) {
    auto exit = std::make_shared<ExitState>();
    Module module(exit);
    const auto first = exit_spec().config({"Done", "info"});
    const auto second = exit_spec().config({"Later", ""});
    auto first_node = ASSERT_NIL_P(module.create(first.make_config()));
    auto second_node = ASSERT_NIL_P(module.create(second.make_config()));
    EXPECT_FALSE(exit->requested().has_value());
    auto ctx = make_context();
    ASSERT_NIL(first_node->next(ctx));
    ASSERT_NIL(second_node->next(ctx));
    ASSERT_TRUE(exit->requested().has_value());
    const auto requested = exit->requested().value();
    EXPECT_EQ(requested.message, "Done");
    EXPECT_EQ(requested.variant, "info");
    EXPECT_FALSE(first_node->is_output_truthy(0));
    exit->clear();
    EXPECT_FALSE(exit->requested().has_value());
}

/// @brief it should reject an exit whose inputs are not strings.
TEST(ProgramModuleTest, RejectsNonStringInputs) {
    Module module(std::make_shared<ExitState>());
    auto spec = exit_spec();
    spec.inputs[0].type = ::arc::types::Type{.kind = ::arc::types::Kind::U8};
    const auto f = spec.config({1, ""});
    ASSERT_OCCURRED_AS_P(module.create(f.make_config()), x::errors::VALIDATION);
}
}
