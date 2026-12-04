// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <atomic>
#include <cstdint>
#include <filesystem>
#include <functional>
#include <memory>
#include <mutex>
#include <string>
#include <thread>
#include <utility>
#include <variant>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/testutil/testutil.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "arc/cpp/runtime/errors/errors.h"
#include "arc/cpp/runtime/node/factory.h"
#include "arc/cpp/runtime/state/state.h"
#include "arc/cpp/stl/testutil/testutil.h"
#include "driver/arc/status/status.h"
#include "driver/journal/journal.h"
#include "driver/outbox/pb/call.pb.h"

namespace driver::arc::status {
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

// make_set_ir_node builds a `set` IR node with the {key_or_name, message, variant}
// config.
::arc::ir::Node make_set_ir_node(
    const std::string &key_or_name,
    const std::string &message,
    const std::string &variant
) {
    ::arc::ir::Node node;
    node.key = "status";
    node.type = "set";
    ::arc::types::Type str_type;
    str_type.kind = ::arc::types::Kind::String;
    ::arc::types::Param key_param;
    key_param.name = "key_or_name";
    key_param.type = str_type;
    key_param.value = key_or_name;
    ::arc::types::Param message_param;
    message_param.name = "message";
    message_param.type = str_type;
    message_param.value = message;
    ::arc::types::Param variant_param;
    variant_param.name = "variant";
    variant_param.type = std::move(str_type);
    variant_param.value = variant;
    node.inputs = ::arc::types::Params{key_param, message_param, variant_param};
    ::arc::types::Type out_type;
    out_type.kind = ::arc::types::Kind::String;
    ::arc::types::Param out;
    out.name = "output";
    out.type = std::move(out_type);
    node.outputs = ::arc::types::Params{out};
    return node;
}

::arc::types::Param str_input(const std::string &name) {
    ::arc::types::Param p;
    p.name = name;
    p.type = ::arc::types::Type{.kind = ::arc::types::Kind::String};
    return p;
}

// set_spec declares the set native's input shape for building test configs.
::arc::stl::testutil::NodeSpec set_spec() {
    ::arc::types::Param out;
    out.name = ::arc::ir::default_output_param;
    out.type = ::arc::types::Type{.kind = ::arc::types::Kind::String};
    ::arc::stl::testutil::NodeSpec spec;
    spec.type = "set";
    spec.outputs.push_back(std::move(out));
    spec.inputs.push_back(str_input("key_or_name"));
    spec.inputs.push_back(str_input("message"));
    spec.inputs.push_back(str_input("variant"));
    return spec;
}

/// @brief a report captured by recordingReporter.
struct Report {
    std::string message;
    std::string description;
};

/// @brief the reports of a recording reporter, which the outbox thread writes.
struct Reports {
    std::mutex mu;
    std::vector<Report> reports;

    std::vector<Report> snapshot() {
        std::lock_guard lock(this->mu);
        return this->reports;
    }
};

/// @brief returns a reporter that appends each report to out.
Reporter recordingReporter(const std::shared_ptr<Reports> &out) {
    return [out](const std::string &message, const std::string &description) {
        std::lock_guard lock(out->mu);
        out->reports.push_back({message, description});
    };
}

Reporter noopReporter() {
    return [](const std::string &, const std::string &) {};
}

// Unique per test to avoid cross-run contamination on a shared cluster.
std::string unique_name(const std::string &prefix) {
    return prefix + std::to_string(
                        static_cast<unsigned>(x::telem::TimeStamp::now().nanoseconds())
                    );
}

// build_ir wraps a node in a minimal ir::IR so state::State can be built.
::arc::ir::IR build_ir(::arc::ir::Node node) {
    ::arc::ir::IR ir;
    ir.nodes.push_back(std::move(node));
    ::arc::ir::Function fn;
    fn.key = "fn";
    ir.functions.push_back(fn);
    return ir;
}

}

class StatusTest : public ::testing::Test {
protected:
    std::shared_ptr<synnax::Synnax> client;
    std::filesystem::path dir;
    std::shared_ptr<::driver::outbox::Outbox> outbox;
    std::filesystem::path keys_path;
    std::shared_ptr<Keys> keys;

