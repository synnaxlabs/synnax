// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <atomic>
#include <chrono>
#include <condition_variable>
#include <filesystem>
#include <future>
#include <mutex>
#include <optional>
#include <thread>
#include <unordered_map>

#include "gtest/gtest.h"

#include "client/cpp/errors/errors.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/defer/defer.h"
#include "x/cpp/sync/list.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/unit/unit.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/bypass/pipeline/streamer.h"
#include "driver/bypass/pipeline/writer.h"
#include "driver/common/units.h"
#include "driver/control/testutil.h"
#include "driver/pipeline/acquisition.h"
#include "driver/pipeline/testutil/pipeline.h"

namespace driver::bypass::pipeline {
namespace {
/// @brief what the writer of a task tells about its subject.
const auto TASK = control::testutil::writer_subject({.key = "task", .name = "task"});

/// @brief returns a channel for each of the given keys.
std::pair<std::vector<synnax::channel::Channel>, x::errors::Error> channels_of(
    const std::vector<synnax::channel::Key> &keys,
    const std::shared_ptr<freighter::Canceler> &
) {
    std::vector<synnax::channel::Channel> channels(keys.size());
    for (size_t i = 0; i < keys.size(); i++)
        channels[i].key = keys[i];
    return {channels, x::errors::NIL};
}

/// @brief returns the frames of the segments in spool that subject_name wrote.
std::vector<x::telem::Frame>
spooled_frames(spool::Spool &spool, const std::string &subject_name) {
    std::vector<x::telem::Frame> frames;
    for (const auto &key: spool.segments()) {
        const auto reader = ASSERT_NIL_P(spool.open_reader(key));
        if (reader->header.subject.name != subject_name) continue;
        while (true) {
            auto next = ASSERT_NIL_P(reader->read());
            if (!next.has_value()) break;
            frames.push_back(std::move(next.value()));
        }
    }
    return frames;
}

/// @brief opens a writer of factory on channels at authorities for subject.
std::unique_ptr<::driver::pipeline::Writer> open_writer(
    WriterFactory &factory,
    const std::vector<synnax::channel::Key> &channels,
    const std::vector<x::control::Authority> &authorities,
    const x::control::Subject &subject
) {
    return ASSERT_NIL_P(factory.open_writer(
        {.channels = channels,
         .authorities = authorities,
         .subject = control::testutil::writer_subject(subject)},
        nullptr
    ));
}

/// @brief opens a writer of factory on channel 1 at authority for subject.
std::unique_ptr<::driver::pipeline::Writer> open_writer(
    WriterFactory &factory,
    const x::control::Authority authority,
    const x::control::Subject &subject
) {
    return open_writer(factory, {1}, {authority}, subject);
}

/// @brief returns the error of a Core that cannot be reached.
std::pair<std::vector<synnax::channel::Channel>, x::errors::Error> unreachable(
    const std::vector<synnax::channel::Key> &,
    const std::shared_ptr<freighter::Canceler> &
) {
    return {{}, freighter::UNREACHABLE};
}

/// @brief returns a writer factory on a Core whose writers are unreachable.
WriterFactory unreachable_core(
    const std::shared_ptr<Bus> &bus,
    const std::shared_ptr<control::States> &states,
    RetrieveChannels retrieve_channels = channels_of
) {
    return WriterFactory(
        std::make_shared<::driver::pipeline::testutil::WriterFactory>(
            std::make_shared<x::sync::List<x::telem::Frame>>(),
            std::vector<x::errors::Error>(1000, freighter::UNREACHABLE)
        ),
        bus,
        states,
        0,
        std::move(retrieve_channels),
        {.drain_timeout = 10 * x::telem::MILLISECOND,
         .breaker = {.base_interval = x::telem::MILLISECOND}}
    );
}

/// @brief returns a writer factory of group 7 on server that gets channels from the
/// Core and spools to spool under cluster and rack 7.
WriterFactory spooling_core(
    std::shared_ptr<::driver::pipeline::WriterFactory> server,
    const std::shared_ptr<spool::Spool> &spool,
    std::vector<synnax::channel::Channel> channels,
    const std::shared_ptr<control::States> &states =
        std::make_shared<control::States>(),
    const x::uuid::UUID &cluster = x::uuid::create()
) {
    return WriterFactory(
        std::move(server),
        std::make_shared<Bus>(),
        states,
        7,
        [channels = std::move(channels)](
            const std::vector<synnax::channel::Key> &,
            const std::shared_ptr<freighter::Canceler> &
        ) { return std::pair{channels, x::errors::NIL}; },
        {.breaker = {.base_interval = x::telem::HOUR}},
        {.spool = spool, .header = {.cluster = cluster, .rack = 7}}
    );
}
}

/// @brief a writer factory over a mock Core, with the bus and the control states that
/// it shares.
struct Rig {
    /// @brief the bus that the factory publishes the frames of its writers to.
    std::shared_ptr<Bus> bus = std::make_shared<Bus>();
    /// @brief the control states that the factory reads and updates.
    std::shared_ptr<control::States> states = std::make_shared<control::States>();
    /// @brief the mock Core that the factory opens its writers on.
    std::shared_ptr<::driver::pipeline::testutil::WriterFactory> mock_factory;
    /// @brief the factory under test.
    WriterFactory factory;

