// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// cspell:ignore tstill

#include <algorithm>
#include <atomic>
#include <chrono>
#include <condition_variable>
#include <cstdint>
#include <cstdlib>
#include <filesystem>
#include <functional>
#include <future>
#include <limits>
#include <memory>
#include <mutex>
#include <optional>
#include <set>
#include <stdexcept>
#include <thread>
#include <tuple>
#include <unordered_map>
#include <utility>
#include <variant>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/arc/proto.gen.h"
#include "client/cpp/channel/proto.gen.h"
#include "client/cpp/testutil/testutil.h"
#include "freighter/cpp/freighter.h"
#include "freighter/cpp/testutil/testutil.h"
#include "x/cpp/defer/defer.h"
#include "x/cpp/sync/list.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/thread/rt/rt.h"
#include "x/cpp/unit/unit.h"
#include "x/cpp/uuid/uuid.h"

#include "arc/cpp/runtime/errors/errors.h"
#include "arc/cpp/runtime/loop/loop.h"
#include "core/pkg/transport/grpc/arc/arc.pb.h"
#include "core/pkg/transport/grpc/channel/channel.pb.h"
#include "core/pkg/transport/grpc/status/status.pb.h"
#include "driver/arc/arc.h"
#include "driver/arc/task.h"
#include "driver/bypass/bypass.h"
#include "driver/bypass/pipeline/streamer.h"
#include "driver/bypass/pipeline/writer.h"
#include "driver/common/units.h"
#include "driver/control/state.h"
#include "driver/journal/journal.h"
#include "driver/outbox/outbox.h"
#include "driver/outbox/testutil/testutil.h"
#include "driver/pipeline/testutil/pipeline.h"
#include "driver/task/task.h"

namespace driver::arc {
/// @brief a task that runs an Arc program, and the config parsed from it.
struct ConfiguredTask {
    synnax::task::Task meta;
    arc::TaskConfig cfg;
};

/// @brief creates a rack, and configures a task named name on it to run arc_prog.
ConfiguredTask configure_task(
    const std::shared_ptr<synnax::Synnax> &client,
    const std::string &name,
    const synnax::arc::AutomationArc &arc_prog
) {
    const auto rack = ASSERT_NIL_P(
        client->racks.create(make_unique_channel_name(name + "_rack"))
    );
    synnax::task::Task meta{
        .rack = rack.key,
        .name = name,
        .type = "arc_runtime",
    };
    meta.config = nlohmann::json{{"arc_key", arc_prog.key.to_string()}};
    auto parser = x::json::Parser(meta.config);
    auto cfg = ASSERT_NIL_P(arc::TaskConfig::parse(client, parser));
    return {.meta = std::move(meta), .cfg = std::move(cfg)};
}

/// @brief returns status keys in a new temporary file, which it removes when the keys
/// end.
/// @throws std::runtime_error when the keys fail to open.
std::pair<std::shared_ptr<status::Keys>, x::errors::Error> test_keys() {
    const auto path = std::filesystem::temp_directory_path() /
                      ("status_keys_" + x::uuid::create().to_string());
    auto [keys, err] = status::Keys::open(path, "cluster");
    if (err) throw std::runtime_error(err.message());
    return {
        std::shared_ptr<status::Keys>(
            keys.get(),
            [keys, path](status::Keys *) mutable {
                keys.reset();
                std::error_code ec;
                std::filesystem::remove(path, ec);
            }
        ),
        x::errors::NIL
    };
}

/// @brief creates the Arc task with status keys in a new temporary file.
std::unique_ptr<arc::Task> create_task(
    const synnax::task::Task &task_meta,
    const std::shared_ptr<task::MockContext> &ctx,
    const arc::TaskConfig &task_cfg,
    std::shared_ptr<pipeline::WriterFactory> writer_factory,
    std::shared_ptr<pipeline::StreamerFactory> streamer_factory
) {
    return ASSERT_NIL_P(
        arc::Task::create(
            task_meta,
            ctx,
            task_cfg,
            test_keys(),
            std::move(writer_factory),
            std::move(streamer_factory)
        )
    );
}

/// @brief creates automation in the cluster and assigns its key.
x::errors::Error create_automation(
    const std::shared_ptr<synnax::Synnax> &client,
    synnax::arc::AutomationArc &automation
) {
    synnax::arc::Arc arc = automation;
    if (auto err = client->arcs.create(arc)) return err;
    automation = std::get<synnax::arc::AutomationArc>(arc);
    return x::errors::NIL;
}

/// @brief a stored input channel and a stored output channel of one data type.
struct IOChannels {
    synnax::channel::Channel input_ch;
    synnax::channel::Channel output_ch;
};

/// @brief creates a stored channel under a unique name built from the given one.
synnax::channel::Channel create_stored(
    const std::shared_ptr<synnax::Synnax> &client,
    const std::string &name,
    const x::telem::DataType &data_type
) {
    return ASSERT_NIL_P(
        client->channels.create(make_unique_channel_name(name), data_type, false)
    );
}

/// @brief creates an input and an output channel of the data type, under unique names
/// built from the given ones.
IOChannels create_io_channels(
    const std::shared_ptr<synnax::Synnax> &client,
    const std::string &input_name,
    const std::string &output_name,
    const x::telem::DataType &data_type
) {
    return {
        .input_ch = create_stored(client, input_name, data_type),
        .output_ch = create_stored(client, output_name, data_type),
    };
}

/// @brief creates an automation that passes the input channel of io to its output
/// channel, under a unique name built from the given one.
synnax::arc::AutomationArc create_passthrough_automation(
    const std::shared_ptr<synnax::Synnax> &client,
    const std::string &name,
    const IOChannels &io
) {
    synnax::arc::AutomationArc automation{{.name = make_unique_channel_name(name)}};
    automation.source = synnax::arc::TextSource{
        .text = ::arc::text::Text{
            .raw = "func pass() {val f32} f32 { return val }\n" + io.input_ch.name +
                   " -> pass() -> " + io.output_ch.name + "\n"
        }
    };
    EXPECT_NIL(create_automation(client, automation));
    return automation;
}

/// @brief creates a mock task context that holds an open outbox.
std::shared_ptr<task::MockContext>
create_context(const std::shared_ptr<synnax::Synnax> &client) {
    return std::make_shared<task::MockContext>(
        client,
        ::driver::outbox::testutil::open(client->statuses, client->ranges)
    );
}

/// @brief adds values of ch at stamps to fr, as the Core streams them: on a clock that
/// the time beside the channels names too, both at alignment.
template<typename T>
void add_samples(
    x::telem::Frame &fr,
    const synnax::channel::Channel &ch,
    const std::vector<x::telem::Timestamp> &stamps,
    const std::vector<T> &values,
    const x::telem::Alignment alignment = x::telem::Alignment(1, 0)
) {
    x::telem::Series data(values), time(stamps);
    data.alignment = time.alignment = alignment;
    // No channel of these specs has this key.
    data.clock = time.clock = ~ch.key;
    if (fr.times == nullptr)
        fr.times = std::make_unique<std::vector<x::telem::GroupTime>>();
    fr.times->push_back(x::telem::GroupTime{.series = std::move(time)});
    fr.emplace(ch.key, std::move(data));
}

/// @brief returns a frame that holds value of ch at stamp, as the Core streams it.
template<typename T>
x::telem::Frame stamped(
    const synnax::channel::Channel &ch,
    const x::telem::Timestamp stamp,
    const T value,
    const x::telem::Alignment alignment = x::telem::Alignment(1, 0)
) {
    x::telem::Frame fr(1);
    add_samples(fr, ch, {stamp}, std::vector<T>{value}, alignment);
    return fr;
}

/// @brief it should give the Arc runtime the key, type, virtual flag, name, and units
/// of a channel.
TEST(DigestOf, TakesEachFieldOfTheChannel) {
    synnax::channel::Channel ch;
    ch.key = 5;
    ch.data_type = x::telem::FLOAT64_T;
    ch.is_virtual = true;
    ch.name = "pressure";
    ch.unit_key = 1;
    ch.units = {{0, "psi"}, {1, "bar"}};
    const auto d = arc::digest_of(ch);
    EXPECT_EQ(d.key, 5);
    EXPECT_EQ(d.data_type, x::telem::FLOAT64_T);
    EXPECT_TRUE(d.is_virtual);
    EXPECT_EQ(d.name, "pressure");
    EXPECT_EQ(d.unit, 1);
    EXPECT_EQ(d.units, *ch.units);
}

/// @brief it should give the Arc runtime no unit for a channel that never had one.
TEST(DigestOf, TakesAChannelWithNoUnit) {
    const auto d = arc::digest_of(synnax::channel::Channel{});
    EXPECT_EQ(d.unit, 0);
    EXPECT_TRUE(d.units.empty());
}

TEST(TaskConfigParsing, DefaultLoopConfig) {
    nlohmann::json cfg{{"arc_key", "12345678-1234-5678-1234-567812345678"}};
    auto parser = x::json::Parser(nlohmann::to_string(cfg));
    arc::TaskConfig task_cfg(parser);
    ASSERT_TRUE(parser.ok());
    EXPECT_EQ(task_cfg.loop.mode, ::arc::runtime::loop::ExecutionMode::AUTO);
}

TEST(TaskConfigParsing, PerformanceLevels) {
    std::vector<std::pair<std::string, ::arc::runtime::loop::ExecutionMode>> levels = {
        {"auto", ::arc::runtime::loop::ExecutionMode::AUTO},
        {"low", ::arc::runtime::loop::ExecutionMode::EVENT_DRIVEN},
        {"medium", ::arc::runtime::loop::ExecutionMode::HYBRID},
        {"high", ::arc::runtime::loop::ExecutionMode::BUSY_WAIT},
    };
    for (const auto &[level, expected_mode]: levels) {
        nlohmann::json cfg{
            {"arc_key", "12345678-1234-5678-1234-567812345678"},
            {"performance", level}
        };
        auto parser = x::json::Parser(nlohmann::to_string(cfg));
        arc::TaskConfig task_cfg(parser);
        ASSERT_TRUE(parser.ok()) << "failed to parse performance: " << level;
        EXPECT_EQ(task_cfg.loop.mode, expected_mode) << "mode mismatch for: " << level;
    }
}

TEST(TaskConfigParsing, InvalidPerformance) {
    nlohmann::json cfg{
        {"arc_key", "12345678-1234-5678-1234-567812345678"},
        {"performance", "extreme"}
    };
    auto parser = x::json::Parser(nlohmann::to_string(cfg));
    arc::TaskConfig task_cfg(parser);
    ASSERT_FALSE(parser.ok());
    EXPECT_NE(
        parser.error().data().find(
            "invalid performance: extreme (must be auto, low, medium, or high)"
        ),
        std::string::npos
    );
}

/// @brief it should refuse a task config whose Arc is a module.
TEST(TaskConfigParsing, Module) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    synnax::arc::Arc module = synnax::arc::ModuleArc{
        {.name = make_unique_channel_name("module")}
    };
    ASSERT_NIL(client->arcs.create(module));
    nlohmann::json cfg{
        {"arc_key", std::get<synnax::arc::ModuleArc>(module).key.to_string()}
    };
    auto parser = x::json::Parser(cfg);
    ASSERT_OCCURRED_AS_P(arc::TaskConfig::parse(client, parser), x::errors::VALIDATION);
}

/// @brief it should load the calculated channels that the program reads through the
/// calculations route, nested ones included, with dependencies first.
TEST(TaskConfigParsing, NestedCalculations) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto base_ch = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("config_base"),
        x::telem::FLOAT32_T,
        true
    ));
    const auto inner = ASSERT_NIL_P(create_calculated_channel(
        *client,
        make_unique_channel_name("config_inner"),
        "return " + base_ch.name + " * 2"
    ));
    const auto outer = ASSERT_NIL_P(create_calculated_channel(
        *client,
        make_unique_channel_name("config_outer"),
        "return " + inner.name + " + 1"
    ));
    const auto out = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("config_out"),
        x::telem::FLOAT32_T,
        true
    ));
    synnax::arc::Arc automation = synnax::arc::AutomationArc{{
        .name = make_unique_channel_name("config_calculations"),
        .source = synnax::arc::TextSource{
            .text = {.raw = outer.name + " -> " + out.name}
        },
    }};
    ASSERT_NIL(client->arcs.create(automation));
    nlohmann::json cfg{{"arc_key", synnax::arc::base(automation).key.to_string()}};
    auto parser = x::json::Parser(cfg);
    const auto task_cfg = ASSERT_NIL_P(arc::TaskConfig::parse(client, parser));
    ASSERT_EQ(task_cfg.calculations.size(), 2);
    ASSERT_EQ(task_cfg.calculations[0].channel, inner.key);
    ASSERT_EQ(task_cfg.calculations[1].channel, outer.key);
}

/// @brief it should fail the config with the error of the calculations route.
TEST(TaskConfigParsing, CalculationsRouteError) {
    synnax::arc::AutomationArc automation{{.name = "calculations_route"}};
    automation.program = ::arc::program::Program{};
    const auto res = ASSERT_NIL_P(
        synnax::arc::RetrieveResponse{.arcs = {automation}}.to_proto()
    );
    const auto calculations = std::make_shared<freighter::testutil::UnaryClient<
        ::grpc::arc::CalculationsRequest,
        ::grpc::arc::CalculationsResponse>>(
        ::grpc::arc::CalculationsResponse{},
        freighter::UNREACHABLE
    );
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    client->arcs = synnax::arc::Client(
        std::make_shared<freighter::testutil::UnaryClient<
            ::grpc::arc::RetrieveRequest,
            ::api::arc::pb::RetrieveResponse>>(res, x::errors::NIL),
        nullptr,
        calculations
    );
    nlohmann::json cfg{{"arc_key", automation.key.to_string()}};
    auto parser = x::json::Parser(cfg);
    ASSERT_OCCURRED_AS_P(
        arc::TaskConfig::parse(client, parser),
        freighter::UNREACHABLE
    );
    ASSERT_EQ(calculations->sent().size(), 1);
}

TEST(ArcTests, testCalcDoubling) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());

    const auto io = create_io_channels(
        client,
        "ox_pt_1",
        "ox_pt_doubled",
        x::telem::FLOAT32_T
    );

    synnax::arc::AutomationArc arc_prog{
        {.name = make_unique_channel_name("calc_test")}
    };
    arc_prog.source = synnax::arc::TextSource{
        .text = ::arc::text::Text{
            .raw = "func calc() {val f32} f32 {\n"
                   "    return val * 2\n"
                   "}\n" +
                   io.input_ch.name + " -> calc() -> " + io.output_ch.name + "\n"
        }
    };
    ASSERT_NIL(create_automation(client, arc_prog));

    auto [task_meta, task_cfg] = configure_task(client, "arc_calc_test", arc_prog);

    auto mock_writer = std::make_shared<driver::pipeline::testutil::WriterFactory>();

    auto input_frames = std::make_shared<std::vector<x::telem::Frame>>();
    auto now = x::telem::Timestamp::now();
    input_frames->push_back(stamped(io.input_ch, now, 5.0f));

    auto mock_streamer = driver::pipeline::testutil::simple_streamer_factory(
        {io.input_ch.key},
        input_frames
    );

    auto ctx = create_context(client);

    auto task = create_task(task_meta, ctx, task_cfg, mock_writer, mock_streamer);

    task->start("test_start");
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 1);

    ASSERT_EVENTUALLY_GE(mock_writer->writer_opens.load(std::memory_order_acquire), 1);
    ASSERT_EVENTUALLY_GE(mock_writer->writes->size(), 1);

    const auto &output_fr = mock_writer->writes->at(0);
    ASSERT_TRUE(output_fr.contains(io.output_ch.key));
    auto output_val = output_fr.at<float>(io.output_ch.key, 0);
    EXPECT_FLOAT_EQ(output_val, 10.0f);
    EXPECT_EQ(
        mock_writer->last_config().data_types,
        (std::unordered_map<synnax::channel::Key, x::telem::DataType>{
            {io.output_ch.key, x::telem::FLOAT32_T},
        })
    );
}

/// @brief returns each value that a task wrote to the channel of key, with its stamp.
std::vector<std::pair<float, std::int64_t>>
outputs_of(const pipeline::testutil::WriterFactory &writer, const std::uint32_t key) {
    std::vector<std::pair<float, std::int64_t>> outputs;
    for (size_t i = 0; i < writer.writes->size(); i++) {
        const auto &frame = writer.writes->at(i);
        if (!frame.contains(key)) continue;
        const auto groups = writer.last_config().time_groups;
        const auto group = std::ranges::find_if(groups, [key](const auto &keys) {
            return std::ranges::contains(keys, key);
        });
        const auto *time = frame.time(group - groups.begin());
        for (const auto &[k, series]: frame)
            for (size_t j = 0; k == key && j < series.size(); j++)
                outputs.emplace_back(
                    series.at<float>(static_cast<int>(j)),
                    time->at<std::int64_t>(static_cast<int>(j))
                );
    }
    return outputs;
}

/// @brief moves the times of fr into a frame of their own.
x::telem::Frame take_times(x::telem::Frame &fr) {
    x::telem::Frame times;
    times.times = std::move(fr.times);
    return times;
}

/// @brief it should give a program, and a calculation that it reads, each sample at its
/// stamp when the stamp comes with the sample, after it, and before it.
TEST(ArcTests, PairsASampleWithAStampOfAnotherFrame) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto in = create_stored(client, "late_in", x::telem::FLOAT32_T);
    const auto out = create_stored(client, "late_out", x::telem::FLOAT32_T);
    const auto calc_out = create_stored(client, "late_calc_out", x::telem::FLOAT32_T);
    const auto calc = ASSERT_NIL_P(create_calculated_channel(
        *client,
        make_unique_channel_name("late_calc"),
        "return " + in.name + " * 2"
    ));
    synnax::arc::AutomationArc automation{
        {.name = make_unique_channel_name("late_stamps")}
    };
    automation.source = synnax::arc::TextSource{
        .text = ::arc::text::Text{
            .raw = in.name + " -> " + out.name + "\n" + calc.name + " -> " +
                   calc_out.name + "\n"
        }
    };
    ASSERT_NIL(create_automation(client, automation));
    const auto now = x::telem::Timestamp::now();
    const auto sample = [&](const std::uint32_t i) {
        return stamped(
            in,
            now + x::telem::SECOND * i,
            static_cast<float>(i),
            x::telem::Alignment(1, i)
        );
    };
    auto frames = std::make_shared<std::vector<x::telem::Frame>>();
    frames->push_back(sample(1));
    auto after = sample(2);
    auto after_time = take_times(after);
    frames->push_back(std::move(after));
    frames->push_back(std::move(after_time));
    auto before = sample(3);
    frames->push_back(take_times(before));
    frames->push_back(std::move(before));
    auto [task_meta, task_cfg] = configure_task(client, "late_stamps", automation);
    auto writer = std::make_shared<pipeline::testutil::WriterFactory>();
    auto ctx = create_context(client);
    auto task = create_task(
        task_meta,
        ctx,
        task_cfg,
        writer,
        pipeline::testutil::simple_streamer_factory({in.key}, frames)
    );
    task->start("test_start");
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    ASSERT_EVENTUALLY_GE(outputs_of(*writer, out.key).size(), 3);
    ASSERT_EVENTUALLY_GE(outputs_of(*writer, calc_out.key).size(), 3);
    std::vector<std::pair<float, std::int64_t>> plain, doubled;
    for (int i = 1; i <= 3; i++) {
        const auto stamp = (now + x::telem::SECOND * i).nanoseconds();
        plain.emplace_back(static_cast<float>(i), stamp);
        doubled.emplace_back(static_cast<float>(2 * i), stamp);
    }
    EXPECT_EQ(outputs_of(*writer, out.key), plain);
    EXPECT_EQ(outputs_of(*writer, calc_out.key), doubled);
}

/// @brief an Arc on a live Core that reads in, a channel on the times of source, whose
/// writer commits by hand. Sample i of each channel is at start + i seconds.
struct HandCommitRig {
    std::shared_ptr<synnax::Synnax> client = std::make_shared<synnax::Synnax>(
        new_test_client()
    );
    synnax::channel::Channel source = create_stored(
        client,
        "commit_source",
        x::telem::FLOAT32_T
    );
    synnax::channel::Channel in = create_stored(
        client,
        "commit_in",
        x::telem::FLOAT32_T
    );
    synnax::channel::Channel out = create_stored(
        client,
        "commit_out",
        x::telem::FLOAT32_T
    );
    x::telem::Timestamp start = x::telem::Timestamp::now();
    std::shared_ptr<pipeline::testutil::WriterFactory>
        outputs = std::make_shared<pipeline::testutil::WriterFactory>();
    std::shared_ptr<task::MockContext> ctx = create_context(client);
    std::unique_ptr<arc::Task> task;
    std::optional<synnax::framer::Writer> times, samples;

    /// @brief starts an Arc with the line in -> out beside lines, and returns once it
    /// streams.
    void open(const std::string &lines) {
        const auto pong = create_stored(client, "commit_pong", x::telem::FLOAT32_T);
        const auto ping = ASSERT_NIL_P(client->channels.create(
            make_unique_channel_name("commit_ping"),
            x::telem::FLOAT32_T,
            true
        ));
        synnax::arc::AutomationArc automation{
            {.name = make_unique_channel_name("commit_by_hand")}
        };
        automation.source = synnax::arc::TextSource{
            .text = ::arc::text::Text{
                .raw = in.name + " -> " + out.name + "\n" + ping.name + " -> " +
                       pong.name + "\n" + lines
            }
        };
        ASSERT_NIL(create_automation(client, automation));
        const auto [meta, cfg] = configure_task(client, "commit_by_hand", automation);
        task = create_task(
            meta,
            ctx,
            cfg,
            outputs,
            std::make_shared<pipeline::SynnaxStreamerFactory>(client)
        );
        task->start("start");
        auto pinger = ASSERT_NIL_P(
            client->telem.open_writer(absolute_writer_config({ping.key}, start, "ping"))
        );
        const auto streams = [&] {
            EXPECT_NIL(pinger.write(x::telem::Frame(ping.key, x::telem::Series(1.0f))));
            return !outputs_of(*outputs, pong.key).empty();
        };
        ASSERT_EVENTUALLY_TRUE(streams());
        ASSERT_NIL(pinger.close());
        auto cfg_times = timed_writer_config({source.key}, start, "source");
        cfg_times.enable_auto_commit = false;
        times.emplace(ASSERT_NIL_P(client->telem.open_writer(cfg_times)));
    }

    /// @brief writes sample i of source, and returns once the Core streamed it.
    void write_source(const int i) {
        x::telem::Frame frame(source.key, x::telem::Series(static_cast<float>(i)));
        frame.emplace_time(0, x::telem::Series(start + x::telem::SECOND * i));
        auto &writer = times.value();
        ASSERT_NIL(writer.write(frame));
        ASSERT_NIL(writer.set_authority(x::control::AUTHORITY_ABSOLUTE));
    }

    /// @brief writes samples of in at the stored samples of source with the given
    /// numbers, with their numbers as values, and returns once the Core streamed them.
    void write_in(const std::vector<float> &values) {
        if (!samples.has_value()) {
            auto cfg = absolute_writer_config({in.key}, start, "samples");
            cfg.time_of = source.key;
            samples.emplace(ASSERT_NIL_P(client->telem.open_writer(cfg)));
        }
        auto &writer = samples.value();
        std::vector<x::telem::Timestamp> stamps;
        stamps.reserve(values.size());
        for (const auto value: values)
            stamps.push_back(start + x::telem::SECOND * static_cast<int>(value));
        x::telem::Frame frame(in.key, x::telem::Series(values));
        frame.emplace_time(0, x::telem::Series(stamps));
        ASSERT_NIL(writer.write(frame));
        ASSERT_NIL(writer.set_authority(x::control::AUTHORITY_ABSOLUTE));
    }

    /// @brief returns what outputs_of gives for a channel that holds scale times the
    /// number of each sample in numbers.
    [[nodiscard]] std::vector<std::pair<float, std::int64_t>>
    expected(const std::vector<int> &numbers, const int scale = 1) const {
        std::vector<std::pair<float, std::int64_t>> want;
        want.reserve(numbers.size());
        for (const auto i: numbers)
            want.emplace_back(
                static_cast<float>(i * scale),
                (start + x::telem::SECOND * i).nanoseconds()
            );
        return want;
    }

    /// @brief commits the samples of source.
    void commit() { ASSERT_NIL_P(times.value().commit()); }

    void close() {
        commit();
        ASSERT_NIL(samples.value().close());
        ASSERT_NIL(times.value().close());
        task->stop("stop", true);
    }
};

/// @brief it should give a program, and a calculation that it reads, each sample once
/// and at its own stamp, when the program reads the source too, and the stamps reach it
/// before the source commits and the samples come.
TEST(ArcTests, PairsSamplesBehindTheStampsOfAnUncommittedSource) {
    HandCommitRig rig;
    const auto echo = create_stored(rig.client, "commit_echo", x::telem::FLOAT32_T);
    const auto twice_out = create_stored(rig.client, "twice_out", x::telem::FLOAT32_T);
    const auto twice = ASSERT_NIL_P(create_calculated_channel(
        *rig.client,
        make_unique_channel_name("commit_twice"),
        "return " + rig.in.name + " * 2"
    ));
    ASSERT_NO_FATAL_FAILURE(rig.open(
        rig.source.name + " -> " + echo.name + "\n" + twice.name + " -> " +
        twice_out.name + "\n"
    ));
    for (const auto i: {0, 1, 2})
        rig.write_source(i);
    ASSERT_EVENTUALLY_EQ(outputs_of(*rig.outputs, echo.key).size(), 3);
    rig.commit();
    rig.write_in({0, 1, 2});
    rig.write_source(3);
    rig.commit();
    rig.write_in({3});
    ASSERT_EVENTUALLY_GE(outputs_of(*rig.outputs, rig.out.key).size(), 4);
    ASSERT_EVENTUALLY_GE(outputs_of(*rig.outputs, twice_out.key).size(), 4);
    EXPECT_EQ(outputs_of(*rig.outputs, rig.out.key), rig.expected({0, 1, 2, 3}));
    EXPECT_EQ(outputs_of(*rig.outputs, twice_out.key), rig.expected({0, 1, 2, 3}, 2));
    rig.close();
}

/// @brief it should not give a stage a sample from before its entry whose stamp comes
/// after the entry.
TEST(ArcTests, DropsASampleFromBeforeTheEntryWhoseStampComesAfterIt) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto in = create_stored(client, "entry_in", x::telem::FLOAT32_T);
    const auto enter = create_stored(client, "entry_start", x::telem::UINT8_T);
    const auto out = create_stored(client, "entry_out", x::telem::FLOAT32_T);
    synnax::arc::AutomationArc automation{
        {.name = make_unique_channel_name("entry_stamps")}
    };
    automation.source = synnax::arc::TextSource{
        .text = ::arc::text::Text{
            .raw = "sequence main() {\n    stage copy {\n        " + in.name + " -> " +
                   out.name + "\n    }\n}\n" + enter.name + " => main()\n"
        }
    };
    ASSERT_NIL(create_automation(client, automation));
    // The stamps are after the entry, so only the arrival can drop the first sample.
    const auto later = x::telem::Timestamp::now() + x::telem::HOUR;
    auto frames = std::make_shared<std::vector<x::telem::Frame>>();
    auto first = stamped(in, later, 1.0F, x::telem::Alignment(1, 0));
    auto first_time = take_times(first);
    frames->push_back(std::move(first));
    frames->push_back(
        stamped(enter, x::telem::Timestamp::now(), static_cast<std::uint8_t>(1))
    );
    frames->push_back(std::move(first_time));
    const auto second = later + x::telem::SECOND;
    frames->push_back(stamped(in, second, 2.0F, x::telem::Alignment(1, 1)));
    auto [task_meta, task_cfg] = configure_task(client, "entry_stamps", automation);
    auto writer = std::make_shared<pipeline::testutil::WriterFactory>();
    auto ctx = create_context(client);
    auto task = create_task(
        task_meta,
        ctx,
        task_cfg,
        writer,
        pipeline::testutil::simple_streamer_factory({in.key, enter.key}, frames)
    );
    task->start("test_start");
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    ASSERT_EVENTUALLY_GE(outputs_of(*writer, out.key).size(), 1);
    EXPECT_EQ(
        outputs_of(*writer, out.key),
        (std::vector<std::pair<float, std::int64_t>>{{2.0F, second.nanoseconds()}})
    );
}

/// @brief it should take the RT core at start and return it at stop, so a task built
/// beside a running one gets the core once the running one stops.
TEST(ArcTests, testRTCoreHeldOnlyWhileRunning) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto input = create_stored(client, "rt_in", x::telem::FLOAT32_T);
    const auto output = create_stored(client, "rt_out", x::telem::FLOAT32_T);
    synnax::arc::AutomationArc arc_prog{{.name = make_unique_channel_name("rt_test")}};
    arc_prog.source = synnax::arc::TextSource{
        .text = ::arc::text::Text{
            .raw = "func calc() {val f32} f32 {\n"
                   "    return val * 2\n"
                   "}\n" +
                   input.name + " -> calc() -> " + output.name + "\n"
        }
    };
    ASSERT_NIL(create_automation(client, arc_prog));
    auto [task_meta, task_cfg] = configure_task(client, "arc_rt_test", arc_prog);
    auto ctx = std::make_shared<driver::task::MockContext>(client);
    auto rt = std::make_shared<x::thread::rt::Manager>(std::vector{0});
    const auto build = [&] {
        return ASSERT_NIL_P(
            arc::Task::create(
                task_meta,
                ctx,
                task_cfg,
                test_keys(),
                std::make_shared<driver::pipeline::testutil::WriterFactory>(),
                driver::pipeline::testutil::simple_streamer_factory(
                    {input.key},
                    std::make_shared<std::vector<x::telem::Frame>>()
                ),
                rt
            )
        );
    };
    auto running = build();
    EXPECT_EQ(rt->available_cores(), 1);
    running->start("start-1");
    x::defer::defer stop_running([&] { running->stop("stop-1", true); });
    ASSERT_EVENTUALLY_EQ(rt->available_cores(), 0);
    auto built = build();
    EXPECT_EQ(rt->available_cores(), 0);
    running->stop("stop-1", true);
    EXPECT_EQ(rt->available_cores(), 1);
    built->start("start-2");
    x::defer::defer stop_built([&] { built->stop("stop-2", true); });
    ASSERT_EVENTUALLY_EQ(rt->available_cores(), 0);
    built->stop("stop-2", true);
    EXPECT_EQ(rt->available_cores(), 1);
}

TEST(ArcTests, testBasicSequence) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());

    // Create trigger channel (start_cmd)
    auto start_cmd_name = make_unique_channel_name("start_cmd");
    auto start_cmd_ch = synnax::channel::Channel{
        .name = start_cmd_name,
        .data_type = x::telem::UINT8_T
    };
    ASSERT_NIL(client->channels.create(start_cmd_ch));

    // Create output channel (valve_cmd)
    auto valve_cmd_name = make_unique_channel_name("valve_cmd");
    auto valve_cmd_ch = synnax::channel::Channel{
        .name = valve_cmd_name,
        .data_type = x::telem::INT64_T
    };
    ASSERT_NIL(client->channels.create(valve_cmd_ch));

    // Create Arc program with the sequence
    synnax::arc::AutomationArc arc_prog{
        {.name = make_unique_channel_name("sequence_test")}
    };
    arc_prog.source = synnax::arc::TextSource{
        .text = ::arc::text::Text{
            .raw = "sequence main() {\n"
                   "    stage run {\n"
                   "        1 -> " +
                   valve_cmd_name +
                   "\n"
                   "    }\n"
                   "}\n"
                   "\n" +
                   start_cmd_name + " => main()\n"
        }
    };
    ASSERT_NIL(create_automation(client, arc_prog));

    auto [task_meta, task_cfg] = configure_task(client, "arc_sequence_test", arc_prog);

    // Setup mock writer to capture outputs
    auto mock_writer = std::make_shared<driver::pipeline::testutil::WriterFactory>();

    // Setup mock streamer to send trigger frame
    auto input_frames = std::make_shared<std::vector<x::telem::Frame>>();
    auto now = x::telem::Timestamp::now();
    input_frames->push_back(stamped(start_cmd_ch, now, static_cast<uint8_t>(1)));

    auto mock_streamer = driver::pipeline::testutil::simple_streamer_factory(
        {start_cmd_ch.key},
        input_frames
    );

    auto ctx = create_context(client);

    auto task = create_task(task_meta, ctx, task_cfg, mock_writer, mock_streamer);

    task->start("test_start");
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 1);

    // Wait for the sequence to execute and write to valve_cmd
    ASSERT_EVENTUALLY_GE(mock_writer->writer_opens.load(std::memory_order_acquire), 1);
    ASSERT_EVENTUALLY_GE(mock_writer->writes->size(), 1);

    // Verify valve_cmd received the value 1
    bool found_valve_cmd = false;
    for (const auto &output_fr: mock_writer->writes->snapshot()) {
        if (output_fr.contains(valve_cmd_ch.key)) {
            auto output_val = output_fr.at<int64_t>(valve_cmd_ch.key, 0);
            EXPECT_EQ(output_val, 1);
            found_valve_cmd = true;
            break;
        }
    }
    EXPECT_TRUE(found_valve_cmd) << "valve_cmd channel was not written to";
}

/// @brief it should write the key of a range created by a computed initializer.
TEST(ArcTests, testComputedRangeKeyWrite) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());

    auto trig_ch = synnax::channel::Channel{
        .name = make_unique_channel_name("computed_range_trig"),
        .data_type = x::telem::UINT8_T
    };
    ASSERT_NIL(client->channels.create(trig_ch));
    auto out_ch = synnax::channel::Channel{
        .name = make_unique_channel_name("computed_range_out"),
        .data_type = x::telem::STRING_T,
        .is_virtual = true
    };
    ASSERT_NIL(client->channels.create(out_ch));

    const auto name = make_unique_channel_name("computed_range");
    synnax::arc::AutomationArc arc_prog{
        {.name = make_unique_channel_name("computed_range_test")}
    };
    arc_prog.source = synnax::arc::TextSource{
        .text = ::arc::text::Text{
            .raw = "import ranges\n"
                   "\n"
                   "sequence main() {\n"
                   "    key := ranges.create(\"" +
                   name +
                   "\")\n"
                   "    key -> " +
                   out_ch.name +
                   "\n"
                   "}\n"
                   "\n" +
                   trig_ch.name + " => main()\n"
        }
    };
    ASSERT_NIL(create_automation(client, arc_prog));

    auto [task_meta, task_cfg] = configure_task(
        client,
        "arc_computed_range_test",
        arc_prog
    );

    auto mock_writer = std::make_shared<driver::pipeline::testutil::WriterFactory>();
    auto input_frames = std::make_shared<std::vector<x::telem::Frame>>();
    input_frames->push_back(
        stamped(trig_ch, x::telem::Timestamp::now(), static_cast<uint8_t>(1))
    );
    auto mock_streamer = driver::pipeline::testutil::simple_streamer_factory(
        {trig_ch.key},
        input_frames
    );
    auto ctx = create_context(client);
    auto task = create_task(task_meta, ctx, task_cfg, mock_writer, mock_streamer);

    task->start("test_start");
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 1);
    ASSERT_EVENTUALLY_GE(mock_writer->writes->size(), 1);

    ASSERT_EVENTUALLY_NIL(client->ranges.retrieve(name).second);
    auto rng = ASSERT_NIL_P(client->ranges.retrieve(name));
    const auto expected = rng.key.to_string();
    bool found = false;
    for (const auto &output_fr: mock_writer->writes->snapshot())
        for (const auto &[ch, series]: output_fr)
            if (ch == out_ch.key)
                for (const auto &v: series.strings())
                    found = found || v == expected;
    EXPECT_TRUE(found) << "the computed range key was not written";
}