    void SetUp() override {
        this->client = std::make_shared<synnax::Synnax>(new_test_client());
        this->dir = std::filesystem::temp_directory_path() /
                    ("status_test_" + x::uuid::create().to_string());
        this->keys_path = std::filesystem::temp_directory_path() /
                          ("status_keys_" + x::uuid::create().to_string());
        this->keys = ASSERT_NIL_P(Keys::open(this->keys_path, "cluster"));
        this->outbox = this->open_outbox(this->client);
    }

    void TearDown() override {
        this->outbox.reset();
        std::filesystem::remove_all(this->dir);
        std::filesystem::remove(this->keys_path);
    }

    [[nodiscard]] std::shared_ptr<::driver::outbox::Outbox> open_outbox(
        const std::shared_ptr<synnax::Synnax> &c,
        const std::uint64_t max_bytes = ::driver::outbox::Config{}.max_bytes,
        const x::telem::TimeSpan retry = x::telem::SECOND
    ) const {
        ::driver::outbox::Config cfg{
            .dir = this->dir,
            .statuses = c->statuses,
            .max_bytes = max_bytes,
        };
        cfg.retry.base_interval = retry;
        cfg.retry.max_interval = retry;
        // The outbox records each resolved key, as the rack makes it do.
        cfg.on_resolved =
            [this](const std::string &key_or_name, const std::string &key) {
                return this->keys->set(key_or_name, key);
            };
        return ASSERT_NIL_P(::driver::outbox::Outbox::open(cfg));
    }

    void wait_sent() const { ASSERT_EVENTUALLY_EQ(this->outbox->size(), 0); }
};

/// @brief it should handle only the set node.
TEST_F(StatusTest, HandlesSet) {
    Module module(this->outbox, this->keys, noopReporter());
    EXPECT_TRUE(module.handles("set"));
    EXPECT_FALSE(module.handles("delete"));
    EXPECT_FALSE(module.handles("set_status"));
    EXPECT_FALSE(module.handles("anything_else"));
}

/// @brief it should name the module status.
TEST_F(StatusTest, ModuleNameIsStatus) {
    Module module(this->outbox, this->keys, noopReporter());
    EXPECT_EQ(module.module_name(), "status");
}

/// @brief it should create a set node from the bare type.
TEST_F(StatusTest, CreatesSetNodeFromBareType) {
    auto node = make_set_ir_node("test_key", "msg", "warning");
    auto ir = build_ir(node);
    const auto s = ASSERT_NIL_P(
        ::arc::runtime::state::State::open(
            ::arc::runtime::state::Config{.ir = ir, .channels = {}},
            ::arc::runtime::errors::noop_handler
        )
    );
    auto st = ASSERT_NIL_P(s->node("status"));
    Module module(this->outbox, this->keys, noopReporter());
    auto created = ASSERT_NIL_P(
        module.create(::arc::runtime::node::Config(ir, ir.nodes[0], std::move(st)))
    );
    ASSERT_NE(created, nullptr);
    EXPECT_NE(dynamic_cast<SetStatus *>(created.get()), nullptr);
}

/// @brief it should create a set node from the qualified type through a multi
/// factory.
TEST_F(StatusTest, CreatesNodeWithQualifiedTypeViaMultiFactory) {
    auto node = make_set_ir_node("test_key", "msg", "warning");
    node.type = "status.set";
    auto ir = build_ir(node);
    const auto s = ASSERT_NIL_P(
        ::arc::runtime::state::State::open(
            ::arc::runtime::state::Config{.ir = ir, .channels = {}},
            ::arc::runtime::errors::noop_handler
        )
    );
    auto st = ASSERT_NIL_P(s->node("status"));
    auto module = std::make_shared<Module>(this->outbox, this->keys, noopReporter());
    ::arc::runtime::node::MultiFactory multi({module});
    auto created = ASSERT_NIL_P(
        multi.create(::arc::runtime::node::Config(ir, ir.nodes[0], std::move(st)))
    );
    ASSERT_NE(created, nullptr);
    EXPECT_NE(dynamic_cast<SetStatus *>(created.get()), nullptr);
}

/// @brief it should return NOT_FOUND for an unknown node type.
TEST_F(StatusTest, ReturnsNotFoundForUnknownType) {
    auto node = make_set_ir_node("test_key", "msg", "warning");
    node.type = "not_set_or_delete";
    auto ir = build_ir(node);
    const auto s = ASSERT_NIL_P(
        ::arc::runtime::state::State::open(
            ::arc::runtime::state::Config{.ir = ir, .channels = {}},
            ::arc::runtime::errors::noop_handler
        )
    );
    auto st = ASSERT_NIL_P(s->node("status"));
    Module module(this->outbox, this->keys, noopReporter());
    const auto created = ASSERT_OCCURRED_AS_P(
        module.create(::arc::runtime::node::Config(ir, ir.nodes[0], std::move(st))),
        x::errors::NOT_FOUND
    );
    EXPECT_EQ(created, nullptr);
}