    /// @brief builds the factory over mock_factory. The factory puts group in the
    /// config of each writer, so the Core can drop duplicate writes.
    explicit Rig(
        std::shared_ptr<::driver::pipeline::testutil::WriterFactory> mock_factory =
            std::make_shared<::driver::pipeline::testutil::WriterFactory>(),
        const std::uint32_t group = 0
    ):
        mock_factory(std::move(mock_factory)),
        factory(this->mock_factory, this->bus, this->states, group, channels_of) {}
};

/// @brief a source that numbers its frames on channel 1 from 0.
class CountingSource final : public ::driver::pipeline::Source {
    uint64_t reads = 0;

public:
    x::errors::Error read(
        x::breaker::Breaker &,
        x::telem::Frame &fr,
        ::driver::pipeline::Authorities &
    ) override {
        std::this_thread::sleep_for(std::chrono::microseconds(100));
        fr.emplace(1, x::telem::Series(this->reads++));
        return x::errors::NIL;
    }
};

/// @brief it should pass the data types of the config to the Core unchanged, after
/// the types that a retrieve gives change.
TEST(ChannelFactoryTest, PassesTheNamedTypesOfTheConfig) {
    auto server = std::make_shared<::driver::pipeline::testutil::WriterFactory>();
    auto data_type = x::telem::FLOAT32_T;
    ChannelFactory factory(
        server,
        [&data_type](
            const std::vector<synnax::channel::Key> &keys,
            const std::shared_ptr<freighter::Canceler> &
        ) {
            std::vector<synnax::channel::Channel> channels(keys.size());
            for (size_t i = 0; i < keys.size(); i++) {
                channels[i].key = keys[i];
                channels[i].data_type = data_type;
            }
            return std::pair{channels, x::errors::NIL};
        }
    );
    using Types = std::unordered_map<synnax::channel::Key, x::telem::DataType>;
    const synnax::framer::WriterConfig cfg{
        .channels = {1, 2},
        .data_types = {{1, x::telem::UINT8_T}},
    };
    const auto first = ASSERT_NIL_P(factory.open_writer(cfg, nullptr));
    ASSERT_EQ(server->last_config().data_types, (Types{{1, x::telem::UINT8_T}}));
    data_type = x::telem::FLOAT64_T;
    const auto second = ASSERT_NIL_P(factory.open_writer(cfg, nullptr));
    ASSERT_EQ(server->last_config().data_types, (Types{{1, x::telem::UINT8_T}}));
}

/// @brief it should give each channel of a segment the type that the writer names,
/// and give a channel the writer does not name its retrieved type.
TEST(SegmentHeaderTest, NamesTheTypesOfTheWriter) {
    std::vector<synnax::channel::Channel> channels(2);
    channels[0].key = 1;
    channels[0].data_type = x::telem::TIMESTAMP_T;
    channels[1].key = 2;
    channels[1].data_type = x::telem::FLOAT64_T;
    const auto
        header = segment_header({}, channels, {}, {}, {{2, x::telem::FLOAT32_T}}, {});
    ASSERT_EQ(
        header.data_types,
        (std::vector{x::telem::TIMESTAMP_T, x::telem::FLOAT32_T})
    );
}

/// @brief it should give each channel the unit that the writer names, or the one that
/// the channel has when the writer names none.
TEST(SegmentHeaderTest, NamesTheUnitsOfTheWriter) {
    std::vector<synnax::channel::Channel> channels(3);
    channels[0].key = 1;
    channels[0].unit_key = 4;
    channels[1].key = 2;
    channels[1].unit_key = 5;
    channels[2].key = 3;
    channels[2].unit_key = 6;
    const auto header = segment_header(
        {},
        channels,
        {},
        {},
        {},
        {
            {2, {.key = 3, .text = "psi"}},
            {3, {.key = x::unit::NAMED_KEY, .text = "bar"}},
        }
    );
    ASSERT_EQ(header.unit_keys, (std::vector<std::uint16_t>{4, 3, x::unit::NAMED_KEY}));
    ASSERT_EQ(header.unit_texts, (std::map<std::uint32_t, std::string>{{3, "bar"}}));
}

namespace {
/// @brief the unit of a channel that was in psi first and is in bar now.
const synnax::channel::Unit BAR{.key = 2, .text = "bar", .first_text = "psi"};

/// @brief returns 50 from a task that opens its writer on ch, as a reader in BAR of the
/// same Driver gets it.
/// @param server the mock Core of the writer.
/// @param configured ch as it was when the task was configured, if it was different.
x::telem::Frame read_in_bar(
    const synnax::channel::Channel &ch,
    const std::shared_ptr<::driver::pipeline::testutil::WriterFactory> &server,
    const std::optional<synnax::channel::Channel> &configured = std::nullopt
) {
    auto bus = std::make_shared<Bus>();
    WriterFactory writers(
        server,
        bus,
        std::make_shared<control::States>(),
        0,
        [ch](const auto &, const auto &) {
            return std::pair{std::vector{ch}, x::errors::NIL};
        }
    );
    StreamerFactory readers(
        ::driver::pipeline::testutil::simple_streamer_factory(
            {ch.key},
            std::make_shared<std::vector<x::telem::Frame>>()
        ),
        bus,
        {.name = "reader"},
        {.base_interval = x::telem::MILLISECOND}
    );
    synnax::framer::WriterConfig cfg{.channels = {ch.key}, .subject = TASK};
    common::name_units(cfg, {configured.value_or(ch)});
    const auto writer = ASSERT_NIL_P(writers.open_writer(cfg, nullptr));
    const auto reader = ASSERT_NIL_P(
        readers.open_streamer({.channels = {ch.key}, .units = {{ch.key, BAR}}}, nullptr)
    );
    EXPECT_NIL(writer->write(x::telem::Frame(ch.key, x::telem::Series(50.0f))));
    auto read = ASSERT_NIL_P(reader->read());
    EXPECT_NIL(writer->close());
    reader->close_send();
    EXPECT_NIL(reader->close());
    return read;
}

/// @brief returns channel 1 after it was in psi, then in bar, and then lost its unit.
synnax::channel::Channel unit_lost() {
    synnax::channel::Channel ch;
    ch.key = 1;
    ch.unit_key = 3;
    ch.units = {{0, "psi"}, {2, "bar"}, {3, ""}};
    return ch;
}
}

/// @brief it should give a reader the samples of a channel that had lost its unit when
/// the writer opened as they are, in a unit that nobody knows.
TEST(WriterFactoryTest, GivesNoUnitToAChannelThatLostIt) {
    const auto read = read_in_bar(
        unit_lost(),
        std::make_shared<::driver::pipeline::testutil::WriterFactory>()
    );
    EXPECT_FLOAT_EQ(read.at<float>(1, 0), 50);
    EXPECT_EQ(read.series->at(0).unit_key, x::unit::UNKNOWN_KEY);
}

/// @brief it should keep the samples of a channel that had no unit when the writer
/// opened in its first unit, which a person can name later. An output in another unit
/// then skips them.
TEST(WriterFactoryTest, KeepsTheFirstUnitOfAChannelThatHadNone) {
    synnax::channel::Channel ch;
    ch.key = 1;
    const auto read = read_in_bar(
        ch,
        std::make_shared<::driver::pipeline::testutil::WriterFactory>()
    );
    EXPECT_EQ(read.series->at(0).unit_key, 0);
    EXPECT_FALSE(common::is_in(BAR, read.series->at(0).unit_key));
}

/// @brief it should convert the samples of a channel that got its first unit between
/// the configure of the task and the open of its writer.
TEST(WriterFactoryTest, ConvertsFromAUnitThatTheChannelGotBeforeTheOpen) {
    synnax::channel::Channel configured;
    configured.key = 1;
    auto opened = configured;
    opened.unit = "psi";
    opened.units = {{0, "psi"}};
    const auto read = read_in_bar(
        opened,
        std::make_shared<::driver::pipeline::testutil::WriterFactory>(),
        configured
    );
    EXPECT_NEAR(read.at<float>(1, 0), 3.447, 0.001);
    EXPECT_EQ(read.series->at(0).unit_key, BAR.key);
}

/// @brief it should name no unit to the Core for a channel that lost it, so that the
/// Core refuses a new unit while the writer has the channel open.
TEST(WriterFactoryTest, NamesNoUnitToTheCoreForAChannelThatLostIt) {
    const auto server = std::make_shared<::driver::pipeline::testutil::WriterFactory>();
    read_in_bar(unit_lost(), server);
    EXPECT_EQ(server->writer_opens.load(), 1);
    EXPECT_TRUE(server->last_config().units.empty());
}

/// @brief it should publish each frame to the bus once when the forwarder sends it
/// again to a reopened Core writer.
TEST(WriterTest, RewrittenFrameReachesBusOnce) {
    auto bus = std::make_shared<Bus>();
    auto sub = bus->subscribe({1});
    // The second Core write fails and the close returns a transient error, so the
    // forwarder reopens the Core writer and sends the frame again.
    const auto server = std::make_shared<::driver::pipeline::testutil::WriterFactory>(
        std::make_shared<x::sync::List<x::telem::Frame>>(),
        std::vector<x::errors::Error>{},
        std::vector{freighter::UNREACHABLE},
        std::vector{1}
    );
    auto pipeline = ::driver::pipeline::Acquisition(
        std::make_shared<WriterFactory>(
            server,
            bus,
            std::make_shared<control::States>(),
            0,
            channels_of,
            ForwarderConfig{.breaker = {.base_interval = x::telem::MICROSECOND * 10}}
        ),
        synnax::framer::WriterConfig{.channels = {1}, .subject = TASK},
        std::make_shared<CountingSource>(),
        x::breaker::Config{.base_interval = x::telem::MICROSECOND * 10}
    );
    ASSERT_TRUE(pipeline.start());
    x::defer::defer stop([&] { pipeline.stop(); });
    ASSERT_EVENTUALLY_GE(server->writer_opens.load(), 2);
    ASSERT_EVENTUALLY_GE(server->writes->size(), 3);
    ASSERT_TRUE(pipeline.stop());
    std::vector<uint64_t> received;
    x::telem::Frame fr;
    while (sub->try_pop(fr))
        received.push_back(fr.at<uint64_t>(1, 0));
    ASSERT_GE(received.size(), 3);
    for (size_t i = 0; i < received.size(); i++)
        EXPECT_EQ(received[i], i);
}

/// @brief it should keep a task writing when the Core refuses its reopened writer for
/// the control subject that its broken writer still holds, until the Core drops it.
TEST(WriterTest, ReopensWriterWhileSubjectTaken) {
    const auto server = std::make_shared<::driver::pipeline::testutil::WriterFactory>(
        std::make_shared<x::sync::List<x::telem::Frame>>(),
        std::vector{
            x::errors::NIL,
            freighter::UNREACHABLE,
            x::errors::SUBJECT_TAKEN,
            x::errors::SUBJECT_TAKEN,
        },
        std::vector{freighter::UNREACHABLE},
        std::vector{1}
    );
    auto pipeline = ::driver::pipeline::Acquisition(
        std::make_shared<WriterFactory>(
            server,
            std::make_shared<Bus>(),
            std::make_shared<control::States>(),
            0,
            channels_of,
            ForwarderConfig{.breaker = {.base_interval = x::telem::MICROSECOND * 10}}
        ),
        synnax::framer::WriterConfig{.channels = {1}, .subject = TASK},
        std::make_shared<CountingSource>(),
        x::breaker::Config{.base_interval = x::telem::MICROSECOND * 10}
    );
    ASSERT_TRUE(pipeline.start());
    x::defer::defer stop([&] { pipeline.stop(); });
    ASSERT_EVENTUALLY_GE(server->writes->size(), 3);
    ASSERT_TRUE(pipeline.stop());
    ASSERT_EQ(server->writer_opens.load(std::memory_order_acquire), 5);
}

TEST(WriterTest, PublishesToBusAndForwardsToCore) {
    Rig r;
    auto sub = r.bus->subscribe({1});
    auto writer = ASSERT_NIL_P(
        r.factory.open_writer({.channels = {1}, .subject = TASK}, nullptr)
    );
    x::telem::Frame frame;
    frame.emplace(1, x::telem::Series(static_cast<float>(42.0)));
    ASSERT_NIL(writer->write(frame));
    ASSERT_EVENTUALLY_EQ(r.mock_factory->writes->size(), 1);
    x::telem::Frame received;
    ASSERT_TRUE(sub->try_pop(received));
    ASSERT_EQ(received.size(), 1);
}

/// @brief it should publish a frame that it moves into the queue for the Core, and
/// leave an empty frame while no sent frame is left.
TEST(WriterTest, WriteAndSwapMovesTheFrameToTheCore) {
    Rig r;
    auto sub = r.bus->subscribe({1});
    auto writer = ASSERT_NIL_P(
        r.factory.open_writer({.channels = {1}, .subject = TASK}, nullptr)
    );
    x::telem::Frame frame(1, x::telem::Series(static_cast<float>(42.0)));
    ASSERT_NIL(writer->write_and_swap(frame));
    ASSERT_TRUE(frame.empty());
    ASSERT_EVENTUALLY_EQ(r.mock_factory->writes->size(), 1);
    ASSERT_EQ(r.mock_factory->writes->at(0).at<float>(1, 0), 42.0f);
    x::telem::Frame received;
    ASSERT_TRUE(sub->try_pop(received));
    ASSERT_EQ(received.at<float>(1, 0), 42.0f);
}

/// @brief it should send writes to the Core but not the bus while the control state
/// is held, then deliver the held frames of a writer with authority in order.
TEST(WriterTest, HoldDelaysBusUntilControlIsRead) {
    Rig r;
    auto sub = r.bus->subscribe({1});
    const x::control::Subject owner{.key = "owner", .name = "owner"};
    const x::control::Subject other{.key = "other", .name = "other"};
    auto owned = ASSERT_NIL_P(r.factory.open_writer(
        {.channels = {1}, .subject = control::testutil::writer_subject(owner)},
        nullptr
    ));
    auto unowned = ASSERT_NIL_P(r.factory.open_writer(
        {.channels = {1}, .subject = control::testutil::writer_subject(other)},
        nullptr
    ));
    r.states->hold();
    for (const double v: {1.0, 2.0})
        ASSERT_NIL(owned->write(x::telem::Frame(1, x::telem::Series(v))));
    ASSERT_NIL(unowned->write(x::telem::Frame(1, x::telem::Series(9.0))));
    ASSERT_EVENTUALLY_EQ(r.mock_factory->writes->size(), 3);
    x::telem::Frame received;
    ASSERT_FALSE(sub->try_pop(received));
    r.states->set({{.subject = owner, .resource = 1, .authority = 200}});
    std::vector<double> values;
    while (sub->try_pop(received))
        values.push_back(received.at<double>(1, 0));
    ASSERT_EQ(values, (std::vector<double>{1.0, 2.0}));
}

TEST(WriterTest, WritesWithNoSubscribers) {
    Rig r;
    auto writer = ASSERT_NIL_P(
        r.factory.open_writer({.channels = {1}, .subject = TASK}, nullptr)
    );
    x::telem::Frame frame;
    frame.emplace(1, x::telem::Series(static_cast<float>(42.0)));
    ASSERT_NIL(writer->write(frame));
    ASSERT_EVENTUALLY_EQ(r.mock_factory->writes->size(), 1);
}

TEST(WriterTest, LateSubscriberReceivesFrames) {
    Rig r;
    auto writer = ASSERT_NIL_P(
        r.factory.open_writer({.channels = {1}, .subject = TASK}, nullptr)
    );
    auto sub = r.bus->subscribe({1});
    x::telem::Frame frame;
    frame.emplace(1, x::telem::Series(static_cast<float>(42.0)));
    ASSERT_NIL(writer->write(frame));
    x::telem::Frame received;
    ASSERT_TRUE(sub->try_pop(received));
    ASSERT_EQ(received.size(), 1);
}

TEST(WriterTest, DelegatesSetAuthority) {
    Rig r;
    auto writer = ASSERT_NIL_P(
        r.factory.open_writer({.channels = {1}, .subject = TASK}, nullptr)
    );
    ::driver::pipeline::Authorities auth{.keys = {1}, .authorities = {200}};
    ASSERT_NIL(writer->set_authority(auth));
    ASSERT_EVENTUALLY_EQ(r.mock_factory->authority_changes->size(), 1);
}

TEST(WriterTest, DelegatesClose) {
    Rig r;
    auto writer = ASSERT_NIL_P(
        r.factory.open_writer({.channels = {1}, .subject = TASK}, nullptr)
    );
    ASSERT_NIL(writer->close());
}

/// @brief it should fail to open with a permanent error from the first Core open.
TEST(WriterTest, PropagatesOpenError) {
    Rig r(
        std::make_shared<::driver::pipeline::testutil::WriterFactory>(
            std::make_shared<x::sync::List<x::telem::Frame>>(),
            std::vector<x::errors::Error>{x::errors::VALIDATION}
        )
    );
    ASSERT_OCCURRED_AS_P(
        r.factory.open_writer({.channels = {1}, .subject = TASK}, nullptr),
        x::errors::VALIDATION
    );
}

/// @brief it should open while the Core is unreachable.
TEST(WriterTest, OpensWhileTheCoreIsUnreachable) {
    auto bus = std::make_shared<Bus>();
    auto states = std::make_shared<control::States>();
    auto factory = unreachable_core(bus, states);
    auto writer = ASSERT_NIL_P(
        factory.open_writer({.channels = {1}, .subject = TASK}, nullptr)
    );
    ASSERT_NIL(writer->close());
}

TEST(WriterTest, InjectsGroupIntoWriterConfig) {
    Rig r(std::make_shared<::driver::pipeline::testutil::WriterFactory>(), 77);
    auto writer = ASSERT_NIL_P(
        r.factory.open_writer({.channels = {1}, .subject = TASK}, nullptr)
    );
    ASSERT_EVENTUALLY_EQ(r.mock_factory->writer_opens.load(), 1);
    ASSERT_EQ(r.mock_factory->last_config().subject.group, 77);
}

TEST(WriterTest, DoesNotOverrideExistingGroup) {
    Rig r(std::make_shared<::driver::pipeline::testutil::WriterFactory>(), 77);
    auto writer = ASSERT_NIL_P(r.factory.open_writer(
        {
            .channels = {1},
            .subject = control::testutil::writer_subject({"w", "w", 99}),
        },
        nullptr
    ));
    ASSERT_EVENTUALLY_EQ(r.mock_factory->writer_opens.load(), 1);
    ASSERT_EQ(r.mock_factory->last_config().subject.group, 99);
}

TEST(WriterTest, DoesNotInjectGroupWhenZero) {
    Rig r;
    auto writer = ASSERT_NIL_P(
        r.factory.open_writer({.channels = {1}, .subject = TASK}, nullptr)
    );
    ASSERT_EVENTUALLY_EQ(r.mock_factory->writer_opens.load(), 1);
    ASSERT_EQ(r.mock_factory->last_config().subject.group, 0);
}

/// @brief it should refuse a writer that names no task, since the mirror files each
/// local writer by its task.
TEST(WriterTest, RefusesAWriterWithNoTask) {
    WriterFactory factory(
        std::make_shared<::driver::pipeline::testutil::WriterFactory>(),
        std::make_shared<Bus>(),
        std::make_shared<control::States>(),
        0,
        channels_of
    );
    ASSERT_OCCURRED_AS_P(
        factory.open_writer({.channels = {1}, .subject = {.name = "arc"}}, nullptr),
        x::errors::VALIDATION
    );
}

TEST(WriterTest, SetAuthorityIncreaseUpdatesMirror) {
    Rig r;
    auto writer = ASSERT_NIL_P(r.factory.open_writer(
        {
            .channels = {1, 2},
            .subject = control::testutil::writer_subject({"arc", "arc-1"}),
        },
        nullptr
    ));
    ASSERT_NIL(writer->set_authority({.keys = {1, 2}, .authorities = {200}}));
    ASSERT_TRUE(r.states->is_authorized(1, {"arc", "arc-1"}));
    ASSERT_TRUE(r.states->is_authorized(2, {"arc", "arc-1"}));
}

/// @brief it should apply the authorities that a writer opens with to the mirror, since
/// the Core gives control at open.
TEST(WriterTest, OpenAppliesItsAuthoritiesToTheMirror) {
    Rig r;
    const x::control::Subject arc{"arc", "arc-1"};
    const x::control::Subject op{"operator", "op-1"};
    r.states->set_authority(op, 1001, 1, 100);
    r.states->set_authority(op, 1001, 2, 100);
    auto writer = ASSERT_NIL_P(r.factory.open_writer(
        {
            .channels = {1, 2},
            .authorities = {200, 50},
            .subject = control::testutil::writer_subject(arc),
        },
        nullptr
    ));
    ASSERT_TRUE(r.states->is_authorized(1, arc));
    ASSERT_TRUE(r.states->is_authorized(2, op));
}

/// @brief it should hand a channel back to the next local writer when the holder lowers
/// its authority while the Core is down.
TEST(WriterTest, SetAuthorityDecreaseHandsOffLocally) {
    Rig r;
    r.states->disconnect();
    const x::control::Subject arc{"arc", "arc-1"};
    const x::control::Subject op{"operator", "op-1"};
    auto op_writer = open_writer(r.factory, 150, op);
    auto arc_writer = open_writer(r.factory, 200, arc);
    ASSERT_TRUE(r.states->is_authorized(1, arc));
    ASSERT_NIL(arc_writer->set_authority({.keys = {1}, .authorities = {100}}));
    ASSERT_TRUE(r.states->is_authorized(1, op));
    ASSERT_FALSE(r.states->is_authorized(1, arc));
    ASSERT_NIL(arc_writer->close());
    ASSERT_NIL(op_writer->close());
}

/// @brief it should keep the gate of a reconfigured task when the writer it replaces
/// closes, with the Core unreachable.
TEST(WriterTest, KeepsTheGateOfAReplacementWriter) {
    auto bus = std::make_shared<Bus>();
    auto states = std::make_shared<control::States>();
    states->disconnect();
    const x::control::Subject arc{"arc", "arc-1"};
    const x::control::Subject op{"operator", "op-1"};
    auto factory = unreachable_core(bus, states);
    auto op_writer = open_writer(factory, 150, op);
    auto old_writer = open_writer(factory, 200, arc);
    auto new_writer = open_writer(factory, 200, arc);
    ASSERT_NIL(old_writer->close());
    old_writer.reset();
    ASSERT_TRUE(states->is_authorized(1, arc));
    ASSERT_NIL(new_writer->set_authority({.keys = {1}, .authorities = {100}}));
    ASSERT_TRUE(states->is_authorized(1, op));
    ASSERT_NIL(new_writer->close());
    ASSERT_NIL(op_writer->close());
}

/// @brief checks that a channel goes to the next local writer when the holder closes,
/// with the Core unreachable and channels retrieved with retrieve_channels.
void expect_close_hands_off_locally(RetrieveChannels retrieve_channels) {
    auto bus = std::make_shared<Bus>();
    auto states = std::make_shared<control::States>();
    states->disconnect();
    const x::control::Subject arc{"arc", "arc-1"};
    const x::control::Subject op{"operator", "op-1"};
    auto factory = unreachable_core(bus, states, std::move(retrieve_channels));
    auto op_writer = open_writer(factory, 150, op);
    auto arc_writer = open_writer(factory, 200, arc);
    auto sub = bus->subscribe({1});
    x::telem::Frame fr;
    fr.emplace(1, x::telem::Series(static_cast<float>(1.0)));
    ASSERT_NIL(op_writer->write(fr));
    ASSERT_FALSE(sub->try_pop(fr));
    ASSERT_NIL(arc_writer->close());
    x::telem::Frame fr2;
    fr2.emplace(1, x::telem::Series(static_cast<float>(2.0)));
    ASSERT_NIL(op_writer->write(fr2));
    x::telem::Frame received;
    ASSERT_TRUE(sub->try_pop(received));
    ASSERT_NIL(op_writer->close());
    ASSERT_TRUE(states->is_authorized(1, {"other", "other-1"}));
}

/// @brief it should hand a channel to the next local writer when the holder closes,
/// with the Core unreachable.
TEST(WriterTest, CloseHandsOffLocallyWhileTheCoreIsUnreachable) {
    expect_close_hands_off_locally(channels_of);
}

/// @brief it should hand a channel to the next local writer when the holder closes,
/// while the Core cannot give the channels of either writer.
TEST(WriterTest, CloseHandsOffLocallyWhileChannelsCannotBeRetrieved) {
    expect_close_hands_off_locally(unreachable);
}

/// @brief it should hand a channel to the next local writer when the holder is
/// destroyed without a close, with the Core unreachable.
TEST(WriterTest, DestroyHandsOffLocallyWhileTheCoreIsUnreachable) {
    auto bus = std::make_shared<Bus>();
    auto states = std::make_shared<control::States>();
    states->disconnect();
    const x::control::Subject arc{"arc", "arc-1"};
    const x::control::Subject op{"operator", "op-1"};
    auto factory = unreachable_core(bus, states);
    auto op_writer = open_writer(factory, 150, op);
    auto arc_writer = open_writer(factory, 200, arc);
    ASSERT_FALSE(states->is_authorized(1, op));
    arc_writer.reset();
    ASSERT_TRUE(states->is_authorized(1, op));
    auto sub = bus->subscribe({1});
    x::telem::Frame fr;
    fr.emplace(1, x::telem::Series(static_cast<float>(1.0)));
    ASSERT_NIL(op_writer->write(fr));
    x::telem::Frame received;
    ASSERT_TRUE(sub->try_pop(received));
    ASSERT_NIL(op_writer->close());
}

TEST(WriterTest, SetAuthorityGlobalKeysExpandsToWriterChannels) {
    Rig r;
    auto writer = ASSERT_NIL_P(r.factory.open_writer(
        {
            .channels = {1, 2, 3},
            .subject = control::testutil::writer_subject({"arc", "arc-1"}),
        },
        nullptr
    ));
    ASSERT_NIL(writer->set_authority({.keys = {}, .authorities = {255}}));
    ASSERT_TRUE(r.states->is_authorized(1, {"arc", "arc-1"}));
    ASSERT_TRUE(r.states->is_authorized(2, {"arc", "arc-1"}));
    ASSERT_TRUE(r.states->is_authorized(3, {"arc", "arc-1"}));
}

TEST(WriterTest, SetAuthorityIncreaseEndToEnd) {
    auto bus = std::make_shared<Bus>();
    auto states = std::make_shared<control::States>();
    const x::control::Subject hotfire{"hotfire", "hf-1"};
    const x::control::Subject abort_sub{"abort", "abort-1"};

    states->set_authority(hotfire, 1002, 1, 200);

    auto mock_writer_factory = std::make_shared<
        ::driver::pipeline::testutil::WriterFactory>();
    WriterFactory writer_factory(mock_writer_factory, bus, states, 0, channels_of);
    auto writer = open_writer(writer_factory, 100, abort_sub);

    x::telem::Frame hotfire_frame;
    hotfire_frame.emplace(1, x::telem::Series(static_cast<float>(1.0)));
    auto filtered_before = states->filter(hotfire_frame, hotfire);
    ASSERT_EQ(filtered_before.size(), 1);

    ASSERT_NIL(writer->set_authority({.keys = {1}, .authorities = {255}}));

    auto filtered_after = states->filter(hotfire_frame, hotfire);
    ASSERT_TRUE(filtered_after.empty());

    x::telem::Frame abort_frame;
    abort_frame.emplace(1, x::telem::Series(static_cast<float>(0.0)));
    auto abort_filtered = states->filter(abort_frame, abort_sub);
    ASSERT_EQ(abort_filtered.size(), 1);
}

TEST(WriterTest, WriteFiltersUnauthorizedChannelsFromBus) {
    Rig r;
    const x::control::Subject arc{"arc", "arc-1"};
    const x::control::Subject other{"other", "other-1"};
    r.states->set_authority(other, 1003, 1, 200);
    auto sub = r.bus->subscribe({1, 2});
    auto writer = ASSERT_NIL_P(r.factory.open_writer(
        {
            .channels = {1, 2},
            .authorities = {100},
            .subject = control::testutil::writer_subject(arc),
        },
        nullptr
    ));
    x::telem::Frame frame;
    frame.emplace(1, x::telem::Series(static_cast<float>(1.0)));
    frame.emplace(2, x::telem::Series(static_cast<float>(2.0)));
    ASSERT_NIL(writer->write(frame));
    ASSERT_EVENTUALLY_EQ(r.mock_factory->writes->size(), 1);
    ASSERT_EQ(r.mock_factory->writes->at(0).size(), 2);
    x::telem::Frame received;
    ASSERT_TRUE(sub->try_pop(received));
    ASSERT_EQ(received.size(), 1);
}

TEST(WriterTest, WritePublishesNothingToBusWhenFullyUnauthorized) {
    Rig r;
    const x::control::Subject arc{"arc", "arc-1"};
    const x::control::Subject other{"other", "other-1"};
    r.states->set_authority(other, 1003, 1, 200);
    auto sub = r.bus->subscribe({1});
    auto writer = open_writer(r.factory, 100, arc);
    x::telem::Frame frame;
    frame.emplace(1, x::telem::Series(static_cast<float>(1.0)));
    ASSERT_NIL(writer->write(frame));
    ASSERT_EVENTUALLY_EQ(r.mock_factory->writes->size(), 1);
    x::telem::Frame received;
    ASSERT_FALSE(sub->try_pop(received));
}

TEST(WriterTest, WriteStillPublishesWhenNoAuthorityState) {
    Rig r;
    auto sub = r.bus->subscribe({1});
    auto writer = ASSERT_NIL_P(r.factory.open_writer(
        {
            .channels = {1},
            .subject = control::testutil::writer_subject({"arc", "arc-1"}),
        },
        nullptr
    ));
    x::telem::Frame frame;
    frame.emplace(1, x::telem::Series(static_cast<float>(42.0)));
    ASSERT_NIL(writer->write(frame));
    x::telem::Frame received;
    ASSERT_TRUE(sub->try_pop(received));
    ASSERT_EQ(received.size(), 1);
}

TEST(WriterTest, WriteFilterEndToEnd) {
    auto bus = std::make_shared<Bus>();
    auto states = std::make_shared<control::States>();
    const x::control::Subject hotfire{"hotfire", "hf-1"};
    const x::control::Subject abort_sub{"abort", "abort-1"};

    auto sub = bus->subscribe({1});
    auto mock_factory = std::make_shared<::driver::pipeline::testutil::WriterFactory>();
    WriterFactory factory(mock_factory, bus, states, 0, channels_of);

    auto hf_writer = open_writer(factory, 100, hotfire);
    auto ab_writer = open_writer(factory, 100, abort_sub);

    ASSERT_NIL(hf_writer->set_authority({.keys = {1}, .authorities = {200}}));

    x::telem::Frame hf_frame;
    hf_frame.emplace(1, x::telem::Series(static_cast<float>(1.0)));
    ASSERT_NIL(hf_writer->write(hf_frame));
    x::telem::Frame received;
    ASSERT_TRUE(sub->try_pop(received));
    ASSERT_EQ(received.size(), 1);

    ASSERT_NIL(ab_writer->set_authority({.keys = {1}, .authorities = {255}}));

    x::telem::Frame hf_frame2;
    hf_frame2.emplace(1, x::telem::Series(static_cast<float>(2.0)));
    ASSERT_NIL(hf_writer->write(hf_frame2));
    ASSERT_FALSE(sub->try_pop(received));

    x::telem::Frame ab_frame;
    ab_frame.emplace(1, x::telem::Series(static_cast<float>(0.0)));
    ASSERT_NIL(ab_writer->write(ab_frame));
    ASSERT_TRUE(sub->try_pop(received));
    ASSERT_EQ(received.size(), 1);
}

/// @brief it should fail a later write once the Core refuses a second frame, after the
/// bus already has the frame.
TEST(WriterTest, WriteErrorPropagatesFromCore) {
    Rig r(
        std::make_shared<::driver::pipeline::testutil::WriterFactory>(
            std::make_shared<x::sync::List<x::telem::Frame>>(),
            std::vector<x::errors::Error>{},
            std::vector<x::errors::Error>{},
            std::vector<int>{0, 0}
        )
    );
    auto sub = r.bus->subscribe({1});
    auto writer = ASSERT_NIL_P(
        r.factory.open_writer({.channels = {1}, .subject = TASK}, nullptr)
    );
    x::telem::Frame frame;
    frame.emplace(1, x::telem::Series(static_cast<float>(42.0)));
    ASSERT_NIL(writer->write(frame));
    x::telem::Frame received;
    ASSERT_TRUE(sub->try_pop(received));
    ASSERT_EQ(received.size(), 1);
    ASSERT_EVENTUALLY_TRUE(writer->write(frame).matches(x::errors::VALIDATION));
    ASSERT_OCCURRED_AS(writer->close(), x::errors::VALIDATION);
}

/// @brief it should not report an unreachable Core when it closes.
TEST(WriterTest, CloseIgnoresAnUnreachableCore) {
    Rig r(
        std::make_shared<::driver::pipeline::testutil::WriterFactory>(
            std::make_shared<x::sync::List<x::telem::Frame>>(),
            std::vector<x::errors::Error>{},
            std::vector<x::errors::Error>{freighter::UNREACHABLE}
        )
    );
    auto writer = ASSERT_NIL_P(
        r.factory.open_writer({.channels = {1}, .subject = TASK}, nullptr)
    );
    ASSERT_EVENTUALLY_EQ(r.mock_factory->writer_opens.load(), 1);
    ASSERT_NIL(writer->close());
}

/// @brief it should reopen the Core writer after an unreachable Core fails an
/// authority change, and send the change again.
TEST(WriterTest, SetAuthorityRetriesAfterAnUnreachableCore) {
    auto bus = std::make_shared<Bus>();
    auto states = std::make_shared<control::States>();
    auto mock_factory = std::make_shared<::driver::pipeline::testutil::WriterFactory>(
        std::make_shared<x::sync::List<x::telem::Frame>>(),
        std::vector<x::errors::Error>{},
        std::vector<x::errors::Error>{},
        std::vector<int>{},
        std::vector<x::errors::Error>{freighter::UNREACHABLE}
    );
    WriterFactory factory(
        mock_factory,
        bus,
        states,
        0,
        channels_of,
        {.breaker = {.base_interval = x::telem::MICROSECOND}}
    );
    auto writer = ASSERT_NIL_P(factory.open_writer(
        {
            .channels = {1},
            .subject = control::testutil::writer_subject({"arc", "arc-1"}),
        },
        nullptr
    ));
    ASSERT_NIL(writer->set_authority({.keys = {1}, .authorities = {200}}));
    ASSERT_TRUE(states->is_authorized(1, {"arc", "arc-1"}));
    ASSERT_EVENTUALLY_EQ(mock_factory->authority_changes->size(), 2);
    ASSERT_EQ(mock_factory->writer_opens.load(), 2);
    ASSERT_NIL(writer->close());
}

/// @brief it should reopen the Core writer with the authorities it last set.
TEST(WriterTest, ReopensWithTheAuthoritiesInEffect) {
    auto bus = std::make_shared<Bus>();
    auto states = std::make_shared<control::States>();
    auto mock_factory = std::make_shared<::driver::pipeline::testutil::WriterFactory>(
        std::make_shared<x::sync::List<x::telem::Frame>>(),
        std::vector<x::errors::Error>{},
        std::vector<x::errors::Error>{freighter::UNREACHABLE},
        std::vector<int>{0}
    );
    WriterFactory factory(
        mock_factory,
        bus,
        states,
        0,
        channels_of,
        {.breaker = {.base_interval = x::telem::MICROSECOND}}
    );
    auto writer = ASSERT_NIL_P(
        factory.open_writer({.channels = {1}, .subject = TASK}, nullptr)
    );
    ASSERT_NIL(writer->set_authority({.keys = {1}, .authorities = {200}}));
    x::telem::Frame frame;
    frame.emplace(1, x::telem::Series(static_cast<float>(42.0)));
    ASSERT_NIL(writer->write(frame));
    ASSERT_EVENTUALLY_EQ(mock_factory->writes->size(), 1);
    ASSERT_EQ(mock_factory->writer_opens.load(), 2);
    ASSERT_EQ(
        mock_factory->last_config().authorities,
        std::vector<x::control::Authority>{200}
    );
    ASSERT_NIL(writer->close());
}

/// @brief it should keep accepting writes while the Core is unreachable, and deliver
/// them once it returns.
TEST(WriterTest, WritesWhileTheCoreIsUnreachable) {
    auto bus = std::make_shared<Bus>();
    auto states = std::make_shared<control::States>();
    auto sub = bus->subscribe({1});
    auto mock_factory = std::make_shared<::driver::pipeline::testutil::WriterFactory>(
        std::make_shared<x::sync::List<x::telem::Frame>>(),
        std::vector<x::errors::Error>{
            freighter::UNREACHABLE,
            freighter::UNREACHABLE,
            freighter::UNREACHABLE,
        }
    );
    WriterFactory factory(
        mock_factory,
        bus,
        states,
        0,
        channels_of,
        {.breaker = {.base_interval = x::telem::MILLISECOND * 20}}
    );
    auto writer = ASSERT_NIL_P(
        factory.open_writer({.channels = {1}, .subject = TASK}, nullptr)
    );
    for (int i = 0; i < 3; i++) {
        x::telem::Frame frame;
        frame.emplace(1, x::telem::Series(static_cast<float>(i)));
        ASSERT_NIL(writer->write(frame));
        x::telem::Frame received;
        ASSERT_TRUE(sub->try_pop(received));
    }
    ASSERT_EVENTUALLY_EQ(mock_factory->writes->size(), 3);
    ASSERT_EQ(mock_factory->writer_opens.load(), 4);
    ASSERT_NIL(writer->close());
}

/// @brief set_authority should return a validation error when the authorities size does
/// not match the keys size and is not 1.
TEST(WriterTest, SetAuthorityRejectsMismatchedSizes) {
    Rig r;
    auto writer = ASSERT_NIL_P(
        r.factory.open_writer({.channels = {1, 2, 3}, .subject = TASK}, nullptr)
    );
    ASSERT_OCCURRED_AS(
        writer->set_authority({.keys = {1, 2, 3}, .authorities = {100, 200}}),
        x::errors::VALIDATION
    );
}

/// @brief set_authority should accept a single authority broadcast to all keys.
TEST(WriterTest, SetAuthoritySingleAuthorityBroadcast) {
    Rig r;
    auto writer = ASSERT_NIL_P(
        r.factory.open_writer({.channels = {1, 2, 3}, .subject = TASK}, nullptr)
    );
    ASSERT_NIL(writer->set_authority({.keys = {1, 2, 3}, .authorities = {200}}));
}

/// @brief set_authority should accept per-key authorities with matching sizes.
TEST(WriterTest, SetAuthorityMatchingSizes) {
    Rig r;
    auto writer = ASSERT_NIL_P(
        r.factory.open_writer({.channels = {1, 2}, .subject = TASK}, nullptr)
    );
    ASSERT_NIL(writer->set_authority({.keys = {1, 2}, .authorities = {100, 200}}));
}

/// @brief it should fail to open a writer when its channels cannot be retrieved.
TEST(WriterTest, FailsToOpenWhenChannelsCannotBeRetrieved) {
    const RetrieveChannels retrieve = [](const std::vector<synnax::channel::Key> &,
                                         const std::shared_ptr<freighter::Canceler> &) {
        return std::pair{
            std::vector<synnax::channel::Channel>{},
            x::errors::Error(x::errors::VALIDATION, "channel 1 not found")
        };
    };
    WriterFactory factory(
        std::make_shared<::driver::pipeline::testutil::WriterFactory>(),
        std::make_shared<Bus>(),
        std::make_shared<control::States>(),
        0,
        retrieve
    );
    ASSERT_OCCURRED_AS_P(
        factory.open_writer({.channels = {1}, .subject = TASK}, nullptr),
        x::errors::VALIDATION
    );
}

/// @brief it should open and queue frames while the Core cannot give the channels, then
/// deliver them once it can.
TEST(WriterTest, OpensWhileChannelsCannotBeRetrieved) {
    auto bus = std::make_shared<Bus>();
    auto sub = bus->subscribe({2});
    auto retrieves = std::make_shared<std::atomic<int>>(0);
    const RetrieveChannels retrieve = [retrieves](
                                          const std::vector<synnax::channel::Key> &,
                                          const std::shared_ptr<freighter::Canceler> &
                                      ) {
        if (retrieves->fetch_add(1) < 3)
            return std::pair{
                std::vector<synnax::channel::Channel>{},
                x::errors::Error(freighter::UNREACHABLE)
            };
        std::vector<synnax::channel::Channel> channels(1);
        channels[0].key = 2;
        return std::pair{channels, x::errors::NIL};
    };
    auto mock_factory = std::make_shared<::driver::pipeline::testutil::WriterFactory>();
    WriterFactory factory(
        mock_factory,
        bus,
        std::make_shared<control::States>(),
        0,
        retrieve,
        {.breaker = {.base_interval = x::telem::MILLISECOND}}
    );
    auto writer = ASSERT_NIL_P(
        factory.open_writer({.channels = {2}, .subject = TASK}, nullptr)
    );
    x::telem::Frame fr;
    fr.emplace(2, x::telem::Series(1.0f));
    ASSERT_NIL(writer->write(fr));
    x::telem::Frame received;
    ASSERT_TRUE(sub->try_pop(received));
    ASSERT_EVENTUALLY_EQ(mock_factory->writes->size(), 1);
    ASSERT_GE(retrieves->load(), 4);
    x::telem::Frame fr2;
    fr2.emplace(2, x::telem::Series(2.0f));
    ASSERT_NIL(writer->write(fr2));
    ASSERT_TRUE(sub->try_pop(received));
    ASSERT_NIL(writer->close());
}

/// @brief a source that sends a set number of frames, then empty ones.
class BoundedSource final : public ::driver::pipeline::Source {
public:
    std::atomic<size_t> remaining = 0;