TEST(ArcTests, testOneShotTruthiness) {
    // This test verifies that one-shot edges (=>) only fire when the value is truthy.
    // A value of 0 should NOT trigger the sequence, while a value of 1 should.
    auto client = std::make_shared<synnax::Synnax>(new_test_client());

    // Create trigger channel (start_cmd)
    auto start_cmd_name = make_unique_channel_name("truthiness_start_cmd");
    auto start_cmd_ch = synnax::channel::Channel{
        .name = start_cmd_name,
        .data_type = x::telem::UINT8_T
    };
    ASSERT_NIL(client->channels.create(start_cmd_ch));

    // Create output channel (valve_cmd)
    auto valve_cmd_name = make_unique_channel_name("truthiness_valve_cmd");
    auto valve_cmd_ch = synnax::channel::Channel{
        .name = valve_cmd_name,
        .data_type = x::telem::INT64_T
    };
    ASSERT_NIL(client->channels.create(valve_cmd_ch));

    // Create Arc program with a sequence triggered by one-shot edge
    synnax::arc::AutomationArc arc_prog{
        {.name = make_unique_channel_name("truthiness_test")}
    };
    arc_prog.source = synnax::arc::TextSource{
        .text = ::arc::text::Text{
            .raw = "sequence main() {\n"
                   "    stage run {\n"
                   "        42 -> " +
                   valve_cmd_name +
                   "\n"
                   "    }\n"
                   "}\n"
                   "\n" +
                   start_cmd_name + " => main()\n"
        }
    };
    ASSERT_NIL(create_automation(client, arc_prog));

    auto [task_meta, task_cfg] = configure_task(
        client,
        "arc_truthiness_test",
        arc_prog
    );

    // Setup mock writer to capture outputs
    auto mock_writer = std::make_shared<driver::pipeline::testutil::WriterFactory>();

    // Setup mock streamer to send TWO frames:
    // 1. First frame with value 0 (should NOT trigger)
    // 2. Second frame with value 1 (should trigger)
    auto input_frames = std::make_shared<std::vector<x::telem::Frame>>();

    // Frame 1: falsy trigger (0) - should NOT trigger the sequence
    auto now = x::telem::Timestamp::now();
    input_frames->push_back(stamped(start_cmd_ch, now, static_cast<uint8_t>(0)));

    // Frame 2: truthy trigger (1) - should trigger the sequence
    auto later = x::telem::Timestamp::now() + x::telem::SECOND;
    input_frames->push_back(
        stamped(start_cmd_ch, later, static_cast<uint8_t>(1), x::telem::Alignment(1, 1))
    );

    auto mock_streamer = driver::pipeline::testutil::simple_streamer_factory(
        {start_cmd_ch.key},
        input_frames
    );

    auto ctx = create_context(client);

    auto task = create_task(task_meta, ctx, task_cfg, mock_writer, mock_streamer);

    task->start("test_start");
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 1);

    // Wait for the sequence to execute and write to valve_cmd
    ASSERT_EVENTUALLY_GE(mock_writer->writer_opens.load(std::memory_order_acquire), 1);
    ASSERT_EVENTUALLY_GE(mock_writer->writes->size(), 1);

    // Verify valve_cmd received the value 42 (from the sequence stage)
    // This confirms the sequence was triggered only by the truthy value (1),
    // not by the falsy value (0)
    bool found_valve_cmd = false;
    for (const auto &output_fr: mock_writer->writes->snapshot()) {
        if (output_fr.contains(valve_cmd_ch.key)) {
            auto output_val = output_fr.at<int64_t>(valve_cmd_ch.key, 0);
            EXPECT_EQ(output_val, 42);
            found_valve_cmd = true;
            break;
        }
    }
    EXPECT_TRUE(found_valve_cmd)
        << "valve_cmd channel was not written to - "
           "sequence should have been triggered by truthy value (1)";
}

TEST(ArcTests, testTwoStageSequenceWithTransition) {
    // This test verifies two-stage sequence execution with per-stage stratification.
    // It tests the two-tier execution model where:
    // 1. Each stage has independent strata (stage-local sources at stratum 0)
    // 2. Stage transitions work correctly via the convergence loop
    //
    // Sequence flow:
    // - start_cmd triggers sequence entry to "pressurize" stage
    // - "pressurize" stage: outputs 1 to valve, monitors pressure for transition
    // - When pressure > 50, transitions to "idle" stage
    // - "idle" stage: outputs 0 to valve
    auto client = std::make_shared<synnax::Synnax>(new_test_client());

    // Create trigger channel (start_cmd)
    auto start_cmd_name = make_unique_channel_name("two_stage_start_cmd");
    auto start_cmd_ch = synnax::channel::Channel{
        .name = start_cmd_name,
        .data_type = x::telem::UINT8_T
    };
    ASSERT_NIL(client->channels.create(start_cmd_ch));

    // Create pressure sensor channel
    auto pressure_name = make_unique_channel_name("two_stage_pressure");
    auto pressure_ch = synnax::channel::Channel{
        .name = pressure_name,
        .data_type = x::telem::FLOAT32_T
    };
    ASSERT_NIL(client->channels.create(pressure_ch));

    // Create output channel (valve_cmd)
    auto valve_cmd_name = make_unique_channel_name("two_stage_valve_cmd");
    auto valve_cmd_ch = synnax::channel::Channel{
        .name = valve_cmd_name,
        .data_type = x::telem::INT64_T
    };
    ASSERT_NIL(client->channels.create(valve_cmd_ch));

    // Create Arc program with a two-stage sequence
    // Stage "pressurize": outputs 1, transitions to "idle" when pressure > 50
    // Stage "idle": outputs 0 (terminal stage)
    synnax::arc::AutomationArc arc_prog{
        {.name = make_unique_channel_name("two_stage_test")}
    };
    arc_prog.source = synnax::arc::TextSource{
        .text = ::arc::text::Text{
            .raw = "sequence main() {\n"
                   "    stage pressurize {\n"
                   "        1 -> " +
                   valve_cmd_name +
                   "\n"
                   "        " +
                   pressure_name + " -> " + pressure_name +
                   " > 50 => next\n"
                   "    }\n"
                   "    stage idle {\n"
                   "        0 -> " +
                   valve_cmd_name +
                   "\n"
                   "    }\n"
                   "}\n"
                   "\n" +
                   start_cmd_name + " => main()\n"
        }
    };
    ASSERT_NIL(create_automation(client, arc_prog));

    auto [task_meta, task_cfg] = configure_task(client, "arc_two_stage_test", arc_prog);

    // Setup mock writer to capture outputs
    auto mock_writer = std::make_shared<driver::pipeline::testutil::WriterFactory>();

    // Setup mock streamer to send frames:
    // 1. Trigger frame to start the sequence
    // 2. Pressure frame with value < 50 (should stay in pressurize stage)
    // 3. Pressure frame with value > 50 (should transition to idle stage)
    auto input_frames = std::make_shared<std::vector<x::telem::Frame>>();

    // Frame 1: Trigger the sequence
    x::telem::Frame trigger_fr(2);
    auto now = x::telem::Timestamp::now();
    add_samples(trigger_fr, start_cmd_ch, {now}, std::vector<std::uint8_t>{1});
    add_samples(trigger_fr, pressure_ch, {now}, std::vector{10.0f});
    input_frames->push_back(std::move(trigger_fr));

    // A stage drops samples stamped before its entry. An hour ahead puts these after
    // the entry however long the task takes to start.
    const auto after_entry = now + x::telem::HOUR;

    // Frame 2: Pressure still low - should stay in pressurize, output 1
    auto t2 = after_entry + x::telem::MILLISECOND * 100;
    input_frames->push_back(stamped(pressure_ch, t2, 30.0f, x::telem::Alignment(1, 1)));

    // Frame 3: Pressure exceeds threshold - should transition to idle, output 0
    auto t3 = after_entry + x::telem::MILLISECOND * 200;
    input_frames->push_back(stamped(pressure_ch, t3, 60.0f, x::telem::Alignment(1, 2)));

    auto mock_streamer = driver::pipeline::testutil::simple_streamer_factory(
        {start_cmd_ch.key, pressure_ch.key},
        input_frames
    );

    auto ctx = create_context(client);

    auto task = create_task(task_meta, ctx, task_cfg, mock_writer, mock_streamer);

    task->start("test_start");
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 1);

    // Wait for multiple writes (at least 2: one from pressurize stage, one from idle
    // stage)
    ASSERT_EVENTUALLY_GE(mock_writer->writer_opens.load(std::memory_order_acquire), 1);
    ASSERT_EVENTUALLY_GE(mock_writer->writes->size(), 2);

    // Verify we got both valve states:
    // - At least one write with value 1 (from pressurize stage)
    // - At least one write with value 0 (from idle stage after transition)
    bool found_pressurize_output = false;
    bool found_idle_output = false;

    for (const auto &output_fr: mock_writer->writes->snapshot()) {
        if (output_fr.contains(valve_cmd_ch.key)) {
            auto output_val = output_fr.at<int64_t>(valve_cmd_ch.key, 0);
            if (output_val == 1) {
                found_pressurize_output = true;
            } else if (output_val == 0) {
                found_idle_output = true;
            }
        }
    }

    EXPECT_TRUE(found_pressurize_output)
        << "valve_cmd should have received value 1 from pressurize stage";
    EXPECT_TRUE(found_idle_output)
        << "valve_cmd should have received value 0 from idle stage after transition";
}

/// @brief returns a copy of the first status in statuses with variant, or null.
std::shared_ptr<const synnax::task::Status> find_status_by_variant(
    const std::vector<synnax::task::Status> &statuses,
    const std::string &variant
) {
    for (const auto &s: statuses)
        if (s.variant == variant)
            return std::make_shared<const synnax::task::Status>(s);
    return nullptr;
}

/// @brief waits for a status with variant in ctx, and returns a copy of it, or null on
/// timeout. The flusher sends one status per window, so a status can wait a window
/// behind the scopes status of the program.
std::shared_ptr<const synnax::task::Status>
wait_for_status(task::MockContext &ctx, const std::string &variant) {
    std::shared_ptr<const synnax::task::Status> status;
    EXPECT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        (status = find_status_by_variant(ctx.snapshot(), variant)) != nullptr,
        std::chrono::seconds(5),
        std::chrono::milliseconds(5)
    );
    return status;
}

void expect_status(
    const synnax::task::Status &status,
    const std::string &expected_variant,
    bool expected_running,
    const std::string &message_contains = ""
) {
    EXPECT_EQ(status.variant, expected_variant);
    EXPECT_EQ(status.details.running, expected_running);
    if (!message_contains.empty()) {
        EXPECT_TRUE(status.message.contains(message_contains))
            << "Expected message to contain '" << message_contains
            << "' but got: " << status.message;
    }
}

/// @brief it should send a warning and keep the task running when a node traps.
TEST(ArcErrorHandling, WasmTrapSendsWarning) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());

    const auto
        io = create_io_channels(client, "trap_input", "trap_output", x::telem::INT32_T);

    synnax::arc::AutomationArc arc_prog{
        {.name = make_unique_channel_name("trap_test")}
    };
    arc_prog.source = synnax::arc::TextSource{
        .text = ::arc::text::Text{
            .raw = "func divide_by_zero() {val i32} i32 { return val / 0 }\n" +
                   io.input_ch.name + " -> divide_by_zero() -> " + io.output_ch.name +
                   "\n"
        }
    };
    ASSERT_NIL(create_automation(client, arc_prog));

    auto [task_meta, task_cfg] = configure_task(client, "arc_trap_test", arc_prog);

    auto mock_writer = std::make_shared<pipeline::testutil::WriterFactory>();

    auto input_frames = std::make_shared<std::vector<x::telem::Frame>>();
    auto now = x::telem::Timestamp::now();
    input_frames->push_back(stamped(io.input_ch, now, static_cast<int32_t>(42)));

    auto mock_streamer = pipeline::testutil::simple_streamer_factory(
        {io.input_ch.key},
        input_frames
    );

    auto ctx = create_context(client);

    auto task = create_task(task_meta, ctx, task_cfg, mock_writer, mock_streamer);

    x::defer::defer stop([&] { task->stop("test_stop", true); });
    task->start("test_start");
    const auto warning = wait_for_status(*ctx, synnax::status::VARIANT_WARNING);
    ASSERT_NE(warning, nullptr);
    expect_status(*warning, synnax::status::VARIANT_WARNING, true);
    EXPECT_EQ(warning->message, "Node failed");
    EXPECT_TRUE(warning->description.starts_with("The divide_by_zero node failed: "));
    EXPECT_TRUE(
        warning->description.ends_with("at sample 0/1: integer divide by zero")
    );
    EXPECT_EQ(
        find_status_by_variant(ctx->snapshot(), synnax::status::VARIANT_ERROR),
        nullptr
    );
}

/// @brief it should show a running task and the text of the warning in each warning
/// status, when a warning of the first cycle races the answer to the start.
TEST(ArcErrorHandling, FirstCycleWarningShowsARunningTask) {
    const auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto out = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("first_cycle_out"),
        x::telem::INT32_T,
        true
    ));
    synnax::arc::AutomationArc prog{{.name = make_unique_channel_name("first_cycle")}};
    prog.source = synnax::arc::TextSource{
        .text = ::arc::text::Text{
            .raw = "func divide_by_zero() {val i32} i32 { return val / 0 }\n"
                   "1 -> divide_by_zero() -> " +
                   out.name + "\n"
        }
    };
    ASSERT_NIL(create_automation(client, prog));
    const auto [meta, cfg] = configure_task(client, "arc_first_cycle", prog);
    const auto ctx = create_context(client);
    const auto task = create_task(
        meta,
        ctx,
        cfg,
        std::make_shared<pipeline::testutil::WriterFactory>(),
        nullptr
    );
    for (int i = 0; i < 50; i++) {
        const auto key = "start_" + std::to_string(i);
        task->start(key);
        x::defer::defer stop([&] { task->stop("stop", true); });
        ASSERT_EVENTUALLY_TRUE(std::ranges::any_of(ctx->snapshot(), [&](const auto &s) {
            return s.details.cmd == key;
        }));
        // Later runs do not wait for the warning, which the status window can delay.
        if (i == 0) {
            ASSERT_NE(wait_for_status(*ctx, synnax::status::VARIANT_WARNING), nullptr);
        }
    }
    for (const auto &s: ctx->snapshot()) {
        if (s.variant != synnax::status::VARIANT_WARNING) continue;
        EXPECT_TRUE(s.details.running);
        EXPECT_EQ(s.message, "Node failed");
    }
}

/// @brief it should send a node warning with its own message and description.
TEST(ArcErrorHandling, NodeWarningSendsItsOwnMessage) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto io = create_io_channels(
        client,
        "nyquist_input",
        "nyquist_output",
        x::telem::FLOAT64_T
    );
    synnax::arc::AutomationArc arc_prog{
        {.name = make_unique_channel_name("nyquist_test")}
    };
    arc_prog.source = synnax::arc::TextSource{
        .text = ::arc::text::Text{
            .raw = "import math\n" + io.input_ch.name +
                   " -> math.low_pass(cutoff=1khz) -> " + io.output_ch.name + "\n"
        }
    };
    ASSERT_NIL(create_automation(client, arc_prog));
    auto rack = ASSERT_NIL_P(
        client->racks.create(make_unique_channel_name("arc_nyquist_test_rack"))
    );
    synnax::task::Task task_meta{
        .rack = rack.key,
        .name = "arc_nyquist_test",
        .type = "arc_runtime",
    };
    auto task_cfg = configure_task(client, task_meta, arc_prog);
    auto mock_writer = std::make_shared<pipeline::testutil::WriterFactory>();
    auto input_frames = std::make_shared<std::vector<x::telem::Frame>>();
    const auto now = x::telem::Timestamp::now();
    x::telem::Frame fr(2);
    auto idx_series = x::telem::Series(
        std::vector<x::telem::Timestamp>{
            now,
            now + x::telem::MILLISECOND * 10,
            now + x::telem::MILLISECOND * 20,
            now + x::telem::MILLISECOND * 30,
        }
    );
    idx_series.alignment = x::telem::Alignment(1, 0);
    auto value_series = x::telem::Series(std::vector<double>{1, 2, 3, 4});
    value_series.alignment = x::telem::Alignment(1, 0);
    // The mock streamer stands in for the Core, which stamps each series' clock.
    idx_series.clock = io.input_idx.key;
    value_series.clock = io.input_idx.key;
    fr.emplace(io.input_idx.key, std::move(idx_series));
    fr.emplace(io.input_ch.key, std::move(value_series));
    input_frames->push_back(std::move(fr));
    auto mock_streamer = pipeline::testutil::simple_streamer_factory(
        {io.input_idx.key, io.input_ch.key},
        input_frames
    );
    auto ctx = create_context(client);
    auto task = create_task(task_meta, ctx, task_cfg, mock_writer, mock_streamer);
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    task->start("test_start");
    const auto warning = wait_for_status(*ctx, synnax::status::VARIANT_WARNING);
    ASSERT_NE(warning, nullptr);
    expect_status(*warning, synnax::status::VARIANT_WARNING, true);
    EXPECT_EQ(warning->message, "Cutoff is near the Nyquist limit");
    EXPECT_TRUE(
        warning->description.starts_with("The low_pass cutoff of 1000 Hz is 0.49 or")
    );
}

/// @brief it should stop a program whose cycle uses its whole loop budget.
TEST(ArcErrorHandling, LoopBudgetStopsProgram) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    synnax::arc::AutomationArc arc_prog{
        {.name = make_unique_channel_name("loop_budget_test")}
    };
    arc_prog.source = synnax::arc::TextSource{
        .text = ::arc::text::Text{
            .raw = "func spin() {\n    for {}\n}\ninterval(period=10ms) -> spin()\n"
        }
    };
    ASSERT_NIL(create_automation(client, arc_prog));
    auto rack = ASSERT_NIL_P(
        client->racks.create(make_unique_channel_name("arc_loop_budget_rack"))
    );
    synnax::task::Task task_meta{
        .rack = rack.key,
        .name = "arc_loop_budget_test",
        .type = "arc_runtime",
    };
    task_meta.config = nlohmann::json{{"arc_key", arc_prog.key.to_string()}};
    auto parser = x::json::Parser(task_meta.config);
    auto task_cfg = ASSERT_NIL_P(arc::TaskConfig::parse(client, parser));
    auto ctx = create_context(client);
    auto task = ASSERT_NIL_P(
        arc::Task::create(
            task_meta,
            ctx,
            task_cfg,
            test_keys(),
            std::make_shared<pipeline::testutil::WriterFactory>(),
            pipeline::testutil::simple_streamer_factory(
                {},
                std::make_shared<std::vector<x::telem::Frame>>()
            )
        )
    );
    task->start("test_start");
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        [&] {
            auto statuses = ctx->snapshot();
            return find_status_by_variant(statuses, synnax::status::VARIANT_ERROR) !=
                   nullptr;
        }(),
        std::chrono::seconds(10),
        std::chrono::milliseconds(50)
    );
    auto statuses = ctx->snapshot();
    const auto error_status = find_status_by_variant(
        statuses,
        synnax::status::VARIANT_ERROR
    );
    expect_status(*error_status, synnax::status::VARIANT_ERROR, false);
    EXPECT_EQ(error_status->message, "Program ran too long");
    EXPECT_TRUE(error_status->description.starts_with("The spin node failed: "));
}

/// @brief streams a frame that triggers a channel every 5ms until the pipeline closes.
class TriggerStreamer final : public pipeline::Streamer {
    synnax::channel::Key ch;
    std::atomic<bool> closed = false;

public:
    explicit TriggerStreamer(const synnax::channel::Key ch): ch(ch) {}

    std::pair<x::telem::Frame, x::errors::Error> read() override {
        std::this_thread::sleep_for(std::chrono::milliseconds(5));
        if (this->closed) return {x::telem::Frame{}, freighter::STREAM_CLOSED};
        return {
            x::telem::Frame(this->ch, x::telem::Series(static_cast<int32_t>(1))),
            x::errors::NIL,
        };
    }

    void close_send() override { this->closed = true; }

    x::errors::Error close() override { return x::errors::NIL; }

    x::errors::Error set_channels(
        const std::vector<synnax::channel::Key> &,
        const synnax::framer::Units &
    ) override {
        return x::errors::NIL;
    }
};

class TriggerStreamerFactory final : public pipeline::StreamerFactory {
    synnax::channel::Key ch;

public:
    explicit TriggerStreamerFactory(const synnax::channel::Key ch): ch(ch) {}

    std::pair<std::unique_ptr<pipeline::Streamer>, x::errors::Error> open_streamer(
        synnax::framer::StreamerConfig,
        const std::shared_ptr<freighter::Canceler> &
    ) override {
        return {std::make_unique<TriggerStreamer>(this->ch), x::errors::NIL};
    }
};

/// @brief it should keep the loop budget status while input keeps arriving after the
/// program stops.
TEST(ArcErrorHandling, LoopBudgetStatusSurvivesLaterInput) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    auto input_ch = create_stored(client, "budget_input", x::telem::INT32_T);
    synnax::arc::AutomationArc arc_prog{
        {.name = make_unique_channel_name("budget_input_test")}
    };
    arc_prog.source = synnax::arc::TextSource{
        .text = ::arc::text::Text{
            .raw = "func spin() {val i32} {\n"
                   "    for {}\n"
                   "}\n" +
                   input_ch.name + " -> spin()\n"
        }
    };
    ASSERT_NIL(create_automation(client, arc_prog));
    auto rack = ASSERT_NIL_P(
        client->racks.create(make_unique_channel_name("arc_budget_input_rack"))
    );
    synnax::task::Task task_meta{
        .rack = rack.key,
        .name = "arc_budget_input_test",
        .type = "arc_runtime",
    };
    task_meta.config = nlohmann::json{{"arc_key", arc_prog.key.to_string()}};
    auto parser = x::json::Parser(task_meta.config);
    auto task_cfg = ASSERT_NIL_P(arc::TaskConfig::parse(client, parser));
    task_cfg.loop_budget = 1000;
    auto ctx = create_context(client);
    auto task = ASSERT_NIL_P(
        arc::Task::create(
            task_meta,
            ctx,
            task_cfg,
            test_keys(),
            std::make_shared<pipeline::testutil::WriterFactory>(),
            std::make_shared<TriggerStreamerFactory>(input_ch.key)
        )
    );
    task->start("test_start");
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        [&] {
            auto statuses = ctx->snapshot();
            return find_status_by_variant(statuses, synnax::status::VARIANT_ERROR) !=
                   nullptr;
        }(),
        std::chrono::seconds(10),
        std::chrono::milliseconds(50)
    );
    // Gives the streamer time to send frames after the runtime stopped.
    std::this_thread::sleep_for(std::chrono::milliseconds(100));
    task->stop("test_stop", true);
    for (const auto &s: ctx->snapshot()) {
        if (s.variant == synnax::status::VARIANT_ERROR) {
            EXPECT_EQ(s.message, "Program ran too long");
        }
    }
}

/// @brief it should stop a program that runs an infinite loop, and report a successful
/// stop with no error.
TEST(ArcErrorHandling, StopInterruptsInfiniteLoop) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    auto input_ch = create_stored(client, "spin_input", x::telem::INT32_T);
    auto output_ch = create_stored(client, "spin_output", x::telem::INT32_T);
    synnax::arc::AutomationArc arc_prog{
        {.name = make_unique_channel_name("spin_test")}
    };
    arc_prog.source = synnax::arc::TextSource{
        .text = ::arc::text::Text{
            .raw = "func spin() {val i32} i32 {\n"
                   "    for { val = val + 1 }\n"
                   "    return val\n"
                   "}\n" +
                   input_ch.name + " -> spin() -> " + output_ch.name + "\n"
        }
    };
    ASSERT_NIL(create_automation(client, arc_prog));
    auto rack = ASSERT_NIL_P(
        client->racks.create(make_unique_channel_name("arc_spin_test_rack"))
    );
    synnax::task::Task task_meta{
        .rack = rack.key,
        .name = "arc_spin_test",
        .type = "arc_runtime",
    };
    task_meta.config = nlohmann::json{{"arc_key", arc_prog.key.to_string()}};
    auto parser = x::json::Parser(task_meta.config);
    auto task_cfg = ASSERT_NIL_P(arc::TaskConfig::parse(client, parser));
    task_cfg.loop_budget = std::numeric_limits<std::int64_t>::max();
    auto input_frames = std::make_shared<std::vector<x::telem::Frame>>();
    input_frames->push_back(
        stamped(input_ch, x::telem::Timestamp::now(), static_cast<int32_t>(1))
    );
    auto ctx = create_context(client);
    auto task = ASSERT_NIL_P(
        arc::Task::create(
            task_meta,
            ctx,
            task_cfg,
            test_keys(),
            std::make_shared<pipeline::testutil::WriterFactory>(),
            pipeline::testutil::simple_streamer_factory({input_ch.key}, input_frames)
        )
    );

    task->start("test_start");
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 1);
    std::this_thread::sleep_for(std::chrono::milliseconds(300));
    const auto stopping = std::chrono::steady_clock::now();
    task->stop("test_stop", true);
    EXPECT_LT(std::chrono::steady_clock::now() - stopping, std::chrono::seconds(1));
    EXPECT_EQ(
        find_status_by_variant(ctx->snapshot(), synnax::status::VARIANT_ERROR),
        nullptr
    );
    const auto stop_state = ctx->snapshot().back();
    EXPECT_EQ(stop_state.details.cmd, "test_stop");
    EXPECT_EQ(stop_state.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(stop_state.message, "Stopped task");
}

TEST(ArcErrorHandling, NodeWarningKeepsProgramRunning) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());

    auto input_ch = synnax::channel::Channel{
        .name = make_unique_channel_name("parked_input"),
        .data_type = x::telem::UINT8_T
    };
    auto output_ch = synnax::channel::Channel{
        .name = make_unique_channel_name("parked_output"),
        .data_type = x::telem::UINT8_T
    };
    ASSERT_NIL(client->channels.create(input_ch));
    ASSERT_NIL(client->channels.create(output_ch));

    synnax::arc::AutomationArc arc_prog{
        {.name = make_unique_channel_name("parked_test")}
    };
    arc_prog.source = synnax::arc::TextSource{
        .text = ::arc::text::Text{
            .raw = "import time\n"
                   "sequence main() {\n"
                   "    hold := i64 ns(0s)\n"
                   "    stage parked {\n"
                   "        time.wait(duration=hold) -> " +
                   output_ch.name +
                   "\n"
                   "        time.wait(2s) => reenter\n"
                   "    }\n"
                   "    stage reenter {\n"
                   "        time.wait(10ms) => sequence { hold = i64 ns(100ms) }\n"
                   "        time.wait(50ms) => parked\n"
                   "    }\n"
                   "}\n" +
                   input_ch.name + " => main()\n"
        }
    };
    ASSERT_NIL(create_automation(client, arc_prog));

    auto rack = ASSERT_NIL_P(
        client->racks.create(make_unique_channel_name("arc_parked_test_rack"))
    );
    synnax::task::Task task_meta{
        .rack = rack.key,
        .name = "arc_parked_test",
        .type = "arc_runtime",
    };
    task_meta.config = nlohmann::json{{"arc_key", arc_prog.key.to_string()}};
    auto parser = x::json::Parser(task_meta.config);
    auto task_cfg = ASSERT_NIL_P(arc::TaskConfig::parse(client, parser));

    auto input_frames = std::make_shared<std::vector<x::telem::Frame>>();
    input_frames->push_back(
        stamped(input_ch, x::telem::Timestamp::now(), static_cast<uint8_t>(1))
    );

    auto ctx = create_context(client);
    auto task = ASSERT_NIL_P(
        arc::Task::create(
            task_meta,
            ctx,
            task_cfg,
            test_keys(),
            std::make_shared<pipeline::testutil::WriterFactory>(),
            pipeline::testutil::simple_streamer_factory({input_ch.key}, input_frames)
        )
    );

    x::defer::defer stop([&] { task->stop("test_stop", true); });
    task->start("test_start");
    const auto warning = wait_for_status(*ctx, synnax::status::VARIANT_WARNING);
    ASSERT_NE(warning, nullptr);
    expect_status(*warning, synnax::status::VARIANT_WARNING, true);
    EXPECT_EQ(warning->message, "Node failed");
    EXPECT_EQ(
        warning->description,
        "The time.wait node failed: The wait duration must be positive, not 0s."
    );
    EXPECT_EQ(
        find_status_by_variant(ctx->snapshot(), synnax::status::VARIANT_ERROR),
        nullptr
    );
}

/// @brief it should keep running when a channel it reads changes data type, as after an
/// edit of the expression of a calculated channel: it reads each series of the new type
/// by that type, and warns of a value that the flow's type cannot hold.
TEST(ArcErrorHandling, ReadsChannelThatChangedType) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto io = create_io_channels(
        client,
        "calc_level",
        "calc_level_out",
        x::telem::UINT8_T
    );
    synnax::arc::AutomationArc arc_prog{
        {.name = make_unique_channel_name("type_change_test")}
    };
    arc_prog.source = synnax::arc::TextSource{
        .text = ::arc::text::Text{
            .raw = "func pass() {val u8} u8 { return val }\n" + io.input_ch.name +
                   " -> pass() -> " + io.output_ch.name + "\n"
        }
    };
    ASSERT_NIL(create_automation(client, arc_prog));
    auto [task_meta, task_cfg] = configure_task(
        client,
        "arc_type_change_test",
        arc_prog
    );
    const auto now = x::telem::Timestamp::now();
    auto input_frames = std::make_shared<std::vector<x::telem::Frame>>();
    input_frames->push_back(stamped(io.input_ch, now, static_cast<std::uint8_t>(5)));
    input_frames->push_back(stamped(
        io.input_ch,
        now + x::telem::MILLISECOND,
        static_cast<std::int64_t>(7),
        x::telem::Alignment(1, 1)
    ));
    input_frames->push_back(stamped(
        io.input_ch,
        now + 2 * x::telem::MILLISECOND,
        static_cast<std::int64_t>(300),
        x::telem::Alignment(1, 2)
    ));
    input_frames->push_back(stamped(
        io.input_ch,
        now + 3 * x::telem::MILLISECOND,
        static_cast<std::int64_t>(9),
        x::telem::Alignment(1, 3)
    ));
    auto mock_writer = std::make_shared<driver::pipeline::testutil::WriterFactory>();
    auto ctx = create_context(client);
    auto task = ASSERT_NIL_P(
        arc::Task::create(
            task_meta,
            ctx,
            task_cfg,
            test_keys(),
            mock_writer,
            driver::pipeline::testutil::simple_streamer_factory(
                {io.input_ch.key},
                input_frames
            )
        )
    );
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    task->start("test_start");
    const auto warning = wait_for_status(*ctx, synnax::status::VARIANT_WARNING);
    ASSERT_NE(warning, nullptr);
    expect_status(*warning, synnax::status::VARIANT_WARNING, true);
    EXPECT_EQ(warning->message, "Node failed");
    EXPECT_EQ(
        warning->description,
        "The on node failed: channel " + io.input_ch.name + " (" +
            std::to_string(io.input_ch.key) +
            "): value 300 of an int64 series is out of range of uint8"
    );
    const auto written = [&] {
        std::vector<std::uint8_t> out;
        for (const auto &fr: mock_writer->writes->snapshot())
            for (const auto &[key, s]: fr)
                if (key == io.output_ch.key)
                    for (std::size_t i = 0; i < s.size(); i++)
                        out.push_back(s.at<std::uint8_t>(static_cast<int>(i)));
        return out;
    };
    ASSERT_EVENTUALLY_EQ(written().size(), 3);
    EXPECT_EQ(written(), (std::vector<std::uint8_t>{5, 7, 9}));
    EXPECT_EQ(
        find_status_by_variant(ctx->snapshot(), synnax::status::VARIANT_ERROR),
        nullptr
    );
}

/// @brief it should warn, and go on with the old types, when a channel that it reads
/// changes from an integer to a float. A stop and a start should do the same, and read
/// no types again.
TEST(ArcErrorHandling, WarnsWhenChannelBecomesFloat) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto io = create_io_channels(
        client,
        "type_level",
        "type_level_out",
        x::telem::INT64_T
    );
    synnax::arc::AutomationArc arc_prog{
        {.name = make_unique_channel_name("type_compare_test")}
    };
    arc_prog.source = synnax::arc::TextSource{
        .text = ::arc::text::Text{
            .raw = "func level() i64 {\n\tif " + io.input_ch.name +
                   " > 2 {\n\t\treturn 30\n\t}\n\treturn 10\n}\n" + io.input_ch.name +
                   " -> level() -> " + io.output_ch.name + "\n"
        }
    };
    ASSERT_NIL(create_automation(client, arc_prog));
    auto [task_meta, task_cfg] = configure_task(
        client,
        "arc_type_compare_test",
        arc_prog
    );
    const auto now = x::telem::Timestamp::now();
    auto input_frames = std::make_shared<std::vector<x::telem::Frame>>();
    input_frames->push_back(stamped(io.input_ch, now, static_cast<std::int64_t>(1)));
    input_frames->push_back(stamped(
        io.input_ch,
        now + x::telem::MILLISECOND,
        2.5f,
        x::telem::Alignment(1, 1)
    ));
    auto mock_writer = std::make_shared<driver::pipeline::testutil::WriterFactory>();
    auto ctx = create_context(client);
    auto task = create_task(
        task_meta,
        ctx,
        task_cfg,
        mock_writer,
        pipeline::testutil::simple_streamer_factory({io.input_ch.key}, input_frames)
    );
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    task->start("test_start");
    const auto written = [&] {
        std::vector<std::int64_t> out;
        for (const auto &fr: mock_writer->writes->snapshot())
            for (const auto &[key, s]: fr)
                if (key == io.output_ch.key)
                    for (std::size_t i = 0; i < s.size(); i++)
                        out.push_back(s.at<std::int64_t>(static_cast<int>(i)));
        return out;
    };
    ASSERT_EVENTUALLY_EQ(written().size(), 2);
    EXPECT_EQ(written(), (std::vector<std::int64_t>{10, 10}));
    const auto warning = wait_for_status(*ctx, synnax::status::VARIANT_WARNING);
    ASSERT_NE(warning, nullptr);
    expect_status(*warning, synnax::status::VARIANT_WARNING, true);
    EXPECT_EQ(warning->message, "Channel data type changed");
    EXPECT_EQ(
        warning->description,
        "The channel " + io.input_ch.name + " (" + std::to_string(io.input_ch.key) +
            ") now holds float32 samples, but the automation reads them as int64 and "
            "drops their fractions. Deploy the automation to read the new type."
    );

    task->stop("test_restart", true);
    auto retyped_in = io.input_ch;
    retyped_in.data_type = x::telem::FLOAT32_T;
    auto retyped_out = io.output_ch;
    retyped_out.data_type = x::telem::FLOAT64_T;
    const synnax::channel::RetrieveResponse retyped{
        .channels = {retyped_in, retyped_out}
    };
    const auto res = ASSERT_NIL_P(retyped.to_proto());
    client->channels = synnax::channel::Client(
        std::make_shared<freighter::testutil::UnaryClient<
            ::grpc::channel::RetrieveRequest,
            ::api::channel::pb::RetrieveResponse>>(
            std::vector(8, res),
            std::vector<x::errors::Error>(8)
        ),
        nullptr
    );
    mock_writer->writes->clear();
    ctx->clear();
    input_frames->clear();
    input_frames->push_back(
        stamped(io.input_ch, now + x::telem::SECOND, 2.5f, x::telem::Alignment(2, 0))
    );
    task->start("test_start_again");
    ASSERT_EVENTUALLY_EQ(written().size(), 1);
    EXPECT_EQ(written(), (std::vector<std::int64_t>{10}));
    EXPECT_EQ(
        mock_writer->last_config().data_types.at(io.output_ch.key),
        x::telem::INT64_T
    );
    const auto again = wait_for_status(*ctx, synnax::status::VARIANT_WARNING);
    ASSERT_NE(again, nullptr);
    EXPECT_EQ(again->message, "Channel data type changed");
}