/// @brief it should read a var-bound message when the node runs.
TEST_F(StatusTest, ReadsAVarBoundMessageAtFireTime) {
    const auto reports = std::make_shared<Reports>();
    const auto name = unique_name("var_msg_");
    const auto f = set_spec().config(
        {name,
         std::shared_ptr<::arc::stl::testutil::VarBinding>(
             ::arc::stl::testutil::var_of<std::string>("live message")
         ),
         "info"}
    );
    Module module(this->outbox, this->keys, recordingReporter(reports));
    auto created = ASSERT_NIL_P(module.create(f.make_config()));

    auto ctx = make_context();
    ASSERT_NIL(created->next(ctx));
    this->wait_sent();
    ASSERT_NIL(created->next(ctx));

    const auto node = f.make_node();
    const auto new_key = std::get<std::string>((*node.output(0)).at(0));
    const auto retrieved = ASSERT_NIL_P(this->client->statuses.retrieve(new_key));
    EXPECT_EQ(retrieved.message, "live message");
    EXPECT_TRUE(reports->snapshot().empty());
}

/// @brief it should output an empty key before the first set resolves, and the key
/// of the last resolved set after.
TEST_F(StatusTest, OutputsLastResolvedKey) {
    const auto name = unique_name("set_next_");
    const auto f = set_spec().config({name, "the message", "info"});
    Module module(this->outbox, this->keys, noopReporter());
    auto created = ASSERT_NIL_P(module.create(f.make_config()));
    const auto node = f.make_node();
    auto ctx = make_context();

    ASSERT_NIL(created->next(ctx));
    EXPECT_EQ(std::get<std::string>((*node.output(0)).at(0)), "");
    this->wait_sent();
    ASSERT_NIL(created->next(ctx));
    const auto key = std::get<std::string>((*node.output(0)).at(0));
    ASSERT_FALSE(key.empty());
    const auto retrieved = ASSERT_NIL_P(this->client->statuses.retrieve(key));
    EXPECT_EQ(retrieved.name, name);
    EXPECT_EQ(retrieved.message, "the message");
    EXPECT_EQ(retrieved.variant, "info");
}

/// @brief it should output the key of a name that resolved before a restart at once.
TEST_F(StatusTest, OutputsKnownKeyAfterRestart) {
    const auto name = unique_name("set_restart_");
    const auto f = set_spec().config({name, "the message", "info"});
    std::string key;
    {
        Module module(this->outbox, this->keys, noopReporter());
        auto created = ASSERT_NIL_P(module.create(f.make_config()));
        auto ctx = make_context();
        ASSERT_NIL(created->next(ctx));
        this->wait_sent();
        key = this->keys->get(name);
        ASSERT_FALSE(key.empty());
    }
    this->keys = ASSERT_NIL_P(Keys::open(this->keys_path, "cluster"));
    Module module(this->outbox, this->keys, noopReporter());
    auto created = ASSERT_NIL_P(module.create(f.make_config()));
    const auto node = f.make_node();
    auto ctx = make_context();
    ASSERT_NIL(created->next(ctx));
    EXPECT_EQ(std::get<std::string>((*node.output(0)).at(0)), key);
}

/// @brief it should output the key of a set that waited on the disk through a restart,
/// once the Core takes it.
TEST_F(StatusTest, OutputsKeyOfReplayedSet) {
    const auto name = unique_name("set_replay_");
    const auto f = set_spec().config({name, "the message", "info"});
    this->outbox.reset();
    auto cfg = test_client_config();
    cfg.port = 1;
    this->outbox = this->open_outbox(std::make_shared<synnax::Synnax>(cfg));
    {
        Module module(this->outbox, this->keys, noopReporter());
        auto created = ASSERT_NIL_P(module.create(f.make_config()));
        auto ctx = make_context();
        ASSERT_NIL(created->next(ctx));
    }
    this->outbox.reset();
    this->keys = ASSERT_NIL_P(Keys::open(this->keys_path, "cluster"));
    this->outbox = this->open_outbox(this->client);
    this->wait_sent();
    Module module(this->outbox, this->keys, noopReporter());
    auto created = ASSERT_NIL_P(module.create(f.make_config()));
    const auto node = f.make_node();
    auto ctx = make_context();
    ASSERT_NIL(created->next(ctx));
    const auto key = std::get<std::string>((*node.output(0)).at(0));
    ASSERT_FALSE(key.empty());
    EXPECT_EQ(ASSERT_NIL_P(this->client->statuses.retrieve(key)).name, name);
}