    x::errors::Error read(
        x::breaker::Breaker &,
        x::telem::Frame &fr,
        ::driver::pipeline::Authorities &
    ) override {
        std::this_thread::sleep_for(std::chrono::microseconds(100));
        if (this->remaining == 0) return x::errors::NIL;
        this->remaining--;
        fr.emplace(1, x::telem::Series(static_cast<float>(1.0)));
        return x::errors::NIL;
    }
};

/// @brief it should start the drop count of a new run at 0, after a run that dropped
/// frames.
TEST(WriterTest, StartsEachRunWithNoDrops) {
    const auto server = std::make_shared<::driver::pipeline::testutil::WriterFactory>(
        std::make_shared<x::sync::List<x::telem::Frame>>(),
        std::vector<x::errors::Error>(1000, freighter::UNREACHABLE)
    );
    using Warnings = x::sync::List<std::pair<std::string, std::string>>;
    const auto warnings = std::make_shared<Warnings>();
    constexpr size_t frame_size = FRAME_OVERHEAD + SERIES_OVERHEAD + sizeof(float);
    const auto source = std::make_shared<BoundedSource>();
    auto pipeline = ::driver::pipeline::Acquisition(
        std::make_shared<WriterFactory>(
            server,
            std::make_shared<Bus>(),
            std::make_shared<control::States>(),
            0,
            channels_of,
            ForwarderConfig{
                .budget = std::make_shared<Budget>(2 * frame_size),
                .drain_timeout = 10 * x::telem::MILLISECOND,
                .warn = [warnings](
                            const std::string &message,
                            const std::string &description
                        ) { warnings->push_back({message, description}); },
                .breaker = {.base_interval = x::telem::MILLISECOND},
            }
        ),
        synnax::framer::WriterConfig{.channels = {1}, .subject = TASK},
        source,
        x::breaker::Config{.base_interval = x::telem::MICROSECOND * 10}
    );
    source->remaining = 5;
    ASSERT_TRUE(pipeline.start());
    ASSERT_EVENTUALLY_EQ(source->remaining.load(), 0);
    ASSERT_TRUE(pipeline.stop());
    ASSERT_EQ(
        warnings->at(warnings->size() - 1).second,
        "Dropped 3 frames because the Driver's queue for the Core was full. Dropped 2 frames "
        "because the task stopped before delivery to the Core."
    );
    const auto first_run = warnings->size();
    // Ends the outage for the second run.
    server->open_errors.clear();
    source->remaining = 2;
    ASSERT_TRUE(pipeline.start());
    ASSERT_EVENTUALLY_EQ(server->writes->size(), 2);
    ASSERT_TRUE(pipeline.stop());
    for (size_t i = first_run; i < warnings->size(); i++)
        EXPECT_NE(warnings->at(i).first, "Dropped frames");
}

/// @brief it should mark a writer open on the Core once its forwarder opens, so a
/// decrease waits for the Core's transfer.
TEST(WriterTest, MarksAWriterOpenOnTheCore) {
    auto states = std::make_shared<control::States>();
    WriterFactory factory(
        std::make_shared<::driver::pipeline::testutil::WriterFactory>(),
        std::make_shared<Bus>(),
        states,
        0,
        channels_of
    );
    const x::control::Subject arc{.key = "arc-1", .name = "arc"};
    const x::control::Subject op{.key = "op-1", .name = "operator"};
    auto arc_writer = open_writer(factory, 200, arc);
    auto op_writer = open_writer(factory, 100, op);
    ASSERT_NIL(arc_writer->set_authority({.keys = {1}, .authorities = {50}}));
    ASSERT_TRUE(states->is_authorized(1, arc));
    ASSERT_NIL(op_writer->close());
    ASSERT_NIL(arc_writer->close());
}

namespace {
x::telem::Frame frame(const float value) {
    x::telem::Frame fr;
    fr.emplace(1, x::telem::Series(value));
    return fr;
}

x::control::State<synnax::channel::Key>
held(const x::control::Subject &subject, const x::control::Authority authority) {
    return {.subject = subject, .resource = 1, .authority = authority};
}
}

/// @brief it should leave a writer that the Core still lists as a holder open on
/// reconnect, so it keeps waiting for the Core.
TEST(WriterTest, SetKeepsAWriterTheCoreStillLists) {
    auto bus = std::make_shared<Bus>();
    auto states = std::make_shared<control::States>();
    const x::control::Subject arc{"arc", "arc-1"};
    const x::control::Subject op{"operator", "op-1"};
    auto arc_core = std::make_shared<::driver::pipeline::testutil::WriterFactory>();
    auto op_core = std::make_shared<::driver::pipeline::testutil::WriterFactory>();
    WriterFactory arc_factory(arc_core, bus, states, 0, channels_of);
    WriterFactory op_factory(op_core, bus, states, 0, channels_of);
    auto arc_writer = open_writer(arc_factory, 150, arc);
    auto op_writer = open_writer(op_factory, 200, op);
    states->disconnect();
    states->set({held(op, 200)});
    ASSERT_NIL(op_writer->write(frame(1)));
    ASSERT_EVENTUALLY_EQ(op_core->writes->size(), 1);
    ASSERT_EQ(op_core->writer_opens.load(), 1);
    ASSERT_EQ(arc_core->writer_opens.load(), 1);
    ASSERT_NIL(op_writer->set_authority({.keys = {1}, .authorities = {100}}));
    ASSERT_TRUE(states->is_authorized(1, op));
    ASSERT_FALSE(states->is_authorized(1, arc));
    ASSERT_NIL(op_writer->close());
    ASSERT_NIL(arc_writer->close());
}

/// @brief it should leave a healthy writer open on reconnect when the Core does not
/// list it as a holder, so it keeps waiting for the Core.
TEST(WriterTest, SetKeepsAWriterTheCoreDoesNotList) {
    auto bus = std::make_shared<Bus>();
    auto states = std::make_shared<control::States>();
    const x::control::Subject arc{"arc", "arc-1"};
    const x::control::Subject op{"operator", "op-1"};
    auto arc_core = std::make_shared<::driver::pipeline::testutil::WriterFactory>();
    auto op_core = std::make_shared<::driver::pipeline::testutil::WriterFactory>();
    WriterFactory arc_factory(arc_core, bus, states, 0, channels_of);
    WriterFactory op_factory(op_core, bus, states, 0, channels_of);
    auto arc_writer = open_writer(arc_factory, 150, arc);
    auto op_writer = open_writer(op_factory, 200, op);
    states->disconnect();
    states->set({});
    ASSERT_NIL(op_writer->set_authority({.keys = {1}, .authorities = {100}}));
    ASSERT_NIL(op_writer->write(frame(1)));
    ASSERT_EVENTUALLY_EQ(op_core->writes->size(), 1);
    ASSERT_EQ(op_core->writer_opens.load(), 1);
    ASSERT_EQ(arc_core->writer_opens.load(), 1);
    ASSERT_TRUE(states->is_authorized(1, op));
    ASSERT_FALSE(states->is_authorized(1, arc));
    ASSERT_NIL(op_writer->close());
    ASSERT_NIL(arc_writer->close());
}

/// @brief it should hand a channel off locally when a writer that did not hold it at a
/// Core restart closes, because the restart ended its idle Core stream.
TEST(WriterTest, HandsOffLocallyForAWriterTheCoreForgot) {
    auto bus = std::make_shared<Bus>();
    auto states = std::make_shared<control::States>();
    const x::control::Subject arc{"arc", "arc-1"};
    const x::control::Subject op{"operator", "op-1"};
    const x::control::Subject remote{"console", "console-1"};
    std::vector<x::errors::Error> open_errors(1000, freighter::UNREACHABLE);
    open_errors[0] = x::errors::NIL;
    auto arc_core = std::make_shared<::driver::pipeline::testutil::WriterFactory>(
        std::make_shared<x::sync::List<x::telem::Frame>>(),
        open_errors
    );
    auto op_core = std::make_shared<::driver::pipeline::testutil::WriterFactory>();
    WriterFactory arc_factory(
        arc_core,
        bus,
        states,
        0,
        channels_of,
        {.drain_timeout = 10 * x::telem::MILLISECOND,
         .breaker = {.base_interval = x::telem::MILLISECOND}}
    );
    WriterFactory op_factory(op_core, bus, states, 0, channels_of);
    states->set({held(remote, 200)});
    auto arc_writer = open_writer(arc_factory, 150, arc);
    auto op_writer = open_writer(op_factory, 100, op);
    ASSERT_TRUE(states->is_authorized(1, remote));
    states->disconnect();
    arc_core->end_stream(freighter::UNREACHABLE);
    ASSERT_EVENTUALLY_GE(arc_core->writer_opens.load(), 2);
    states->set({});
    ASSERT_TRUE(states->is_authorized(1, arc));
    ASSERT_NIL(arc_writer->close());
    ASSERT_TRUE(states->is_authorized(1, op));
    ASSERT_NIL(op_writer->close());
}

/// @brief it should keep waiting for the Core after reconnect for a writer that
/// reopened on the Core before the disconnect ran.
TEST(WriterTest, KeepsAWriterThatReopenedBeforeTheDisconnect) {
    auto bus = std::make_shared<Bus>();
    auto states = std::make_shared<control::States>();
    const x::control::Subject arc{"arc", "arc-1"};
    const x::control::Subject op{"operator", "op-1"};
    auto arc_core = std::make_shared<::driver::pipeline::testutil::WriterFactory>(
        std::make_shared<x::sync::List<x::telem::Frame>>(),
        std::vector<x::errors::Error>{},
        std::vector<x::errors::Error>{freighter::UNREACHABLE},
        std::vector<int>{0}
    );
    auto op_core = std::make_shared<::driver::pipeline::testutil::WriterFactory>();
    WriterFactory arc_factory(
        arc_core,
        bus,
        states,
        0,
        channels_of,
        {.breaker = {.base_interval = x::telem::MILLISECOND}}
    );
    WriterFactory op_factory(op_core, bus, states, 0, channels_of);
    auto arc_writer = open_writer(arc_factory, 200, arc);
    auto op_writer = open_writer(op_factory, 150, op);
    ASSERT_NIL(arc_writer->write(frame(0)));
    ASSERT_EVENTUALLY_EQ(arc_core->writes->size(), 1);
    ASSERT_EQ(arc_core->writer_opens.load(), 2);
    states->disconnect();
    states->set({held(arc, 200)});
    ASSERT_NIL(arc_writer->write(frame(1)));
    ASSERT_EVENTUALLY_EQ(arc_core->writes->size(), 2);
    ASSERT_EQ(arc_core->writer_opens.load(), 2);
    ASSERT_NIL(arc_writer->set_authority({.keys = {1}, .authorities = {100}}));
    ASSERT_TRUE(states->is_authorized(1, arc));
    ASSERT_FALSE(states->is_authorized(1, op));
    ASSERT_NIL(op_writer->close());
    ASSERT_NIL(arc_writer->close());
}

/// @brief it should open the Core writer again at once when the control state is read
/// after reconnect, instead of waiting out its backoff.
TEST(WriterTest, ReopensAtOnceOnReconnect) {
    auto states = std::make_shared<control::States>();
    auto mock_factory = std::make_shared<::driver::pipeline::testutil::WriterFactory>(
        std::make_shared<x::sync::List<x::telem::Frame>>(),
        std::vector<x::errors::Error>{freighter::UNREACHABLE}
    );
    WriterFactory factory(
        mock_factory,
        std::make_shared<Bus>(),
        states,
        0,
        channels_of,
        {.breaker = {.base_interval = x::telem::HOUR}}
    );
    auto writer = ASSERT_NIL_P(
        factory.open_writer({.channels = {1}, .subject = TASK}, nullptr)
    );
    ASSERT_NIL(writer->write(frame(0)));
    states->disconnect();
    states->set({});
    ASSERT_EVENTUALLY_EQ(mock_factory->writes->size(), 1);
    ASSERT_EQ(mock_factory->writer_opens.load(), 2);
    ASSERT_NIL(writer->close());
}

/// @brief a spool in a new temporary directory, which the fixture removes when it
/// ends.
class WriterSpoolTest : public ::testing::Test {
    std::filesystem::path dir = std::filesystem::temp_directory_path() /
                                ("writer_test_" + x::uuid::create().to_string());

protected:
    std::shared_ptr<spool::Spool> spool = ASSERT_NIL_P(
        spool::Spool::open({.dir = this->dir})
    );