TEST(ArcErrorHandling, RestartAfterWasmTrap) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());

    const auto io = create_io_channels(
        client,
        "restart_trap_input",
        "restart_trap_output",
        x::telem::INT32_T
    );

    synnax::arc::AutomationArc arc_prog{
        {.name = make_unique_channel_name("restart_trap_test")}
    };
    arc_prog.source = synnax::arc::TextSource{
        .text = ::arc::text::Text{
            .raw = "func maybe_trap() {val i32} i32 {\n"
                   "    if val == 0 { return 1 / val }\n"
                   "    return val * 2\n"
                   "}\n" +
                   io.input_ch.name + " -> maybe_trap() -> " + io.output_ch.name + "\n"
        }
    };
    ASSERT_NIL(create_automation(client, arc_prog));

    auto [task_meta, task_cfg] = configure_task(
        client,
        "arc_restart_trap_test",
        arc_prog
    );

    auto mock_writer = std::make_shared<pipeline::testutil::WriterFactory>();
    auto input_frames = std::make_shared<std::vector<x::telem::Frame>>();

    auto now = x::telem::Timestamp::now();
    input_frames->push_back(stamped(io.input_ch, now, static_cast<int32_t>(0)));

    auto mock_streamer = pipeline::testutil::simple_streamer_factory(
        {io.input_ch.key},
        input_frames
    );

    auto ctx = create_context(client);

    auto task = create_task(task_meta, ctx, task_cfg, mock_writer, mock_streamer);

    x::defer::defer stop([&] { task->stop("test_stop_2", true); });
    task->start("test_start_1");
    ASSERT_NE(wait_for_status(*ctx, synnax::status::VARIANT_WARNING), nullptr);
    EXPECT_EQ(
        find_status_by_variant(ctx->snapshot(), synnax::status::VARIANT_ERROR),
        nullptr
    );

    task->stop("test_stop_1", true);

    mock_writer->writes->clear();
    mock_writer->writer_opens.store(0, std::memory_order_relaxed);
    ctx->clear();
    input_frames->clear();

    auto now2 = x::telem::Timestamp::now();
    input_frames->push_back(
        stamped(io.input_ch, now2, static_cast<int32_t>(5), x::telem::Alignment(2, 0))
    );

    task->start("test_start_2");
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 1);
    ASSERT_EVENTUALLY_GE(mock_writer->writes->size(), 1);

    bool found_output = false;
    for (const auto &fr: mock_writer->writes->snapshot()) {
        if (fr.contains(io.output_ch.key)) {
            auto val = fr.at<int32_t>(io.output_ch.key, 0);
            EXPECT_EQ(val, 10);
            found_output = true;
            break;
        }
    }
    EXPECT_TRUE(found_output) << "Task should produce output after restart from trap";
}

TEST(ArcErrorHandling, MultipleErrorRecoveryCycles) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());

    const auto io = create_io_channels(
        client,
        "multi_cycle_input",
        "multi_cycle_output",
        x::telem::FLOAT32_T
    );

    synnax::arc::AutomationArc arc_prog{
        {.name = make_unique_channel_name("multi_cycle_test")}
    };
    arc_prog.source = synnax::arc::TextSource{
        .text = ::arc::text::Text{
            .raw = "func double() {val f32} f32 { return val * 2 }\n" +
                   io.input_ch.name + " -> double() -> " + io.output_ch.name + "\n"
        }
    };
    ASSERT_NIL(create_automation(client, arc_prog));

    auto [task_meta, task_cfg] = configure_task(
        client,
        "arc_multi_cycle_test",
        arc_prog
    );

    auto mock_writer = std::make_shared<pipeline::testutil::WriterFactory>();
    auto input_frames = std::make_shared<std::vector<x::telem::Frame>>();

    auto mock_streamer = pipeline::testutil::simple_streamer_factory(
        {io.input_ch.key},
        input_frames
    );

    auto ctx = create_context(client);

    auto task = create_task(task_meta, ctx, task_cfg, mock_writer, mock_streamer);

    for (int cycle = 0; cycle < 3; cycle++) {
        mock_writer->writes->clear();
        mock_writer->writer_opens.store(0, std::memory_order_relaxed);
        ctx->clear();
        input_frames->clear();

        auto now = x::telem::Timestamp::now();
        input_frames->push_back(stamped(
            io.input_ch,
            now,
            static_cast<float>(cycle + 1),
            x::telem::Alignment(cycle + 1, 0)
        ));

        task->start("test_start_" + std::to_string(cycle));
        x::defer::defer stop([&] {
            task->stop("test_stop_" + std::to_string(cycle), true);
        });
        ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 1);
        ASSERT_EVENTUALLY_GE(mock_writer->writes->size(), 1);

        bool found_output = false;
        for (const auto &fr: mock_writer->writes->snapshot()) {
            if (fr.contains(io.output_ch.key)) {
                auto val = fr.at<float>(io.output_ch.key, 0);
                EXPECT_FLOAT_EQ(val, static_cast<float>((cycle + 1) * 2));
                found_output = true;
                break;
            }
        }
        EXPECT_TRUE(found_output) << "Cycle " << cycle << " should produce output";
    }
}

TEST(ArcStatusVerification, StartStatusHasCorrectVariantAndRunning) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());

    const auto io = create_io_channels(
        client,
        "status_verify_input",
        "status_verify_output",
        x::telem::FLOAT32_T
    );

    const auto arc_prog = create_passthrough_automation(
        client,
        "status_verify_test",
        io
    );

    auto [task_meta, task_cfg] = configure_task(
        client,
        "arc_status_verify_test",
        arc_prog
    );

    auto mock_writer = std::make_shared<pipeline::testutil::WriterFactory>();
    auto input_frames = std::make_shared<std::vector<x::telem::Frame>>();

    auto now = x::telem::Timestamp::now();
    input_frames->push_back(stamped(io.input_ch, now, 1.0f));

    auto mock_streamer = pipeline::testutil::simple_streamer_factory(
        {io.input_ch.key},
        input_frames
    );

    std::promise<void> open;
    mock_streamer->open_gate = open.get_future().share();

    auto ctx = create_context(client);

    auto task = create_task(task_meta, ctx, task_cfg, mock_writer, mock_streamer);

    // An automatic start has no command key. A second start arrives while the first
    // waits for the command streamer.
    task->start("");
    task->start("verify_start");
    x::defer::defer stop([&] { task->stop("verify_stop", true); });
    // A client that waits for the start status must be able to send commands at once.
    std::this_thread::sleep_for(std::chrono::milliseconds(50));
    EXPECT_EQ(
        find_status_by_variant(ctx->snapshot(), synnax::status::VARIANT_SUCCESS),
        nullptr
    );
    open.set_value();
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 2);
    for (const std::string key: {"", "verify_start"})
        EXPECT_TRUE(
            std::ranges::any_of(
                ctx->snapshot(),
                [&](const auto &s) { return s.details.cmd == key && s.details.running; }
            )
        ) << "no running status for start "
          << key;

    const auto start_status = find_status_by_variant(
        ctx->snapshot(),
        synnax::status::VARIANT_SUCCESS
    );
    ASSERT_NE(start_status, nullptr) << "Should have a success status after start";
    expect_status(*start_status, synnax::status::VARIANT_SUCCESS, true, "Started task");

    task->stop("verify_stop", true);

    const auto stop_status = find_status_by_variant(
        ctx->snapshot(),
        synnax::status::VARIANT_SUCCESS
    );
    ASSERT_NE(stop_status, nullptr);

    bool found_stopped = false;
    for (const auto &s: ctx->snapshot()) {
        if (s.variant == synnax::status::VARIANT_SUCCESS && !s.details.running) {
            found_stopped = true;
            break;
        }
    }
    EXPECT_TRUE(found_stopped)
        << "Should have a success status with running=false after stop";
}

TEST(ArcStatusVerification, StopCommandStatusCarriesCommandKey) {
    x::breaker::Breaker cancel;
    auto client = std::make_shared<synnax::Synnax>(new_test_client());

    const auto io = create_io_channels(
        client,
        "stop_cmd_input",
        "stop_cmd_output",
        x::telem::FLOAT32_T
    );

    const auto arc_prog = create_passthrough_automation(client, "stop_cmd_test", io);

    auto rack = ASSERT_NIL_P(
        client->racks.create(make_unique_channel_name("arc_stop_cmd_rack"))
    );

    synnax::task::Task task_meta{
        .rack = rack.key,
        .name = "arc_stop_cmd_test",
        .type = "arc_runtime",
    };
    task_meta.config = nlohmann::json{{"arc_key", arc_prog.key.to_string()}};

    auto parser = x::json::Parser(task_meta.config);
    auto task_cfg = ASSERT_NIL_P(arc::TaskConfig::parse(client, parser));

    auto mock_writer = std::make_shared<pipeline::testutil::WriterFactory>();
    auto input_frames = std::make_shared<std::vector<x::telem::Frame>>();
    auto mock_streamer = pipeline::testutil::simple_streamer_factory(
        {io.input_ch.key},
        input_frames
    );

    auto ctx = create_context(client);

    auto task = create_task(task_meta, ctx, task_cfg, mock_writer, mock_streamer);

    synnax::task::Command start_cmd{
        .task = task_meta.key,
        .type = "start",
        .key = "stop_cmd_test_start",
    };
    cancel.start();
    task->exec(start_cmd, cancel);
    cancel.stop();
    x::defer::defer stop([&] { task->stop("", false); });
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 1);

    synnax::task::Command stop_cmd{
        .task = task_meta.key,
        .type = "stop",
        .key = "stop_cmd_test_stop",
    };
    cancel.start();
    task->exec(stop_cmd, cancel);
    cancel.stop();

    bool found_stop_reply = false;
    for (const auto &s: ctx->snapshot())
        if (s.details.cmd == stop_cmd.key && !s.details.running) {
            found_stop_reply = true;
            break;
        }
    EXPECT_TRUE(found_stop_reply)
        << "The stop status should carry the stop command's key";
}

/// @brief it should keep the stopped status when the outbox answers a set after the
/// task stops.
TEST(ArcStatusVerification, LateSetResultKeepsStoppedStatus) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    synnax::arc::AutomationArc arc_prog{
        {.name = make_unique_channel_name("late_set_test")}
    };
    arc_prog.source = synnax::arc::TextSource{
        .text = ::arc::text::Text{
            .raw = "import status\n\n"
                   "interval(period=50ms) -> status.set(\n"
                   "    key_or_name=\"late_set_status\",\n"
                   "    message=\"late\",\n"
                   "    variant=\"info\"\n"
                   ")\n"
        }
    };
    ASSERT_NIL(create_automation(client, arc_prog));
    auto rack = ASSERT_NIL_P(
        client->racks.create(make_unique_channel_name("arc_late_set_rack"))
    );
    synnax::task::Task task_meta{
        .rack = rack.key,
        .name = "arc_late_set_test",
        .type = "arc_runtime",
    };
    task_meta.config = nlohmann::json{{"arc_key", arc_prog.key.to_string()}};
    auto parser = x::json::Parser(task_meta.config);
    auto task_cfg = ASSERT_NIL_P(arc::TaskConfig::parse(client, parser));

    // The first send finds the Core unreachable, and every later one is rejected.
    std::vector<x::errors::Error> errors(1000, x::errors::VALIDATION);
    errors.front() = freighter::UNREACHABLE;
    const auto sets = std::make_shared<freighter::testutil::UnaryClient<
        ::grpc::status::SetByKeyOrNameRequest,
        ::grpc::status::SetByKeyOrNameResponse>>(
        std::vector<::grpc::status::SetByKeyOrNameResponse>(errors.size()),
        errors
    );
    const auto dir = std::filesystem::temp_directory_path() /
                     ("late_set_" + x::uuid::create().to_string());
    x::defer::defer remove([&] { std::filesystem::remove_all(dir); });
    outbox::Config outbox_cfg{
        .dir = dir,
        .statuses = synnax::status::Client(nullptr, nullptr, nullptr, sets),
    };
    outbox_cfg.retry.base_interval = 500 * x::telem::MILLISECOND;
    outbox_cfg.retry.max_interval = 500 * x::telem::MILLISECOND;
    const std::shared_ptr outbox = ASSERT_NIL_P(outbox::Outbox::open(outbox_cfg));
    auto ctx = std::make_shared<task::MockContext>(client, outbox);
    auto task = ASSERT_NIL_P(
        arc::Task::create(
            task_meta,
            ctx,
            task_cfg,
            test_keys(),
            std::make_shared<pipeline::testutil::WriterFactory>(),
            pipeline::testutil::simple_streamer_factory(
                {},
                std::make_shared<std::vector<x::telem::Frame>>()
            )
        )
    );
    task->start("test_start");
    ASSERT_EVENTUALLY_GE(outbox->size(), 1);
    task->stop("test_stop", true);
    const auto stopped = ctx->snapshot().size();
    ASSERT_EVENTUALLY_GE(outbox->dropped(), 1);
    ASSERT_EVENTUALLY_EQ(outbox->size(), 0);
    const auto statuses = ctx->snapshot();
    ASSERT_EQ(statuses.size(), stopped);
    EXPECT_FALSE(statuses.back().details.running);
    EXPECT_EQ(statuses.back().details.cmd, "test_stop");
}

/// @brief returns the config of a task that runs source, compiled by the Core.
TaskConfig set_status_task(
    const std::shared_ptr<synnax::Synnax> &client,
    synnax::task::Task &task_meta,
    const std::string &source
) {
    synnax::arc::AutomationArc arc_prog{
        {.name = make_unique_channel_name("no_outbox_test")}
    };
    arc_prog.source = synnax::arc::TextSource{.text = ::arc::text::Text{.raw = source}};
    if (const auto err = create_automation(client, arc_prog))
        throw std::runtime_error(err.message());
    task_meta = synnax::task::Task{.name = "arc_no_outbox", .type = "arc_runtime"};
    task_meta.config = nlohmann::json{{"arc_key", arc_prog.key.to_string()}};
    auto parser = x::json::Parser(task_meta.config);
    auto [cfg, err] = TaskConfig::parse(client, parser);
    if (err) throw std::runtime_error(err.message());
    return std::move(cfg);
}

const auto NO_OUTBOX = x::errors::Error(
    outbox::CORRUPT,
    "The Driver cannot open its outbox. Move it aside, then restart the Driver."
);

/// @brief it should fail to start a task whose flow sets a status when the outbox did
/// not open, and give the reason the outbox did not open.
TEST(ArcNoOutbox, FailsToStartFlowSet) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    synnax::task::Task task_meta;
    const auto task_cfg = set_status_task(
        client,
        task_meta,
        "import status\n\n"
        "interval(period=50ms) -> status.set(\n"
        "    key_or_name=\"no_outbox_flow\",\n"
        "    message=\"m\",\n"
        "    variant=\"info\"\n"
        ")\n"
    );
    const auto ctx = std::make_shared<task::MockContext>(client, NO_OUTBOX);
    const auto err = Task::create(task_meta, ctx, task_cfg, test_keys()).second;
    ASSERT_OCCURRED_AS(err, outbox::CORRUPT);
    ASSERT_EQ(err.data(), NO_OUTBOX.data());
}

/// @brief it should fail to start a task whose function sets a status when the outbox
/// did not open.
TEST(ArcNoOutbox, FailsToStartFunctionSet) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    synnax::task::Task task_meta;
    const auto task_cfg = set_status_task(
        client,
        task_meta,
        "import status\n\n"
        "func set_it() {\n"
        "    k := status.set(\"no_outbox_func\", \"m\", \"info\")\n"
        "}\n"
        "interval(period=50ms) -> set_it()\n"
    );
    const auto ctx = std::make_shared<task::MockContext>(client, NO_OUTBOX);
    ASSERT_OCCURRED_AS_P(
        Task::create(task_meta, ctx, task_cfg, test_keys()),
        outbox::CORRUPT
    );
}

/// @brief it should fail to start a task whose flow creates a range when the outbox
/// did not open.
TEST(ArcNoOutbox, FailsToStartFlowRange) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    synnax::task::Task task_meta;
    const auto task_cfg = set_status_task(
        client,
        task_meta,
        "import ranges\n\n"
        "interval(period=50ms) -> ranges.create(name=\"no_outbox_range\")\n"
    );
    const auto ctx = std::make_shared<task::MockContext>(client, NO_OUTBOX);
    ASSERT_OCCURRED_AS_P(
        Task::create(task_meta, ctx, task_cfg, test_keys()),
        outbox::CORRUPT
    );
}

/// @brief it should fail to start a task whose function ends a range when the outbox
/// did not open.
TEST(ArcNoOutbox, FailsToStartFunctionRange) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    synnax::task::Task task_meta;
    const auto task_cfg = set_status_task(
        client,
        task_meta,
        "import ranges\n\n"
        "func end_it() {\n"
        "    k := ranges.end(\"00000000-0000-0000-0000-000000000000\")\n"
        "}\n"
        "interval(period=50ms) -> end_it()\n"
    );
    const auto ctx = std::make_shared<task::MockContext>(client, NO_OUTBOX);
    ASSERT_OCCURRED_AS_P(
        Task::create(task_meta, ctx, task_cfg, test_keys()),
        outbox::CORRUPT
    );
}

/// @brief it should start a task that sets no statuses when the outbox did not open.
TEST(ArcNoOutbox, StartsTaskWithoutSets) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    synnax::task::Task task_meta;
    const auto task_cfg = set_status_task(
        client,
        task_meta,
        "func tick() {\n"
        "    x := 1\n"
        "}\n"
        "interval(period=50ms) -> tick()\n"
    );
    const auto ctx = std::make_shared<task::MockContext>(client, NO_OUTBOX);
    ASSERT_NIL_P(Task::create(task_meta, ctx, task_cfg, test_keys()));
}

/// @brief it should fail to start a task that sets a status when its keys did not
/// load.
TEST(ArcNoOutbox, FailsToStartSetWithoutKeys) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    synnax::task::Task task_meta;
    const auto task_cfg = set_status_task(
        client,
        task_meta,
        "import status\n\n"
        "interval(period=50ms) -> status.set(\n"
        "    key_or_name=\"no_keys_flow\",\n"
        "    message=\"m\",\n"
        "    variant=\"info\"\n"
        ")\n"
    );
    const auto ctx = std::make_shared<task::MockContext>(
        client,
        outbox::testutil::open(client->statuses)
    );
    const auto keys_err = x::errors::Error(journal::CORRUPT, "keys are damaged");
    ASSERT_OCCURRED_AS_P(
        Task::create(task_meta, ctx, task_cfg, {nullptr, keys_err}),
        journal::CORRUPT
    );
}

/// @brief it should fail to configure a task that sets a status when the Driver cannot
/// read the keys file, and tell the user what to do.
TEST(ArcNoOutbox, FactoryReportsUnreadableKeys) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto keys_path = std::filesystem::temp_directory_path() /
                           ("status_keys_" + x::uuid::create().to_string());
    synnax::task::Task task_meta;
    set_status_task(
        client,
        task_meta,
        "import status\n\n"
        "interval(period=50ms) -> status.set(\n"
        "    key_or_name=\"damaged_keys\",\n"
        "    message=\"m\",\n"
        "    variant=\"info\"\n"
        ")\n"
    );
    task_meta.type = TASK_TYPE;
    const auto ctx = std::make_shared<task::MockContext>(
        client,
        outbox::testutil::open(client->statuses)
    );
    const auto keys_err = x::errors::Error(journal::BASE_ERROR, "permission denied");
    Factory factory(nullptr, {nullptr, status::keys_failure(keys_path, keys_err)});
    x::breaker::Breaker cancel;
    const auto [tsk, handled] = factory.configure_task(
        ctx,
        task_meta,
        task::NO_COMMAND,
        cancel
    );
    EXPECT_TRUE(handled);
    EXPECT_EQ(tsk, nullptr);
    const auto statuses = ctx->snapshot();
    ASSERT_EQ(statuses.size(), 1);
    EXPECT_NE(
        statuses[0].description.find("can read " + keys_path.string()),
        std::string::npos
    ) << statuses[0].description;
}

TEST(ArcEdgeCases, RapidStartStop) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());

    const auto io = create_io_channels(
        client,
        "rapid_input",
        "rapid_output",
        x::telem::FLOAT32_T
    );

    const auto arc_prog = create_passthrough_automation(client, "rapid_test", io);

    auto [task_meta, task_cfg] = configure_task(client, "arc_rapid_test", arc_prog);

    auto mock_writer = std::make_shared<pipeline::testutil::WriterFactory>();
    auto input_frames = std::make_shared<std::vector<x::telem::Frame>>();

    auto mock_streamer = pipeline::testutil::simple_streamer_factory(
        {io.input_ch.key},
        input_frames
    );

    auto ctx = create_context(client);

    auto task = create_task(task_meta, ctx, task_cfg, mock_writer, mock_streamer);

    for (int i = 0; i < 5; i++) {
        task->start("rapid_start_" + std::to_string(i));
        task->stop("rapid_stop_" + std::to_string(i), true);
    }

    task->start("final_start");
    x::defer::defer stop([&] { task->stop("final_stop", true); });
    ASSERT_EVENTUALLY_TRUE(std::ranges::any_of(ctx->snapshot(), [](const auto &s) {
        return s.details.cmd == "final_start" && s.details.running;
    }));
    for (int i = 0; i < 5; i++)
        for (const auto *command: {"start_", "stop_"}) {
            const auto key = std::string("rapid_") + command + std::to_string(i);
            EXPECT_EQ(
                std::ranges::count_if(
                    ctx->snapshot(),
                    [&](const auto &s) { return s.details.cmd == key; }
                ),
                1
            ) << key;
        }
}

TEST(ArcEdgeCases, StopWithoutStart) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());

    const auto io = create_io_channels(
        client,
        "nostart_input",
        "nostart_output",
        x::telem::FLOAT32_T
    );

    const auto arc_prog = create_passthrough_automation(client, "nostart_test", io);

    auto [task_meta, task_cfg] = configure_task(client, "arc_nostart_test", arc_prog);

    auto mock_writer = std::make_shared<pipeline::testutil::WriterFactory>();
    auto input_frames = std::make_shared<std::vector<x::telem::Frame>>();

    auto mock_streamer = pipeline::testutil::simple_streamer_factory(
        {io.input_ch.key},
        input_frames
    );

    auto ctx = create_context(client);

    auto task = create_task(task_meta, ctx, task_cfg, mock_writer, mock_streamer);

    task->stop("stop_without_start", true);

    task->start("start_after_cold_stop");
    x::defer::defer stop([&] { task->stop("final_stop", true); });
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 1);

    const auto status = find_status_by_variant(
        ctx->snapshot(),
        synnax::status::VARIANT_SUCCESS
    );
    ASSERT_NE(status, nullptr);
}

TEST(ArcTests, testChannelConfigParam) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());

    // Trigger channel (u8)
    auto trigger_name = make_unique_channel_name("cfg_ch_trigger");
    auto trigger_ch = synnax::channel::Channel{
        .name = trigger_name,
        .data_type = x::telem::UINT8_T
    };
    ASSERT_NIL(client->channels.create(trigger_ch));

    // Data channel that the config param refers to (f32)
    auto data_name = make_unique_channel_name("cfg_ch_data");
    auto data_ch = synnax::channel::Channel{
        .name = data_name,
        .data_type = x::telem::FLOAT32_T
    };
    ASSERT_NIL(client->channels.create(data_ch));

    // Output channel (f32)
    auto output_name = make_unique_channel_name("cfg_ch_output");
    auto output_ch = synnax::channel::Channel{
        .name = output_name,
        .data_type = x::telem::FLOAT32_T
    };
    ASSERT_NIL(client->channels.create(output_ch));

    // Arc program: function with channel-typed config param
    synnax::arc::AutomationArc arc_prog{
        {.name = make_unique_channel_name("cfg_ch_test")}
    };
    arc_prog.source = synnax::arc::TextSource{
        .text = ::arc::text::Text{
            .raw = "func read_data(ch chan f32) {trigger u8} f32 {\n"
                   "    return ch + f32(0.0)\n"
                   "}\n" +
                   trigger_name + " -> read_data(ch=" + data_name + ") -> " +
                   output_name + "\n"
        }
    };
    ASSERT_NIL(create_automation(client, arc_prog));

    auto [task_meta, task_cfg] = configure_task(client, "arc_cfg_ch_test", arc_prog);

    auto mock_writer = std::make_shared<pipeline::testutil::WriterFactory>();

    // Build input frames: trigger + data channel values in same frame
    auto input_frames = std::make_shared<std::vector<x::telem::Frame>>();
    x::telem::Frame input_fr(2);
    const auto now = x::telem::Timestamp::now();
    add_samples(input_fr, trigger_ch, {now}, std::vector<std::uint8_t>{1});
    add_samples(input_fr, data_ch, {now}, std::vector{42.5f});
    input_frames->push_back(std::move(input_fr));

    auto mock_streamer = pipeline::testutil::simple_streamer_factory(
        {trigger_ch.key, data_ch.key},
        input_frames
    );

    auto ctx = create_context(client);

    auto task = create_task(task_meta, ctx, task_cfg, mock_writer, mock_streamer);

    task->start("test_start");
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 1);

    ASSERT_EVENTUALLY_GE(mock_writer->writer_opens.load(std::memory_order_acquire), 1);
    ASSERT_EVENTUALLY_GE(mock_writer->writes->size(), 1);

    bool found_output = false;
    for (const auto &output_fr: mock_writer->writes->snapshot()) {
        if (output_fr.contains(output_ch.key)) {
            auto output_val = output_fr.at<float>(output_ch.key, 0);
            EXPECT_FLOAT_EQ(output_val, 42.5f)
                << "Channel config param should read the data channel value (42.5)";
            found_output = true;
            break;
        }
    }
    EXPECT_TRUE(
        found_output
    ) << "Output channel should have been written with the config param channel value";
}

TEST(ArcTests, testChannelConfigParamReadWrite) {
    // Reproducer for the real-world count_rising pattern:
    // func with two chan config params - one read, one write.
    auto client = std::make_shared<synnax::Synnax>(new_test_client());

    // Input trigger channel (u8)
    auto input_name = make_unique_channel_name("crw_input");
    auto input_ch = synnax::channel::Channel{
        .name = input_name,
        .data_type = x::telem::UINT8_T
    };
    ASSERT_NIL(client->channels.create(input_ch));

    // Counter max channel - READ only config param (f32)
    auto max_name = make_unique_channel_name("crw_max");
    auto max_ch = synnax::channel::Channel{
        .name = max_name,
        .data_type = x::telem::FLOAT32_T
    };
    ASSERT_NIL(client->channels.create(max_ch));

    // Counter output channel - WRITE config param (f32)
    auto counter_name = make_unique_channel_name("crw_counter");
    auto counter_ch = synnax::channel::Channel{
        .name = counter_name,
        .data_type = x::telem::FLOAT32_T
    };
    ASSERT_NIL(client->channels.create(counter_ch));

    // Arc program mimicking count_rising:
    // counter_ch is a WRITE config param (channel_write_f32)
    // max_ch is a READ config param (channel_read_f32)
    synnax::arc::AutomationArc arc_prog{{.name = make_unique_channel_name("crw_test")}};
    arc_prog.source = synnax::arc::TextSource{
        .text = ::arc::text::Text{
            .raw =
                "func count_rising_test(counter_ch chan f32, max_ch chan f32) {input u8} {\n"
                "    prev u8 $= input\n"
                "    counter f32 $= 0.0\n"
                "    read_val := max_ch + f32(0.0)\n"
                "    if counter < read_val {\n"
                "        counter = read_val\n"
                "    }\n"
                "    if input != 0 and prev == 0 {\n"
                "        counter = counter + 1.0\n"
                "    }\n"
                "    counter_ch = counter\n"
                "    prev = input\n"
                "}\n" +
                input_name + " -> count_rising_test(counter_ch=" + counter_name +
                ", max_ch=" + max_name + ")\n"
        }
    };
    ASSERT_NIL(create_automation(client, arc_prog));

    auto [task_meta, task_cfg] = configure_task(client, "arc_crw_test", arc_prog);

    auto mock_writer = std::make_shared<pipeline::testutil::WriterFactory>();

    // Frame: trigger=1 (rising edge from 0), max_ch=100.0
    auto input_frames = std::make_shared<std::vector<x::telem::Frame>>();
    x::telem::Frame input_fr(2);
    const auto now = x::telem::Timestamp::now();
    add_samples(input_fr, input_ch, {now}, std::vector<std::uint8_t>{1});
    add_samples(input_fr, max_ch, {now}, std::vector{100.0f});
    input_frames->push_back(std::move(input_fr));

    auto mock_streamer = pipeline::testutil::simple_streamer_factory(
        {input_ch.key, max_ch.key},
        input_frames
    );

    auto ctx = create_context(client);

    auto task = create_task(task_meta, ctx, task_cfg, mock_writer, mock_streamer);

    task->start("test_start");
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 1);

    ASSERT_EVENTUALLY_GE(mock_writer->writer_opens.load(std::memory_order_acquire), 1);
    ASSERT_EVENTUALLY_GE(mock_writer->writes->size(), 1);

    // counter should be 100: prev $= input initializes prev=1, so no rising
    // edge. But counter < read_val (0 < 100) → counter = 100.
    // This proves the config param channel read returned 100 (not 0).
    bool found_output = false;
    for (const auto &output_fr: mock_writer->writes->snapshot()) {
        if (output_fr.contains(counter_ch.key)) {
            auto output_val = output_fr.at<float>(counter_ch.key, 0);
            EXPECT_FLOAT_EQ(output_val, 100.0f)
                << "counter should be 100 (read from max_ch config param channel)";
            found_output = true;
            break;
        }
    }
    EXPECT_TRUE(
        found_output
    ) << "counter_ch should have been written with the counter value";
}

TEST(ArcEdgeCases, DoubleStart) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());

    const auto io = create_io_channels(
        client,
        "double_start_input",
        "double_start_output",
        x::telem::FLOAT32_T
    );

    const auto arc_prog = create_passthrough_automation(
        client,
        "double_start_test",
        io
    );

    auto [task_meta, task_cfg] = configure_task(
        client,
        "arc_double_start_test",
        arc_prog
    );

    auto mock_writer = std::make_shared<pipeline::testutil::WriterFactory>();
    auto input_frames = std::make_shared<std::vector<x::telem::Frame>>();

    auto now = x::telem::Timestamp::now();
    input_frames->push_back(stamped(io.input_ch, now, 5.0f));

    auto mock_streamer = pipeline::testutil::simple_streamer_factory(
        {io.input_ch.key},
        input_frames
    );

    auto ctx = create_context(client);

    auto task = create_task(task_meta, ctx, task_cfg, mock_writer, mock_streamer);

    task->start("first_start");
    x::defer::defer stop([&] { task->stop("final_stop", true); });
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 1);

    task->start("second_start");

    ASSERT_EVENTUALLY_GE(mock_writer->writes->size(), 1);
}

TEST(ArcTests, testRestartResetsState) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());

    const auto io = create_io_channels(
        client,
        "restart_input",
        "restart_output",
        x::telem::INT64_T
    );

    synnax::arc::AutomationArc arc_prog{
        {.name = make_unique_channel_name("restart_test")}
    };
    arc_prog.source = synnax::arc::TextSource{
        .text = ::arc::text::Text{
            .raw = "func counter() {trigger i64} i64 {\n"
                   "    count $= 0\n"
                   "    count = count + trigger\n"
                   "    return count\n"
                   "}\n" +
                   io.input_ch.name + " -> counter() -> " + io.output_ch.name + "\n"
        }
    };
    ASSERT_NIL(create_automation(client, arc_prog));

    auto [task_meta, task_cfg] = configure_task(client, "arc_restart_test", arc_prog);

    auto mock_writer = std::make_shared<pipeline::testutil::WriterFactory>();

    auto input_frames = std::make_shared<std::vector<x::telem::Frame>>();
    auto now = x::telem::Timestamp::now();
    input_frames->push_back(stamped(io.input_ch, now, static_cast<int64_t>(1)));

    auto mock_streamer = pipeline::testutil::simple_streamer_factory(
        {io.input_ch.key},
        input_frames
    );

    auto ctx = create_context(client);

    auto task = create_task(task_meta, ctx, task_cfg, mock_writer, mock_streamer);

    task->start("test_start_1");
    x::defer::defer stop([&] { task->stop("test_stop_2", true); });
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 1);
    ASSERT_EVENTUALLY_GE(mock_writer->writer_opens.load(std::memory_order_acquire), 1);
    ASSERT_EVENTUALLY_GE(mock_writer->writes->size(), 1);

    const auto &output_fr_1 = mock_writer->writes->at(0);
    ASSERT_TRUE(output_fr_1.contains(io.output_ch.key));
    auto output_val_1 = output_fr_1.at<int64_t>(io.output_ch.key, 0);
    EXPECT_EQ(output_val_1, 1);

    task->stop("test_stop_1", true);

    mock_writer->writes->clear();
    mock_writer->writer_opens.store(0, std::memory_order_relaxed);
    ctx->clear();

    input_frames->clear();
    auto now_2 = x::telem::Timestamp::now();
    input_frames->push_back(
        stamped(io.input_ch, now_2, static_cast<int64_t>(1), x::telem::Alignment(2, 0))
    );

    task->start("test_start_2");
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 1);
    ASSERT_EVENTUALLY_GE(mock_writer->writer_opens.load(std::memory_order_acquire), 1);
    ASSERT_EVENTUALLY_GE(mock_writer->writes->size(), 1);

    const auto &output_fr_2 = mock_writer->writes->at(0);
    ASSERT_TRUE(output_fr_2.contains(io.output_ch.key));
    auto output_val_2 = output_fr_2.at<int64_t>(io.output_ch.key, 0);
    EXPECT_EQ(output_val_2, 1) << "State should be reset on restart, count should be 1";
}