/// @brief it should stamp the status with the time the node runs.
TEST_F(StatusTest, NextStampsTimeWhenItRuns) {
    const auto name = unique_name("set_time_");
    const auto preset_key = ASSERT_NIL_P(this->client->statuses.set_by_key_or_name(
                                             name,
                                             "initial",
                                             "info",
                                             x::telem::TimeStamp(1)
                                         ))
                                .key;
    const auto f = set_spec().config({preset_key, "the message", "info"});
    Module module(this->outbox, this->keys, noopReporter());
    auto created = ASSERT_NIL_P(module.create(f.make_config()));

    auto ctx = make_context();
    const auto before = x::telem::TimeStamp::now();
    ASSERT_NIL(created->next(ctx));
    const auto after = x::telem::TimeStamp::now();
    this->wait_sent();

    const auto retrieved = ASSERT_NIL_P(this->client->statuses.retrieve(preset_key));
    EXPECT_EQ(retrieved.message, "the message");
    EXPECT_GE(retrieved.time, before);
    EXPECT_LE(retrieved.time, after);
}

/// @brief it should send every set, in order.
TEST_F(StatusTest, NextRepeatedCallsKeepWriting) {
    const auto name = unique_name("set_repeat_");
    const auto preset_key = ASSERT_NIL_P(this->client->statuses.set_by_key_or_name(
                                             name,
                                             "initial",
                                             "info",
                                             x::telem::TimeStamp()
                                         ))
                                .key;
    const auto f = set_spec().config({preset_key, "msg", "info"});
    Module module(this->outbox, this->keys, noopReporter());
    auto created = ASSERT_NIL_P(module.create(f.make_config()));

    auto ctx = make_context();
    ASSERT_NIL(created->next(ctx));
    ASSERT_NIL(created->next(ctx));
    ASSERT_NIL(created->next(ctx));
    this->wait_sent();
    const auto retrieved = ASSERT_NIL_P(this->client->statuses.retrieve(preset_key));
    EXPECT_EQ(retrieved.message, "msg");
}

/// @brief it should warn when the Core rejects a set, and drop the set.
TEST_F(StatusTest, NextWarnsOnInvalidVariant) {
    const auto reports = std::make_shared<Reports>();
    const auto f = set_spec().config({unique_name("set_iv_"), "msg", "bogus"});
    Module module(this->outbox, this->keys, recordingReporter(reports));
    auto created = ASSERT_NIL_P(module.create(f.make_config()));

    auto ctx = make_context();
    ASSERT_NIL(created->next(ctx));
    this->wait_sent();
    EXPECT_EQ(this->outbox->dropped(), 1);
    const auto calls = reports->snapshot();
    ASSERT_EQ(calls.size(), 1u);
    EXPECT_EQ(calls[0].message, "Failed to set status");
    EXPECT_NE(calls[0].description.find("invalid status variant"), std::string::npos);
}

/// @brief it should queue a set and return at once while the Core is unreachable.
TEST_F(StatusTest, NeverBlocksWithCoreUnreachable) {
    this->outbox.reset();
    auto cfg = test_client_config();
    cfg.port = 1;
    this->outbox = this->open_outbox(std::make_shared<synnax::Synnax>(cfg));
    const auto reports = std::make_shared<Reports>();
    const auto f = set_spec().config({unique_name("set_down_"), "msg", "info"});
    Module module(this->outbox, this->keys, recordingReporter(reports));
    auto created = ASSERT_NIL_P(module.create(f.make_config()));
    const auto node = f.make_node();

    auto ctx = make_context();
    const auto start = x::telem::TimeStamp::now();
    for (int i = 0; i < 3; i++)
        ASSERT_NIL(created->next(ctx));
    EXPECT_LT(x::telem::TimeStamp::now() - start, x::telem::SECOND);
    EXPECT_EQ(std::get<std::string>((*node.output(0)).at(0)), "");
    // The outbox can drop a set that a later set of the same status replaces.
    EXPECT_GE(this->outbox->size(), 1);
    EXPECT_EQ(this->outbox->dropped(), 0);
    EXPECT_TRUE(reports->snapshot().empty());
}