    void TearDown() override {
        this->spool.reset();
        std::filesystem::remove_all(this->dir);
    }
};

/// @brief it should spool the frames of an outage under a header with the channels of
/// the writer, their types, and its time groups.
TEST_F(WriterSpoolTest, SpoolsWithTheChannelsOfTheWriter) {
    const auto cluster = x::uuid::create();
    const auto server = std::make_shared<::driver::pipeline::testutil::WriterFactory>(
        std::make_shared<x::sync::List<x::telem::Frame>>(),
        std::vector<x::errors::Error>{freighter::UNREACHABLE}
    );
    auto factory = spooling_core(
        server,
        spool,
        {{.key = 1, .data_type = x::telem::TIMESTAMP_T},
         {.key = 2, .data_type = x::telem::FLOAT32_T},
         {.key = 3, .data_type = x::telem::FLOAT64_T}},
        std::make_shared<control::States>(),
        cluster
    );
    auto writer = ASSERT_NIL_P(factory.open_writer(
        {.channels = {1, 2, 3}, .subject = TASK, .time_groups = {{1, 2, 3}}},
        nullptr
    ));
    x::telem::Frame fr;
    fr.emplace_time(0, x::telem::Series(x::telem::Timestamp(20)));
    fr.emplace(1, x::telem::Series(x::telem::Timestamp(10)));
    fr.emplace(2, x::telem::Series(1.5f));
    fr.emplace(3, x::telem::Series(2.5));
    ASSERT_NIL(writer->write(fr));
    ASSERT_NIL(writer->close());
    const auto keys = spool->segments();
    ASSERT_EQ(keys.size(), 1);
    const auto reader = ASSERT_NIL_P(spool->open_reader(keys[0]));
    EXPECT_EQ(reader->header.cluster, cluster);
    EXPECT_EQ(reader->header.rack, 7);
    EXPECT_EQ(reader->header.subject.name, "task");
    EXPECT_EQ(reader->header.subject.group, 7);
    EXPECT_EQ(reader->header.channels, (std::vector<std::uint32_t>{1, 2, 3}));
    EXPECT_EQ(
        reader->header.time_groups,
        (std::vector<std::vector<std::uint32_t>>{{1, 2, 3}})
    );
    EXPECT_EQ(
        reader->header.data_types,
        (std::vector{x::telem::TIMESTAMP_T, x::telem::FLOAT32_T, x::telem::FLOAT64_T})
    );
    const auto read = ASSERT_NIL_P(reader->read());
    ASSERT_TRUE(read.has_value());
    EXPECT_EQ(read.value().at<float>(2, 0), 1.5f);
    EXPECT_EQ(read.value().at<double>(3, 0), 2.5);
    EXPECT_EQ(spool::first_timestamp(read.value()), x::telem::Timestamp(20));
}

/// @brief it should spool each channel in the type that the writer names, not in the
/// type that a retrieve gives after a channel edit.
TEST_F(WriterSpoolTest, SpoolsInTheTypesThatTheWriterNames) {
    const auto server = std::make_shared<::driver::pipeline::testutil::WriterFactory>(
        std::make_shared<x::sync::List<x::telem::Frame>>(),
        std::vector<x::errors::Error>{freighter::UNREACHABLE}
    );
    auto factory = spooling_core(
        server,
        spool,
        {{.key = 1, .data_type = x::telem::TIMESTAMP_T},
         {.key = 2, .data_type = x::telem::FLOAT64_T}},
        std::make_shared<control::States>(),
        x::uuid::create()
    );
    auto writer = ASSERT_NIL_P(factory.open_writer(
        {
            .channels = {1, 2},
            .subject = TASK,
            .data_types = {{2, x::telem::FLOAT32_T}},
        },
        nullptr
    ));
    x::telem::Frame fr;
    fr.emplace(1, x::telem::Series(x::telem::Timestamp(10)));
    fr.emplace(2, x::telem::Series(1.5f));
    ASSERT_NIL(writer->write(fr));
    ASSERT_NIL(writer->close());
    const auto keys = spool->segments();
    ASSERT_EQ(keys.size(), 1);
    const auto reader = ASSERT_NIL_P(spool->open_reader(keys[0]));
    EXPECT_EQ(
        reader->header.data_types,
        (std::vector{x::telem::TIMESTAMP_T, x::telem::FLOAT32_T})
    );
}

/// @brief it should spool its queue with the channels it held before its gate closed,
/// also when a lower local writer takes them at the close.
TEST_F(WriterSpoolTest, SpoolsWithTheAuthorityItHeldBeforeItsGateCloses) {
    const auto server = std::make_shared<::driver::pipeline::testutil::WriterFactory>(
        std::make_shared<x::sync::List<x::telem::Frame>>(),
        std::vector<x::errors::Error>(4, freighter::UNREACHABLE)
    );
    auto factory = spooling_core(
        server,
        spool,
        {{.key = 1, .data_type = x::telem::FLOAT32_T}}
    );
    auto high = open_writer(factory, 200, {.key = "high", .name = "high"});
    auto low = open_writer(factory, 100, {.key = "low", .name = "low"});
    x::telem::Frame fr;
    fr.emplace(1, x::telem::Series(1.5f));
    ASSERT_NIL(high->write(fr));
    ASSERT_NIL(high->close());
    const auto keys = spool->segments();
    ASSERT_EQ(keys.size(), 1);
    const auto reader = ASSERT_NIL_P(spool->open_reader(keys[0]));
    EXPECT_EQ(reader->header.subject.name, "high");
    const auto spooled = ASSERT_NIL_P(reader->read());
    ASSERT_TRUE(spooled.has_value());
    EXPECT_EQ(spooled.value().size(), 1);
    ASSERT_NIL(low->close());
}

/// @brief finds the Core unreachable, and once held, holds each open until the test
/// releases it.
class HeldOpenFactory final : public ::driver::pipeline::WriterFactory {
    std::mutex mu;
    std::condition_variable cv;
    bool released = false;

public:
    std::atomic<bool> held = false;
    std::atomic<bool> holding = false;