TEST(ArcTests, testStaticAuthorityConfig) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());

    const auto io = create_io_channels(
        client,
        "auth_input",
        "auth_output",
        x::telem::FLOAT32_T
    );

    synnax::arc::AutomationArc arc_prog{
        {.name = make_unique_channel_name("auth_test")}
    };
    arc_prog.source = synnax::arc::TextSource{
        .text = ::arc::text::Text{
            .raw = "authority 200\n"
                   "func calc() {val f32} f32 {\n"
                   "    return val * 2\n"
                   "}\n" +
                   io.input_ch.name + " -> calc() -> " + io.output_ch.name + "\n"
        }
    };
    ASSERT_NIL(create_automation(client, arc_prog));

    auto [task_meta, task_cfg] = configure_task(client, "arc_auth_test", arc_prog);

    auto mock_writer = std::make_shared<pipeline::testutil::WriterFactory>();

    auto input_frames = std::make_shared<std::vector<x::telem::Frame>>();
    auto now = x::telem::Timestamp::now();
    input_frames->push_back(stamped(io.input_ch, now, 5.0f));

    auto mock_streamer = pipeline::testutil::simple_streamer_factory(
        {io.input_ch.key},
        input_frames
    );

    auto ctx = create_context(client);

    auto task = create_task(task_meta, ctx, task_cfg, mock_writer, mock_streamer);

    ASSERT_TRUE(task_cfg.program.authorities.default_.has_value())
        << "IR AuthorityConfig.default_ should be set from 'authority 200'";
    EXPECT_EQ(task_cfg.program.authorities.default_.value(), 200);

    task->start("test_start");
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    ASSERT_EVENTUALLY_GE(mock_writer->writer_opens.load(std::memory_order_acquire), 1);

    ASSERT_FALSE(mock_writer->last_config().authorities.empty());
    for (const auto &a: mock_writer->last_config().authorities)
        EXPECT_EQ(a, 200);

    ASSERT_EVENTUALLY_GE(mock_writer->writes->size(), 1);
}

TEST(ArcTests, testPerChannelAuthorityConfig) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());

    auto input_name = make_unique_channel_name("pca_input");
    auto out_a_name = make_unique_channel_name("pca_out_a");
    auto out_b_name = make_unique_channel_name("pca_out_b");

    auto input_ch = synnax::channel::Channel{
        .name = input_name,
        .data_type = x::telem::FLOAT32_T,
    };
    ASSERT_NIL(client->channels.create(input_ch));
    auto out_a_ch = synnax::channel::Channel{
        .name = out_a_name,
        .data_type = x::telem::FLOAT32_T,
    };
    ASSERT_NIL(client->channels.create(out_a_ch));
    auto out_b_ch = synnax::channel::Channel{
        .name = out_b_name,
        .data_type = x::telem::FLOAT32_T,
    };
    ASSERT_NIL(client->channels.create(out_b_ch));

    synnax::arc::AutomationArc arc_prog{{.name = make_unique_channel_name("pca_test")}};
    arc_prog.source = synnax::arc::TextSource{
        .text = ::arc::text::Text{
            .raw = "authority (\n"
                   "    100\n"
                   "    " +
                   out_a_name +
                   " 200\n"
                   ")\n"
                   "func calc() {val f32} f32 {\n"
                   "    return val * 2\n"
                   "}\n" +
                   input_name + " -> calc() -> " + out_a_name + "\n" + input_name +
                   " -> calc() -> " + out_b_name + "\n"
        }
    };
    ASSERT_NIL(create_automation(client, arc_prog));

    auto [task_meta, task_cfg] = configure_task(client, "arc_pca_test", arc_prog);

    ASSERT_TRUE(task_cfg.program.authorities.default_.has_value());
    EXPECT_EQ(task_cfg.program.authorities.default_.value(), 100);
    ASSERT_EQ(task_cfg.program.authorities.channels.count(out_a_ch.key), 1);
    EXPECT_EQ(task_cfg.program.authorities.channels.at(out_a_ch.key), 200);

    auto mock_writer = std::make_shared<pipeline::testutil::WriterFactory>();

    auto input_frames = std::make_shared<std::vector<x::telem::Frame>>();
    auto now = x::telem::Timestamp::now();
    input_frames->push_back(stamped(input_ch, now, 5.0f));

    auto mock_streamer = pipeline::testutil::simple_streamer_factory(
        {input_ch.key},
        input_frames
    );

    auto ctx = create_context(client);

    auto task = create_task(task_meta, ctx, task_cfg, mock_writer, mock_streamer);

    task->start("test_start");
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    ASSERT_EVENTUALLY_GE(mock_writer->writer_opens.load(std::memory_order_acquire), 1);

    const auto config = mock_writer->last_config();
    ASSERT_EQ(config.authorities.size(), config.channels.size());
    for (size_t i = 0; i < config.channels.size(); i++) {
        auto key = config.channels[i];
        if (key == out_a_ch.key) {
            EXPECT_EQ(config.authorities[i], 200);
        } else if (key == out_b_ch.key) {
            EXPECT_EQ(config.authorities[i], 100);
        }
    }

    ASSERT_EVENTUALLY_GE(mock_writer->writes->size(), 1);
}

/// @brief it should forward dynamic authority changes from a set_authority call
/// inside a sequence stage to the mock writer.
TEST(ArcTests, testDynamicSetAuthorityInSequence) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());

    auto start_cmd_name = make_unique_channel_name("dyn_auth_start_cmd");
    auto start_cmd_ch = synnax::channel::Channel{
        .name = start_cmd_name,
        .data_type = x::telem::UINT8_T,
    };
    ASSERT_NIL(client->channels.create(start_cmd_ch));

    auto valve_cmd_name = make_unique_channel_name("dyn_auth_valve_cmd");
    auto valve_cmd_ch = synnax::channel::Channel{
        .name = valve_cmd_name,
        .data_type = x::telem::INT64_T,
    };
    ASSERT_NIL(client->channels.create(valve_cmd_ch));

    synnax::arc::AutomationArc arc_prog{
        {.name = make_unique_channel_name("dyn_auth_test")}
    };
    arc_prog.source = synnax::arc::TextSource{
        .text = ::arc::text::Text{
            .raw = "sequence main() {\n"
                   "    stage run {\n"
                   "        1 -> " +
                   valve_cmd_name +
                   "\n"
                   "        set_authority(value=150)\n"
                   "    }\n"
                   "}\n"
                   "\n" +
                   start_cmd_name + " => main()\n"
        }
    };
    ASSERT_NIL(create_automation(client, arc_prog));

    auto [task_meta, task_cfg] = configure_task(client, "arc_dyn_auth_test", arc_prog);

    auto mock_writer = std::make_shared<pipeline::testutil::WriterFactory>();

    auto input_frames = std::make_shared<std::vector<x::telem::Frame>>();
    auto now = x::telem::Timestamp::now();
    input_frames->push_back(stamped(start_cmd_ch, now, static_cast<uint8_t>(1)));

    auto mock_streamer = pipeline::testutil::simple_streamer_factory(
        {start_cmd_ch.key},
        input_frames
    );

    auto ctx = create_context(client);

    auto task = create_task(task_meta, ctx, task_cfg, mock_writer, mock_streamer);

    task->start("test_start");
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 1);
    ASSERT_EVENTUALLY_GE(mock_writer->writer_opens.load(std::memory_order_acquire), 1);
    ASSERT_EVENTUALLY_GE(mock_writer->authority_changes->size(), 1);

    const auto &change = mock_writer->authority_changes->at(0);
    EXPECT_EQ(
        std::set(change.keys.begin(), change.keys.end()),
        (std::set{valve_cmd_ch.key})
    );
    EXPECT_EQ(
        change.authorities,
        std::vector<x::control::Authority>(change.keys.size(), 150)
    );
}

/// @brief it should forward per-channel dynamic authority changes from a
/// set_authority call with a channel parameter to the mock writer.
TEST(ArcTests, testDynamicPerChannelSetAuthority) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());

    auto start_cmd_name = make_unique_channel_name("dpc_auth_start_cmd");
    auto start_cmd_ch = synnax::channel::Channel{
        .name = start_cmd_name,
        .data_type = x::telem::UINT8_T,
    };
    ASSERT_NIL(client->channels.create(start_cmd_ch));

    auto valve_cmd_name = make_unique_channel_name("dpc_auth_valve_cmd");
    auto valve_cmd_ch = synnax::channel::Channel{
        .name = valve_cmd_name,
        .data_type = x::telem::UINT8_T,
    };
    ASSERT_NIL(client->channels.create(valve_cmd_ch));

    synnax::arc::AutomationArc arc_prog{
        {.name = make_unique_channel_name("dpc_auth_test")}
    };
    arc_prog.source = synnax::arc::TextSource{
        .text = ::arc::text::Text{
            .raw = "sequence main() {\n"
                   "    stage run {\n"
                   "        1 -> " +
                   valve_cmd_name +
                   "\n"
                   "        set_authority(value=200, channel=" +
                   valve_cmd_name +
                   ")\n"
                   "    }\n"
                   "}\n"
                   "\n" +
                   start_cmd_name + " => main()\n"
        }
    };
    ASSERT_NIL(create_automation(client, arc_prog));

    auto [task_meta, task_cfg] = configure_task(client, "arc_dpc_auth_test", arc_prog);

    auto mock_writer = std::make_shared<pipeline::testutil::WriterFactory>();

    auto input_frames = std::make_shared<std::vector<x::telem::Frame>>();
    auto now = x::telem::Timestamp::now();
    input_frames->push_back(stamped(start_cmd_ch, now, static_cast<uint8_t>(1)));

    auto mock_streamer = pipeline::testutil::simple_streamer_factory(
        {start_cmd_ch.key},
        input_frames
    );

    auto ctx = create_context(client);

    auto task = create_task(task_meta, ctx, task_cfg, mock_writer, mock_streamer);

    task->start("test_start");
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 1);
    ASSERT_EVENTUALLY_GE(mock_writer->writer_opens.load(std::memory_order_acquire), 1);
    ASSERT_EVENTUALLY_GE(mock_writer->authority_changes->size(), 1);

    const auto &change = mock_writer->authority_changes->at(0);
    ASSERT_EQ(change.authorities.size(), 1);
    EXPECT_EQ(change.authorities[0], 200);
    ASSERT_EQ(change.keys.size(), 1);
    EXPECT_EQ(change.keys[0], valve_cmd_ch.key);
}

/// @brief it should apply a global and a per-channel set_authority call that run in
/// the same cycle, expanding the global call to each write channel.
TEST(ArcTests, testGlobalAndPerChannelSetAuthorityInOneCycle) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());

    auto start_cmd_ch = synnax::channel::Channel{
        .name = make_unique_channel_name("mix_auth_start_cmd"),
        .data_type = x::telem::UINT8_T,
    };
    ASSERT_NIL(client->channels.create(start_cmd_ch));
    auto valve_cmd_ch = synnax::channel::Channel{
        .name = make_unique_channel_name("mix_auth_valve_cmd"),
        .data_type = x::telem::UINT8_T,
    };
    ASSERT_NIL(client->channels.create(valve_cmd_ch));

    synnax::arc::AutomationArc arc_prog{
        {.name = make_unique_channel_name("mix_auth_test")}
    };
    arc_prog.source = synnax::arc::TextSource{
        .text = ::arc::text::Text{
            .raw = "sequence main() {\n"
                   "    stage run {\n"
                   "        1 -> " +
                   valve_cmd_ch.name +
                   "\n"
                   "        set_authority(value=150)\n"
                   "        set_authority(value=200, channel=" +
                   valve_cmd_ch.name +
                   ")\n"
                   "    }\n"
                   "}\n"
                   "\n" +
                   start_cmd_ch.name + " => main()\n"
        }
    };
    ASSERT_NIL(create_automation(client, arc_prog));

    auto [task_meta, task_cfg] = configure_task(client, "arc_mix_auth_test", arc_prog);
    auto mock_writer = std::make_shared<pipeline::testutil::WriterFactory>();

    auto input_frames = std::make_shared<std::vector<x::telem::Frame>>();
    input_frames->push_back(
        stamped(start_cmd_ch, x::telem::Timestamp::now(), static_cast<uint8_t>(1))
    );
    auto mock_streamer = pipeline::testutil::simple_streamer_factory(
        {start_cmd_ch.key},
        input_frames
    );

    auto ctx = create_context(client);
    auto task = create_task(task_meta, ctx, task_cfg, mock_writer, mock_streamer);

    task->start("test_start");
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    ASSERT_EVENTUALLY_GE(mock_writer->authority_changes->size(), 1);

    const auto change = mock_writer->authority_changes->at(0);
    ASSERT_NIL(change.validate());
    ASSERT_EQ(change.keys.size(), change.authorities.size());
    const auto has = [&](const synnax::channel::Key key,
                         const x::control::Authority authority) {
        for (size_t i = 0; i < change.keys.size(); i++)
            if (change.keys[i] == key && change.authorities[i] == authority)
                return true;
        return false;
    };
    EXPECT_TRUE(has(valve_cmd_ch.key, 150));
    EXPECT_TRUE(has(valve_cmd_ch.key, 200));
}

/// @brief it should process data and set authority in the same execution cycle
/// using top-level flows (not sequences).
TEST(ArcTests, testSetAuthorityWithCalcInTopLevelFlow) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());

    const auto io = create_io_channels(
        client,
        "auth_calc_input",
        "auth_calc_output",
        x::telem::UINT8_T
    );

    synnax::arc::AutomationArc arc_prog{
        {.name = make_unique_channel_name("auth_calc_test")}
    };
    arc_prog.source = synnax::arc::TextSource{
        .text = ::arc::text::Text{
            .raw = "func double() {val u8} u8 {\n"
                   "    return val * 2\n"
                   "}\n" +
                   io.input_ch.name + " -> double() -> " + io.output_ch.name + "\n" +
                   io.input_ch.name + " -> set_authority(value=100)\n"
        }
    };
    ASSERT_NIL(create_automation(client, arc_prog));

    auto [task_meta, task_cfg] = configure_task(client, "arc_auth_calc_test", arc_prog);

    auto mock_writer = std::make_shared<pipeline::testutil::WriterFactory>();

    auto input_frames = std::make_shared<std::vector<x::telem::Frame>>();
    auto now = x::telem::Timestamp::now();
    input_frames->push_back(stamped(io.input_ch, now, static_cast<uint8_t>(5)));

    auto mock_streamer = pipeline::testutil::simple_streamer_factory(
        {io.input_ch.key},
        input_frames
    );

    auto ctx = create_context(client);

    auto task = create_task(task_meta, ctx, task_cfg, mock_writer, mock_streamer);

    task->start("test_start");
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 1);
    ASSERT_EVENTUALLY_GE(mock_writer->writer_opens.load(std::memory_order_acquire), 1);
    ASSERT_EVENTUALLY_GE(mock_writer->writes->size(), 1);
    ASSERT_EVENTUALLY_GE(mock_writer->authority_changes->size(), 1);

    bool found_output = false;
    for (const auto &fr: mock_writer->writes->snapshot()) {
        if (fr.contains(io.output_ch.key)) {
            EXPECT_EQ(fr.at<uint8_t>(io.output_ch.key, 0), 10);
            found_output = true;
            break;
        }
    }
    EXPECT_TRUE(found_output);

    const auto &change = mock_writer->authority_changes->at(0);
    EXPECT_EQ(
        std::set(change.keys.begin(), change.keys.end()),
        (std::set{io.output_ch.key})
    );
    EXPECT_EQ(
        change.authorities,
        std::vector<x::control::Authority>(change.keys.size(), 100)
    );
}

/// @brief Arc tasks should open their writer with err_on_unauthorized = false so that
/// a lower-authority Arc program can coexist with a higher-authority writer and accept
/// authority handoff when the higher-authority writer releases control.
TEST(ArcTests, testWriterOpensWithErrOnUnauthorizedFalse) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());

    const auto
        io = create_io_channels(client, "eou_input", "eou_output", x::telem::FLOAT32_T);

    synnax::arc::AutomationArc arc_prog{{.name = make_unique_channel_name("eou_test")}};
    arc_prog.source = synnax::arc::TextSource{
        .text = ::arc::text::Text{
            .raw = "func calc() {val f32} f32 {\n"
                   "    return val * 2\n"
                   "}\n" +
                   io.input_ch.name + " -> calc() -> " + io.output_ch.name + "\n"
        }
    };
    ASSERT_NIL(create_automation(client, arc_prog));

    auto [task_meta, task_cfg] = configure_task(client, "arc_eou_test", arc_prog);

    auto mock_writer = std::make_shared<pipeline::testutil::WriterFactory>();

    auto input_frames = std::make_shared<std::vector<x::telem::Frame>>();
    auto now = x::telem::Timestamp::now();
    input_frames->push_back(stamped(io.input_ch, now, 5.0f));

    auto mock_streamer = pipeline::testutil::simple_streamer_factory(
        {io.input_ch.key},
        input_frames
    );

    auto ctx = create_context(client);

    auto task = create_task(task_meta, ctx, task_cfg, mock_writer, mock_streamer);

    task->start("test_start");
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    ASSERT_EVENTUALLY_GE(mock_writer->writer_opens.load(std::memory_order_acquire), 1);
    ASSERT_FALSE(mock_writer->last_config().err_on_unauthorized)
        << "Arc tasks must open writers with err_on_unauthorized = false to allow "
           "authority handoff between competing writers";

    ASSERT_EVENTUALLY_GE(mock_writer->writes->size(), 1);
}

TEST(ArcErrorHandling, WriterFailurePropagatesErrorStatus) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());

    const auto io = create_io_channels(
        client,
        "writer_fail_input",
        "writer_fail_output",
        x::telem::INT32_T
    );

    synnax::arc::AutomationArc arc_prog{
        {.name = make_unique_channel_name("writer_fail_test")}
    };
    arc_prog.source = synnax::arc::TextSource{
        .text = ::arc::text::Text{
            .raw = "func double() {val i32} i32 { return val * 2 }\n" +
                   io.input_ch.name + " -> double() -> " + io.output_ch.name + "\n"
        }
    };
    ASSERT_NIL(create_automation(client, arc_prog));

    auto [task_meta, task_cfg] = configure_task(
        client,
        "arc_writer_fail_test",
        arc_prog
    );

    // Configure mock writer factory to fail when opening the writer.
    // Writer open errors are propagated through stopped_with_err.
    auto mock_writer = std::make_shared<pipeline::testutil::WriterFactory>(
        std::make_shared<x::sync::List<x::telem::Frame>>(),
        std::vector<x::errors::Error>{x::errors::VALIDATION}
    );

    auto input_frames = std::make_shared<std::vector<x::telem::Frame>>();
    auto now = x::telem::Timestamp::now();
    input_frames->push_back(stamped(io.input_ch, now, static_cast<int32_t>(42)));

    auto mock_streamer = pipeline::testutil::simple_streamer_factory(
        {io.input_ch.key},
        input_frames
    );

    auto ctx = create_context(client);

    auto task = create_task(task_meta, ctx, task_cfg, mock_writer, mock_streamer);

    task->start("test_start");
    // stopped_with_err stops from the pipeline thread, which does not join it.
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 1);

    std::this_thread::sleep_for(std::chrono::milliseconds(500));

    const auto error_status = find_status_by_variant(
        ctx->snapshot(),
        synnax::status::VARIANT_ERROR
    );
    EXPECT_NE(error_status, nullptr)
        << "Writer failure should propagate error status via stopped_with_err";
    if (error_status != nullptr) { EXPECT_FALSE(error_status->details.running); }
}

TEST(ArcTests, testWriterOpensEagerlyBeforeFirstFrame) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());

    const auto io = create_io_channels(
        client,
        "eager_input",
        "eager_output",
        x::telem::FLOAT32_T
    );

    synnax::arc::AutomationArc arc_prog{
        {.name = make_unique_channel_name("eager_open_test")}
    };
    arc_prog.source = synnax::arc::TextSource{
        .text = ::arc::text::Text{
            .raw = "func calc() {val f32} f32 {\n"
                   "    return val * 2\n"
                   "}\n" +
                   io.input_ch.name + " -> calc() -> " + io.output_ch.name + "\n"
        }
    };
    ASSERT_NIL(create_automation(client, arc_prog));

    auto [task_meta, task_cfg] = configure_task(
        client,
        "arc_eager_open_test",
        arc_prog
    );

    auto mock_writer = std::make_shared<pipeline::testutil::WriterFactory>();

    auto empty_input_frames = std::make_shared<std::vector<x::telem::Frame>>();
    auto mock_streamer = pipeline::testutil::simple_streamer_factory(
        {io.input_ch.key},
        empty_input_frames
    );

    auto ctx = create_context(client);

    auto task = create_task(task_meta, ctx, task_cfg, mock_writer, mock_streamer);

    task->start("test_start");
    x::defer::defer stop([&] { task->stop("test_stop", true); });

    ASSERT_EVENTUALLY_GE(mock_writer->writer_opens.load(std::memory_order_acquire), 1);
    ASSERT_EQ(mock_writer->writes->size(), 0)
        << "Writer should open before any frames are produced";
}

/// @brief it should store an output stamped before the task started.
TEST(ArcTests, ForwardsStampFromBeforeStart) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());

    auto input_ch = synnax::channel::Channel{
        .name = make_unique_channel_name("early_input"),
        .data_type = x::telem::FLOAT32_T,
    };
    auto output_ch = synnax::channel::Channel{
        .name = make_unique_channel_name("early_output"),
        .data_type = x::telem::FLOAT32_T,
    };
    ASSERT_NIL(client->channels.create(input_ch));
    ASSERT_NIL(client->channels.create(output_ch));

    synnax::arc::AutomationArc arc_prog{
        {.name = make_unique_channel_name("early_stamp_test")}
    };
    arc_prog.source = synnax::arc::TextSource{
        .text = ::arc::text::Text{
            .raw = "func calc() {val f32} f32 {\n"
                   "    return val * 2\n"
                   "}\n" +
                   input_ch.name + " -> calc() -> " + output_ch.name + "\n"
        }
    };
    ASSERT_NIL(create_automation(client, arc_prog));

    auto rack = ASSERT_NIL_P(
        client->racks.create(make_unique_channel_name("arc_early_rack"))
    );
    synnax::task::Task task_meta{
        .rack = rack.key,
        .name = "arc_early_stamp_test",
        .type = "arc_runtime",
    };
    task_meta.config = nlohmann::json{{"arc_key", arc_prog.key.to_string()}};
    auto parser = x::json::Parser(task_meta.config);
    auto task_cfg = ASSERT_NIL_P(arc::TaskConfig::parse(client, parser));

    const auto early = x::telem::Timestamp::now() - x::telem::MINUTE;
    auto input_frames = std::make_shared<std::vector<x::telem::Frame>>();
    input_frames->push_back(stamped(input_ch, early, 5.0f));
    auto mock_streamer = pipeline::testutil::simple_streamer_factory(
        {input_ch.key},
        input_frames
    );

    auto streamer = ASSERT_NIL_P(client->telem.open_streamer(
        synnax::framer::StreamerConfig{.channels = {output_ch.key}}
    ));
    auto ctx = create_context(client);
    auto task = ASSERT_NIL_P(
        arc::Task::create(
            task_meta,
            ctx,
            task_cfg,
            test_keys(),
            std::make_shared<pipeline::SynnaxWriterFactory>(client),
            mock_streamer
        )
    );
    task->start("test_start");
    auto output_fr = ASSERT_NIL_P(streamer.read());
    ASSERT_NE(output_fr.times, nullptr);
    ASSERT_EQ(output_fr.times->size(), 1);
    EXPECT_EQ(output_fr.times->front().series.at<x::telem::Timestamp>(0), early);
    EXPECT_FLOAT_EQ(output_fr.at<float>(output_ch.key, 0), 10.0f);
    task->stop("test_stop", true);
    EXPECT_EQ(
        find_status_by_variant(ctx->snapshot(), synnax::status::VARIANT_ERROR),
        nullptr
    );
    ASSERT_NIL(streamer.close());
}

/// @brief opens writers on the Core, and keeps the config of the last open.
class RecordingWriterFactory final : public pipeline::WriterFactory {
    pipeline::SynnaxWriterFactory internal;
    std::mutex mu;
    synnax::framer::WriterConfig last;

public:
    /// @brief counts the opens that the Core accepted.
    std::atomic<size_t> opens{0};

    explicit RecordingWriterFactory(std::shared_ptr<synnax::Synnax> client):
        internal(std::move(client)) {}

    std::pair<std::unique_ptr<pipeline::Writer>, x::errors::Error> open_writer(
        const synnax::framer::WriterConfig &config,
        const std::shared_ptr<freighter::Canceler> &canceler
    ) override {
        {
            std::lock_guard lock(this->mu);
            this->last = config;
        }
        auto res = this->internal.open_writer(config, canceler);
        if (!res.second) this->opens.fetch_add(1);
        return res;
    }

    /// @returns the config of the last open.
    [[nodiscard]] synnax::framer::WriterConfig config() {
        std::lock_guard lock(this->mu);
        return this->last;
    }
};

/// @returns the samples of type T of ch that the Core stored in bounds.
template<typename T>
std::vector<T> stored_samples(
    const std::shared_ptr<synnax::Synnax> &client,
    const synnax::channel::Channel &ch,
    const x::telem::TimeRange &bounds
) {
    std::vector<T> samples;
    auto iter = ASSERT_NIL_P(
        client->telem.open_iterator({.channels = {ch.key}, .bounds = bounds})
    );
    auto ok = ASSERT_NIL_P(iter.seek_ge(bounds.start));
    while (ok) {
        ok = ASSERT_NIL_P(iter.next());
        for (size_t i = 0; i < iter.value.size(); i++) {
            const auto &series = iter.value.series->at(i);
            for (size_t j = 0; j < series.size(); j++)
                samples.push_back(series.at<T>(static_cast<int>(j)));
        }
    }
    EXPECT_NIL(iter.close());
    return samples;
}

/// @returns the time of each sample of ch that the Core stored in bounds.
std::vector<x::telem::Timestamp> stored_stamps(
    const std::shared_ptr<synnax::Synnax> &client,
    const synnax::channel::Channel &ch,
    const x::telem::TimeRange &bounds
) {
    std::vector<x::telem::Timestamp> stamps;
    auto iter = ASSERT_NIL_P(
        client->telem.open_iterator({.channels = {ch.key}, .bounds = bounds})
    );
    auto ok = ASSERT_NIL_P(iter.seek_ge(bounds.start));
    while (ok) {
        ok = ASSERT_NIL_P(iter.next());
        if (iter.value.times == nullptr) continue;
        for (const auto &time: *iter.value.times)
            for (const auto stamp: time.series.values<std::int64_t>())
                stamps.emplace_back(stamp);
    }
    EXPECT_NIL(iter.close());
    return stamps;
}

/// @brief it should go on with a warning when a second sensor commands the same
/// channel with an earlier time, and store the commands before and after it.
TEST(ArcErrorHandling, LateCommandOfASecondSensorSendsWarning) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto first = create_io_channels(
        client,
        "late_first",
        "late_valve",
        x::telem::FLOAT32_T
    );
    const auto second = create_io_channels(
        client,
        "late_second",
        "late_unused",
        x::telem::FLOAT32_T
    );
    synnax::arc::AutomationArc prog{{.name = make_unique_channel_name("late")}};
    prog.source = synnax::arc::TextSource{
        .text = ::arc::text::Text{
            .raw = "func pass() {val f32} f32 { return val }\n" + first.input_ch.name +
                   " -> pass() -> " + first.output_ch.name + "\n" +
                   second.input_ch.name + " -> pass() -> " + first.output_ch.name + "\n"
        }
    };
    ASSERT_NIL(create_automation(client, prog));
    const auto [meta, cfg] = configure_task(client, "arc_late_test", prog);
    const auto start = x::telem::Timestamp::now();
    const auto at = [&start](const int seconds) {
        return start + seconds * x::telem::SECOND;
    };
    auto frames = std::make_shared<std::vector<x::telem::Frame>>();
    frames->push_back(stamped(first.input_ch, at(2), 1.0f));
    frames->push_back(stamped(second.input_ch, at(1), 2.0f));
    frames->push_back(stamped(first.input_ch, at(3), 3.0f, x::telem::Alignment(1, 1)));
    auto ctx = create_context(client);
    auto task = create_task(
        meta,
        ctx,
        cfg,
        std::make_shared<bypass::pipeline::WriterFactory>(
            std::make_shared<pipeline::SynnaxWriterFactory>(client),
            std::make_shared<bypass::Bus>(),
            std::make_shared<control::States>(),
            0,
            [client](
                const std::vector<synnax::channel::Key> &keys,
                const std::shared_ptr<freighter::Canceler> &canceler
            ) { return client->channels.retrieve(keys, canceler); }
        ),
        pipeline::testutil::simple_streamer_factory({}, frames)
    );
    task->start("start");
    const auto warning = [&ctx] {
        for (const auto &s: ctx->snapshot())
            if (s.message == "Core left out samples") return s;
        return synnax::task::Status{};
    };
    EXPECT_EVENTUALLY_EQ(warning().message, "Core left out samples");
    const auto got = warning();
    EXPECT_EQ(got.variant, synnax::status::VARIANT_WARNING);
    EXPECT_TRUE(got.details.running);
    EXPECT_TRUE(got.description.contains(first.output_ch.name + " (1)."))
        << got.description;
    task->stop("stop", true);
    // A stopped task no longer says that its automation goes on.
    EXPECT_TRUE(std::ranges::any_of(ctx->snapshot(), [](const auto &s) {
        return s.message == "Stopped task" && !s.description.contains("left out");
    }));
    EXPECT_EQ(
        stored_samples<float>(client, first.output_ch, {start, at(10)}),
        (std::vector<float>{1, 3})
    );
}

/// @brief it should warn when the Core stores a command that is older than one from
/// another source and does not send it on, and send the next one.
TEST(ArcErrorHandling, OldCommandSendsWarning) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto
        io = create_io_channels(client, "old_sensor", "old_valve", x::telem::FLOAT32_T);
    // The Core counts a command from the future at its arrival, and its clock can be
    // behind that of the Driver on Windows.
    const auto click = x::telem::Timestamp::now() - x::telem::SECOND;
    auto person = ASSERT_NIL_P(client->telem.open_writer(timed_writer_config(
        {io.output_ch.key},
        click,
        make_unique_channel_name("person")
    )));
    x::telem::Frame command(io.output_ch.key, x::telem::Series(1.0f));
    command.emplace_time(0, x::telem::Series(click));
    ASSERT_NIL(person.write(command));
    ASSERT_NIL_P(person.commit());
    ASSERT_NIL(person.close());
    synnax::arc::AutomationArc prog{{.name = make_unique_channel_name("old")}};
    prog.source = synnax::arc::TextSource{
        .text = ::arc::text::Text{
            .raw = "func pass() {val f32} f32 { return val }\n" + io.input_ch.name +
                   " -> pass() -> " + io.output_ch.name + "\n"
        }
    };
    ASSERT_NIL(create_automation(client, prog));
    const auto [meta, cfg] = configure_task(client, "arc_old_test", prog);
    auto frames = std::make_shared<std::vector<x::telem::Frame>>();
    frames->push_back(stamped(io.input_ch, click - 2 * x::telem::SECOND, 2.0f));
    frames->push_back(stamped(
        io.input_ch,
        click + x::telem::MILLISECOND,
        3.0f,
        x::telem::Alignment(1, 1)
    ));
    auto ctx = create_context(client);
    auto task = create_task(
        meta,
        ctx,
        cfg,
        std::make_shared<bypass::pipeline::WriterFactory>(
            std::make_shared<pipeline::SynnaxWriterFactory>(client),
            std::make_shared<bypass::Bus>(),
            std::make_shared<control::States>(),
            0,
            [client](
                const std::vector<synnax::channel::Key> &keys,
                const std::shared_ptr<freighter::Canceler> &canceler
            ) { return client->channels.retrieve(keys, canceler); }
        ),
        pipeline::testutil::simple_streamer_factory({}, frames)
    );
    task->start("start");
    const auto warning = [&ctx] {
        for (const auto &s: ctx->snapshot())
            if (s.message == "Old commands stored, not sent on") return s;
        return synnax::task::Status{};
    };
    EXPECT_EVENTUALLY_EQ(warning().message, "Old commands stored, not sent on");
    const auto got = warning();
    EXPECT_EQ(got.variant, synnax::status::VARIANT_WARNING);
    EXPECT_TRUE(got.details.running);
    EXPECT_TRUE(got.description.contains(io.output_ch.name + " (1)."))
        << got.description;
    EXPECT_TRUE(got.description.contains(", 2s before the other command"))
        << got.description;
    task->stop("stop", true);
    EXPECT_EQ(
        stored_samples<float>(
            client,
            io.output_ch,
            {click - 10 * x::telem::SECOND, click + 10 * x::telem::SECOND}
        ),
        (std::vector<float>{2, 1, 3})
    );
}

/// @brief it should open the writer of a program with each of its stored outputs in a
/// time group of its own, and store a cycle that writes only one of the two outputs,
/// for each of them.
TEST(ArcTimeGroups, StoresTwoOutputsWrittenApart) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto first = create_io_channels(
        client,
        "tg_first_in",
        "tg_first_out",
        x::telem::FLOAT32_T
    );
    auto feed = synnax::channel::Channel{
        .name = make_unique_channel_name("tg_apart_in"),
        .data_type = x::telem::FLOAT32_T,
    };
    ASSERT_NIL(client->channels.create(feed));
    auto apart = synnax::channel::Channel{
        .name = make_unique_channel_name("tg_apart_out"),
        .data_type = x::telem::FLOAT32_T,
    };
    ASSERT_NIL(client->channels.create(apart));

    synnax::arc::AutomationArc arc_prog{
        {.name = make_unique_channel_name("time_groups_test")}
    };
    arc_prog.source = synnax::arc::TextSource{
        .text = ::arc::text::Text{
            .raw = "func pass() {val f32} f32 { return val }\n" + first.input_ch.name +
                   " -> pass() -> " + first.output_ch.name + "\n" + feed.name +
                   " -> pass() -> " + apart.name + "\n"
        }
    };
    ASSERT_NIL(create_automation(client, arc_prog));
    auto [task_meta, task_cfg] = configure_task(
        client,
        "arc_time_groups_test",
        arc_prog
    );

    const auto now = x::telem::Timestamp::now();
    const auto first_stamp = now - 2 * x::telem::MINUTE;
    const auto apart_stamp = now - x::telem::MINUTE;
    // Each input frame is one cycle, so each cycle writes one of the two outputs.
    auto input_frames = std::make_shared<std::vector<x::telem::Frame>>();
    input_frames->push_back(stamped(first.input_ch, first_stamp, 5.0f));
    input_frames->push_back(stamped(feed, apart_stamp, 7.0f));
    auto streamer = pipeline::testutil::simple_streamer_factory(
        {first.input_ch.key, feed.key},
        input_frames
    );
    auto writers = std::make_shared<RecordingWriterFactory>(client);
    auto ctx = create_context(client);
    auto task = create_task(task_meta, ctx, task_cfg, writers, streamer);

    task->start("test_start");
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    ASSERT_EVENTUALLY_GE(writers->opens.load(), 1);
    const auto config = writers->config();
    EXPECT_EQ(
        std::set(config.time_groups.begin(), config.time_groups.end()),
        (std::set<std::vector<synnax::channel::Key>>{
            {first.output_ch.key},
            {apart.key},
        })
    );
    EXPECT_EQ(
        std::set(config.channels.begin(), config.channels.end()),
        (std::set{first.output_ch.key, apart.key})
    );

    const x::telem::TimeRange bounds(now - x::telem::HOUR, now + x::telem::HOUR);
    ASSERT_EVENTUALLY_EQ(
        stored_samples<float>(client, first.output_ch, bounds).size(),
        1
    );
    EXPECT_EQ(
        stored_samples<float>(client, first.output_ch, bounds),
        std::vector{5.0f}
    );
    EXPECT_EQ(stored_stamps(client, first.output_ch, bounds), std::vector{first_stamp});
    ASSERT_EVENTUALLY_EQ(stored_samples<float>(client, apart, bounds).size(), 1);
    EXPECT_EQ(stored_samples<float>(client, apart, bounds), std::vector{7.0f});
    EXPECT_EQ(stored_stamps(client, apart, bounds), std::vector{apart_stamp});
    EXPECT_EQ(
        find_status_by_variant(ctx->snapshot(), synnax::status::VARIANT_ERROR),
        nullptr
    );
}