/// @brief it should check output truthiness without throwing.
TEST_F(StatusTest, IsOutputTruthyDoesNotThrow) {
    auto node = make_set_ir_node("truthy", "msg", "info");
    auto ir = build_ir(node);
    const auto s = ASSERT_NIL_P(
        ::arc::runtime::state::State::open(
            ::arc::runtime::state::Config{.ir = ir, .channels = {}},
            ::arc::runtime::errors::noop_handler
        )
    );
    auto st = ASSERT_NIL_P(s->node("status"));
    Module module(this->outbox, this->keys, noopReporter());
    auto created = ASSERT_NIL_P(
        module.create(::arc::runtime::node::Config(ir, ir.nodes[0], std::move(st)))
    );
    EXPECT_NO_THROW({ (void) created->is_output_truthy(0); });
}

/// @brief it should make its output truthy once it queues a set, before the set
/// resolves, and falsy again after a reset.
TEST_F(StatusTest, OutputIsTruthyOnceQueued) {
    this->outbox.reset();
    auto cfg = test_client_config();
    cfg.port = 1;
    this->outbox = this->open_outbox(std::make_shared<synnax::Synnax>(cfg));
    const auto f = set_spec().config({unique_name("set_truthy_"), "msg", "info"});
    Module module(this->outbox, this->keys, noopReporter());
    auto created = ASSERT_NIL_P(module.create(f.make_config()));

    auto ctx = make_context();
    EXPECT_FALSE(created->is_output_truthy(0));
    ASSERT_NIL(created->next(ctx));
    EXPECT_EQ(std::get<std::string>((*f.make_node().output(0)).at(0)), "");
    EXPECT_TRUE(created->is_output_truthy(0));
    created->reset(ctx);
    EXPECT_FALSE(created->is_output_truthy(0));
}

/// @brief it should keep its output falsy when the outbox refuses the set, so a
/// sequence step does not move on.
TEST_F(StatusTest, OutputIsFalsyWhenRefused) {
    this->outbox.reset();
    auto cfg = test_client_config();
    cfg.port = 1;
    this->outbox = this->open_outbox(std::make_shared<synnax::Synnax>(cfg), 1);
    const auto f = set_spec().config({unique_name("set_refused_"), "msg", "info"});
    Module module(this->outbox, this->keys, noopReporter());
    auto created = ASSERT_NIL_P(module.create(f.make_config()));
    auto ctx = make_context();
    ASSERT_NIL(created->next(ctx));
    EXPECT_EQ(this->outbox->refused(), 1);
    EXPECT_FALSE(created->is_output_truthy(0));
}

/// @brief it should drop a set too large for the outbox without a retry, so a sequence
/// step moves on.
TEST_F(StatusTest, DropsASetTooLargeForTheOutbox) {
    const std::string message(::driver::outbox::Config{}.max_payload + 1, 'x');
    const auto f = set_spec().config({unique_name("set_too_large_"), message, "info"});
    Module module(this->outbox, this->keys, noopReporter());
    auto created = ASSERT_NIL_P(module.create(f.make_config()));
    bool replay = false;
    auto ctx = make_context();
    ctx.mark_self_changed = [&] { replay = true; };
    ASSERT_NIL(created->next(ctx));
    EXPECT_FALSE(replay);
    EXPECT_TRUE(created->is_output_truthy(0));
    EXPECT_EQ(this->outbox->size(), 0);
}