    void release() {
        {
            std::lock_guard lock(this->mu);
            this->released = true;
        }
        this->cv.notify_all();
    }

    std::pair<std::unique_ptr<::driver::pipeline::Writer>, x::errors::Error>
    open_writer(
        const synnax::framer::WriterConfig &,
        const std::shared_ptr<freighter::Canceler> &
    ) override {
        if (this->held) {
            std::unique_lock lock(this->mu);
            this->holding = true;
            this->cv.wait(lock, [this] { return this->released; });
        }
        return {nullptr, freighter::UNREACHABLE};
    }
};

/// @brief it should spool the frames it queued before an authority change with the
/// channels it held before the change, also when the change hands them to another
/// writer.
TEST_F(WriterSpoolTest, SpoolsWithTheAuthorityItHeldBeforeAChange) {
    const auto server = std::make_shared<HeldOpenFactory>();
    const auto states = std::make_shared<control::States>();
    auto factory = spooling_core(
        server,
        spool,
        {{.key = 1, .data_type = x::telem::FLOAT32_T}},
        states
    );
    auto high = open_writer(factory, 200, {.key = "high", .name = "high"});
    auto low = open_writer(factory, 100, {.key = "low", .name = "low"});
    server->held = true;
    states->disconnect();
    states->set({});
    ASSERT_EVENTUALLY_TRUE(server->holding.load());
    x::telem::Frame fr;
    fr.emplace(1, x::telem::Series(1.5f));
    ASSERT_NIL(high->write(fr));
    ASSERT_NIL(high->set_authority({.authorities = {50}}));
    server->release();
    ASSERT_NIL(high->close());
    ASSERT_NIL(low->close());
    const auto spooled = spooled_frames(*spool, "high");
    ASSERT_EQ(spooled.size(), 1);
    EXPECT_EQ(spooled[0].size(), 1);
}

/// @brief opens writers whose writes wait until the test loses the Core, then fail as
/// unreachable. Later opens find the Core unreachable.
class StallingFactory final : public ::driver::pipeline::WriterFactory {
    std::mutex mu;
    std::condition_variable cv;
    bool lost = false;