/// @brief it should start an Arc that writes a calculated channel of timestamps, as
/// v0.62 did, and stream live the stamps that it writes.
TEST(ArcTests, StreamsTheStampsWrittenToACalculatedChannel) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto create_virtual = [&](const std::string &name,
                                    const x::telem::DataType &data_type) {
        return ASSERT_NIL_P(
            client->channels.create(make_unique_channel_name(name), data_type, true)
        );
    };
    const auto base = create_virtual("written_base", x::telem::TIMESTAMP_T);
    const auto feed = create_virtual("written_feed", x::telem::TIMESTAMP_T);
    const auto value_time = ASSERT_NIL_P(create_calculated_channel(
        *client,
        make_unique_channel_name("written_time"),
        "return " + base.name
    ));
    synnax::arc::AutomationArc arc_prog{
        {.name = make_unique_channel_name("written_time_test")}
    };
    arc_prog.source = synnax::arc::TextSource{
        .text = ::arc::text::Text{.raw = feed.name + " -> " + value_time.name + "\n"}
    };
    ASSERT_NIL(create_automation(client, arc_prog));
    auto [task_meta, task_cfg] = configure_task(
        client,
        "arc_written_time_test",
        arc_prog
    );

    x::sync::List<std::int64_t> streamed;
    auto live = ASSERT_NIL_P(client->telem.open_streamer(
        synnax::framer::StreamerConfig{.channels = {value_time.key}}
    ));
    std::thread reader([&] {
        while (true) {
            const auto [fr, err] = live.read();
            if (err) return;
            for (const auto &[key, series]: fr)
                if (key == value_time.key)
                    for (const auto stamp: series.values<std::int64_t>())
                        streamed.push_back(stamp);
        }
    });
    x::defer::defer stop_reader([&] {
        live.close_send();
        reader.join();
        EXPECT_NIL(live.close());
    });

    const auto now = x::telem::Timestamp::now();
    const std::vector<std::int64_t> stamps{
        now.nanoseconds(),
        (now + x::telem::MILLISECOND).nanoseconds(),
    };
    auto input_frames = std::make_shared<std::vector<x::telem::Frame>>();
    for (std::uint32_t i = 0; i < stamps.size(); i++) {
        x::telem::Series series{x::telem::Timestamp(stamps[i])};
        series.alignment = x::telem::Alignment(1, i);
        input_frames->emplace_back(feed.key, std::move(series));
    }
    auto writers = std::make_shared<RecordingWriterFactory>(client);
    auto ctx = create_context(client);
    auto task = create_task(
        task_meta,
        ctx,
        task_cfg,
        writers,
        pipeline::testutil::simple_streamer_factory({feed.key}, input_frames)
    );
    task->start("test_start");
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    ASSERT_EVENTUALLY_GE(writers->opens.load(), 1);
    ASSERT_EVENTUALLY_GE(streamed.size(), stamps.size());
    EXPECT_TRUE(std::ranges::equal(streamed.snapshot(), stamps));
    EXPECT_EQ(
        find_status_by_variant(ctx->snapshot(), synnax::status::VARIANT_ERROR),
        nullptr
    );
}

TEST(ArcTests, testReadOnlyNoWriteChannels) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());

    auto start_cmd_name = make_unique_channel_name("start_monitor_cmd");
    auto start_cmd_ch = synnax::channel::Channel{
        .name = start_cmd_name,
        .data_type = x::telem::UINT8_T,
        .is_virtual = true,
    };
    ASSERT_NIL(client->channels.create(start_cmd_ch));

    auto input_name = make_unique_channel_name("tstill");
    auto input_ch = synnax::channel::Channel{
        .name = input_name,
        .data_type = x::telem::FLOAT32_T
    };
    ASSERT_NIL(client->channels.create(input_ch));

    synnax::arc::AutomationArc arc_prog{
        {.name = make_unique_channel_name("read_only_test")}
    };
    arc_prog.source = synnax::arc::TextSource{
        .text = ::arc::text::Text{
            .raw = "import status\n\n" + start_cmd_name +
                   " => main()\n"
                   "sequence main() {\n"
                   "    stage on {\n"
                   "        " +
                   input_name +
                   " > 305 => status.set(\n"
                   "            key_or_name = \"tstill_status\",\n"
                   "            message = \"TStill too warm\",\n"
                   "            variant = \"error\"\n"
                   "        )\n"
                   "        " +
                   input_name +
                   " < 305 => status.set(\n"
                   "            key_or_name = \"tstill_status\",\n"
                   "            message = \"TStill nominal\",\n"
                   "            variant = \"success\"\n"
                   "        )\n"
                   "    }\n"
                   "}\n"
        }
    };
    ASSERT_NIL(create_automation(client, arc_prog));

    auto [task_meta, task_cfg] = configure_task(client, "arc_read_only_test", arc_prog);

    auto mock_writer = std::make_shared<pipeline::testutil::WriterFactory>();

    auto input_frames = std::make_shared<std::vector<x::telem::Frame>>();
    auto now = x::telem::Timestamp::now();
    input_frames->push_back(stamped(input_ch, now, 305.0f));

    auto mock_streamer = pipeline::testutil::simple_streamer_factory(
        {input_ch.key},
        input_frames
    );

    auto ctx = create_context(client);

    auto task = create_task(task_meta, ctx, task_cfg, mock_writer, mock_streamer);

    task->start("test_start");
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 1);

    EXPECT_EQ(mock_writer->writer_opens.load(std::memory_order_acquire), 0)
        << "Writer should not open when there are no write channels";
}

/// @brief it should open the writer of a program that writes a stored output and reads
/// it back.
TEST(ArcTimeGroups, OpensTheWriterOfAProgramThatReadsItsOutput) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto feed = create_stored(client, "tg_loop_in", x::telem::FLOAT32_T);
    const auto cmd = create_stored(client, "tg_loop_cmd", x::telem::FLOAT32_T);
    const auto echo = create_stored(client, "tg_loop_echo", x::telem::FLOAT32_T);

    synnax::arc::AutomationArc arc_prog{
        {.name = make_unique_channel_name("time_groups_loop_test")}
    };
    arc_prog.source = synnax::arc::TextSource{
        .text = ::arc::text::Text{
            .raw = "func pass() {val f32} f32 { return val }\n" + feed.name +
                   " -> pass() -> " + cmd.name + "\n" + cmd.name + " -> pass() -> " +
                   echo.name + "\n"
        }
    };
    ASSERT_NIL(create_automation(client, arc_prog));
    auto [task_meta, task_cfg] = configure_task(
        client,
        "arc_time_groups_loop_test",
        arc_prog
    );

    const auto now = x::telem::Timestamp::now();
    auto input_frames = std::make_shared<std::vector<x::telem::Frame>>();
    input_frames->push_back(stamped(feed, now - x::telem::MINUTE, 7.0f));
    auto streamer = pipeline::testutil::simple_streamer_factory(
        {feed.key, cmd.key},
        input_frames
    );
    auto writers = std::make_shared<RecordingWriterFactory>(client);
    auto ctx = create_context(client);
    auto task = create_task(task_meta, ctx, task_cfg, writers, streamer);

    task->start("test_start");
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    ASSERT_EVENTUALLY_GE(writers->opens.load(), 1);
    EXPECT_EQ(
        writers->config().time_groups,
        (std::vector<std::vector<synnax::channel::Key>>{{cmd.key}, {echo.key}})
    );
    const x::telem::TimeRange bounds(now - x::telem::HOUR, now + x::telem::HOUR);
    ASSERT_EVENTUALLY_EQ(stored_samples<float>(client, cmd, bounds).size(), 1);
    EXPECT_EQ(stored_samples<float>(client, cmd, bounds), std::vector{7.0f});
    EXPECT_EQ(
        find_status_by_variant(ctx->snapshot(), synnax::status::VARIANT_ERROR),
        nullptr
    );
}

TEST(ArcTests, testWriteOnlyNoReadChannels) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());

    auto output_name = make_unique_channel_name("valve_cmd");

    auto output_ch = synnax::channel::Channel{
        .name = output_name,
        .data_type = x::telem::INT64_T
    };
    ASSERT_NIL(client->channels.create(output_ch));

    synnax::arc::AutomationArc arc_prog{
        {.name = make_unique_channel_name("write_only_test")}
    };
    arc_prog.source = synnax::arc::TextSource{
        .text = ::arc::text::Text{
            .raw = "func write_valve() {\n"
                   "    " +
                   output_name +
                   " = 1\n"
                   "}\n"
                   "interval(period=100ms) -> write_valve()\n"
        }
    };
    ASSERT_NIL(create_automation(client, arc_prog));

    auto [task_meta, task_cfg] = configure_task(
        client,
        "arc_write_only_test",
        arc_prog
    );

    auto mock_writer = std::make_shared<pipeline::testutil::WriterFactory>();
    auto empty_frames = std::make_shared<std::vector<x::telem::Frame>>();
    auto mock_streamer = pipeline::testutil::simple_streamer_factory({}, empty_frames);

    auto ctx = create_context(client);

    auto task = create_task(task_meta, ctx, task_cfg, mock_writer, mock_streamer);

    task->start("test_start");
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    ASSERT_EVENTUALLY_GE(ctx->snapshot().size(), 1);

    ASSERT_EVENTUALLY_GE(mock_writer->writer_opens.load(std::memory_order_acquire), 1);
    ASSERT_EVENTUALLY_GE(mock_writer->writes->size(), 1);
}

/// @brief it should run the first cycle after the command streamer opens, so that the
/// program reads its own first write.
TEST(ArcTests, ReadsItsOwnFirstWrite) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());

    auto first = synnax::channel::Channel{
        .name = make_unique_channel_name("own_write_first"),
        .data_type = x::telem::UINT8_T,
        .is_virtual = true,
    };
    ASSERT_NIL(client->channels.create(first));
    auto second = synnax::channel::Channel{
        .name = make_unique_channel_name("own_write_second"),
        .data_type = x::telem::UINT8_T,
        .is_virtual = true,
    };
    ASSERT_NIL(client->channels.create(second));

    synnax::arc::AutomationArc arc_prog{
        {.name = make_unique_channel_name("own_write_test")}
    };
    arc_prog.source = synnax::arc::TextSource{
        .text = ::arc::text::Text{
            .raw = "1 -> " + first.name + "\n" + first.name + " -> " + second.name +
                   "\n"
        }
    };
    ASSERT_NIL(create_automation(client, arc_prog));

    auto [task_meta, task_cfg] = configure_task(client, "arc_own_write_test", arc_prog);

    auto mock_writer = std::make_shared<pipeline::testutil::WriterFactory>();
    auto mock_streamer = pipeline::testutil::simple_streamer_factory(
        {first.key},
        std::make_shared<std::vector<x::telem::Frame>>()
    );
    std::promise<void> open;
    mock_streamer->open_gate = open.get_future().share();

    auto bus = std::make_shared<bypass::Bus>();
    auto ctx = create_context(client);

    auto task = ASSERT_NIL_P(
        arc::Task::create(
            task_meta,
            ctx,
            task_cfg,
            test_keys(),
            std::make_shared<bypass::pipeline::WriterFactory>(
                mock_writer,
                bus,
                std::make_shared<control::States>(),
                0,
                [client](
                    const std::vector<synnax::channel::Key> &keys,
                    const std::shared_ptr<freighter::Canceler> &canceler
                ) { return client->channels.retrieve(keys, canceler); }
            ),
            std::make_shared<bypass::pipeline::StreamerFactory>(
                mock_streamer,
                bus,
                x::control::WriterSubject{},
                x::breaker::default_config("arc_test")
            )
        )
    );

    task->start("test_start");
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    std::this_thread::sleep_for(std::chrono::milliseconds(50));
    EXPECT_EQ(mock_writer->writes->size(), 0);
    open.set_value();
    ASSERT_EVENTUALLY_TRUE(
        std::ranges::any_of(mock_writer->writes->snapshot(), [&](const auto &fr) {
            return fr.contains(second.key);
        })
    );
}

/// @brief the state of a pipeline thread that a HeldFailure holds in its catch block.
struct Hold {
    std::atomic<bool> entered{false};
    std::atomic<bool> released{false};
};

/// @brief a failure that holds the thread that caught it until its Hold is released.
class HeldFailure final : public std::runtime_error {
    std::shared_ptr<Hold> hold;

public:
    explicit HeldFailure(std::shared_ptr<Hold> hold):
        std::runtime_error("held failure"), hold(std::move(hold)) {}

    ~HeldFailure() override {
        if (this->hold == nullptr || this->hold->entered.exchange(true)) return;
        this->hold->released.wait(false);
    }
};

/// @brief a streamer factory whose open throws a HeldFailure.
class HeldFailureFactory final : public pipeline::StreamerFactory {
    std::shared_ptr<Hold> hold;

public:
    explicit HeldFailureFactory(std::shared_ptr<Hold> hold): hold(std::move(hold)) {}

    std::pair<std::unique_ptr<pipeline::Streamer>, x::errors::Error> open_streamer(
        synnax::framer::StreamerConfig,
        const std::shared_ptr<freighter::Canceler> &
    ) override {
        throw HeldFailure(this->hold);
    }
};

/// @brief it should answer a start that arrives while the pipeline of a failed start is
/// still on its way out.
TEST(ArcTests, AnswersStartWhileFailedStartExits) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());

    auto input = synnax::channel::Channel{
        .name = make_unique_channel_name("failed_start_input"),
        .data_type = x::telem::UINT8_T,
        .is_virtual = true,
    };
    ASSERT_NIL(client->channels.create(input));
    auto output = synnax::channel::Channel{
        .name = make_unique_channel_name("failed_start_output"),
        .data_type = x::telem::UINT8_T,
        .is_virtual = true,
    };
    ASSERT_NIL(client->channels.create(output));

    synnax::arc::AutomationArc arc_prog{
        {.name = make_unique_channel_name("failed_start_test")}
    };
    arc_prog.source = synnax::arc::TextSource{
        .text = ::arc::text::Text{.raw = input.name + " -> " + output.name + "\n"}
    };
    ASSERT_NIL(create_automation(client, arc_prog));

    auto [task_meta, task_cfg] = configure_task(
        client,
        "arc_failed_start_test",
        arc_prog
    );

    auto hold = std::make_shared<Hold>();
    auto ctx = create_context(client);
    auto task = ASSERT_NIL_P(
        arc::Task::create(
            task_meta,
            ctx,
            task_cfg,
            test_keys(),
            std::make_shared<pipeline::testutil::WriterFactory>(),
            std::make_shared<HeldFailureFactory>(hold)
        )
    );
    // The release comes first, because the stop joins the held thread.
    x::defer::defer cleanup([&] {
        hold->released.store(true);
        hold->released.notify_all();
        task->stop("test_stop", true);
    });

    task->start("failed_start");
    ASSERT_EVENTUALLY_TRUE(hold->entered.load());
    task->start("next_start");
    ASSERT_EVENTUALLY_TRUE(std::ranges::any_of(ctx->snapshot(), [](const auto &s) {
        return s.details.cmd == "next_start" && !s.details.running;
    }));
}

/// @brief a writer factory whose opens wait until a release, or until a stop cancels
/// them.
class HeldWriterFactory final : public pipeline::WriterFactory {
    std::shared_ptr<pipeline::testutil::WriterFactory> internal;
    std::mutex mu;
    std::condition_variable cv;
    bool released = false;

public:
    /// @brief the number of opens that began.
    std::atomic<size_t> entered{0};
    /// @brief what an open that a stop cancels returns.
    x::errors::Error cancel_err = x::errors::CANCELLED;

    explicit HeldWriterFactory(
        std::shared_ptr<pipeline::testutil::WriterFactory> internal
    ):
        internal(std::move(internal)) {}

    void release() {
        {
            std::lock_guard lock(this->mu);
            this->released = true;
        }
        this->cv.notify_all();
    }

    std::pair<std::unique_ptr<pipeline::Writer>, x::errors::Error> open_writer(
        const synnax::framer::WriterConfig &config,
        const std::shared_ptr<freighter::Canceler> &canceler
    ) override {
        std::atomic cancelled = false;
        {
            const auto hold = canceler->hold([this, &cancelled] {
                {
                    std::lock_guard lock(this->mu);
                    cancelled = true;
                }
                this->cv.notify_all();
            });
            if (!hold) return {nullptr, x::errors::CANCELLED};
            this->entered++;
            std::unique_lock lock(this->mu);
            this->cv.wait(lock, [&] { return this->released || cancelled; });
        }
        if (cancelled) return {nullptr, this->cancel_err};
        return this->internal->open_writer(config, canceler);
    }
};

/// @brief runs Arc tasks whose writer opens when the spec says so. The parameter is
/// true for a program that reads a channel.
class ArcWriterOpen : public ::testing::TestWithParam<bool> {
protected:
    std::shared_ptr<synnax::Synnax> client = std::make_shared<synnax::Synnax>(
        new_test_client()
    );
    std::shared_ptr<task::MockContext> ctx = create_context(this->client);
    std::shared_ptr<pipeline::testutil::WriterFactory>
        writer = std::make_shared<pipeline::testutil::WriterFactory>();
    std::shared_ptr<HeldWriterFactory> held = std::make_shared<HeldWriterFactory>(
        this->writer
    );
    /// @brief the frames that the command streamer delivers.
    std::shared_ptr<std::vector<x::telem::Frame>>
        frames = std::make_shared<std::vector<x::telem::Frame>>();
    synnax::channel::Channel in;
    /// @brief the channel that gets each value of in, for a program that reads it.
    synnax::channel::Channel echo;
    std::unique_ptr<arc::Task> task;

    void SetUp() override {
        const auto create = [this](const std::string &name) {
            return ASSERT_NIL_P(this->client->channels.create(
                make_unique_channel_name(name),
                x::telem::UINT8_T,
                true
            ));
        };
        this->in = create("writer_open_in");
        this->echo = create("writer_open_echo");
        const auto out = create("writer_open_out");
        std::string raw = "1 -> " + out.name + "\n";
        if (GetParam()) raw += this->in.name + " -> " + this->echo.name + "\n";
        synnax::arc::AutomationArc prog{
            {.name = make_unique_channel_name("writer_open_test")}
        };
        prog.source = synnax::arc::TextSource{.text = ::arc::text::Text{.raw = raw}};
        ASSERT_NIL(create_automation(this->client, prog));
        const auto [meta, cfg] = configure_task(this->client, "arc_writer_open", prog);
        this->task = create_task(
            meta,
            this->ctx,
            cfg,
            this->held,
            pipeline::testutil::simple_streamer_factory({this->in.key}, this->frames)
        );
    }

    void TearDown() override {
        if (this->task != nullptr) this->task->stop("teardown", true);
    }

    /// @brief sends a command to the task, as the task manager does.
    void exec(const std::string &type, const std::string &key) const {
        synnax::task::Command cmd{.type = type, .key = key};
        x::breaker::Breaker breaker;
        this->task->exec(cmd, breaker);
    }

    /// @returns the statuses that answer the command with key.
    [[nodiscard]] std::vector<synnax::task::Status>
    answers(const std::string &key) const {
        std::vector<synnax::task::Status> found;
        for (const auto &s: this->ctx->snapshot())
            if (s.details.cmd == key) found.push_back(s);
        return found;
    }

    /// @returns true if any status shows a running task.
    [[nodiscard]] bool ran() const {
        return std::ranges::any_of(this->ctx->snapshot(), [](const auto &s) {
            return s.details.running;
        });
    }
};

/// @brief it should run the program and answer each start once, after the writer opens.
TEST_P(ArcWriterOpen, StartsAfterTheWriterOpens) {
    this->exec("start", "first");
    ASSERT_EVENTUALLY_EQ(this->held->entered.load(), 1);
    this->exec("start", "second");
    const auto released = x::telem::Timestamp::now();
    this->held->release();
    ASSERT_EVENTUALLY_GE(this->writer->writes->size(), 1);
    for (const std::string key: {"first", "second"}) {
        ASSERT_EVENTUALLY_EQ(this->answers(key).size(), 1);
        const auto answer = this->answers(key).front();
        EXPECT_TRUE(answer.details.running);
        EXPECT_EQ(answer.message, "Started task");
        EXPECT_GE(answer.time, released);
    }
}

/// @brief it should answer a start as not running, and never run the program, when a
/// stop comes while the writer opens.
TEST_P(ArcWriterOpen, StopsWhileTheWriterOpens) {
    this->exec("start", "start");
    ASSERT_EVENTUALLY_EQ(this->held->entered.load(), 1);
    this->exec("stop", "stop");
    ASSERT_EQ(this->answers("start").size(), 1);
    EXPECT_FALSE(this->answers("start").front().details.running);
    ASSERT_EQ(this->answers("stop").size(), 1);
    EXPECT_FALSE(this->ran());
    EXPECT_EQ(this->writer->writes->size(), 0);

    this->held->release();
    this->exec("start", "again");
    ASSERT_EVENTUALLY_EQ(this->answers("again").size(), 1);
    EXPECT_TRUE(this->answers("again").front().details.running);
    ASSERT_EVENTUALLY_GE(this->writer->writes->size(), 1);
}

/// @brief it should end the wait for the writer when the task is configured again.
TEST_P(ArcWriterOpen, ReconfiguresWhileTheWriterOpens) {
    this->exec("start", "start");
    ASSERT_EVENTUALLY_EQ(this->held->entered.load(), 1);
    this->task->stop(true);
    this->task.reset();
    EXPECT_FALSE(this->ran());
    ASSERT_EQ(this->answers("start").size(), 1);
}

/// @brief it should answer each start with the error of a writer that the Core refuses,
/// and never run the program. The next start runs it.
TEST_P(ArcWriterOpen, AnswersWithAPermanentOpenError) {
    this->writer->open_errors = {x::errors::Error(x::errors::VALIDATION, "refused")};
    this->exec("start", "first");
    ASSERT_EVENTUALLY_EQ(this->held->entered.load(), 1);
    this->exec("start", "second");
    this->held->release();
    for (const std::string key: {"first", "second"}) {
        ASSERT_EVENTUALLY_EQ(this->answers(key).size(), 1);
        const auto answer = this->answers(key).front();
        EXPECT_EQ(answer.variant, synnax::status::VARIANT_ERROR);
        EXPECT_FALSE(answer.details.running);
        EXPECT_EQ(answer.message, "Failed to start task");
        EXPECT_EQ(answer.description, "refused");
    }
    EXPECT_FALSE(this->ran());

    this->exec("start", "again");
    ASSERT_EVENTUALLY_EQ(this->answers("again").size(), 1);
    EXPECT_TRUE(this->answers("again").front().details.running);
    ASSERT_EVENTUALLY_GE(this->writer->writes->size(), 1);
}

/// @brief it should answer each command once when the open fails as a stop ends it, so
/// that the pipeline thread and the stop halt the task at once.
TEST_P(ArcWriterOpen, StopsAsTheOpenFails) {
    // Only the halt of the stop cancels the open. It then joins the pipeline thread, so
    // the halt for this error always runs inside it.
    this->held->cancel_err = x::errors::Error(x::errors::VALIDATION, "refused");
    this->exec("start", "start");
    ASSERT_EVENTUALLY_EQ(this->held->entered.load(), 1);
    this->exec("stop", "stop");
    ASSERT_EQ(this->answers("start").size(), 1);
    EXPECT_EQ(this->answers("start").front().description, "refused");
    ASSERT_EQ(this->answers("stop").size(), 1);
    EXPECT_FALSE(this->ran());

    this->held->release();
    this->exec("start", "again");
    ASSERT_EVENTUALLY_EQ(this->answers("again").size(), 1);
    EXPECT_TRUE(this->answers("again").front().details.running);
}

/// @brief it should run the program when the Core is unreachable at the start.
TEST_P(ArcWriterOpen, StartsWhileTheCoreIsUnreachable) {
    this->writer->open_errors = std::vector(10000, freighter::UNREACHABLE);
    this->held->release();
    this->exec("start", "start");
    ASSERT_EVENTUALLY_EQ(this->answers("start").size(), 1);
    EXPECT_TRUE(this->answers("start").front().details.running);
    this->exec("stop", "stop");
    ASSERT_EQ(this->answers("stop").size(), 1);
    EXPECT_FALSE(this->answers("stop").front().details.running);
}

/// @brief it should answer a start once when the writer opens again after an outage.
TEST_P(ArcWriterOpen, AnswersOnceWhenTheWriterReopens) {
    this->writer->open_errors = {freighter::UNREACHABLE};
    this->held->release();
    this->exec("start", "start");
    // The task writes only through the second open.
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        !this->writer->writes->empty(),
        std::chrono::seconds(10),
        std::chrono::milliseconds(10)
    );
    ASSERT_EVENTUALLY_EQ(this->answers("start").size(), 1);
    this->exec("stop", "stop");
    EXPECT_EQ(this->answers("start").size(), 1);
    EXPECT_FALSE(this->ctx->snapshot().back().details.running);
}

/// @brief runs only the program that reads a channel.
class ArcWriterOpenInput : public ArcWriterOpen {};

/// @brief it should give the program the input that arrives while the writer opens.
TEST_P(ArcWriterOpenInput, KeepsInputUntilTheProgramRuns) {
    this->frames->emplace_back(this->in.key, x::telem::Series(std::uint8_t(7)));
    this->exec("start", "start");
    ASSERT_EVENTUALLY_EQ(this->held->entered.load(), 1);
    this->held->release();
    ASSERT_EVENTUALLY_TRUE(
        std::ranges::any_of(this->writer->writes->snapshot(), [this](const auto &fr) {
            return fr.contains(this->echo.key) &&
                   fr.template at<std::uint8_t>(this->echo.key, 0) == 7;
        })
    );
}

INSTANTIATE_TEST_SUITE_P(Programs, ArcWriterOpenInput, ::testing::Values(true));

INSTANTIATE_TEST_SUITE_P(
    Programs,
    ArcWriterOpen,
    ::testing::Bool(),
    [](const auto &info) { return info.param ? "Reads" : "WritesOnly"; }
);

/// @brief it should write the error of a boot configure that fails, so a status that
/// the Core wrote while the Driver was down does not stay.
TEST(ArcFactory, BootConfigureErrorWritesStatus) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto ctx = create_context(client);
    synnax::task::Task task{.name = "arc_missing", .type = TASK_TYPE};
    task.config = nlohmann::json{{"arc_key", x::uuid::create().to_string()}};
    Factory factory(nullptr, test_keys());
    x::breaker::Breaker cancel;
    auto [tsk, handled] = factory.configure_task(ctx, task, task::NO_COMMAND, cancel);
    EXPECT_TRUE(handled);
    EXPECT_EQ(tsk, nullptr);
    const auto statuses = ctx->snapshot();
    ASSERT_EQ(statuses.size(), 1);
    EXPECT_EQ(statuses[0].variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(statuses[0].message, "Failed to configure task");
    EXPECT_FALSE(statuses[0].details.running);
}

/// @brief it should write an error status that names the channel for a flow over a
/// bytes channel, which the Core does not compile.
TEST(ArcFactory, BytesFlowWritesAnErrorStatus) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    auto in = synnax::channel::Channel{
        .name = make_unique_channel_name("bytes_flow_in"),
        .data_type = x::telem::BYTES_T,
        .is_virtual = true,
    };
    ASSERT_NIL(client->channels.create(in));
    auto out = synnax::channel::Channel{
        .name = make_unique_channel_name("bytes_flow_out"),
        .data_type = x::telem::BYTES_T,
        .is_virtual = true,
    };
    ASSERT_NIL(client->channels.create(out));
    synnax::arc::AutomationArc arc_prog{
        {.name = make_unique_channel_name("bytes_flow")}
    };
    arc_prog.source = synnax::arc::TextSource{
        .text = ::arc::text::Text{.raw = in.name + " -> " + out.name}
    };
    ASSERT_NIL(create_automation(client, arc_prog));
    const auto ctx = std::make_shared<driver::task::MockContext>(client);
    synnax::task::Task task{.name = "arc_bytes_flow", .type = TASK_TYPE};
    task.config = nlohmann::json{{"arc_key", arc_prog.key.to_string()}};
    Factory factory(nullptr, test_keys());
    x::breaker::Breaker cancel;
    auto [tsk, handled] = factory.configure_task(ctx, task, task::NO_COMMAND, cancel);
    EXPECT_TRUE(handled);
    EXPECT_EQ(tsk, nullptr);
    const auto statuses = ctx->snapshot();
    ASSERT_EQ(statuses.size(), 1);
    EXPECT_EQ(statuses[0].variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(statuses[0].message, "Failed to configure task");
    const auto &description = statuses[0].description;
    EXPECT_NE(description.find("E5016"), std::string::npos) << description;
    EXPECT_NE(description.find("'" + in.name + "'"), std::string::npos) << description;
    EXPECT_FALSE(statuses[0].details.running);
}

namespace scope_status {
/// @brief replaces every from in s with to.
std::string replace(std::string s, const std::string &from, const std::string &to) {
    for (auto at = s.find(from); at != std::string::npos; at = s.find(from, at))
        s.replace(at, from.size(), to);
    return s;
}

/// @brief an Arc task that runs, and the context that holds its statuses.
struct Run {
    std::shared_ptr<driver::task::MockContext> ctx;
    std::shared_ptr<driver::pipeline::testutil::WriterFactory> writer;
    synnax::channel::Key out = 0;
    std::unique_ptr<arc::Task> task;

    Run() = default;
    Run(Run &&) = default;
    Run(const Run &) = delete;
    Run &operator=(const Run &) = delete;
    ~Run() {
        if (this->task != nullptr) this->task->stop("stop", true);
    }
};

/// @brief runs source, in which %start%, %pt%, and %out% name a start command, a
/// pressure, and an output channel, through an Arc task. The task gets a start command,
/// then each pressure in order.
Run run(const std::string &source, const std::vector<float> &pressures) {
    auto client = std::make_shared<synnax::Synnax>(new_test_client());
    auto start = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("scope_start"),
        x::telem::UINT8_T,
        true
    ));
    auto pt = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("scope_pt"),
        x::telem::FLOAT32_T,
        true
    ));
    auto out = ASSERT_NIL_P(client->channels.create(
        make_unique_channel_name("scope_out"),
        x::telem::UINT8_T,
        true
    ));
    const auto raw = replace(
        replace(replace(source, "%start%", start.name), "%pt%", pt.name),
        "%out%",
        out.name
    );
    synnax::arc::AutomationArc prog{{.name = make_unique_channel_name("scope_status")}};
    prog.source = synnax::arc::TextSource{.text = ::arc::text::Text{.raw = raw}};
    EXPECT_NIL(create_automation(client, prog));
    auto rack = ASSERT_NIL_P(
        client->racks.create(make_unique_channel_name("scope_rack"))
    );
    synnax::task::Task meta{
        .rack = rack.key,
        .name = "scope_status",
        .type = "arc_runtime",
    };
    meta.config = nlohmann::json{{"arc_key", prog.key.to_string()}};
    auto parser = x::json::Parser(meta.config);
    auto cfg = ASSERT_NIL_P(arc::TaskConfig::parse(client, parser));

    auto frames = std::make_shared<std::vector<x::telem::Frame>>();
    x::telem::Frame trigger(1);
    trigger.emplace(start.key, x::telem::Series(std::uint8_t(1)));
    frames->push_back(std::move(trigger));
    // A source skips a series whose alignment is below the last one it read, as a
    // streamer never sends one, so each pressure gets the next alignment.
    for (std::uint32_t i = 0; i < pressures.size(); i++) {
        x::telem::Frame fr(1);
        auto series = x::telem::Series(pressures[i]);
        series.alignment = x::telem::Alignment(1, i);
        fr.emplace(pt.key, std::move(series));
        frames->push_back(std::move(fr));
    }
    auto ctx = std::make_shared<driver::task::MockContext>(client);
    auto writer = std::make_shared<driver::pipeline::testutil::WriterFactory>();
    auto tsk = ASSERT_NIL_P(
        arc::Task::create(
            meta,
            ctx,
            cfg,
            test_keys(),
            writer,
            driver::pipeline::testutil::simple_streamer_factory(
                {start.key, pt.key},
                frames
            )
        )
    );
    tsk->start("start");
    Run r;
    r.ctx = std::move(ctx);
    r.writer = std::move(writer);
    r.out = out.key;
    r.task = std::move(tsk);
    return r;
}

/// @brief returns the last status in ctx, or a default status when there is none.
synnax::task::Status last(const std::shared_ptr<driver::task::MockContext> &ctx) {
    const auto statuses = ctx->snapshot();
    return statuses.empty() ? synnax::task::Status{} : statuses.back();
}

/// @brief returns the scopes in the data of status.
synnax::arc::task::StatusData data_of(const synnax::task::Status &status) {
    return synnax::arc::task::StatusData::parse(
        x::json::Parser(
            x::json::json(status.details.data.value_or(x::json::json::object_t{}))
        )
    );
}
}

/// @brief it should show the stage that a running sequence is in.
TEST(ArcScopeStatus, ShowsTheActiveStage) {
    const auto r = scope_status::run(
        R"(
sequence main() {
    stage pressurize {
        %pt% > 50 => next
    }
    stage hold {
        %pt% > 80 => pressurize
    }
}
%start% => main()
)",
        {10, 60}
    );
    const auto &ctx = r.ctx;
    // The flusher sends one status per window, so a change can wait a window.
    ASSERT_EVENTUALLY_EQ_WITH_TIMEOUT(
        scope_status::last(ctx).message,
        "Running main › hold",
        std::chrono::seconds(5),
        std::chrono::milliseconds(5)
    );
    const auto status = scope_status::last(ctx);
    EXPECT_EQ(status.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_TRUE(status.details.running);
    const auto data = scope_status::data_of(status);
    ASSERT_EQ(data.scopes.size(), 1);
    EXPECT_EQ(data.scopes[0].path, (std::vector<std::string>{"main", "hold"}));
    r.task->stop("stop", true);
    const auto stopped = scope_status::last(ctx);
    EXPECT_EQ(stopped.message, "Stopped task");
    EXPECT_FALSE(stopped.details.data.has_value());
}