/// @brief it should run again after the retry interval while the outbox refuses its
/// set, and stop once the outbox takes the set.
TEST_F(StatusTest, RetriesARefusedSet) {
    this->outbox.reset();
    auto cfg = test_client_config();
    cfg.port = 1;
    this->outbox = this->open_outbox(
        std::make_shared<synnax::Synnax>(cfg),
        1,
        250 * x::telem::MILLISECOND
    );
    const auto f = set_spec().config({unique_name("set_retry_"), "msg", "info"});
    bool replay = false;
    x::telem::TimeSpan deadline;
    auto ctx = make_context();
    ctx.cycle.elapsed = x::telem::SECOND;
    ctx.mark_self_changed = [&] { replay = true; };
    ctx.set_deadline = [&](const x::telem::TimeSpan at, x::telem::TimeSpan) {
        deadline = at;
    };
    {
        // The module holds the outbox, so it ends before the outbox reopens.
        Module module(this->outbox, this->keys, noopReporter());
        auto created = ASSERT_NIL_P(module.create(f.make_config()));
        ASSERT_NIL(created->next(ctx));
    }
    EXPECT_TRUE(replay);
    EXPECT_EQ(deadline, x::telem::SECOND + 250 * x::telem::MILLISECOND);
    this->outbox.reset();
    this->outbox = this->open_outbox(std::make_shared<synnax::Synnax>(cfg));
    Module taken(this->outbox, this->keys, noopReporter());
    auto again = ASSERT_NIL_P(taken.create(f.make_config()));
    replay = false;
    ASSERT_NIL(again->next(ctx));
    EXPECT_FALSE(replay);
    EXPECT_TRUE(again->is_output_truthy(0));
}

/// @brief it should try a refused set again only at its deadline, and re-arm the
/// deadline on an earlier wake.
TEST_F(StatusTest, RetriesARefusedSetOnlyAtItsDeadline) {
    this->outbox.reset();
    auto cfg = test_client_config();
    cfg.port = 1;
    this->outbox = this->open_outbox(
        std::make_shared<synnax::Synnax>(cfg),
        1,
        250 * x::telem::MILLISECOND
    );
    const auto f = set_spec().config({unique_name("set_deadline_"), "msg", "info"});
    Module module(this->outbox, this->keys, noopReporter());
    auto created = ASSERT_NIL_P(module.create(f.make_config()));
    x::telem::TimeSpan deadline;
    auto ctx = make_context();
    ctx.cycle.elapsed = x::telem::SECOND;
    ctx.set_deadline = [&](const x::telem::TimeSpan at, x::telem::TimeSpan) {
        deadline = at;
    };
    ASSERT_NIL(created->next(ctx));
    ASSERT_EQ(this->outbox->refused(), 1);
    const auto due = x::telem::SECOND + 250 * x::telem::MILLISECOND;
    ctx.cycle.elapsed = x::telem::SECOND + 100 * x::telem::MILLISECOND;
    ASSERT_NIL(created->next(ctx));
    ctx.cycle.elapsed = due;
    ctx.cycle.reason = ::arc::runtime::node::RunReason::ChannelInput;
    ASSERT_NIL(created->next(ctx));
    EXPECT_EQ(this->outbox->refused(), 1);
    EXPECT_EQ(deadline, due);
    ctx.cycle.reason = ::arc::runtime::node::RunReason::TimerTick;
    ASSERT_NIL(created->next(ctx));
    EXPECT_EQ(this->outbox->refused(), 2);
    EXPECT_EQ(deadline, due + 250 * x::telem::MILLISECOND);
}

/// @brief it should report a set the full outbox refuses from the outbox thread, with
/// no later set, since the caller must never wait on the Core.
TEST_F(StatusTest, ReportsARefusedSetFromTheOutboxThread) {
    this->outbox.reset();
    auto cfg = test_client_config();
    cfg.port = 1;
    this->outbox = this->open_outbox(
        std::make_shared<synnax::Synnax>(cfg),
        1,
        x::telem::MILLISECOND
    );
    // The outbox has room for no set, so it refuses the first.
    const auto reports = std::make_shared<Reports>();
    const auto caller = std::this_thread::get_id();
    std::atomic<bool> on_caller = false;
    const auto record = recordingReporter(reports);
    const auto f = set_spec().config({unique_name("set_full_"), "msg", "info"});
    Module module(
        this->outbox,
        this->keys,
        [&, record](const std::string &message, const std::string &description) {
            if (std::this_thread::get_id() == caller) on_caller = true;
            record(message, description);
        }
    );
    auto created = ASSERT_NIL_P(module.create(f.make_config()));

    auto ctx = make_context();
    ASSERT_NIL(created->next(ctx));
    EXPECT_EQ(this->outbox->refused(), 1);
    ASSERT_EVENTUALLY_FALSE(reports->snapshot().empty());
    const auto got = reports->snapshot();
    EXPECT_EQ(got[0].message, HOLD_MSG);
    EXPECT_EQ(got[0].description, refused_description(1, ::driver::outbox::FULL, true));
    EXPECT_FALSE(on_caller.load());
}