    class Writer final : public ::driver::pipeline::Writer {
        StallingFactory &factory;

    public:
        explicit Writer(StallingFactory &factory): factory(factory) {}

        x::errors::Error write(const x::telem::Frame &) override {
            std::unique_lock lock(this->factory.mu);
            this->factory.started++;
            this->factory.cv.wait(lock, [this] { return this->factory.lost; });
            return freighter::UNREACHABLE;
        }

        [[nodiscard]] bool wait() override {
            std::unique_lock lock(this->factory.mu);
            this->factory.cv.wait(lock, [this] { return this->factory.lost; });
            return true;
        }

        x::errors::Error close() override {
            std::lock_guard lock(this->factory.mu);
            return this->factory.lost ? freighter::UNREACHABLE : x::errors::NIL;
        }
    };

public:
    std::atomic<size_t> started = 0;

    void lose() {
        {
            std::lock_guard lock(this->mu);
            this->lost = true;
        }
        this->cv.notify_all();
    }

    std::pair<std::unique_ptr<::driver::pipeline::Writer>, x::errors::Error>
    open_writer(
        const synnax::framer::WriterConfig &,
        const std::shared_ptr<freighter::Canceler> &
    ) override {
        std::lock_guard lock(this->mu);
        if (this->lost) return {nullptr, freighter::UNREACHABLE};
        return {std::make_unique<Writer>(*this), x::errors::NIL};
    }
};

/// @brief it should spool a frame that it wrote while the Core was reachable, also when
/// another writer takes the channel after the Core goes away and before the frame
/// reaches the spool.
TEST_F(WriterSpoolTest, SpoolsAFrameWrittenBeforeALaterHandOff) {
    const auto server = std::make_shared<StallingFactory>();
    auto factory = spooling_core(
        server,
        spool,
        {{.key = 1, .data_type = x::telem::FLOAT32_T}}
    );
    auto low = open_writer(factory, 200, {.key = "low", .name = "low"});
    auto high = open_writer(factory, 100, {.key = "high", .name = "high"});
    x::telem::Frame fr;
    fr.emplace(1, x::telem::Series(1.5f));
    ASSERT_NIL(low->write(fr));
    ASSERT_EVENTUALLY_EQ(server->started.load(), 1);
    server->lose();
    ASSERT_NIL(high->set_authority({.authorities = {250}}));
    ASSERT_NIL(low->close());
    ASSERT_NIL(high->close());
    const auto spooled = spooled_frames(*spool, "low");
    ASSERT_EQ(spooled.size(), 1);
    EXPECT_EQ(spooled[0].size(), 1);
}

/// @brief it should send the Core the full frame while it is reachable, and spool only
/// the channels that the writer held at the write.
TEST_F(WriterSpoolTest, SpoolsTheChannelsItHeldAtALiveWrite) {
    const auto server = std::make_shared<StallingFactory>();
    auto factory = spooling_core(
        server,
        spool,
        {{.key = 1, .data_type = x::telem::FLOAT32_T},
         {.key = 2, .data_type = x::telem::FLOAT32_T}}
    );
    auto high = open_writer(factory, {2}, {200}, {.key = "high", .name = "high"});
    auto low = open_writer(factory, {1, 2}, {100, 100}, {.key = "low", .name = "low"});
    x::telem::Frame fr;
    fr.emplace(1, x::telem::Series(1.5f));
    fr.emplace(2, x::telem::Series(2.5f));
    ASSERT_NIL(low->write(fr));
    ASSERT_EVENTUALLY_EQ(server->started.load(), 1);
    server->lose();
    ASSERT_NIL(low->close());
    ASSERT_NIL(high->close());
    const auto spooled = spooled_frames(*spool, "low");
    ASSERT_EQ(spooled.size(), 1);
    ASSERT_EQ(spooled[0].size(), 1);
    EXPECT_TRUE(spooled[0].contains(1));
}

/// @brief it should keep the frames of an outage in its queue, not in the spool, until
/// it gets the channels of the writer from the Core, and count them as stopped when
/// the task stops first.
TEST_F(WriterSpoolTest, KeepsFramesOutOfTheSpoolBeforeItGetsTheChannels) {
    const auto server = std::make_shared<::driver::pipeline::testutil::WriterFactory>();
    auto warnings = std::make_shared<x::sync::List<std::string>>();
    WriterFactory factory(
        server,
        std::make_shared<Bus>(),
        std::make_shared<control::States>(),
        7,
        [](const std::vector<synnax::channel::Key> &,
           const std::shared_ptr<freighter::Canceler> &) {
            return std::pair{
                std::vector<synnax::channel::Channel>{},
                freighter::UNREACHABLE,
            };
        },
        {.warn =
             [warnings](const std::string &, const std::string &description) {
                 warnings->push_back(description);
             },
         .breaker = {.base_interval = x::telem::HOUR}},
        {.spool = spool, .header = {.cluster = x::uuid::create()}}
    );
    auto writer = ASSERT_NIL_P(
        factory.open_writer({.channels = {1}, .subject = TASK}, nullptr)
    );
    x::telem::Frame fr;
    fr.emplace(1, x::telem::Series(1.5f));
    ASSERT_NIL(writer->write(fr));
    ASSERT_NIL(writer->close());
    ASSERT_TRUE(spool->segments().empty());
    ASSERT_FALSE(warnings->empty());
    ASSERT_EQ(
        warnings->at(warnings->size() - 1),
        "Dropped 1 frame because the task stopped before delivery to the Core."
    );
}

/// @brief it should spool only the channels that the task held when it wrote a frame,
/// and no frame of which it held none.
TEST_F(WriterSpoolTest, SpoolsOnlyTheChannelsThatTheTaskHeldAtTheWrite) {
    const auto server = std::make_shared<StallingFactory>();
    auto factory = spooling_core(
        server,
        spool,
        {{.key = 1, .data_type = x::telem::FLOAT32_T},
         {.key = 2, .data_type = x::telem::FLOAT32_T}}
    );
    auto low = open_writer(factory, {1, 2}, {200}, {.key = "low", .name = "low"});
    auto high = open_writer(factory, {2}, {250}, {.key = "high", .name = "high"});
    x::telem::Frame some;
    some.emplace(1, x::telem::Series(1.5f));
    some.emplace(2, x::telem::Series(2.5f));
    ASSERT_NIL(low->write(some));
    x::telem::Frame none;
    none.emplace(2, x::telem::Series(3.5f));
    ASSERT_NIL(low->write(none));
    ASSERT_EVENTUALLY_EQ(server->started.load(), 1);
    server->lose();
    ASSERT_NIL(low->close());
    ASSERT_NIL(high->close());
    const auto spooled = spooled_frames(*spool, "low");
    ASSERT_EQ(spooled.size(), 1);
    ASSERT_EQ(spooled[0].size(), 1);
    EXPECT_EQ(spooled[0].channels->at(0), 1);
    EXPECT_EQ(spooled[0].at<float>(1, 0), 1.5f);
}

namespace {
/// @returns a frame with one sample on each of keys, and a time of one stamp for each
/// of groups, as a source of a writer with time groups builds it.
x::telem::Frame timed(
    const std::vector<synnax::channel::Key> &keys,
    const std::vector<std::uint32_t> &groups
) {
    x::telem::Frame fr;
    for (const auto key: keys)
        fr.emplace(key, x::telem::Series(static_cast<float>(key)));
    for (const auto group: groups)
        fr.emplace_time(group, x::telem::Series(x::telem::Timestamp(100 + group)));
    return fr;
}

/// @returns the groups of the times of fr, in order.
std::vector<std::uint32_t> time_groups(const x::telem::Frame &fr) {
    std::vector<std::uint32_t> groups;
    if (fr.times != nullptr)
        for (const auto &t: *fr.times)
            groups.push_back(t.group);
    return groups;
}
}

/// @brief it should give each frame on the bus the id of its writer and the group of
/// each series, and leave both off the frame to the Core.
TEST(WriterTest, SetsTheWriterAndGroupsOnTheBusOnly) {
    auto bus = std::make_shared<Bus>();
    auto sub = bus->subscribe({1, 2});
    auto mock_factory = std::make_shared<::driver::pipeline::testutil::WriterFactory>();
    WriterFactory
        factory(mock_factory, bus, std::make_shared<control::States>(), 0, channels_of);
    auto writer = ASSERT_NIL_P(factory.open_writer(
        {.channels = {1, 2}, .subject = TASK, .time_groups = {{1}, {2}}},
        nullptr
    ));
    ASSERT_NIL(writer->write(timed({1, 2}, {0, 1})));
    x::telem::Frame received;
    ASSERT_TRUE(sub->try_pop(received));
    EXPECT_NE(received.writer, 0);
    ASSERT_NE(received.groups, nullptr);
    EXPECT_EQ(*received.groups, (std::vector<std::uint32_t>{0, 1}));
    EXPECT_EQ(time_groups(received), (std::vector<std::uint32_t>{0, 1}));
    ASSERT_EVENTUALLY_EQ(mock_factory->writes->size(), 1);
    const auto &to_core = mock_factory->writes->at(0);
    EXPECT_EQ(to_core.writer, 0);
    EXPECT_EQ(to_core.groups, nullptr);
    EXPECT_EQ(time_groups(to_core), (std::vector<std::uint32_t>{0, 1}));
    ASSERT_NIL(writer->close());
}

/// @brief it should spool the time of a group only while the writer holds a channel
/// of the group, when another writer holds the channel of the other group.
TEST_F(WriterSpoolTest, SpoolsTheTimeOfTheGroupsItHolds) {
    const auto server = std::make_shared<::driver::pipeline::testutil::WriterFactory>(
        std::make_shared<x::sync::List<x::telem::Frame>>(),
        std::vector<x::errors::Error>(4, freighter::UNREACHABLE)
    );
    auto factory = spooling_core(
        server,
        spool,
        {{.key = 1, .data_type = x::telem::FLOAT32_T},
         {.key = 2, .data_type = x::telem::FLOAT32_T}}
    );
    auto high = open_writer(factory, {2}, {200}, {.key = "high", .name = "high"});
    auto grouped = ASSERT_NIL_P(factory.open_writer(
        {.channels = {1, 2},
         .authorities = {100},
         .subject = control::testutil::writer_subject(
             {.key = "grouped", .name = "grouped"}
         ),
         .time_groups = {{1}, {2}}},
        nullptr
    ));
    ASSERT_NIL(grouped->write(timed({1, 2}, {0, 1})));
    ASSERT_NIL(grouped->close());
    const auto spooled = spooled_frames(*spool, "grouped");
    ASSERT_EQ(spooled.size(), 1);
    EXPECT_EQ(*spooled[0].channels, (std::vector<std::uint32_t>{1}));
    EXPECT_EQ(time_groups(spooled[0]), (std::vector<std::uint32_t>{0}));
    ASSERT_NIL(high->close());
}

/// @brief it should spool the time of a group only while the writer holds a channel
/// of the group, when the bus holds its frames and the spool filter decides.
TEST_F(WriterSpoolTest, SpoolsTheTimeOfTheGroupsItHoldsDuringAHold) {
    const auto server = std::make_shared<::driver::pipeline::testutil::WriterFactory>(
        std::make_shared<x::sync::List<x::telem::Frame>>(),
        std::vector<x::errors::Error>(4, freighter::UNREACHABLE)
    );
    const auto states = std::make_shared<control::States>();
    auto factory = spooling_core(
        server,
        spool,
        {{.key = 1, .data_type = x::telem::FLOAT32_T},
         {.key = 2, .data_type = x::telem::FLOAT32_T}},
        states
    );
    auto high = open_writer(factory, {2}, {200}, {.key = "high", .name = "high"});
    auto grouped = ASSERT_NIL_P(factory.open_writer(
        {.channels = {1, 2},
         .authorities = {100},
         .subject = control::testutil::writer_subject(
             {.key = "grouped", .name = "grouped"}
         ),
         .time_groups = {{1}, {2}}},
        nullptr
    ));
    states->hold();
    ASSERT_NIL(grouped->write(timed({1, 2}, {0, 1})));
    ASSERT_NIL(grouped->close());
    const auto spooled = spooled_frames(*spool, "grouped");
    ASSERT_EQ(spooled.size(), 1);
    EXPECT_EQ(*spooled[0].channels, (std::vector<std::uint32_t>{1}));
    EXPECT_EQ(time_groups(spooled[0]), (std::vector<std::uint32_t>{0}));
    ASSERT_NIL(high->close());
}

/// @brief it should publish a group with its time before the open reaches the Core and
/// while the Core cannot give the channels.
TEST(WriterTest, PublishesAGroupWhileTheCoreIsDown) {
    auto bus = std::make_shared<Bus>();
    auto sub = bus->subscribe({1});
    auto factory = unreachable_core(
        bus,
        std::make_shared<control::States>(),
        unreachable
    );
    auto writer = ASSERT_NIL_P(factory.open_writer(
        {.channels = {1}, .subject = TASK, .time_groups = {{1}}},
        nullptr
    ));
    for (const std::uint32_t want: {0, 1}) {
        ASSERT_NIL(writer->write(timed({1}, {0})));
        x::telem::Frame received;
        ASSERT_TRUE(sub->try_pop(received));
        EXPECT_EQ(received.series->at(0).alignment.sample_index(), want);
        ASSERT_EQ(time_groups(received), (std::vector<std::uint32_t>{0}));
        EXPECT_EQ(received.times->at(0).series.alignment.sample_index(), want);
        EXPECT_EQ(
            received.times->at(0).series.at<x::telem::Timestamp>(0),
            x::telem::Timestamp(100)
        );
    }
    ASSERT_NIL(writer->close());
}

/// @brief it should close a writer on the bus at its close, publish a frame held past
/// the close with its time in a new stretch, and give the next writer another one.
TEST(WriterTest, PublishesAFrameHeldPastItsCloseInANewStretch) {
    auto bus = std::make_shared<Bus>();
    auto states = std::make_shared<control::States>();
    auto sub = bus->subscribe({1});
    WriterFactory factory(
        std::make_shared<::driver::pipeline::testutil::WriterFactory>(),
        bus,
        states,
        0,
        channels_of
    );
    const synnax::framer::WriterConfig cfg{
        .channels = {1},
        .subject = TASK,
        .time_groups = {{1}}
    };
    auto first = ASSERT_NIL_P(factory.open_writer(cfg, nullptr));
    ASSERT_EQ(bus->open_writers(), 1);
    ASSERT_NIL(first->write(timed({1}, {0})));
    states->hold();
    ASSERT_NIL(first->write(timed({1}, {0})));
    ASSERT_NIL(first->close());
    ASSERT_EQ(bus->open_writers(), 0);
    states->set({});
    ASSERT_EQ(bus->open_writers(), 0);
    x::telem::Frame received;
    ASSERT_TRUE(sub->try_pop(received));
    const auto opened = received.series->at(0).alignment;
    ASSERT_TRUE(sub->try_pop(received));
    const auto held = received.series->at(0).alignment;
    EXPECT_GT(held.domain_index(), opened.domain_index());
    EXPECT_EQ(held.sample_index(), 0);
    EXPECT_EQ(received.times->at(0).series.alignment.uint64(), held.uint64());
    auto second = ASSERT_NIL_P(factory.open_writer(cfg, nullptr));
    ASSERT_NIL(second->write(timed({1}, {0})));
    ASSERT_TRUE(sub->try_pop(received));
    const auto next = received.series->at(0).alignment;
    EXPECT_NE(next.domain_index(), opened.domain_index());
    EXPECT_NE(next.domain_index(), held.domain_index());
    EXPECT_EQ(next.sample_index(), 0);
    ASSERT_NIL(second->close());
}

/// @brief it should keep the time of a frame from a source while the frame keeps a
/// channel, through the filter, a pin before an authority change, and a freeze at a
/// close.
TEST(SubjectFilterTest, KeepsTheTimeOfAFrameThatKeepsAChannel) {
    auto states = std::make_shared<control::States>();
    const x::control::Subject owner{.key = "owner", .name = "owner"};
    const x::control::Subject other{.key = "other", .name = "other"};
    states->set({{.subject = other, .resource = 2, .authority = 200}});
    SubjectFilter filter(states, owner);
    const auto fr = timed({1, 2}, {0});
    const auto pinned = filter.pin({1, 2});
    for (const auto &kept: {filter(fr), pinned(fr)}) {
        EXPECT_EQ(*kept.channels, (std::vector<std::uint32_t>{1}));
        EXPECT_EQ(time_groups(kept), (std::vector<std::uint32_t>{0}));
    }
    filter.freeze({1, 2});
    states->set({{.subject = other, .resource = 1, .authority = 200}});
    const auto frozen = filter(fr);
    EXPECT_EQ(*frozen.channels, (std::vector<std::uint32_t>{1}));
    EXPECT_EQ(time_groups(frozen), (std::vector<std::uint32_t>{0}));
}

/// @brief it should drop the time of a group whose every channel another subject
/// holds, from a frame that holds no groups, as the writer hands it to the forwarder.
TEST(SubjectFilterTest, DropsTheTimeOfAGroupWithNoChannelLeft) {
    auto states = std::make_shared<control::States>();
    const x::control::Subject owner{.key = "owner", .name = "owner"};
    const x::control::Subject other{.key = "other", .name = "other"};
    states->set({{.subject = other, .resource = 2, .authority = 200}});
    SubjectFilter filter(states, owner, {{1}, {2}});
    const auto fr = timed({1, 2}, {0, 1});
    const auto pinned = filter.pin({1, 2});
    for (const auto &kept: {filter(fr), pinned(fr)}) {
        EXPECT_EQ(*kept.channels, (std::vector<std::uint32_t>{1}));
        EXPECT_EQ(time_groups(kept), (std::vector<std::uint32_t>{0}));
    }
    filter.freeze({1, 2});
    const auto frozen = filter(fr);
    EXPECT_EQ(*frozen.channels, (std::vector<std::uint32_t>{1}));
    EXPECT_EQ(time_groups(frozen), (std::vector<std::uint32_t>{0}));
}

namespace {
/// @brief a Core that answers who holds channel 1 when the test tells it.
class DecidingFactory final : public ::driver::pipeline::WriterFactory {
    std::mutex mu;
    std::condition_variable cv;
    x::control::Subject holder;
    bool decided = false;
    bool ended = false;