/// @brief it should show that the program is idle after its sequence ends.
TEST(ArcScopeStatus, ShowsIdleAfterTheSequenceEnds) {
    // The stage holds longer than the status window, so its status is sent before the
    // end of the sequence.
    const auto r = scope_status::run(
        R"(
import time

sequence main() {
    stage pressurize {
        time.wait(duration=1500ms) => next
    }
    0 -> %out%
}
%start% => main()
)",
        {}
    );
    const auto &ctx = r.ctx;
    ASSERT_EVENTUALLY_EQ_WITH_TIMEOUT(
        scope_status::last(ctx).message,
        "Running main › pressurize",
        std::chrono::seconds(5),
        std::chrono::milliseconds(5)
    );
    ASSERT_EVENTUALLY_EQ_WITH_TIMEOUT(
        scope_status::last(ctx).message,
        "Idle",
        std::chrono::seconds(5),
        std::chrono::milliseconds(5)
    );
    const auto status = scope_status::last(ctx);
    EXPECT_TRUE(status.details.running);
    EXPECT_TRUE(scope_status::data_of(status).scopes.empty());
    // The writer thread and the status thread do not share an order.
    ASSERT_EVENTUALLY_TRUE(
        std::ranges::any_of(r.writer->writes->snapshot(), [&r](const auto &fr) {
            return fr.contains(r.out);
        })
    );
}

/// @brief runs Arc programs that call exit. A mock streamer sends each value of the
/// trigger channel in its own frame, and the task writes to the Core.
class ArcExit : public ::testing::Test {
protected:
    std::shared_ptr<synnax::Synnax> client = std::make_shared<synnax::Synnax>(
        new_test_client()
    );
    std::shared_ptr<task::MockContext> ctx = std::make_shared<task::MockContext>(
        client
    );
    synnax::channel::Channel trig{
        .name = make_unique_channel_name("exit_trig"),
        .data_type = x::telem::UINT8_T,
        .is_virtual = true,
    };
    synnax::channel::Channel out{
        .name = make_unique_channel_name("exit_out"),
        .data_type = x::telem::UINT8_T,
        .is_virtual = true,
    };
    std::unique_ptr<arc::Task> task;

    void SetUp() override {
        ASSERT_NIL(this->client->channels.create(this->trig));
        ASSERT_NIL(this->client->channels.create(this->out));
    }

    void TearDown() override {
        if (this->task != nullptr) this->task->stop("test_stop", true);
    }

    /// @brief starts a task that runs src and reads values from the trigger channel.
    /// A read_err fails the command streamer after the last value.
    void start(
        const std::string &src,
        const std::vector<uint8_t> &values,
        std::shared_ptr<pipeline::WriterFactory> writers = nullptr,
        const x::errors::Error &read_err = x::errors::NIL
    ) {
        if (writers == nullptr)
            writers = std::make_shared<pipeline::SynnaxWriterFactory>(this->client);
        synnax::arc::AutomationArc prog{{.name = make_unique_channel_name("exit")}};
        prog.source = synnax::arc::TextSource{
            .text = ::arc::text::Text{.raw = "import program\n" + src}
        };
        ASSERT_NIL(create_automation(this->client, prog));
        const auto rack = ASSERT_NIL_P(
            this->client->racks.create(make_unique_channel_name("arc_exit_rack"))
        );
        synnax::task::Task meta{
            .rack = rack.key,
            .name = "arc_exit_test",
            .type = "arc_runtime",
        };
        meta.config = nlohmann::json{{"arc_key", prog.key.to_string()}};
        auto parser = x::json::Parser(meta.config);
        auto cfg = ASSERT_NIL_P(arc::TaskConfig::parse(this->client, parser));
        auto frames = std::make_shared<std::vector<x::telem::Frame>>();
        // A source skips a series whose alignment is below the last one it read, so
        // each value gets the next alignment.
        for (std::uint32_t i = 0; i < values.size(); i++) {
            auto series = x::telem::Series(values[i]);
            series.alignment = x::telem::Alignment(1, i);
            frames->emplace_back(this->trig.key, std::move(series));
        }
        // The streamer ends after the values, and its close returns read_err.
        std::shared_ptr<std::vector<x::errors::Error>> read_errs;
        if (read_err) {
            read_errs = std::make_shared<std::vector<x::errors::Error>>(values.size());
            read_errs->push_back(read_err);
            frames->emplace_back();
        }
        this->task = ASSERT_NIL_P(
            arc::Task::create(
                meta,
                this->ctx,
                cfg,
                test_keys(),
                writers,
                std::make_shared<pipeline::testutil::StreamerFactory>(
                    std::vector<x::errors::Error>{},
                    std::make_shared<std::vector<pipeline::testutil::StreamerConfig>>(
                        std::vector{pipeline::testutil::StreamerConfig{
                            frames,
                            read_errs,
                            read_err,
                        }}
                    )
                )
            )
        );
        this->task->start("test_start");
    }

    /// @brief returns the status that an exit call wrote, or null.
    [[nodiscard]] std::shared_ptr<const synnax::task::Status> exited() const {
        for (const auto &s: this->ctx->snapshot())
            if (!s.details.running && s.description == EXIT_DESCRIPTION)
                return std::make_shared<const synnax::task::Status>(s);
        return nullptr;
    }
};

/// @brief it should stop the task from a stage with the status that program.exit
/// sets.
TEST_F(ArcExit, StopsFromStage) {
    this->start(
        "sequence main() {\n"
        "    stage burn {\n"
        "        " +
            this->trig.name +
            " == 2 => program.exit(message=\"Burn complete\", variant=\"info\")\n"
            "    }\n"
            "}\n" +
            this->trig.name + " == 1 => main()\n",
        {1, 2}
    );
    ASSERT_EVENTUALLY_TRUE(this->exited() != nullptr);
    const auto status = this->exited();
    EXPECT_EQ(status->variant, synnax::status::VARIANT_INFO);
    EXPECT_EQ(status->message, "Burn complete");
    EXPECT_FALSE(this->task->stop("test_stop", false));
}

/// @brief it should stop the task from a step of a sequence.
TEST_F(ArcExit, StopsFromSequenceStep) {
    this->start(
        "sequence main() {\n"
        "    stage hold {\n"
        "        " +
            this->trig.name +
            " == 2 => next\n"
            "    }\n"
            "    program.exit(message=\"Sequence done\", variant=\"warning\")\n"
            "}\n" +
            this->trig.name + " == 1 => main()\n",
        {1, 2}
    );
    ASSERT_EVENTUALLY_TRUE(this->exited() != nullptr);
    const auto status = this->exited();
    EXPECT_EQ(status->variant, synnax::status::VARIANT_WARNING);
    EXPECT_EQ(status->message, "Sequence done");
}