/// @brief it should report a set that the Core took but whose key the Driver cannot
/// save apart from a failed set.
TEST_F(StatusTest, ReportsAFailedKeySave) {
    this->outbox.reset();
    const auto save_err = x::errors::Error(::driver::journal::BASE_ERROR, "disk full");
    this->outbox = ASSERT_NIL_P(
        ::driver::outbox::Outbox::open({
            .dir = this->dir,
            .statuses = this->client->statuses,
            .on_resolved = [save_err](const std::string &, const std::string &) {
                return save_err;
            },
        })
    );
    const auto reports = std::make_shared<Reports>();
    const auto f = set_spec().config({unique_name("set_save_"), "msg", "info"});
    Module module(this->outbox, this->keys, recordingReporter(reports));
    auto created = ASSERT_NIL_P(module.create(f.make_config()));
    auto ctx = make_context();
    ASSERT_NIL(created->next(ctx));
    ASSERT_EVENTUALLY_FALSE(reports->snapshot().empty());
    const auto got = reports->snapshot();
    EXPECT_EQ(got[0].message, KEY_SAVE_FAILURE_MSG);
    EXPECT_TRUE(got[0].description.contains("disk full"));
}

/// @brief it should report a set whose name several statuses share.
TEST_F(StatusTest, ReportsDuplicateStatusNames) {
    const auto name = unique_name("set_dup_");
    for (const auto *suffix: {"_a", "_b"}) {
        synnax::status::Status<> s;
        s.key = name + suffix;
        s.name = name;
        s.variant = "info";
        s.message = "first";
        s.time = x::telem::TimeStamp::now();
        ASSERT_NIL(this->client->statuses.set(s));
    }
    const auto reports = std::make_shared<Reports>();
    const auto f = set_spec().config({name, "msg", "info"});
    Module module(this->outbox, this->keys, recordingReporter(reports));
    auto created = ASSERT_NIL_P(module.create(f.make_config()));
    auto ctx = make_context();
    ASSERT_NIL(created->next(ctx));
    ASSERT_EVENTUALLY_FALSE(reports->snapshot().empty());
    const auto got = reports->snapshot();
    EXPECT_EQ(got[0].message, MULTI_MATCH_MSG);
    EXPECT_TRUE(got[0].description.contains(name));
}

/// @brief it should send the sets it queued while the Core was unreachable once the
/// Driver restarts and the Core is reachable again, with the last set winning.
TEST_F(StatusTest, SendsSetsQueuedDuringAnOutageAfterARestart) {
    const auto key = ASSERT_NIL_P(this->client->statuses.set_by_key_or_name(
                                      unique_name("set_outage_"),
                                      "initial",
                                      "info",
                                      x::telem::TimeStamp(1)
                                  ))
                         .key;
    this->outbox.reset();
    auto cfg = test_client_config();
    cfg.port = 1;
    this->outbox = this->open_outbox(
        std::make_shared<synnax::Synnax>(cfg),
        ::driver::outbox::Config{}.max_bytes,
        x::telem::HOUR
    );
    {
        Module module(this->outbox, this->keys, noopReporter());
        auto ctx = make_context();
        for (const auto *msg: {"first", "second", "last"}) {
            const auto f = set_spec().config({key, msg, "info"});
            auto created = ASSERT_NIL_P(module.create(f.make_config()));
            ASSERT_NIL(created->next(ctx));
        }
    }
    // The outbox can drop a set that a later set of the same status replaces.
    EXPECT_GE(this->outbox->size(), 1);
    this->outbox.reset();
    this->outbox = this->open_outbox(this->client);
    this->wait_sent();
    const auto retrieved = ASSERT_NIL_P(this->client->statuses.retrieve(key));
    EXPECT_EQ(retrieved.message, "last");
}