    class Writer final : public ::driver::pipeline::Writer {
        DecidingFactory &factory;

    public:
        explicit Writer(DecidingFactory &factory): factory(factory) {}

        x::errors::Error write(const x::telem::Frame &fr) override {
            this->factory.writes.push_back(fr.deep_copy());
            return x::errors::NIL;
        }

        std::pair<
            std::vector<x::control::State<synnax::channel::Key>>,
            x::errors::Error>
        confirm_authority(const ::driver::pipeline::Authorities &authorities) override {
            this->factory.asked.push_back(authorities);
            std::unique_lock lock(this->factory.mu);
            this->factory.cv.wait(lock, [this] {
                return this->factory.decided || this->factory.ended;
            });
            if (this->factory.ended) return {{}, freighter::UNREACHABLE};
            return {{held(this->factory.holder, 255)}, x::errors::NIL};
        }

        void cancel() override { this->factory.end(); }

        x::errors::Error close() override { return x::errors::NIL; }
    };

public:
    x::sync::List<x::telem::Frame> writes;
    /// @brief the authorities of each question.
    x::sync::List<::driver::pipeline::Authorities> asked;

    /// @brief gives channel 1 to subject at 255.
    void decide(const x::control::Subject &subject) {
        {
            std::lock_guard lock(this->mu);
            this->holder = subject;
            this->decided = true;
        }
        this->cv.notify_all();
    }