/// @brief it should skip a falsy value, write the outputs of the exiting cycle, then
/// stop with the default status and release control of its channels.
TEST_F(ArcExit, DeliversWritesThenReleasesControl) {
    auto streamer = ASSERT_NIL_P(this->client->telem.open_streamer(
        synnax::framer::StreamerConfig{.channels = {this->out.key}}
    ));
    this->start(
        this->trig.name + " -> " + this->out.name + "\n" + this->trig.name +
            " => program.exit()\n",
        {0, 7}
    );
    std::vector<uint8_t> written;
    while (written.size() < 2) {
        auto fr = ASSERT_NIL_P(streamer.read());
        if (fr.contains(this->out.key))
            written.push_back(fr.at<uint8_t>(this->out.key, 0));
    }
    EXPECT_EQ(written, (std::vector<uint8_t>{0, 7}));
    ASSERT_EVENTUALLY_TRUE(this->exited() != nullptr);
    const auto status = this->exited();
    EXPECT_EQ(status->variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(status->message, "Stopped task");
    auto writer = ASSERT_NIL_P(this->client->telem.open_writer(
        synnax::framer::WriterConfig{
            .channels = {this->out.key},
            .start = x::telem::Timestamp::now(),
            .authorities = {x::control::AUTHORITY_ABSOLUTE},
            .subject = {.name = "exit_test_writer"},
            .err_on_unauthorized = true,
        }
    ));
    ASSERT_NIL(writer.close());
    streamer.close_send();
    ASSERT_NIL(streamer.close());
}

/// @brief it should answer each start as started when the program exits in its first
/// cycle, so that the exit races the answer.
TEST_F(ArcExit, AnswersTheStartBeforeAFirstCycleExit) {
    this->start(
        "1 => program.exit()\n",
        {},
        std::make_shared<pipeline::testutil::WriterFactory>()
    );
    for (size_t i = 0; i < 50; i++) {
        const auto key = i == 0 ? "test_start" : "start_" + std::to_string(i);
        if (i > 0) {
            synnax::task::Command cmd{.type = "start", .key = key};
            x::breaker::Breaker breaker;
            this->task->exec(cmd, breaker);
        }
        // Each run writes the answer to its start, then the status of its exit.
        ASSERT_EVENTUALLY_EQ(this->ctx->snapshot().size(), 2 * (i + 1));
        const auto statuses = this->ctx->snapshot();
        const auto &answer = statuses[2 * i];
        EXPECT_EQ(answer.details.cmd, key);
        EXPECT_TRUE(answer.details.running) << key;
        EXPECT_EQ(answer.message, "Started task") << key;
        const auto &exit = statuses[(2 * i) + 1];
        EXPECT_FALSE(exit.details.running) << key;
        EXPECT_EQ(exit.description, EXIT_DESCRIPTION) << key;
    }
}

/// @brief it should start again after an exit, with no wait on the past exit thread.
TEST_F(ArcExit, StartsAgainAfterExit) {
    this->start(this->trig.name + " == 1 => program.exit()\n", {1});
    ASSERT_EVENTUALLY_TRUE(this->exited() != nullptr);
    const auto exits = this->ctx->snapshot().size();
    synnax::task::Command start_cmd{.type = "start", .key = "exit_restart"};
    x::breaker::Breaker breaker;
    this->task->exec(start_cmd, breaker);
    ASSERT_EVENTUALLY_TRUE([&] {
        const auto statuses = this->ctx->snapshot();
        for (size_t i = exits; i < statuses.size(); i++)
            if (statuses[i].details.running) return true;
        return false;
    }());
}

/// @brief it should keep the error of a pipeline that fails while it writes the
/// exiting cycle, and start again without a wait on the cancelled exit.
TEST_F(ArcExit, PipelineErrorCancelsExit) {
    auto writers = std::make_shared<pipeline::testutil::WriterFactory>(
        std::make_shared<x::sync::List<x::telem::Frame>>(),
        std::vector<x::errors::Error>{},
        std::vector<x::errors::Error>{
            x::errors::Error(x::errors::VALIDATION, "rejected")
        },
        std::vector<int>{0}
    );
    this->start(
        this->trig.name + " -> " + this->out.name + "\n" + this->trig.name +
            " == 1 => program.exit()\n",
        {1},
        writers
    );
    ASSERT_EVENTUALLY_TRUE(
        find_status_by_variant(this->ctx->snapshot(), synnax::status::VARIANT_ERROR) !=
        nullptr
    );
    const auto exits = this->ctx->snapshot().size();
    synnax::task::Command start_cmd{.type = "start", .key = "exit_error_restart"};
    x::breaker::Breaker breaker;
    this->task->exec(start_cmd, breaker);
    EXPECT_EQ(this->exited(), nullptr);
    ASSERT_EVENTUALLY_TRUE([&] {
        const auto statuses = this->ctx->snapshot();
        for (size_t i = exits; i < statuses.size(); i++)
            if (statuses[i].details.running) return true;
        return false;
    }());
}

/// @brief it should keep an error of the command streamer as the final status of a
/// later exit. The exit waits for the last write, which waits for the error.
TEST_F(ArcExit, KeepsStreamerErrorAfterExit) {
    const std::string message = "Failed to stream commands to the Arc program";
    std::promise<void> write_gate;
    auto writers = std::make_shared<pipeline::testutil::WriterFactory>();
    writers->write_gate = write_gate.get_future().share();
    this->start(
        this->trig.name + " -> " + this->out.name + "\n" + this->trig.name +
            " == 1 => program.exit(message=\"Done\", variant=\"info\")\n",
        {1},
        writers,
        x::errors::Error(x::errors::VALIDATION, "stream lost")
    );
    // The answer to the start and the error race, and each writes one status. A program
    // with no stage sends no status about its scopes, which could delay the error.
    ASSERT_EVENTUALLY_TRUE([&] {
        bool answered = false;
        bool failed = false;
        for (const auto &s: this->ctx->snapshot())
            if (s.details.cmd == "test_start")
                answered = true;
            else if (s.message == message)
                failed = true;
        return answered && failed;
    }());
    const auto before = this->ctx->snapshot().size();
    write_gate.set_value();
    ASSERT_EVENTUALLY_EQ(this->ctx->snapshot().size(), before + 1);
    const auto last = this->ctx->snapshot().back();
    EXPECT_EQ(last.variant, synnax::status::VARIANT_ERROR);
    EXPECT_FALSE(last.details.running);
    EXPECT_EQ(last.message, message);
    EXPECT_EQ(last.description, "stream lost");
}

/// @brief a writer that shares the samples of the last frame it wrote, and records at
/// its close whether another series still holds them.
class WitnessWriterFactory final : public pipeline::WriterFactory {
    class Writer final : public pipeline::Writer {
        std::shared_ptr<std::promise<bool>> held;
        x::telem::Series witness{x::telem::UINT8_T, 0};

    public:
        explicit Writer(std::shared_ptr<std::promise<bool>> held):
            held(std::move(held)) {}

        x::errors::Error write(const x::telem::Frame &fr) override {
            this->witness = fr.series->at(0).shallow_copy();
            return x::errors::NIL;
        }

        x::errors::Error close() override {
            // A detach keeps the buffer only when no other series holds it.
            const auto *samples = this->witness.data();
            this->witness.detach_buffer();
            this->held->set_value(this->witness.data() != samples);
            return x::errors::NIL;
        }
    };

public:
    std::shared_ptr<std::promise<bool>> held = std::make_shared<std::promise<bool>>();

    std::pair<std::unique_ptr<pipeline::Writer>, x::errors::Error> open_writer(
        const synnax::framer::WriterConfig &,
        const std::shared_ptr<freighter::Canceler> &
    ) override {
        return {std::make_unique<Writer>(this->held), x::errors::NIL};
    }
};

/// @brief it should give the used frame of an output back to the runtime, and not free
/// it on the acquisition thread. The exit ends the runtime thread in the cycle of the
/// output, so the runtime still holds the frame when the writer closes.
TEST_F(ArcExit, GivesUsedOutputsBackToTheRuntime) {
    const auto writers = std::make_shared<WitnessWriterFactory>();
    auto held = writers->held->get_future();
    this->start(
        this->trig.name + " -> " + this->out.name + "\n" + this->trig.name +
            " == 1 => program.exit()\n",
        {1},
        writers
    );
    ASSERT_EQ(held.wait_for(std::chrono::seconds(30)), std::future_status::ready);
    EXPECT_TRUE(held.get());
}

/// @brief it should stop once, with the writer error as the final status, when the
/// writer fails to close after an exit drains the outputs.
TEST_F(ArcExit, WriterCloseErrorDuringExitStopsOnce) {
    for (int i = 0; i < 30; i++) {
        this->ctx = std::make_shared<task::MockContext>(this->client);
        auto writers = std::make_shared<pipeline::testutil::WriterFactory>(
            std::make_shared<x::sync::List<x::telem::Frame>>(),
            std::vector<x::errors::Error>{},
            std::vector<x::errors::Error>{
                x::errors::Error(x::errors::VALIDATION, "close rejected")
            }
        );
        this->start(
            this->trig.name + " -> " + this->out.name + "\n" + this->trig.name +
                " == 1 => program.exit()\n",
            {1},
            writers
        );
        ASSERT_EVENTUALLY_TRUE(
            find_status_by_variant(
                this->ctx->snapshot(),
                synnax::status::VARIANT_ERROR
            ) != nullptr
        ) << "iteration "
          << i;
        EXPECT_FALSE(this->task->stop("test_stop", false)) << "iteration " << i;
        const auto last = this->ctx->snapshot().back();
        EXPECT_EQ(last.variant, synnax::status::VARIANT_ERROR) << "iteration " << i;
        EXPECT_FALSE(last.details.running) << "iteration " << i;
        EXPECT_EQ(last.description, "close rejected") << "iteration " << i;
        this->task.reset();
    }
}

/// @brief it should stop in one valid final state when a stop command races an exit
/// call. The stop command's status always comes last, and the exit status, if any,
/// comes before it. The spec cannot force the cancel branch of a pending exit.
TEST_F(ArcExit, StopRacingExitEndsInOneValidState) {
    for (int i = 0; i < 50; i++) {
        this->ctx = std::make_shared<task::MockContext>(this->client);
        this->start(this->trig.name + " == 1 => program.exit()\n", {1});
        std::this_thread::sleep_for(std::chrono::microseconds(i * 100));
        const auto key = "race_stop_" + std::to_string(i);
        auto stopped = std::async(std::launch::async, [&] {
            synnax::task::Command cmd{.type = "stop", .key = key};
            x::breaker::Breaker breaker;
            this->task->exec(cmd, breaker);
        });
        if (stopped.wait_for(std::chrono::seconds(10)) != std::future_status::ready) {
            ADD_FAILURE() << "stop deadlocked on iteration " << i;
            std::abort();
        }
        const auto statuses = this->ctx->snapshot();
        ASSERT_FALSE(statuses.empty()) << "iteration " << i;
        const auto &last = statuses.back();
        EXPECT_EQ(last.details.cmd, key) << "iteration " << i;
        EXPECT_FALSE(last.details.running) << "iteration " << i;
        EXPECT_EQ(last.variant, synnax::status::VARIANT_SUCCESS) << "iteration " << i;
        EXPECT_EQ(last.message, "Stopped task") << "iteration " << i;
        EXPECT_NE(last.description, EXIT_DESCRIPTION) << "iteration " << i;
        size_t exits = 0;
        for (const auto &s: statuses) {
            EXPECT_NE(s.variant, synnax::status::VARIANT_ERROR) << "iteration " << i;
            if (s.description == EXIT_DESCRIPTION) exits++;
        }
        EXPECT_LE(exits, 1) << "iteration " << i;
        this->task.reset();
    }
}

/// @brief it should report an unknown variant as an error.
TEST(ArcExitStatus, UnknownVariantIsError) {
    const auto s = exit_status({.message = "", .variant = "bogus"});
    EXPECT_EQ(s.variant, synnax::status::VARIANT_ERROR);
    EXPECT_EQ(s.message, "Stopped task");
    EXPECT_EQ(
        s.description,
        "The program stopped the task with the unknown variant \"bogus\"."
    );
}

/// @brief it should keep a known variant and default an empty one to success.
TEST(ArcExitStatus, KnownAndEmptyVariants) {
    EXPECT_EQ(
        exit_status({.message = "m", .variant = "warning"}).variant,
        synnax::status::VARIANT_WARNING
    );
    const auto s = exit_status({});
    EXPECT_EQ(s.variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(s.description, EXIT_DESCRIPTION);
}

namespace blocked_writes {
/// @brief the function of a program that writes both channels of a Run.
constexpr auto WRITE_CMD = "func write_cmd() {\n    %ack% = 1\n    %cmd% = 1\n}\n";

/// @brief returns a program that writes its channels only after an hour. header goes
/// after the import, and body at the end.
std::string no_write(const std::string &header = "", const std::string &body = "") {
    return "import time\n" + header + WRITE_CMD +
           "time.wait(duration=1h) -> write_cmd()\n" + body;
}

/// @brief an Arc task that writes two channels, and another writer that can control
/// them.
struct Run {
    std::shared_ptr<synnax::Synnax> client;
    synnax::channel::Channel ack;
    synnax::channel::Channel cmd;
    std::unique_ptr<synnax::framer::Writer> holder;
    std::shared_ptr<control::States> states;
    std::shared_ptr<task::MockContext> ctx;
    std::unique_ptr<arc::Task> task;

    /// @brief returns the channels that the task writes.
    [[nodiscard]] std::vector<synnax::channel::Key> keys() const {
        return {this->ack.key, this->cmd.key};
    }

    /// @brief reads the control state of the Core into states, as the stream of
    /// control updates does in the Driver.
    void read_control() const {
        this->states->set(ASSERT_NIL_P(this->client->control.retrieve(this->keys())));
    }

    /// @brief opens a writer named "Schematic 1" on the channels at authority.
    void open_holder(const x::control::Authority authority) {
        this->holder = std::make_unique<synnax::framer::Writer>(
            ASSERT_NIL_P(this->client->telem.open_writer(
                synnax::framer::WriterConfig{
                    .channels = this->keys(),
                    .authorities = {authority},
                    .subject = {.name = "Schematic 1"},
                }
            ))
        );
    }

    [[nodiscard]] synnax::task::Status last() const {
        const auto statuses = this->ctx->snapshot();
        return statuses.empty() ? synnax::task::Status{} : statuses.back();
    }

    [[nodiscard]] long warnings() const {
        return std::ranges::count_if(this->ctx->snapshot(), [](const auto &s) {
            return s.message == "Writes blocked";
        });
    }

    /// @brief returns the description of a warning for holder at authority on each
    /// channel.
    [[nodiscard]] std::string blocked_by(
        const std::string &holder,
        const int ack_auth,
        const int cmd_auth
    ) const {
        return holder + " controls " + this->ack.name + "[" + std::to_string(ack_auth) +
               "], " + this->cmd.name + "[" + std::to_string(cmd_auth) +
               "]. Release these channels or raise the authority of the task.";
    }

    /// @brief waits for the last status to have message.
    void wait_for(const std::string &message) const {
        ASSERT_EVENTUALLY_EQ_WITH_TIMEOUT(
            this->last().message,
            message,
            std::chrono::seconds(5),
            std::chrono::milliseconds(5)
        );
    }
};

/// @brief starts an Arc task that runs source, in which %ack% and %cmd% name the
/// channels that it writes. With a holder authority, another writer takes the channels
/// at that authority first. The task writes at absolute authority unless source
/// declares another. The channels of a virtual task are not stored.
void start(
    Run &r,
    const std::string &source,
    const std::optional<x::control::Authority> holder_authority =
        x::control::AUTHORITY_ABSOLUTE,
    const bool is_virtual = false
) {
    r.client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto create = [&](const std::string &name) {
        return ASSERT_NIL_P(r.client->channels.create(
            make_unique_channel_name(name),
            x::telem::INT64_T,
            is_virtual
        ));
    };
    r.ack = create("blocked_ack");
    r.cmd = create("blocked_cmd");
    if (holder_authority.has_value()) {
        ASSERT_NO_FATAL_FAILURE(r.open_holder(*holder_authority));
    }
    synnax::arc::AutomationArc prog{{.name = make_unique_channel_name("blocked")}};
    prog.source = synnax::arc::TextSource{
        .text = ::arc::text::Text{
            .raw = scope_status::replace(
                scope_status::replace(source, "%ack%", r.ack.name),
                "%cmd%",
                r.cmd.name
            )
        }
    };
    ASSERT_NIL(create_automation(r.client, prog));
    auto rack = ASSERT_NIL_P(
        r.client->racks.create(make_unique_channel_name("blocked_rack"))
    );
    synnax::task::Task meta{
        .rack = rack.key,
        .name = "blocked_arc",
        .type = "arc_runtime",
    };
    meta.config = nlohmann::json{{"arc_key", prog.key.to_string()}};
    auto parser = x::json::Parser(meta.config);
    auto cfg = ASSERT_NIL_P(arc::TaskConfig::parse(r.client, parser));
    r.states = std::make_shared<control::States>();
    r.read_control();
    r.ctx = std::make_shared<task::MockContext>(
        r.client,
        ::driver::outbox::testutil::open(r.client->statuses),
        r.states
    );
    r.task = ASSERT_NIL_P(
        arc::Task::create(
            meta,
            r.ctx,
            cfg,
            test_keys(),
            std::make_shared<bypass::pipeline::WriterFactory>(
                std::make_shared<pipeline::SynnaxWriterFactory>(r.client),
                std::make_shared<bypass::Bus>(),
                r.states,
                0,
                [client = r.client](
                    const std::vector<synnax::channel::Key> &keys,
                    const std::shared_ptr<freighter::Canceler> &canceler
                ) { return client->channels.retrieve(keys, canceler); }
            ),
            pipeline::testutil::simple_streamer_factory(
                {},
                std::make_shared<std::vector<x::telem::Frame>>()
            )
        )
    );
    r.task->start("start");
}
}

/// @brief it should warn while another writer at equal authority controls the channels
/// of the task, and clear the warning when that writer releases control.
TEST(ArcBlockedWrites, WarnsUntilTheTaskGetsControl) {
    blocked_writes::Run r;
    ASSERT_NO_FATAL_FAILURE(
        blocked_writes::start(
            r,
            std::string(blocked_writes::WRITE_CMD) +
                "interval(period=20ms) -> write_cmd()\n"
        )
    );
    ASSERT_NO_FATAL_FAILURE(r.wait_for("Writes blocked"));
    const auto blocked = r.last();
    EXPECT_EQ(blocked.variant, synnax::status::VARIANT_WARNING);
    EXPECT_TRUE(blocked.details.running);
    EXPECT_EQ(blocked.description, r.blocked_by("Schematic 1", 255, 255));
    EXPECT_EQ(r.warnings(), 1);

    ASSERT_NIL(r.holder->close());
    r.read_control();
    ASSERT_NO_FATAL_FAILURE(r.wait_for("Started task"));
    EXPECT_EQ(r.last().variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(r.warnings(), 1);
    r.task->stop("stop", true);
}

/// @brief it should warn at start, before any write, when another writer already
/// controls the channels of the task.
TEST(ArcBlockedWrites, WarnsAtStartBeforeAWrite) {
    blocked_writes::Run r;
    ASSERT_NO_FATAL_FAILURE(blocked_writes::start(r, blocked_writes::no_write()));
    ASSERT_NO_FATAL_FAILURE(r.wait_for("Writes blocked"));
    EXPECT_TRUE(r.last().details.running);
    EXPECT_EQ(r.last().description, r.blocked_by("Schematic 1", 255, 255));
    EXPECT_EQ(r.warnings(), 1);
    r.task->stop("stop", true);
}

/// @brief it should warn when another writer takes control while the task runs, with
/// no write from the task.
TEST(ArcBlockedWrites, WarnsWhenAnotherWriterTakesControl) {
    blocked_writes::Run r;
    ASSERT_NO_FATAL_FAILURE(
        blocked_writes::start(
            r,
            blocked_writes::no_write("authority 100\n"),
            std::nullopt
        )
    );
    ASSERT_NO_FATAL_FAILURE(r.wait_for("Started task"));
    ASSERT_NO_FATAL_FAILURE(r.open_holder(200));
    r.read_control();
    ASSERT_NO_FATAL_FAILURE(r.wait_for("Writes blocked"));
    EXPECT_EQ(r.last().description, r.blocked_by("Schematic 1", 200, 200));
    r.task->stop("stop", true);
}

/// @brief it should update the warning when the task gets control of one channel and
/// another writer keeps the other.
TEST(ArcBlockedWrites, UpdatesWhenOneChannelClears) {
    blocked_writes::Run r;
    ASSERT_NO_FATAL_FAILURE(blocked_writes::start(r, blocked_writes::no_write()));
    ASSERT_NO_FATAL_FAILURE(r.wait_for("Writes blocked"));
    ASSERT_NIL(r.holder->set_authority(r.ack.key, 100));
    r.read_control();
    ASSERT_EVENTUALLY_EQ_WITH_TIMEOUT(
        r.last().description,
        "Schematic 1 controls " + r.cmd.name +
            "[255]. Release these channels or raise the authority of the task.",
        std::chrono::seconds(5),
        std::chrono::milliseconds(5)
    );
    EXPECT_EQ(r.last().message, "Writes blocked");
    EXPECT_EQ(r.warnings(), 2);
    r.task->stop("stop", true);
}

/// @brief it should clear the warning when the task stops, so a later start that is
/// not blocked shows no warning.
TEST(ArcBlockedWrites, StopClearsTheWarning) {
    blocked_writes::Run r;
    ASSERT_NO_FATAL_FAILURE(blocked_writes::start(r, blocked_writes::no_write()));
    ASSERT_NO_FATAL_FAILURE(r.wait_for("Writes blocked"));
    r.task->stop("stop", true);
    ASSERT_NO_FATAL_FAILURE(r.wait_for("Stopped task"));
    EXPECT_FALSE(r.last().details.running);

    ASSERT_NIL(r.holder->close());
    r.read_control();
    r.task->start("start");
    ASSERT_NO_FATAL_FAILURE(r.wait_for("Started task"));
    std::this_thread::sleep_for(std::chrono::milliseconds(300));
    EXPECT_EQ(r.last().variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_EQ(r.warnings(), 1);
    r.task->stop("stop", true);
}

/// @brief it should clear the warning when the program raises its authority above the
/// holder, with no update from the Core.
TEST(ArcBlockedWrites, ClearsWhenTheTaskRaisesItsAuthority) {
    blocked_writes::Run r;
    ASSERT_NO_FATAL_FAILURE(
        blocked_writes::start(
            r,
            blocked_writes::no_write(
                "authority 100\n",
                "time.wait(duration=500ms) -> set_authority(value=200)\n"
            ),
            150
        )
    );
    ASSERT_NO_FATAL_FAILURE(r.wait_for("Writes blocked"));
    EXPECT_EQ(r.last().description, r.blocked_by("Schematic 1", 150, 150));
    ASSERT_NO_FATAL_FAILURE(r.wait_for("Started task"));
    EXPECT_EQ(r.last().variant, synnax::status::VARIANT_SUCCESS);
    EXPECT_TRUE(r.last().details.running);
    EXPECT_EQ(r.warnings(), 1);
    r.task->stop("stop", true);
}

/// @brief it should not warn when the task opens above the authority of the holder,
/// since the Core gives it control at once.
TEST(ArcBlockedWrites, NoWarningAboveTheHolder) {
    blocked_writes::Run r;
    ASSERT_NO_FATAL_FAILURE(
        blocked_writes::start(
            r,
            std::string(blocked_writes::WRITE_CMD) +
                "interval(period=20ms) -> write_cmd()\n",
            100
        )
    );
    ASSERT_EVENTUALLY_EQ(r.last().message, std::string("Started task"));
    std::this_thread::sleep_for(std::chrono::milliseconds(300));
    EXPECT_EQ(r.warnings(), 0);
    EXPECT_EQ(r.last().variant, synnax::status::VARIANT_SUCCESS);
    r.task->stop("stop", true);
}

/// @brief it should not warn when another writer at equal authority holds a virtual
/// channel of the task, since the Core lets both writers write a shared channel.
TEST(ArcBlockedWrites, NoWarningForAnEqualHolderOfAVirtualChannel) {
    blocked_writes::Run r;
    ASSERT_NO_FATAL_FAILURE(
        blocked_writes::start(r, blocked_writes::no_write("authority 100\n"), 100, true)
    );
    ASSERT_NO_FATAL_FAILURE(r.wait_for("Started task"));
    std::this_thread::sleep_for(std::chrono::milliseconds(300));
    EXPECT_EQ(r.warnings(), 0);
    EXPECT_EQ(r.last().variant, synnax::status::VARIANT_SUCCESS);
    r.task->stop("stop", true);
}

/// @brief opens streamers through another factory, except while down, when the Core is
/// unreachable.
class SwitchedStreamerFactory final : public pipeline::StreamerFactory {
    std::shared_ptr<pipeline::StreamerFactory> factory;

public:
    std::atomic<bool> down = true;

    explicit SwitchedStreamerFactory(
        std::shared_ptr<pipeline::StreamerFactory> factory
    ):
        factory(std::move(factory)) {}

    std::pair<std::unique_ptr<pipeline::Streamer>, x::errors::Error> open_streamer(
        const synnax::framer::StreamerConfig config,
        const std::shared_ptr<freighter::Canceler> &canceler
    ) override {
        if (this->down) return {nullptr, freighter::UNREACHABLE};
        return this->factory->open_streamer(config, canceler);
    }
};

/// @brief opens a control streamer that rejects every channel set and fails its read
/// once fail is set, and then streamers that accept every channel set. Each streamer
/// reads the newest frame of push.
class RejectingStreamerFactory final : public pipeline::StreamerFactory {
    class Streamer final : public pipeline::Streamer {
        RejectingStreamerFactory &factory;
        bool rejects;
        std::atomic<bool> closed = false;

    public:
        Streamer(RejectingStreamerFactory &factory, const bool rejects):
            factory(factory), rejects(rejects) {}

        std::pair<x::telem::Frame, x::errors::Error> read() override {
            std::this_thread::sleep_for(std::chrono::milliseconds(5));
            if (this->closed) return {x::telem::Frame{}, freighter::STREAM_CLOSED};
            if (this->rejects && this->factory.fail)
                return {x::telem::Frame{}, freighter::UNREACHABLE};
            std::lock_guard lock(this->factory.mu);
            return {std::exchange(this->factory.next, {}), x::errors::NIL};
        }

        x::errors::Error close() override {
            return this->rejects ? freighter::UNREACHABLE : x::errors::NIL;
        }

        void close_send() override { this->closed = true; }

        x::errors::Error set_channels(
            const std::vector<synnax::channel::Key> &channels,
            const synnax::framer::Units &units
        ) override {
            if (this->rejects) return freighter::UNREACHABLE;
            this->factory.sets->push(channels, units);
            return x::errors::NIL;
        }
    };

    std::mutex mu;
    x::telem::Frame next;

public:
    std::atomic<int> opens = 0;
    std::atomic<bool> fail = false;

    /// @brief makes frame the next one to read, in place of one not yet read, so that
    /// a spec that pushes until a value arrives never waits behind its older frames.
    void push(x::telem::Frame frame) {
        std::lock_guard lock(this->mu);
        this->next = std::move(frame);
    }
    std::shared_ptr<pipeline::testutil::ChannelSets>
        sets = std::make_shared<pipeline::testutil::ChannelSets>();

    std::pair<std::unique_ptr<pipeline::Streamer>, x::errors::Error> open_streamer(
        synnax::framer::StreamerConfig,
        const std::shared_ptr<freighter::Canceler> &
    ) override {
        return {std::make_unique<Streamer>(*this, ++this->opens == 1), x::errors::NIL};
    }
};

/// @brief opens control streamers that read the newest frame of push, each in a new
/// alignment domain. Once hold is called, each channel set waits for release and
/// returns its error. A task can ask for a second reload of one edit, when it opens
/// during the edit, and that reload must fail as the first did.
class HeldSetStreamerFactory final : public pipeline::StreamerFactory {
    class Streamer final : public pipeline::Streamer {
        HeldSetStreamerFactory &factory;
        std::atomic<bool> closed = false;

    public:
        explicit Streamer(HeldSetStreamerFactory &factory): factory(factory) {}

        std::pair<x::telem::Frame, x::errors::Error> read() override {
            std::this_thread::sleep_for(std::chrono::milliseconds(5));
            if (this->closed) return {x::telem::Frame{}, freighter::STREAM_CLOSED};
            std::lock_guard lock(this->factory.mu);
            return {std::exchange(this->factory.next, {}), x::errors::NIL};
        }

        x::errors::Error close() override { return x::errors::NIL; }

        void close_send() override { this->closed = true; }

        x::errors::Error set_channels(
            const std::vector<synnax::channel::Key> &channels,
            const synnax::framer::Units &units
        ) override {
            std::unique_lock lock(this->factory.mu);
            this->factory.sets.push_back(channels);
            this->factory.unit_sets.push_back(units);
            if (!this->factory.holding) return x::errors::NIL;
            while (!this->factory.released.has_value())
                this->factory.cv.wait(lock);
            return *this->factory.released;
        }
    };

    mutable std::mutex mu;
    std::condition_variable cv;
    x::telem::Frame next;
    std::vector<std::vector<synnax::channel::Key>> sets;
    /// @brief the units of each open and of each set_channels() call.
    std::vector<synnax::framer::Units> unit_sets;
    bool holding = false;
    std::optional<x::errors::Error> released;
    std::uint32_t domain = 0;

public:
    /// @brief makes frame the next one to read, in place of one not yet read, so that
    /// a spec that pushes until a value arrives never waits behind its older frames.
    void push(x::telem::Frame frame) {
        std::lock_guard lock(this->mu);
        ++this->domain;
        for (size_t i = 0; i < frame.size(); i++)
            frame.series->at(i).alignment = x::telem::Alignment(this->domain, 0);
        this->next = std::move(frame);
    }

    /// @returns true once a streamer read the last frame of push.
    [[nodiscard]] bool taken() const {
        std::lock_guard lock(this->mu);
        return this->next.empty();
    }

    /// @brief makes each later channel set wait for release.
    void hold() {
        std::lock_guard lock(this->mu);
        this->holding = true;
    }

    /// @brief ends the held channel set, and each later one, with err.
    void release(const x::errors::Error &err) {
        {
            std::lock_guard lock(this->mu);
            this->released = err;
        }
        this->cv.notify_all();
    }

    /// @returns true if a channel set asked for channels.
    [[nodiscard]] bool set_to(const std::vector<synnax::channel::Key> &channels) const {
        std::lock_guard lock(this->mu);
        return std::ranges::find(this->sets, channels) != this->sets.end();
    }

    /// @returns the units of the open and of each set_channels() call, in order.
    [[nodiscard]] std::vector<synnax::framer::Units> units() const {
        std::lock_guard lock(this->mu);
        return this->unit_sets;
    }

    std::pair<std::unique_ptr<pipeline::Streamer>, x::errors::Error> open_streamer(
        synnax::framer::StreamerConfig config,
        const std::shared_ptr<freighter::Canceler> &
    ) override {
        std::lock_guard lock(this->mu);
        this->unit_sets.push_back(std::move(config.units));
        return {std::make_unique<Streamer>(*this), x::errors::NIL};
    }
};

/// @brief a streamer factory that counts the streamers that factory opened.
class OpenCountingStreamerFactory final : public pipeline::StreamerFactory {
    std::shared_ptr<pipeline::StreamerFactory> factory;
    mutable std::mutex mu;
    std::condition_variable cv;
    std::size_t opens = 0;

public:
    explicit OpenCountingStreamerFactory(
        std::shared_ptr<pipeline::StreamerFactory> factory
    ):
        factory(std::move(factory)) {}

    /// @returns the number of streamers opened so far.
    [[nodiscard]] std::size_t opened() const {
        std::lock_guard lock(this->mu);
        return this->opens;
    }

    /// @brief blocks until count streamers opened.
    void wait_opened(const std::size_t count) {
        std::unique_lock lock(this->mu);
        this->cv.wait(lock, [&] { return this->opens >= count; });
    }

    std::pair<std::unique_ptr<pipeline::Streamer>, x::errors::Error> open_streamer(
        synnax::framer::StreamerConfig config,
        const std::shared_ptr<freighter::Canceler> &canceler
    ) override {
        auto res = this->factory->open_streamer(std::move(config), canceler);
        if (res.second) return res;
        {
            std::lock_guard lock(this->mu);
            ++this->opens;
        }
        this->cv.notify_all();
        return res;
    }
};

/// @brief opens streamers of the frames that a spec pushes, which stand for a stream of
/// the Core.
class CoreFeed final : public pipeline::StreamerFactory {
    using Frames = std::shared_ptr<bypass::Subscription>;

    class Streamer final : public pipeline::Streamer {
        Frames frames;

    public:
        explicit Streamer(Frames frames): frames(std::move(frames)) {}

        std::pair<x::telem::Frame, x::errors::Error> read() override {
            x::telem::Frame frame;
            if (!this->frames->pop(frame))
                return {x::telem::Frame{}, freighter::STREAM_CLOSED};
            return {std::move(frame), x::errors::NIL};
        }

        void close_send() override { this->frames->close(); }

        x::errors::Error close() override { return x::errors::NIL; }

        x::errors::Error set_channels(
            const std::vector<synnax::channel::Key> &,
            const synnax::framer::Units &
        ) override {
            return x::errors::NIL;
        }
    };

    Frames frames = std::make_shared<bypass::Subscription>(
        std::vector<synnax::channel::Key>{}
    );

public:
    /// @brief gives frame to the streamer.
    void push(x::telem::Frame frame) const { this->frames->push(std::move(frame)); }

    std::pair<std::unique_ptr<pipeline::Streamer>, x::errors::Error> open_streamer(
        synnax::framer::StreamerConfig,
        const std::shared_ptr<freighter::Canceler> &
    ) override {
        return {std::make_unique<Streamer>(this->frames), x::errors::NIL};
    }
};

/// @brief runs Arc tasks whose Core streamer is always unreachable, so their input
/// comes only from the bypass bus.
class OutageTest : public ::testing::Test {
protected:
    std::shared_ptr<synnax::Synnax> client;
    std::shared_ptr<bypass::Bus> bus;
    std::shared_ptr<pipeline::testutil::WriterFactory> mock_writer;
    /// @brief opens control streamers that read the bus.
    std::shared_ptr<OpenCountingStreamerFactory> streamers;
    std::shared_ptr<task::MockContext> ctx;

    void SetUp() override {
        this->client = std::make_shared<synnax::Synnax>(new_test_client());
        this->bus = std::make_shared<bypass::Bus>();
        this->mock_writer = std::make_shared<pipeline::testutil::WriterFactory>();
        auto unreachable = std::make_shared<pipeline::testutil::StreamerFactory>(
            std::vector(10000, freighter::UNREACHABLE),
            std::make_shared<std::vector<pipeline::testutil::StreamerConfig>>(
                std::vector<pipeline::testutil::StreamerConfig>{
                    {std::make_shared<std::vector<x::telem::Frame>>(),
                     {},
                     x::errors::NIL}
                }
            )
        );
        this->streamers = std::make_shared<OpenCountingStreamerFactory>(
            std::make_shared<bypass::pipeline::StreamerFactory>(
                std::move(unreachable),
                this->bus,
                x::control::WriterSubject{},
                x::breaker::Config{
                    .name = "arc_test",
                    .base_interval = x::telem::MILLISECOND,
                    .max_retries = 2,
                    .scale = 1,
                    .max_interval = x::telem::MILLISECOND,
                }
            )
        );
        this->ctx = std::make_shared<task::MockContext>(this->client);
    }

    /// @brief creates a virtual channel.
    [[nodiscard]] synnax::channel::Channel
    create_channel(const std::string &name, const x::telem::DataType &data_type) const {
        return ASSERT_NIL_P(this->client->channels.create(
            make_unique_channel_name(name),
            data_type,
            true
        ));
    }

    /// @brief creates a virtual FLOAT32 channel whose samples are in unit.
    [[nodiscard]] synnax::channel::Channel
    create_channel_in(const std::string &name, const std::string &unit) const {
        synnax::channel::Channel ch;
        ch.name = make_unique_channel_name(name);
        ch.data_type = x::telem::FLOAT32_T;
        ch.is_virtual = true;
        ch.unit = unit;
        EXPECT_NIL(this->client->channels.create(ch));
        return ch;
    }

    /// @brief creates a virtual FLOAT32 channel that is in kPa and was in Pa.
    [[nodiscard]] synnax::channel::Channel create_moved(const std::string &name) const {
        const auto ch = this->create_channel(name, x::telem::FLOAT32_T);
        dispatch(ch, {{"type", "set_unit"}, {"set_unit", {{"unit", "kPa"}}}});
        dispatch(
            ch,
            {{"type", "label_unit"}, {"label_unit", {{"key", 0}, {"unit", "Pa"}}}}
        );
        return ASSERT_NIL_P(this->client->channels.retrieve(ch.key));
    }

    /// @brief creates a calculated channel that returns expression.
    [[nodiscard]] synnax::channel::Channel
    create_calculated(const std::string &name, const std::string &expression) const {
        return ASSERT_NIL_P(create_calculated_channel(
            *this->client,
            make_unique_channel_name(name),
            "return " + expression
        ));
    }

    /// @brief creates a stored channel.
    [[nodiscard]] synnax::channel::Channel
    create_stored(const std::string &name) const {
        return ::driver::arc::create_stored(this->client, name, x::telem::FLOAT64_T);
    }

    /// @brief creates a calculated channel that applies operation to expression, with
    /// primary as the channel whose samples time it.
    [[nodiscard]] synnax::channel::Channel create_reduced(
        const std::string &operation,
        const std::string &expression,
        const synnax::channel::Channel &primary
    ) const {
        const auto res = ASSERT_NIL_P(post_api(
            "/calculation/create",
            {{"calculations",
              nlohmann::json::array(
                  {{{"name", make_unique_channel_name(operation)},
                    {"calculation",
                     {{"expression", "return " + expression},
                      {"primary", primary.key},
                      {"operations", nlohmann::json::array({{{"type", operation}}})}}}}}
              )}}
        ));
        return ASSERT_NIL_P(this->client->channels.retrieve(
            res.at("calculations").at(0).at("output").get<synnax::channel::Key>()
        ));
    }

    /// @brief publishes values of ch at stamps, as a local task that writes only ch.
    void publish_timed(
        const synnax::channel::Channel &ch,
        const std::vector<double> &values,
        const std::vector<x::telem::Timestamp> &stamps
    ) const {
        x::telem::Frame frame(ch.key, x::telem::Series(values));
        frame.emplace_time(0, x::telem::Series(stamps));
        this->bus->publish(frame, bypass::Origin(ch.key, {{ch.key}}));
    }

    /// @brief stores value of ch at stamp in the Core.
    void store(
        const synnax::channel::Channel &ch,
        const double value,
        const x::telem::Timestamp stamp
    ) const {
        auto writer = ASSERT_NIL_P(
            this->client->telem.open_writer(timed_writer_config({ch.key}, stamp))
        );
        x::telem::Frame frame(ch.key, x::telem::Series(value));
        frame.emplace_time(0, x::telem::Series(stamp));
        ASSERT_NIL(writer.write(frame));
        ASSERT_NIL_P(writer.commit());
        ASSERT_NIL(writer.close());
    }

    /// @brief a value that the task wrote, with its stamp in nanoseconds.
    using Written = std::pair<double, std::int64_t>;

    /// @brief returns each sample that the task wrote to ch, with its time.
    [[nodiscard]] std::vector<Written>
    written(const synnax::channel::Channel &ch) const {
        const auto groups = this->mock_writer->last_config().time_groups;
        const auto group = std::ranges::find_if(groups, [&](const auto &keys) {
            return std::ranges::contains(keys, ch.key);
        });
        return this->written_with(ch, [&](const x::telem::Frame &fr) {
            return group == groups.end() ? nullptr : fr.time(group - groups.begin());
        });
    }

    /// @brief returns each sample that the task wrote to ch, with the timestamp that it
    /// wrote to stamps in the same frame.
    [[nodiscard]] std::vector<Written> written(
        const synnax::channel::Channel &ch,
        const synnax::channel::Channel &stamps
    ) const {
        return this->written_with(ch, [&](const x::telem::Frame &fr) {
            return find_series(fr, stamps.key);
        });
    }

    /// @brief expects the task to write samples to ch, with their times, and no others.
    void expect_written(
        const synnax::channel::Channel &ch,
        const std::vector<Written> &samples
    ) const {
        EXPECT_EVENTUALLY_GE(this->written(ch).size(), samples.size());
        EXPECT_EQ(this->written(ch), samples);
    }

    /// @brief returns three stamps a millisecond apart, from now.
    [[nodiscard]] static std::vector<x::telem::Timestamp> three_stamps() {
        const auto now = x::telem::Timestamp::now();
        return {
            now,
            now + x::telem::MILLISECOND,
            now + x::telem::MILLISECOND * 2,
        };
    }

    /// @brief creates a task that runs source.
    [[nodiscard]] std::unique_ptr<arc::Task> create_task(
        const std::string &source,
        const std::int64_t loop_budget = ::arc::runtime::wasm::DEFAULT_LOOP_BUDGET,
        std::shared_ptr<pipeline::StreamerFactory> watch_factory = nullptr,
        std::shared_ptr<pipeline::StreamerFactory> control_factory = nullptr,
        nlohmann::json config = nlohmann::json::object(),
        UnitUses units = {}
    ) const {
        synnax::arc::AutomationArc arc_prog{
            {.name = make_unique_channel_name("outage_test"), .units = std::move(units)}
        };
        arc_prog.source = synnax::arc::TextSource{
            .text = ::arc::text::Text{.raw = source}
        };
        EXPECT_NIL(create_automation(this->client, arc_prog));
        const auto rack = ASSERT_NIL_P(
            this->client->racks.create(make_unique_channel_name("arc_outage_rack"))
        );
        synnax::task::Task task_meta{
            .rack = rack.key,
            .name = "arc_outage_test",
            .type = "arc_runtime",
        };
        config["arc_key"] = arc_prog.key.to_string();
        task_meta.config = std::move(config);
        auto parser = x::json::Parser(task_meta.config);
        auto task_cfg = ASSERT_NIL_P(arc::TaskConfig::parse(this->client, parser));
        task_cfg.loop_budget = loop_budget;
        if (control_factory == nullptr) control_factory = this->streamers;
        return ASSERT_NIL_P(
            arc::Task::create(
                task_meta,
                this->ctx,
                task_cfg,
                test_keys(),
                std::make_shared<bypass::pipeline::WriterFactory>(
                    this->mock_writer,
                    this->bus,
                    std::make_shared<control::States>(),
                    0,
                    [client = this->client](
                        const std::vector<synnax::channel::Key> &keys,
                        const std::shared_ptr<freighter::Canceler> &canceler
                    ) { return client->channels.retrieve(keys, canceler); }
                ),
                std::move(control_factory),
                nullptr,
                std::move(watch_factory)
            )
        );
    }

    /// @brief applies action to the channel ch.
    static void dispatch(const synnax::channel::Channel &ch, nlohmann::json action) {
        ASSERT_NIL_P(post_api(
            "/channel/dispatch",
            {{"key", ch.key}, {"actions", nlohmann::json::array({std::move(action)})}}
        ));
    }

    /// @brief sets the expression of the calculation whose output is the calculated
    /// channel ch.
    static void
    set_expression(const synnax::channel::Channel &ch, const std::string &expression) {
        const auto found = ASSERT_NIL_P(post_api(
            "/calculation/retrieve",
            {{"where", {{"output", {{"eq", ch.key}}}}}}
        ));
        const auto &calculations = found.at("calculations");
        ASSERT_EQ(calculations.size(), 1) << found;
        nlohmann::json action = {
            {"type", "set_expression"},
            {"set_expression", {{"expression", "return " + expression}}},
        };
        ASSERT_NIL_P(post_api(
            "/calculation/dispatch",
            {{"key", calculations.at(0).at("key")},
             {"actions", nlohmann::json::array({std::move(action)})}}
        ));
    }

    /// @brief waits out the reload that the watch of a task asks for when it opens, so
    /// that only a later edit can reload. No event shows when that reload ends, so it
    /// waits ten times the default reload delay.
    static void wait_out_open_reload() {
        std::this_thread::sleep_for(std::chrono::seconds(1));
    }

    /// @brief returns the message of the first warning that the task sent, or an
    /// empty string.
    [[nodiscard]] std::string warning() const {
        auto statuses = this->ctx->snapshot();
        const auto found = find_status_by_variant(
            statuses,
            synnax::status::VARIANT_WARNING
        );
        return found == nullptr ? "" : found->message;
    }

    /// @returns the number of warnings with message that the task sent.
    [[nodiscard]] std::size_t warnings(const std::string &message) const {
        const auto statuses = this->ctx->snapshot();
        return std::ranges::count_if(statuses, [&](const auto &status) {
            return status.variant == synnax::status::VARIANT_WARNING &&
                   status.message == message;
        });
    }

    /// @brief starts task and waits until its streamer reads the bus. The wait has no
    /// deadline, so that a stall of the test process cannot fail it.
    void start(arc::Task &task) const {
        const auto opens = this->streamers->opened();
        task.start("test_start");
        this->streamers->wait_opened(opens + 1);
    }

    /// @brief publishes a single sample of key to the bus.
    template<typename T>
    void publish(const synnax::channel::Key key, const T value) const {
        this->bus->publish(x::telem::Frame(key, x::telem::Series(value)));
    }

    /// @brief returns true if the task wrote value to key.
    template<typename T>
    [[nodiscard]] bool wrote(const synnax::channel::Key key, const T value) const {
        return std::ranges::any_of(
            this->mock_writer->writes->snapshot(),
            [&](const auto &fr) {
                return fr.contains(key) && fr.template at<T>(key, 0) == value;
            }
        );
    }

private:
    /// @brief returns the series of key in fr, or null when fr has none.
    static const x::telem::Series *
    find_series(const x::telem::Frame &fr, const synnax::channel::Key key) {
        for (std::size_t i = 0; i < fr.size(); i++)
            if (fr.channels->at(i) == key) return &fr.series->at(i);
        return nullptr;
    }

    /// @brief returns each sample that the task wrote to ch, with its stamp in the
    /// series that stamps_of returns for a frame. A frame without either has none.
    template<typename StampsOf>
    [[nodiscard]] std::vector<Written>
    written_with(const synnax::channel::Channel &ch, const StampsOf &stamps_of) const {
        std::vector<Written> samples;
        for (const auto &fr: this->mock_writer->writes->snapshot()) {
            const x::telem::Series *data = find_series(fr, ch.key);
            const x::telem::Series *time = stamps_of(fr);
            if (data == nullptr || time == nullptr) continue;
            EXPECT_EQ(data->size(), time->size());
            const auto values = data->values<double>();
            const auto stamps = time->values<std::int64_t>();
            for (std::size_t i = 0; i < std::min(values.size(), stamps.size()); i++)
                samples.emplace_back(values[i], stamps[i]);
        }
        return samples;
    }
};

/// @brief it should move a stage on a calculated channel that it computes from base
/// inputs while the Core is unreachable.
TEST_F(OutageTest, MovesStageOnCalculatedChannel) {
    const auto start = this->create_channel("start", x::telem::UINT8_T);
    const auto pressure = this->create_channel("pressure", x::telem::FLOAT32_T);
    const auto valve = this->create_channel("valve", x::telem::INT64_T);
    const auto doubled = this->create_calculated("doubled", pressure.name + " * 2");
    const auto task = this->create_task(
        "sequence main() {\n"
        "    stage pressurize {\n"
        "        1 -> " +
        valve.name + "\n        " + doubled.name + " -> " + doubled.name +
        " > 50 => next\n"
        "    }\n"
        "    stage idle {\n"
        "        0 -> " +
        valve.name + "\n    }\n}\n" + start.name + " => main()\n"
    );
    this->start(*task);
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    this->publish(start.key, static_cast<uint8_t>(1));
    ASSERT_EVENTUALLY_TRUE(this->wrote(valve.key, int64_t{1}));
    this->publish(pressure.key, 10.0f);
    this->publish(pressure.key, 30.0f);
    ASSERT_EVENTUALLY_TRUE(this->wrote(valve.key, int64_t{0}));
}

/// @brief it should compute a calculated channel only from inputs read since the last
/// start.
TEST_F(OutageTest, RestartClearsCalculations) {
    const auto a = this->create_channel("a", x::telem::FLOAT32_T);
    const auto b = this->create_channel("b", x::telem::FLOAT32_T);
    const auto out = this->create_channel("out", x::telem::FLOAT32_T);
    const auto sum = this->create_calculated("sum", a.name + " + " + b.name);
    const auto task = this->create_task(sum.name + " -> " + out.name);
    this->start(*task);
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    this->publish(a.key, 40.0f);
    this->publish(b.key, 5.0f);
    ASSERT_EVENTUALLY_TRUE(this->wrote(out.key, 45.0f));
    task->stop("test_stop", true);
    this->start(*task);
    this->publish(b.key, 20.0f);
    this->publish(a.key, 1.0f);
    ASSERT_EVENTUALLY_TRUE(this->wrote(out.key, 21.0f));
    ASSERT_FALSE(this->wrote(out.key, 60.0f));
}

/// @brief it should configure and compute an Arc task in the config shape that
/// v0.62.1 stores, whose program reads a calculation over a stored channel and a
/// virtual one. v0.62.1 ran it, as the Core streamed the calculation, and the Driver
/// now computes the calculation through a join.
TEST_F(OutageTest, RunsAV0621TaskOverACalculationOfAStoredInput) {
    const auto a = this->create_stored("a");
    const auto b = this->create_channel("b", x::telem::FLOAT64_T);
    const auto out = this->create_channel("out", x::telem::FLOAT64_T);
    const auto sum = this->create_calculated("sum", a.name + " + " + b.name);
    // The task config exactly as v0.62.1 stores it (arc task config v4), but for its
    // arc_key, which create_task sets.
    const auto task = this->create_task(
        sum.name + " -> " + out.name,
        ::arc::runtime::wasm::DEFAULT_LOOP_BUDGET,
        nullptr,
        nullptr,
        nlohmann::json{
            {"key", "8f8e3c0e-1c1a-4f6e-9a39-6d1f3f6b2a10"},
            {"auto_start", false},
            {"data_saving_disabled", false},
            {"hash", ""},
            {"performance", "auto"},
        }
    );
    this->start(*task);
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    this->publish(b.key, 5.0);
    this->publish_timed(a, {40}, {x::telem::Timestamp::now()});
    ASSERT_EVENTUALLY_TRUE(this->wrote(out.key, 45.0));
    EXPECT_EQ(this->warning(), "");
}

/// @brief it should give each reduced result one sample a frame, stamped at the last
/// sample that it reduced.
TEST_F(OutageTest, StampsReducedCalculations) {
    const auto a = this->create_stored("a");
    // The lowest and the highest sample are in the first frame.
    const std::vector<std::tuple<std::string, double, double>> cases{
        {"avg", 3, 3.5},
        {"min", 1, 1},
        {"max", 6, 6},
    };
    std::string source;
    std::vector<synnax::channel::Channel> outs;
    for (const auto &c: cases) {
        const auto &operation = std::get<0>(c);
        const auto calculated = this->create_reduced(operation, a.name, a);
        outs.push_back(this->create_stored("out_" + operation));
        source += calculated.name + " -> " + outs.back().name + "\n";
    }
    const auto task = this->create_task(source);
    this->start(*task);
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    const auto stamps = three_stamps();
    std::vector<x::telem::Timestamp> later;
    later.reserve(stamps.size());
    for (const auto stamp: stamps)
        later.push_back(stamp + x::telem::MILLISECOND * 3);
    this->publish_timed(a, {1, 2, 6}, stamps);
    this->publish_timed(a, {4, 5, 3}, later);
    for (std::size_t i = 0; i < cases.size(); i++) {
        const auto &[_, first, second] = cases[i];
        this->expect_written(
            outs[i],
            {{first, stamps[2].nanoseconds()}, {second, later[2].nanoseconds()}}
        );
    }
}

/// @brief it should give a calculation of an averaged one the stamp of the average.
TEST_F(OutageTest, StampsACalculationOfAnAveragedOne) {
    const auto a = this->create_stored("a");
    const auto out = this->create_stored("out");
    const auto average = this->create_reduced("avg", a.name, a);
    const auto outer = this->create_calculated("outer", average.name + " + 1");
    const auto task = this->create_task(outer.name + " -> " + out.name);
    this->start(*task);
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    const auto stamps = three_stamps();
    this->publish_timed(a, {1, 2, 6}, stamps);
    this->expect_written(out, {{4, stamps[2].nanoseconds()}});
}

/// @brief it should stamp the average of inputs on two clocks by the primary input.
TEST_F(OutageTest, StampsAnAverageOfTwoClocksByThePrimary) {
    const auto a = this->create_stored("a");
    const auto b = this->create_stored("b");
    const auto out = this->create_stored("out");
    const auto average = this->create_reduced("avg", a.name + " + " + b.name, a);
    const auto task = this->create_task(average.name + " -> " + out.name);
    this->start(*task);
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    const auto stamps = three_stamps();
    this->publish_timed(b, {10}, {stamps[0] - x::telem::MILLISECOND});
    this->publish_timed(a, {1, 2, 6}, stamps);
    this->expect_written(out, {{13, stamps[2].nanoseconds()}});
}

/// @brief it should give an Arc that the time of a calculation fires the value of the
/// same sample, for a base on a clock of the Core and for one that a local task
/// publishes with the time of its group.
TEST_F(OutageTest, ReadsTheValueOfTheSampleWhoseTimeFiredIt) {
    using Publish = std::function<
        void(const std::vector<double> &, const std::vector<x::telem::Timestamp> &)>;
    // A quoted calculation has a space in its name.
    const auto check = [&](const bool quoted,
                           const synnax::channel::Channel &base,
                           const Publish &publish,
                           const std::shared_ptr<CoreFeed> &core = nullptr) {
        const auto value = this->create_calculated(
            quoted ? "temp f" : "temp_f",
            base.name + " * 2"
        );
        const auto read = quoted ? "'" + value.name + "'" : value.name;
        const auto stamp = this->create_calculated(
            "temp_f_time",
            "time.of(" + read + ")"
        );
        const auto kept = this->create_channel("kept", x::telem::FLOAT64_T);
        const auto kept_time = this->create_channel("kept_time", x::telem::TIMESTAMP_T);
        const auto task = this->create_task(
            "func keep() {\n    " + kept.name + " = " + read + "\n    " +
                kept_time.name + " = " + stamp.name + "\n}\n\n" + stamp.name +
                " -> keep()",
            ::arc::runtime::wasm::DEFAULT_LOOP_BUDGET,
            nullptr,
            core
        );
        if (core == nullptr)
            this->start(*task);
        else
            task->start("test_start");
        x::defer::defer stop([&] { task->stop("test_stop", true); });
        const auto now = x::telem::Timestamp::now();
        std::vector<x::telem::Timestamp> stamps;
        std::vector<Written> expected;
        for (int i = 0; i < 6; i++) {
            stamps.push_back(now + x::telem::MILLISECOND * i);
            expected.emplace_back(2.0 * (i + 1), stamps.back().nanoseconds());
        }
        for (std::size_t i = 0; i < 3; i++) {
            publish({static_cast<double>(i + 1)}, {stamps[i]});
            EXPECT_EVENTUALLY_GE(this->written(kept, kept_time).size(), i + 1);
            EXPECT_EQ(
                this->written(kept, kept_time),
                (std::vector<Written>{
                    expected.begin(),
                    expected.begin() + static_cast<std::ptrdiff_t>(i) + 1
                })
            );
        }
        // One frame of several samples: the Arc sees the newest of both.
        publish({4, 5, 6}, {stamps[3], stamps[4], stamps[5]});
        ASSERT_EVENTUALLY_TRUE([&] {
            const auto got = this->written(kept, kept_time);
            return !got.empty() && got.back() == expected.back();
        }());
        for (const auto &got: this->written(kept, kept_time))
            EXPECT_TRUE(std::ranges::contains(expected, got))
                << got.first << " at " << got.second;
    };
    {
        SCOPED_TRACE("from the Core");
        const auto base = this->create_stored("temp_a");
        const auto core = std::make_shared<CoreFeed>();
        std::uint32_t alignment = 0;
        check(
            false,
            base,
            [&](const auto &values, const auto &stamps) {
                x::telem::Frame frame(1);
                add_samples(
                    frame,
                    base,
                    stamps,
                    values,
                    x::telem::Alignment(1, alignment)
                );
                core->push(std::move(frame));
                alignment += static_cast<std::uint32_t>(values.size());
            },
            core
        );
    }
    {
        SCOPED_TRACE("from a local task");
        const auto base = this->create_stored("temp_b");
        this->bus->open_writer(base.key);
        check(true, base, [&](const auto &values, const auto &stamps) {
            this->publish_timed(base, values, stamps);
        });
        this->bus->close_writer(base.key);
    }
}

/// @brief it should hold the stored sample of an input that wrote its last one before
/// the task started.
TEST_F(OutageTest, HoldsTheStoredSampleOfAQuietInput) {
    const auto a = this->create_stored("a");
    const auto offset = this->create_stored("offset");
    const auto out = this->create_stored("out");
    const auto now = x::telem::Timestamp::now();
    ASSERT_NO_FATAL_FAILURE(this->store(offset, 100, now - x::telem::HOUR));
    const auto sum = this->create_calculated("sum", a.name + " + " + offset.name);
    const auto task = this->create_task(sum.name + " -> " + out.name);
    this->start(*task);
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    // The samples that arrive before the stored one is read give no output.
    std::uint32_t i = 0;
    ASSERT_EVENTUALLY_TRUE([&] {
        this->publish_timed(
            a,
            {5},
            {now + x::telem::MILLISECOND * static_cast<int>(i)}
        );
        i++;
        return !this->written(out).empty();
    }());
    EXPECT_EQ(this->written(out).front().first, 105);
}

/// @brief it should give the first live sample after a start an output at its stamp,
/// with the stored sample of a quiet input, when no other sample follows.
TEST_F(OutageTest, GivesTheFirstSampleAfterAStartAnOutput) {
    const auto setpoint = this->create_stored("setpoint");
    const auto offset = this->create_stored("offset");
    const auto out = this->create_stored("out");
    const auto now = x::telem::Timestamp::now();
    ASSERT_NO_FATAL_FAILURE(this->store(offset, 100, now - x::telem::HOUR));
    const auto sum = this->create_calculated(
        "sum",
        setpoint.name + " + " + offset.name
    );
    const auto task = this->create_task(sum.name + " -> " + out.name);
    this->start(*task);
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    this->publish_timed(setpoint, {5}, {now});
    this->expect_written(out, {{105, now.nanoseconds()}});
}

/// @brief it should stop while a read of a stored sample is in flight, and read the
/// sample again after the next start.
TEST_F(OutageTest, ReadsTheStoredSampleAgainAfterAStopDuringTheRead) {
    const auto a = this->create_stored("a");
    const auto offset = this->create_stored("offset");
    const auto out = this->create_stored("out");
    const auto now = x::telem::Timestamp::now();
    ASSERT_NO_FATAL_FAILURE(this->store(offset, 100, now - x::telem::HOUR));
    const auto sum = this->create_calculated("sum", a.name + " + " + offset.name);
    const auto task = this->create_task(sum.name + " -> " + out.name);
    std::uint32_t i = 0;
    const auto publish = [&] {
        const auto stamp = now + x::telem::MILLISECOND * static_cast<int>(i);
        this->publish_timed(a, {5}, {stamp});
        i++;
    };
    for (int stops = 0; stops < 5; stops++) {
        this->start(*task);
        publish();
        task->stop("test_stop", true);
    }
    const auto before = this->written(out).size();
    this->start(*task);
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    ASSERT_EVENTUALLY_TRUE([&] {
        publish();
        return this->written(out).size() > before;
    }());
    std::set<std::int64_t> stamps;
    for (const auto &[value, stamp]: this->written(out)) {
        EXPECT_EQ(value, 105);
        EXPECT_TRUE(stamps.insert(stamp).second) << "two outputs at " << stamp;
    }
}

/// @brief it should pair two stored channels of one local task sample by
/// sample, from the stored samples to the live ones, and give each stamp once.
TEST_F(OutageTest, JoinsTwoStoredChannelsOfOneLocalTask) {
    const auto a = this->create_stored("a"), b = this->create_stored("b");
    const auto out = this->create_stored("out");
    const auto start = x::telem::Timestamp::now() - x::telem::SECOND;
    const auto at = [&](const int k) { return start + x::telem::MILLISECOND * 10 * k; };
    // Sample k gives a - b = 9k. A pair of two samples gives a value that no k gives.
    const auto frame_of = [&](const int from, const int to) {
        std::vector<double> as, bs;
        std::vector<x::telem::Timestamp> stamps;
        for (int k = from; k < to; k++) {
            as.push_back(10 * k);
            bs.push_back(k);
            stamps.push_back(at(k));
        }
        x::telem::Frame frame(2);
        x::telem::Series a_data(as), b_data(bs), time(stamps);
        a_data.alignment = b_data.alignment = time.alignment = x::telem::Alignment(
            1,
            static_cast<std::uint32_t>(from)
        );
        frame.emplace(a.key, std::move(a_data));
        frame.emplace(b.key, std::move(b_data));
        frame.emplace_time(0, std::move(time));
        return frame;
    };
    constexpr int STORED = 20;
    auto writer = ASSERT_NIL_P(
        this->client->telem.open_writer(timed_writer_config({a.key, b.key}, at(0)))
    );
    ASSERT_NIL(writer.write(frame_of(0, STORED)));
    ASSERT_NIL_P(writer.commit());
    ASSERT_NIL(writer.close());

    const auto diff = this->create_calculated("diff", a.name + " - " + b.name);
    const auto task = this->create_task(diff.name + " -> " + out.name);
    this->start(*task);
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    const bypass::Origin origin(7, {{a.key, b.key}});
    // The first live samples are stored ones that arrive again.
    int k = STORED - 5;
    ASSERT_EVENTUALLY_TRUE([&] {
        this->bus->publish(frame_of(k, k + 1), origin);
        k++;
        return this->written(out).size() >= 10;
    }());
    std::set<std::int64_t> stamps;
    for (const auto &[value, stamp]: this->written(out)) {
        EXPECT_TRUE(stamps.insert(stamp).second) << "two outputs at " << stamp;
        const auto sample = (stamp - at(0).nanoseconds()) /
                            (x::telem::MILLISECOND * 10).nanoseconds();
        EXPECT_EQ(value, static_cast<double>(9 * sample)) << "at sample " << sample;
    }
}

/// @brief it should give an Arc each sample of the primary input once, beside a plain
/// and an averaged calculation of it, each with its own stamps.
TEST_F(OutageTest, StampsTwoCalculationsBesideThePrimary) {
    const auto a = this->create_stored("a");
    const auto direct_out = this->create_stored("direct_out");
    const auto average_out = this->create_stored("average_out");
    const auto plain_out = this->create_stored("plain_out");
    const auto direct = this->create_calculated("direct", a.name + " * 2");
    const auto average = this->create_reduced("avg", a.name, a);
    const auto task = this->create_task(
        a.name + " -> " + plain_out.name + "\n" + direct.name + " -> " +
        direct_out.name + "\n" + average.name + " -> " + average_out.name
    );
    this->start(*task);
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    const auto stamps = three_stamps();
    const auto t0 = stamps[0].nanoseconds(), t1 = stamps[1].nanoseconds(),
               t2 = stamps[2].nanoseconds();
    this->publish_timed(a, {1, 2, 6}, stamps);
    this->expect_written(plain_out, {{1, t0}, {2, t1}, {6, t2}});
    this->expect_written(direct_out, {{2, t0}, {4, t1}, {12, t2}});
    this->expect_written(average_out, {{3, t2}});
}

/// @brief it should stamp the average of a virtual channel at its arrival.
TEST_F(OutageTest, StampsAnAverageOfAVirtualChannelAtArrival) {
    const auto a = this->create_channel("a", x::telem::FLOAT64_T);
    const auto out = this->create_stored("out");
    const auto average = this->create_reduced("avg", a.name, a);
    const auto task = this->create_task(average.name + " -> " + out.name);
    this->start(*task);
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    const auto start = x::telem::Timestamp::now().nanoseconds();
    this->bus->publish(
        x::telem::Frame(a.key, x::telem::Series(std::vector<double>{1, 2, 6}))
    );
    ASSERT_EVENTUALLY_EQ(this->written(out).size(), 1);
    const auto [value, stamp] = this->written(out)[0];
    EXPECT_EQ(value, 3);
    EXPECT_GE(stamp, start);
}

/// @brief it should use no value or stamp from before a restart in an averaged result.
TEST_F(OutageTest, RestartClearsTheStampsOfAnAverage) {
    const auto a = this->create_stored("a");
    const auto out = this->create_stored("out");
    const auto average = this->create_reduced("avg", a.name, a);
    const auto task = this->create_task(average.name + " -> " + out.name);
    this->start(*task);
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    const auto before = three_stamps();
    this->publish_timed(a, {1, 2, 6}, before);
    ASSERT_EVENTUALLY_EQ(this->written(out).size(), 1);
    task->stop("test_stop", true);
    this->start(*task);
    const auto after = three_stamps();
    this->publish_timed(a, {10, 20, 60}, after);
    this->expect_written(
        out,
        {{3, before[2].nanoseconds()}, {30, after[2].nanoseconds()}}
    );
}

/// @brief it should warn and keep running when a calculation fails.
TEST_F(OutageTest, WarnsOnFailedCalculation) {
    const auto a = this->create_channel("a", x::telem::FLOAT32_T);
    const auto out = this->create_channel("out", x::telem::FLOAT32_T);
    const auto doubled = this->create_calculated("doubled", a.name + " * 2");
    const auto task = this->create_task(doubled.name + " -> " + out.name, 1);
    this->start(*task);
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    this->publish(a.key, 1.0f);
    ASSERT_EVENTUALLY_TRUE([&] {
        auto statuses = this->ctx->snapshot();
        return find_status_by_variant(statuses, synnax::status::VARIANT_WARNING) !=
               nullptr;
    }());
    auto statuses = this->ctx->snapshot();
    const auto warning = find_status_by_variant(
        statuses,
        synnax::status::VARIANT_WARNING
    );
    expect_status(*warning, synnax::status::VARIANT_WARNING, true);
    EXPECT_EQ(warning->message, "Failed to run calculation");
    EXPECT_EQ(find_status_by_variant(statuses, synnax::status::VARIANT_ERROR), nullptr);
}

/// @brief it should compute calculations after two stops that run at once.
TEST_F(OutageTest, ComputesAfterConcurrentStops) {
    const auto a = this->create_channel("a", x::telem::FLOAT32_T);
    const auto out = this->create_channel("out", x::telem::FLOAT32_T);
    const auto doubled = this->create_calculated("doubled", a.name + " * 2");
    const auto task = this->create_task(doubled.name + " -> " + out.name);
    this->start(*task);
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    this->publish(a.key, 1.0f);
    ASSERT_EVENTUALLY_TRUE(this->wrote(out.key, 2.0f));
    std::thread other([&] { task->stop("", true); });
    task->stop("test_stop", true);
    other.join();
    this->start(*task);
    this->publish(a.key, 3.0f);
    ASSERT_EVENTUALLY_TRUE(this->wrote(out.key, 6.0f));
}

/// @brief it should apply an edit of a calculated channel's expression while the task
/// runs, and keep the state of the Arc.
TEST_F(OutageTest, ReloadsEditedExpression) {
    const auto start = this->create_channel("start", x::telem::UINT8_T);
    const auto pressure = this->create_channel("pressure", x::telem::FLOAT32_T);
    const auto valve = this->create_channel("valve", x::telem::INT64_T);
    const auto scaled = this->create_calculated("scaled", pressure.name + " * 2");
    const auto task = this->create_task(
        "sequence main() {\n"
        "    stage pressurize {\n"
        "        1 -> " +
        valve.name + "\n        " + scaled.name + " -> " + scaled.name +
        " > 50 => next\n"
        "    }\n"
        "    stage idle {\n"
        "        0 -> " +
        valve.name + "\n    }\n}\n" + start.name + " => main()\n"
    );
    this->start(*task);
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    this->publish(start.key, static_cast<uint8_t>(1));
    ASSERT_EVENTUALLY_TRUE(this->wrote(valve.key, int64_t{1}));
    this->publish(pressure.key, 6.0f);
    wait_out_open_reload();
    this->set_expression(scaled, pressure.name + " * 10");
    // The sequence leaves its first stage only if the runtime kept its state.
    ASSERT_EVENTUALLY_TRUE([&] {
        this->publish(pressure.key, 6.0f);
        return this->wrote(valve.key, int64_t{0});
    }());
}

/// @brief it should apply an edit of a nested calculated channel that changes the
/// channels the task streams.
TEST_F(OutageTest, ReloadsEditedNestedCalculation) {
    const auto a = this->create_channel("a", x::telem::FLOAT32_T);
    const auto b = this->create_channel("b", x::telem::FLOAT32_T);
    const auto out = this->create_channel("out", x::telem::FLOAT32_T);
    const auto inner = this->create_calculated("inner", a.name + " * 2");
    const auto outer = this->create_calculated("outer", inner.name + " + 1");
    const auto task = this->create_task(outer.name + " -> " + out.name);
    this->start(*task);
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    this->publish(a.key, 1.0f);
    ASSERT_EVENTUALLY_TRUE(this->wrote(out.key, 3.0f));
    wait_out_open_reload();
    this->set_expression(inner, b.name + " * 3");
    ASSERT_EVENTUALLY_TRUE([&] {
        this->publish(b.key, 2.0f);
        return this->wrote(out.key, 7.0f);
    }());
}

/// @brief it should stream a calculated channel that reads a deleted one, instead of
/// computing it, as the Core cannot compute it either, and compute it again once a
/// nested channel is fixed.
TEST_F(OutageTest, StreamsCalculationOfDeletedChannel) {
    const auto a = this->create_channel("a", x::telem::FLOAT32_T);
    const auto out = this->create_channel("out", x::telem::FLOAT32_T);
    const auto inner = this->create_calculated("inner", a.name + " * 2");
    const auto middle = this->create_calculated("middle", inner.name + " * 1");
    const auto outer = this->create_calculated("outer", middle.name + " + 1");
    const auto task = this->create_task(outer.name + " -> " + out.name);
    this->start(*task);
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    this->publish(a.key, 1.0f);
    ASSERT_EVENTUALLY_TRUE(this->wrote(out.key, 3.0f));
    ASSERT_NIL_P(
        post_api("/channel/delete", {{"keys", nlohmann::json::array({inner.key})}})
    );
    ASSERT_EVENTUALLY_TRUE([&] {
        this->publish(outer.key, 42.0f);
        return this->wrote(out.key, 42.0f);
    }());
    this->set_expression(middle, a.name + " * 5");
    ASSERT_EVENTUALLY_TRUE([&] {
        this->publish(a.key, 1.0f);
        return this->wrote(out.key, 6.0f);
    }());
}

/// @brief it should keep its calculations and warn when it cannot load them again.
TEST_F(OutageTest, KeepsCalculationsWhenReloadFails) {
    const auto a = this->create_channel("a", x::telem::FLOAT32_T);
    const auto out = this->create_channel("out", x::telem::FLOAT32_T);
    const auto doubled = this->create_calculated("doubled", a.name + " * 2");
    const auto task = this->create_task(doubled.name + " -> " + out.name);
    this->start(*task);
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    this->publish(a.key, 1.0f);
    ASSERT_EVENTUALLY_TRUE(this->wrote(out.key, 2.0f));
    // The Arc names the deleted channel, so it no longer compiles. A rename would not
    // do, as the Core edits the Arc text to the new name.
    ASSERT_NIL_P(
        post_api("/channel/delete", {{"keys", nlohmann::json::array({doubled.key})}})
    );
    ASSERT_EVENTUALLY_EQ(this->warning(), "Failed to reload calculations");
    this->publish(a.key, 4.0f);
    ASSERT_EVENTUALLY_TRUE(this->wrote(out.key, 8.0f));
}

/// @brief it should keep the calculation of a deleted channel that the Arc reads when
/// the Arc still compiles, as a new channel has the deleted channel's name.
TEST_F(OutageTest, KeepsCalculationOfDeletedChannelThatArcReads) {
    const auto a = this->create_channel("a", x::telem::FLOAT32_T);
    const auto out = this->create_channel("out", x::telem::FLOAT32_T);
    const auto doubled = this->create_calculated("doubled", a.name + " * 2");
    const auto task = this->create_task(doubled.name + " -> " + out.name);
    ASSERT_NIL_P(
        post_api("/channel/delete", {{"keys", nlohmann::json::array({doubled.key})}})
    );
    ASSERT_NIL_P(create_calculated_channel(
        *this->client,
        doubled.name,
        "return " + a.name + " * 3"
    ));
    this->start(*task);
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    ASSERT_EVENTUALLY_EQ(this->warning(), "Failed to reload calculations");
    this->publish(a.key, 1.0f);
    ASSERT_EVENTUALLY_TRUE(this->wrote(out.key, 2.0f));
}

/// @brief it should keep the calculation of a deleted channel that the Arc reads when
/// a channel it reads was deleted too.
TEST_F(OutageTest, KeepsNestedCalculationOfDeletedChannelThatArcReads) {
    const auto a = this->create_channel("a", x::telem::FLOAT32_T);
    const auto out = this->create_channel("out", x::telem::FLOAT32_T);
    const auto inner = this->create_calculated("inner", a.name + " * 2");
    const auto outer = this->create_calculated("outer", inner.name + " + 1");
    const auto task = this->create_task(outer.name + " -> " + out.name);
    ASSERT_NIL_P(post_api(
        "/channel/delete",
        {{"keys", nlohmann::json::array({inner.key, outer.key})}}
    ));
    ASSERT_NIL_P(create_calculated_channel(
        *this->client,
        outer.name,
        "return " + a.name + " * 3"
    ));
    this->start(*task);
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    ASSERT_EVENTUALLY_EQ(this->warning(), "Failed to reload calculations");
    this->publish(a.key, 2.0f);
    ASSERT_EVENTUALLY_TRUE(this->wrote(out.key, 5.0f));
    EXPECT_FALSE(this->wrote(out.key, 6.0f));
}

/// @brief it should drop a nested calculation that an edit leaves unread.
TEST_F(OutageTest, DropsCalculationNoLongerRead) {
    const auto a = this->create_channel("a", x::telem::FLOAT32_T);
    const auto out = this->create_channel("out", x::telem::FLOAT32_T);
    const auto inner = this->create_calculated("inner", a.name + " * 2");
    const auto outer = this->create_calculated("outer", inner.name + " + 1");
    const auto task = this->create_task(outer.name + " -> " + out.name);
    this->start(*task);
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    this->publish(a.key, 1.0f);
    ASSERT_EVENTUALLY_TRUE(this->wrote(out.key, 3.0f));
    this->set_expression(outer, a.name + " * 5");
    ASSERT_EVENTUALLY_TRUE([&] {
        this->publish(a.key, 1.0f);
        return this->wrote(out.key, 5.0f);
    }());
    EXPECT_EQ(this->warning(), "");
}

/// @brief it should keep a calculation and warn when the Core can no longer compile it,
/// as the Core keeps computing its last good version.
TEST_F(OutageTest, KeepsCalculationThatNoLongerCompiles) {
    const auto a = this->create_channel("a", x::telem::FLOAT32_T);
    const auto out = this->create_channel("out", x::telem::FLOAT32_T);
    const auto inner = this->create_calculated("inner", a.name + " * 2");
    const auto outer = this->create_calculated("outer", inner.name + " + " + a.name);
    const auto task = this->create_task(outer.name + " -> " + out.name);
    this->start(*task);
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    this->publish(a.key, 1.0f);
    ASSERT_EVENTUALLY_TRUE(this->wrote(out.key, 3.0f));
    // outer adds a float32 to the int64 that inner now returns, so it no longer
    // compiles.
    this->set_expression(inner, "i64(" + a.name + ") * 2");
    ASSERT_EVENTUALLY_EQ(this->warning(), "Failed to reload calculations");
    EXPECT_EQ(
        find_status_by_variant(this->ctx->snapshot(), synnax::status::VARIANT_WARNING)
            ->description,
        "The Arc keeps its previous calculations. The Core cannot compute " +
            outer.name + ". Fix its expression."
    );
    this->publish(a.key, 4.0f);
    ASSERT_EVENTUALLY_TRUE(this->wrote(out.key, 12.0f));
}

/// @brief it should retry a failed reload when the control streamer opens again.
TEST_F(OutageTest, RetriesFailedReloadWhenControlReopens) {
    const auto a = this->create_channel("a", x::telem::FLOAT32_T);
    const auto b = this->create_channel("b", x::telem::FLOAT32_T);
    const auto out = this->create_channel("out", x::telem::FLOAT32_T);
    const auto inner = this->create_calculated("inner", a.name + " * 2");
    const auto outer = this->create_calculated("outer", inner.name + " + 1");
    const auto control = std::make_shared<RejectingStreamerFactory>();
    const auto task = this->create_task(
        outer.name + " -> " + out.name,
        ::arc::runtime::wasm::DEFAULT_LOOP_BUDGET,
        nullptr,
        control
    );
    // The edit comes before the watch opens, so only the reload of the open fails.
    this->set_expression(inner, b.name + " * 3");
    task->start("test_start");
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    ASSERT_EVENTUALLY_GE(control->opens.load(), 1);
    ASSERT_EVENTUALLY_EQ(this->warning(), "Failed to reload calculations");
    // The failed reload keeps the old calculations.
    ASSERT_EVENTUALLY_TRUE([&] {
        control->push(x::telem::Frame(a.key, x::telem::Series(1.0f)));
        return this->wrote(out.key, 3.0f);
    }());
    control->fail = true;
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        [&] {
            const auto sets = control->sets->snapshot();
            return std::ranges::find(sets, std::vector{b.key}) != sets.end();
        }(),
        std::chrono::seconds(10),
        std::chrono::milliseconds(50)
    );
}

/// @brief it should not retry a reload that the Core rejected when the control streamer
/// opens again.
TEST_F(OutageTest, DoesNotRetryRejectedReloadWhenControlReopens) {
    const auto a = this->create_channel("a", x::telem::FLOAT32_T);
    const auto out = this->create_channel("out", x::telem::FLOAT32_T);
    const auto doubled = this->create_calculated("doubled", a.name + " * 2");
    const auto control = std::make_shared<RejectingStreamerFactory>();
    const auto task = this->create_task(
        doubled.name + " -> " + out.name,
        ::arc::runtime::wasm::DEFAULT_LOOP_BUDGET,
        nullptr,
        control
    );
    // The Arc names the deleted channel, so it no longer compiles. The delete comes
    // before the watch opens, so only the reload of the open fails.
    ASSERT_NIL_P(
        post_api("/channel/delete", {{"keys", nlohmann::json::array({doubled.key})}})
    );
    task->start("test_start");
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    ASSERT_EVENTUALLY_GE(control->opens.load(), 1);
    ASSERT_EVENTUALLY_EQ(this->warnings("Failed to reload calculations"), 1);
    control->fail = true;
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        [&] {
            control->push(x::telem::Frame(a.key, x::telem::Series(5.0f)));
            return this->wrote(out.key, 10.0f);
        }(),
        std::chrono::seconds(10),
        std::chrono::milliseconds(50)
    );
    // A retry would follow the reopen after the 100 ms reload delay.
    std::this_thread::sleep_for(std::chrono::milliseconds(500));
    EXPECT_EQ(this->warnings("Failed to reload calculations"), 1);
}

/// @brief it should name the unit of each channel that it reads at the open, and of
/// each channel that a reload adds, so a channel that stays keeps the unit it has.
TEST_F(OutageTest, NamesTheUnitsOfTheChannelsItReads) {
    const auto a = this->create_channel_in("a", "psi");
    const auto b = this->create_channel_in("b", "kPa");
    const auto out = this->create_channel_in("out", "bar");
    const auto calc = this->create_calculated("calc", a.name + " * 2");
    const auto control = std::make_shared<HeldSetStreamerFactory>();
    const auto task = this->create_task(
        calc.name + " -> " + out.name,
        ::arc::runtime::wasm::DEFAULT_LOOP_BUDGET,
        nullptr,
        control
    );
    task->start("test_start");
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    const synnax::framer::Units opened{{a.key, {.key = 0, .text = "psi"}}};
    ASSERT_EVENTUALLY_TRUE(control->units() == std::vector{opened});
    ASSERT_EVENTUALLY_GE(
        this->mock_writer->writer_opens.load(std::memory_order_acquire),
        1
    );
    EXPECT_EQ(
        this->mock_writer->last_config().units,
        (synnax::framer::Units{
            {out.key, {.key = 0, .text = "bar", .first_text = "bar"}}
        })
    );
    wait_out_open_reload();
    this->set_expression(calc, a.name + " + " + b.name);
    const synnax::framer::Units added{{b.key, {.key = 0, .text = "kPa"}}};
    ASSERT_EVENTUALLY_TRUE((control->units() == std::vector{opened, added}));
}

/// @brief it should read and write each channel in the unit that the automation names,
/// beside a calculation that takes the same channel in its unit of now.
TEST_F(OutageTest, KeepsTheUnitsOfTheProgram) {
    const auto in = this->create_moved("in");
    const auto out = this->create_moved("out");
    const auto twice = this->create_channel("twice", x::telem::FLOAT32_T);
    const auto calc = this->create_calculated("calc", in.name + " * 2");
    const auto control = std::make_shared<HeldSetStreamerFactory>();
    const auto task = this->create_task(
        in.name + " -> " + out.name + "\n" + calc.name + " -> " + twice.name,
        ::arc::runtime::wasm::DEFAULT_LOOP_BUDGET,
        nullptr,
        control,
        nlohmann::json::object(),
        {{.channel = in.key, .unit = 0}, {.channel = out.key, .unit = 0}}
    );
    task->start("test_start");
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    const synnax::framer::Units opened{{in.key, {.key = 0, .text = "Pa"}}};
    ASSERT_EVENTUALLY_TRUE(control->units() == std::vector{opened});
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        [&] {
            x::telem::Series in_kpa(5.0f);
            in_kpa.unit_key = in.unit_key;
            control->push(x::telem::Frame(in.key, std::move(in_kpa)));
            return this->wrote(out.key, 5000.0f) && this->wrote(twice.key, 10.0f);
        }(),
        std::chrono::seconds(10),
        std::chrono::milliseconds(50)
    );
    EXPECT_EQ(
        this->mock_writer->last_config().units,
        (synnax::framer::Units{{out.key, {.key = 0, .text = "Pa", .first_text = "Pa"}}})
    );
}

/// @brief it should keep the limit of a running automation when a person changes the
/// unit of its channel, for the samples of a task of the same Driver.
TEST_F(OutageTest, KeepsALimitWhenAChannelOfTheDriverChangesUnits) {
    const auto in = this->create_channel_in("in", "Pa");
    const auto out = this->create_channel("out", x::telem::FLOAT32_T);
    const auto high = this->create_channel("high", x::telem::BOOLEAN_T);
    const auto task = this->create_task(
        in.name + " -> " + out.name + "\n" + in.name + " > 50000 -> " + high.name
    );
    this->start(*task);
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    // write gives the automation value from a task that opened when the channel was as
    // ch says.
    const auto write = [&](const synnax::channel::Channel &ch, const float value) {
        this->bus->publish(
            x::telem::Frame(ch.key, x::telem::Series(value)),
            bypass::Origin(ch.key, {}, {{ch.key, common::written_unit_of(ch)}})
        );
    };
    const auto pa = ASSERT_NIL_P(this->client->channels.retrieve(in.key));
    write(pa, 40000.0f);
    ASSERT_EVENTUALLY_TRUE(this->wrote(out.key, 40000.0f));
    ASSERT_EVENTUALLY_TRUE(this->wrote(high.key, false));
    dispatch(in, {{"type", "set_unit"}, {"set_unit", {{"unit", "kPa"}}}});
    const auto kpa = ASSERT_NIL_P(this->client->channels.retrieve(in.key));
    ASSERT_EQ(kpa.unit, "kPa");
    // Below the limit, though the number is above 50.
    write(kpa, 45.0f);
    ASSERT_EVENTUALLY_TRUE(this->wrote(out.key, 45000.0f));
    // The task that opened before the change still sends Pa.
    write(pa, 30000.0f);
    ASSERT_EVENTUALLY_TRUE(this->wrote(out.key, 30000.0f));
    dispatch(in, {{"type", "set_unit"}, {"set_unit", {{"unit", ""}}}});
    write(ASSERT_NIL_P(this->client->channels.retrieve(in.key)), 20000.0f);
    ASSERT_EVENTUALLY_TRUE(this->wrote(out.key, 20000.0f));
    EXPECT_FALSE(this->wrote(high.key, true));
    write(kpa, 60.0f);
    ASSERT_EVENTUALLY_TRUE(this->wrote(out.key, 60000.0f));
    ASSERT_EVENTUALLY_TRUE(this->wrote(high.key, true));
}

/// @brief it should keep the limit of a running automation while a person changes the
/// unit of its channel, for the samples that the Core streams. It should leave out the
/// samples that do not convert.
TEST_F(OutageTest, KeepsALimitWhenAStreamedChannelChangesUnits) {
    const auto in = this->create_channel_in("in", "Pa");
    const auto out = this->create_channel("out", x::telem::FLOAT32_T);
    const auto high = this->create_channel("high", x::telem::BOOLEAN_T);
    const auto task = this->create_task(
        in.name + " -> " + out.name + "\n" + in.name + " > 50000 -> " + high.name,
        ::arc::runtime::wasm::DEFAULT_LOOP_BUDGET,
        nullptr,
        std::make_shared<pipeline::SynnaxStreamerFactory>(this->client)
    );
    task->start("test_start");
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    const auto set_unit = [&](const std::string &unit) {
        dispatch(in, {{"type", "set_unit"}, {"set_unit", {{"unit", unit}}}});
    };
    // write writes value to in, in the unit that in has now.
    const auto write = [&](const float value) {
        auto writer = ASSERT_NIL_P(this->client->telem.open_writer(
            synnax::framer::WriterConfig{
                .channels = {in.key},
                .start = x::telem::Timestamp::now(),
                .subject = {.name = "unit_test_writer"},
            }
        ));
        ASSERT_NIL(writer.write(x::telem::Frame(in.key, x::telem::Series(value))));
        ASSERT_NIL(writer.close());
    };
    // The stream of the automation opens after its start.
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        [&] {
            write(40000.0f);
            return this->wrote(out.key, 40000.0f);
        }(),
        std::chrono::seconds(10),
        std::chrono::milliseconds(50)
    );
    ASSERT_EVENTUALLY_TRUE(this->wrote(high.key, false));
    set_unit("kPa");
    write(45.0f);
    ASSERT_EVENTUALLY_TRUE(this->wrote(out.key, 45000.0f));
    set_unit("");
    write(30000.0f);
    ASSERT_EVENTUALLY_TRUE(this->wrote(out.key, 30000.0f));
    set_unit("V");
    write(70000.0f);
    set_unit("Pa");
    write(20000.0f);
    ASSERT_EVENTUALLY_TRUE(this->wrote(out.key, 20000.0f));
    EXPECT_FALSE(this->wrote(out.key, 70000.0f));
    EXPECT_FALSE(this->wrote(high.key, true));
    set_unit("kPa");
    write(60.0f);
    ASSERT_EVENTUALLY_TRUE(this->wrote(out.key, 60000.0f));
    ASSERT_EVENTUALLY_TRUE(this->wrote(high.key, true));
}