/// @brief it should report a refused set while the outbox waits to retry a send.
TEST_F(StatusTest, ReportsARefusedSetDuringARetryWait) {
    this->outbox.reset();
    auto cfg = test_client_config();
    cfg.port = 1;
    const auto name = unique_name("set_wait_");
    ::driver::outbox::pb::Call call;
    auto *set = call.mutable_set_status();
    set->set_key_or_name(name);
    // A long message, so one set is larger than the headers of two segments.
    const std::string message(200, 'm');
    set->set_message(message);
    set->set_variant("info");
    set->set_time(x::telem::TimeStamp::now().nanoseconds());
    const auto call_bytes = ::driver::journal::RECORD_PREFIX_SIZE + call.ByteSizeLong();
    // Room for one set, with or without the header of a new segment.
    this->outbox = this->open_outbox(
        std::make_shared<synnax::Synnax>(cfg),
        2 * ::driver::journal::HEADER_SIZE + call_bytes + call_bytes / 2,
        x::telem::HOUR
    );
    const auto reports = std::make_shared<Reports>();
    Module module(this->outbox, this->keys, recordingReporter(reports));
    auto ctx = make_context();
    // A set of another status of the same size, so the outbox cannot replace the first.
    auto other = name;
    other[0] = 't';
    for (const auto &n: {name, other}) {
        const auto f = set_spec().config({n, message, "info"});
        auto created = ASSERT_NIL_P(module.create(f.make_config()));
        ASSERT_NIL(created->next(ctx));
    }
    ASSERT_EVENTUALLY_FALSE(reports->snapshot().empty());
}

/// @brief it should report the refused sets once, with their count and reason.
TEST(SetsTest, ReportsRefusedSetsOnce) {
    const auto reports = std::make_shared<Reports>();
    Sets sets(nullptr, recordingReporter(reports));
    const auto full = x::errors::Error(::driver::outbox::FULL, "outbox is full");
    sets.refuse(full);
    sets.refuse(full);
    sets.report_refused();
    sets.report_refused();
    const auto calls = reports->snapshot();
    ASSERT_EQ(calls.size(), 1u);
    EXPECT_EQ(calls[0].message, SET_FAILURE_MSG);
    EXPECT_EQ(
        calls[0].description,
        "Dropped 2 sets, because the Driver holds the most changes it can until the "
        "Core takes them. Check the connection to the Core, or set statuses less "
        "often."
    );
}

/// @brief it should report held sets apart from dropped sets.
TEST(SetsTest, ReportsHeldSetsApartFromDroppedSets) {
    const auto reports = std::make_shared<Reports>();
    Sets sets(nullptr, recordingReporter(reports));
    const auto full = x::errors::Error(::driver::outbox::FULL, "outbox is full");
    sets.refuse(full);
    sets.refuse(full, true);
    sets.refuse(full, true);
    sets.report_refused();
    const auto calls = reports->snapshot();
    ASSERT_EQ(calls.size(), 2u);
    EXPECT_EQ(calls[0].message, SET_FAILURE_MSG);
    EXPECT_TRUE(calls[0].description.starts_with("Dropped 1 set,"));
    EXPECT_EQ(calls[1].message, HOLD_MSG);
    EXPECT_TRUE(calls[1].description.starts_with("Holding 2 sets to try again,"));
}

/// @brief it should count a set that a node tries again as held only once.
TEST_F(StatusTest, CountsARetriedSetAsHeldOnce) {
    this->outbox.reset();
    auto cfg = test_client_config();
    cfg.port = 1;
    this->outbox = this->open_outbox(
        std::make_shared<synnax::Synnax>(cfg),
        1,
        250 * x::telem::MILLISECOND
    );
    const auto reports = std::make_shared<Reports>();
    const auto f = set_spec().config({unique_name("set_held_"), "msg", "info"});
    Module module(this->outbox, this->keys, recordingReporter(reports));
    auto created = ASSERT_NIL_P(module.create(f.make_config()));
    auto ctx = make_context();
    for (int i = 0; i < 3; i++) {
        ctx.cycle.elapsed = i * x::telem::SECOND;
        ASSERT_NIL(created->next(ctx));
    }
    ASSERT_EQ(this->outbox->refused(), 3);
    ASSERT_EVENTUALLY_FALSE(reports->snapshot().empty());
    const auto got = reports->snapshot();
    ASSERT_EQ(got.size(), 1u);
    EXPECT_EQ(got[0].message, HOLD_MSG);
    EXPECT_EQ(got[0].description, refused_description(1, ::driver::outbox::FULL, true));
}

/// @brief it should give the error of a set the outbox failed to write.
TEST(SetsTest, ReportsTheErrorOfAFailedWrite) {
    const auto reports = std::make_shared<Reports>();
    Sets sets(nullptr, recordingReporter(reports));
    sets.refuse(x::errors::Error(::driver::outbox::BASE_ERROR, "disk failed"));
    sets.report_refused();
    const auto calls = reports->snapshot();
    ASSERT_EQ(calls.size(), 1u);
    EXPECT_EQ(calls[0].description, "Dropped 1 set: disk failed");
}

}