    /// @brief ends the question in progress and each later one, as a lost Core does.
    void end() {
        {
            std::lock_guard lock(this->mu);
            this->ended = true;
        }
        this->cv.notify_all();
    }

    std::pair<std::unique_ptr<::driver::pipeline::Writer>, x::errors::Error>
    open_writer(
        const synnax::framer::WriterConfig &,
        const std::shared_ptr<freighter::Canceler> &
    ) override {
        return {std::make_unique<Writer>(*this), x::errors::NIL};
    }
};

/// @brief an Arc writer at authority 100 on channel 1, which an operator outside the
/// Driver holds at 255.
struct TieRig {
    const x::control::Subject arc{.key = "arc-1", .name = "arc"};
    const x::control::Subject op{.key = "op-1", .name = "operator"};
    std::shared_ptr<DecidingFactory> core = std::make_shared<DecidingFactory>();
    std::shared_ptr<Bus> bus = std::make_shared<Bus>();
    std::shared_ptr<control::States> states = std::make_shared<control::States>();
    std::shared_ptr<Subscription> sub = this->bus->subscribe({1});
    WriterFactory factory;
    std::unique_ptr<::driver::pipeline::Writer> writer;

    explicit TieRig(const bool is_virtual):
        factory(
            this->core,
            this->bus,
            this->states,
            0,
            [is_virtual](
                const std::vector<synnax::channel::Key> &,
                const std::shared_ptr<freighter::Canceler> &
            ) {
                synnax::channel::Channel ch;
                ch.key = 1;
                ch.is_virtual = is_virtual;
                return std::pair{std::vector{ch}, x::errors::NIL};
            },
            {.drain_timeout = 10 * x::telem::MILLISECOND,
             .breaker = {.base_interval = x::telem::HOUR}}
        ) {
        this->states->set({held(this->op, 255)});
        this->writer = open_writer(this->factory, 100, this->arc);
    }

    /// @brief raises the Arc to 255 and writes the values, as an abort does.
    void abort(const std::vector<float> &values) const {
        ASSERT_NIL(this->writer->set_authority({.keys = {}, .authorities = {255}}));
        for (const auto v: values)
            ASSERT_NIL(this->writer->write(frame(v)));
    }

    /// @returns the values that reached the bus since the last call.
    [[nodiscard]] std::vector<float> received() const {
        std::vector<float> out;
        x::telem::Frame fr;
        while (this->sub->try_pop(fr))
            out.push_back(fr.at<float>(1, 0));
        return out;
    }
};
}

/// @brief it should publish an abort at once on a virtual channel that an operator
/// holds at the same authority, and ask the Core nothing.
TEST(WriterTest, AnAbortWritesBesideAnOperatorOnAVirtualChannel) {
    const TieRig r(true);
    ASSERT_NO_FATAL_FAILURE(r.abort({1, 2}));
    const std::vector<float> want{1, 2};
    ASSERT_EQ(r.received(), want);
    ASSERT_NIL(r.writer->close());
    ASSERT_EQ(r.core->asked.size(), 0);
}

/// @brief it should publish an abort once on a stored channel when the Core gives it
/// the tie, because the Arc opened first, and then stop the operator.
TEST(WriterTest, AnAbortThatOpenedFirstTakesAStoredChannel) {
    const TieRig r(false);
    ASSERT_NO_FATAL_FAILURE(r.abort({1, 2}));
    ASSERT_TRUE(r.received().empty());
    r.core->decide(r.arc);
    ASSERT_EVENTUALLY_EQ(r.core->writes.size(), 2);
    const std::vector<float> want{1, 2};
    ASSERT_EQ(r.received(), want);
    ASSERT_FALSE(r.states->is_authorized(1, r.op));
    const auto asked = r.core->asked.snapshot();
    ASSERT_EQ(asked.size(), 1);
    ASSERT_EQ(asked[0].keys, std::vector<synnax::channel::Key>{1});
    ASSERT_EQ(asked[0].authorities, std::vector<x::control::Authority>{255});
}

/// @brief it should drop an abort on a stored channel when the Core keeps the operator,
/// who opened first.
TEST(WriterTest, AnOperatorThatOpenedFirstKeepsAStoredChannel) {
    const TieRig r(false);
    ASSERT_NO_FATAL_FAILURE(r.abort({1, 2}));
    r.core->decide(r.op);
    ASSERT_EVENTUALLY_EQ(r.core->writes.size(), 2);
    ASSERT_TRUE(r.received().empty());
    ASSERT_TRUE(r.states->is_authorized(1, r.op));
}

/// @brief it should drop the frames of a tie when the Core is lost before it decides.
TEST(WriterTest, ALostCoreDropsAnUndecidedAbort) {
    const TieRig r(false);
    ASSERT_NO_FATAL_FAILURE(r.abort({1}));
    ASSERT_EVENTUALLY_EQ(r.core->asked.size(), 1);
    r.core->end();
    ASSERT_NIL(r.writer->close());
    ASSERT_TRUE(r.received().empty());
}

/// @brief it should close at once and drop the frames of a tie when the task stops
/// before the Core decides.
TEST(WriterTest, AStopDropsAnUndecidedAbort) {
    const TieRig r(false);
    ASSERT_NO_FATAL_FAILURE(r.abort({1}));
    ASSERT_EVENTUALLY_EQ(r.core->asked.size(), 1);
    ASSERT_NIL(r.writer->close());
    r.core->decide(r.arc);
    ASSERT_TRUE(r.received().empty());
}
}