/// @brief it should give a calculation in the unit of now the whole numbers of a
/// channel as they are, beside an automation that takes the channel in its unit of
/// before.
TEST_F(OutageTest, KeepsWholeNumbersBesideTheUnitOfTheProgram) {
    const auto in = this->create_channel("in", x::telem::INT16_T);
    dispatch(in, {{"type", "set_unit"}, {"set_unit", {{"unit", "bar"}}}});
    dispatch(
        in,
        {{"type", "label_unit"}, {"label_unit", {{"key", 0}, {"unit", "psi"}}}}
    );
    const auto out = this->create_channel("out", x::telem::FLOAT64_T);
    const auto same = this->create_channel("same", x::telem::INT16_T);
    const auto calc = this->create_calculated("calc", in.name + " * 1");
    const auto control = std::make_shared<HeldSetStreamerFactory>();
    const auto task = this->create_task(
        in.name + " -> " + out.name + "\n" + calc.name + " -> " + same.name,
        ::arc::runtime::wasm::DEFAULT_LOOP_BUDGET,
        nullptr,
        control,
        nlohmann::json::object(),
        {{.channel = in.key, .unit = 0}}
    );
    task->start("test_start");
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    ASSERT_EVENTUALLY_EQ(control->units().size(), 1);
    const auto streamed = control->units()[0].at(in.key);
    // What the Core sends to a stream in the unit that this one names.
    x::telem::Series sent(std::vector<std::int16_t>{21});
    if (streamed.key == 0)
        sent = x::unit::Conversion::between(
                   *x::unit::find("bar"),
                   *x::unit::find("psi")
        )
                   .value()
                   .series(sent);
    sent.unit_key = streamed.key;
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        [&] {
            control->push(x::telem::Frame(in.key, sent.deep_copy()));
            return this->wrote(same.key, static_cast<std::int16_t>(21));
        }(),
        std::chrono::seconds(10),
        std::chrono::milliseconds(50)
    );
}

/// @brief it should stream a channel that a reload adds in the unit that the automation
/// writes it in, and whole numbers in the unit that they have now.
TEST_F(OutageTest, KeepsTheUnitsOfTheProgramForChannelsOfAReload) {
    const auto pressure = this->create_moved("pressure");
    const auto count = this->create_channel("count", x::telem::INT16_T);
    dispatch(count, {{"type", "set_unit"}, {"set_unit", {{"unit", "kPa"}}}});
    dispatch(
        count,
        {{"type", "label_unit"}, {"label_unit", {{"key", 0}, {"unit", "Pa"}}}}
    );
    const auto now = ASSERT_NIL_P(this->client->channels.retrieve(count.key)).unit_key;
    ASSERT_NE(now, 0);
    const auto other = this->create_channel("other", x::telem::FLOAT32_T);
    const auto out = this->create_channel("out", x::telem::FLOAT32_T);
    const auto counted = this->create_channel("counted", x::telem::FLOAT32_T);
    const auto a = this->create_calculated("a", other.name + " * 2");
    const auto b = this->create_calculated("b", other.name + " * 3");
    const auto control = std::make_shared<HeldSetStreamerFactory>();
    const auto task = this->create_task(
        a.name + " -> " + out.name + "\n" + b.name + " -> " + counted.name + "\n" +
            other.name + " -> " + pressure.name + "\n3 -> " + count.name,
        ::arc::runtime::wasm::DEFAULT_LOOP_BUDGET,
        nullptr,
        control,
        nlohmann::json::object(),
        {{.channel = pressure.key, .unit = 0}, {.channel = count.key, .unit = 0}}
    );
    task->start("test_start");
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    ASSERT_EVENTUALLY_EQ(control->units().size(), 1);
    wait_out_open_reload();
    const auto streamed_in = [&](const synnax::channel::Channel &ch,
                                 const synnax::channel::UnitKey unit) {
        return std::ranges::any_of(control->units(), [&](const auto &units) {
            const auto it = units.find(ch.key);
            return it != units.end() && it->second.key == unit;
        });
    };
    this->set_expression(a, pressure.name + " * 2");
    ASSERT_EVENTUALLY_TRUE(streamed_in(pressure, 0));
    this->set_expression(b, "f32(" + count.name + ")");
    ASSERT_EVENTUALLY_TRUE(streamed_in(count, now));
}

/// @brief it should read a sample that another local task publishes in the unit that
/// the automation names.
TEST_F(OutageTest, KeepsTheUnitsOfTheProgramOnTheBus) {
    const auto in = this->create_moved("in");
    const auto out = this->create_channel("out", x::telem::FLOAT32_T);
    const auto task = this->create_task(
        in.name + " -> " + out.name,
        ::arc::runtime::wasm::DEFAULT_LOOP_BUDGET,
        nullptr,
        nullptr,
        nlohmann::json::object(),
        {{.channel = in.key, .unit = 0}}
    );
    this->start(*task);
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    x::telem::Series in_kpa(5.0f);
    in_kpa.unit_key = in.unit_key;
    this->bus->publish(
        x::telem::Frame(in.key, std::move(in_kpa)),
        bypass::Origin(
            in.key,
            {},
            {{in.key, {.key = in.unit_key, .text = "kPa", .first_text = "Pa"}}}
        )
    );
    ASSERT_EVENTUALLY_TRUE(this->wrote(out.key, 5000.0f));
}

/// @brief it should put the old calculations back when a channel change fails after
/// the control thread took the new ones.
TEST_F(OutageTest, RestoresTakenReloadWhenChannelChangeFails) {
    const auto a = this->create_channel("a", x::telem::FLOAT32_T);
    const auto b = this->create_channel("b", x::telem::FLOAT32_T);
    const auto out = this->create_channel("out", x::telem::FLOAT32_T);
    const auto inner = this->create_calculated("inner", a.name + " * 2");
    const auto outer = this->create_calculated("outer", inner.name + " + 1");
    const auto control = std::make_shared<HeldSetStreamerFactory>();
    const auto task = this->create_task(
        outer.name + " -> " + out.name,
        ::arc::runtime::wasm::DEFAULT_LOOP_BUDGET,
        nullptr,
        control
    );
    task->start("test_start");
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    ASSERT_EVENTUALLY_TRUE([&] {
        control->push(x::telem::Frame(a.key, x::telem::Series(1.0f)));
        return this->wrote(out.key, 3.0f);
    }());
    control->hold();
    this->set_expression(inner, b.name + " * 3");
    ASSERT_EVENTUALLY_TRUE(control->set_to({b.key}));
    ASSERT_EVENTUALLY_TRUE([&] {
        control->push(x::telem::Frame(b.key, x::telem::Series(1.0f)));
        return this->wrote(out.key, 4.0f);
    }());
    control->release(freighter::UNREACHABLE);
    ASSERT_EVENTUALLY_EQ(this->warning(), "Failed to reload calculations");
    ASSERT_EVENTUALLY_TRUE([&] {
        control->push(x::telem::Frame(a.key, x::telem::Series(2.0f)));
        return this->wrote(out.key, 5.0f);
    }());
}

/// @brief it should keep the calculations that match the streamed channels when a
/// channel change fails after the control thread took a reload that replaced one it
/// never took.
TEST_F(OutageTest, RestoresUntakenReloadWhenChannelChangeFails) {
    const auto a = this->create_channel("a", x::telem::FLOAT32_T);
    const auto b = this->create_channel("b", x::telem::FLOAT32_T);
    const auto c = this->create_channel("c", x::telem::FLOAT32_T);
    const auto out = this->create_channel("out", x::telem::FLOAT32_T);
    const auto inner = this->create_calculated("inner", a.name + " * 2");
    const auto outer = this->create_calculated("outer", inner.name + " + 1");
    const auto control = std::make_shared<HeldSetStreamerFactory>();
    const auto task = this->create_task(
        outer.name + " -> " + out.name,
        ::arc::runtime::wasm::DEFAULT_LOOP_BUDGET,
        nullptr,
        control
    );
    task->start("test_start");
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    ASSERT_EVENTUALLY_TRUE([&] {
        control->push(x::telem::Frame(a.key, x::telem::Series(1.0f)));
        return this->wrote(out.key, 3.0f);
    }());
    // No frame comes after this reload, so the control thread never takes it.
    this->set_expression(inner, b.name + " * 3");
    ASSERT_EVENTUALLY_TRUE(control->set_to({b.key}));
    control->hold();
    this->set_expression(inner, c.name + " * 4");
    ASSERT_EVENTUALLY_TRUE(control->set_to({c.key}));
    ASSERT_EVENTUALLY_TRUE([&] {
        control->push(x::telem::Frame(c.key, x::telem::Series(1.0f)));
        return this->wrote(out.key, 5.0f);
    }());
    control->release(freighter::UNREACHABLE);
    ASSERT_EVENTUALLY_EQ(this->warning(), "Failed to reload calculations");
    // The streamer still has the channels of the first reload.
    ASSERT_EVENTUALLY_TRUE([&] {
        control->push(x::telem::Frame(b.key, x::telem::Series(1.0f)));
        return this->wrote(out.key, 4.0f);
    }());
}

/// @brief it should apply an edit made while the Core was unreachable once it is
/// reachable again.
TEST_F(OutageTest, AppliesEditMadeDuringOutage) {
    const auto a = this->create_channel("a", x::telem::FLOAT32_T);
    const auto out = this->create_channel("out", x::telem::FLOAT32_T);
    const auto scaled = this->create_calculated("scaled", a.name + " * 2");
    const auto watch = std::make_shared<SwitchedStreamerFactory>(
        std::make_shared<pipeline::SynnaxStreamerFactory>(this->client)
    );
    const auto task = this->create_task(
        scaled.name + " -> " + out.name,
        ::arc::runtime::wasm::DEFAULT_LOOP_BUDGET,
        watch
    );
    this->start(*task);
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    this->publish(a.key, 1.0f);
    ASSERT_EVENTUALLY_TRUE(this->wrote(out.key, 2.0f));
    this->set_expression(scaled, a.name + " * 10");
    watch->down = false;
    ASSERT_EVENTUALLY_TRUE_WITH_TIMEOUT(
        [&] {
            this->publish(a.key, 1.0f);
            return this->wrote(out.key, 10.0f);
        }(),
        std::chrono::seconds(10),
        std::chrono::milliseconds(50)
    );
}

/// @brief it should skip a change series that does not hold the data type of its
/// channel, and reload on the next change.
TEST_F(OutageTest, SkipsChangeOfAnotherDataType) {
    const auto a = this->create_channel("a", x::telem::FLOAT32_T);
    const auto out = this->create_channel("out", x::telem::FLOAT32_T);
    const auto scaled = this->create_calculated("scaled", a.name + " * 2");
    const auto channel_set = ASSERT_NIL_P(
        this->client->channels.retrieve(synnax::channel::SET_CHANNEL)
    );
    const auto watch = std::make_shared<HeldSetStreamerFactory>();
    const auto task = this->create_task(
        scaled.name + " -> " + out.name,
        ::arc::runtime::wasm::DEFAULT_LOOP_BUDGET,
        watch
    );
    this->start(*task);
    x::defer::defer stop([&] { task->stop("test_stop", true); });
    wait_out_open_reload();
    this->set_expression(scaled, a.name + " * 10");
    watch->push(x::telem::Frame(channel_set.key, x::telem::Series(1.0)));
    ASSERT_EVENTUALLY_TRUE(watch->taken());
    watch->push(
        x::telem::Frame(
            channel_set.key,
            x::telem::Series(x::json::json{{"key", scaled.key}})
        )
    );
    ASSERT_EVENTUALLY_TRUE([&] {
        this->publish(a.key, 1.0f);
        return this->wrote(out.key, 10.0f);
    }());
}
}
