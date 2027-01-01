// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <atomic>
#include <chrono>
#include <condition_variable>
#include <filesystem>
#include <iostream>
#include <memory>
#include <mutex>
#include <thread>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/testutil/pipe.h"
#include "client/cpp/testutil/testutil.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/defer/defer.h"
#include "x/cpp/sync/list.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/bypass/pipeline/factory.h"
#include "driver/bypass/pipeline/forwarder.h"
#include "driver/control/state.h"
#include "driver/control/testutil.h"
#include "driver/pipeline/acquisition.h"
#include "driver/spool/spool.h"
#include "driver/task/status_cache.h"

namespace driver::bypass::pipeline {
/// @brief what the writer of a task tells about its subject.
const auto TASK = control::testutil::writer_subject({.key = "task", .name = "task"});

/// @returns a context on client with no outbox, which passes args to the context after
/// its outbox.
template<typename... Args>
std::shared_ptr<task::SynnaxContext>
create_context(const std::shared_ptr<synnax::Synnax> &client, Args &&...args) {
    return std::make_shared<task::SynnaxContext>(
        client,
        std::make_shared<task::StatusCache>(client->statuses),
        std::make_shared<task::DeviceStatusCache>(client, 0),
        std::pair<std::shared_ptr<::driver::outbox::Outbox>, x::errors::Error>{
            nullptr,
            x::errors::NIL
        },
        std::forward<Args>(args)...
    );
}

/// @returns a spool in a new temporary directory, which it removes when the spool
/// ends.
std::shared_ptr<spool::Spool> open_temp_spool() {
    const auto dir = std::filesystem::temp_directory_path() /
                     ("factory_test_" + x::uuid::create().to_string());
    auto opened = ASSERT_NIL_P(spool::Spool::open({.dir = dir}));
    return {opened.release(), [dir](const spool::Spool *s) {
                delete s;
                std::error_code ec;
                std::filesystem::remove_all(dir, ec);
            }};
}

/// @returns a segment header source that always gives header.
SegmentHeader fixed_header(spool::Header header) {
    return [header = std::move(header)] {
        return std::pair<spool::Header, x::errors::Error>{header, x::errors::NIL};
    };
}

/// @returns the values 0 to n - 1.
std::vector<float> upto(const size_t n) {
    std::vector<float> values(n);
    for (size_t i = 0; i < n; i++)
        values[i] = static_cast<float>(i);
    return values;
}

/// @brief writes to ch, in one commit, a sample at start plus each of seconds, whose
/// value is its offset in seconds.
void write_seconds(
    const synnax::Synnax &client,
    const synnax::channel::Channel &ch,
    const x::telem::Timestamp start,
    const std::vector<int> &seconds
) {
    auto writer = ASSERT_NIL_P(client.telem.open_writer(
        timed_writer_config({ch.key}, start + x::telem::SECOND * seconds.front())
    ));
    std::vector<x::telem::Timestamp> times;
    std::vector<float> values;
    for (const auto offset: seconds) {
        times.push_back(start + x::telem::SECOND * offset);
        values.push_back(static_cast<float>(offset));
    }
    x::telem::Frame fr;
    fr.emplace(ch.key, x::telem::Series(values));
    fr.emplace_time(0, x::telem::Series(times));
    ASSERT_NIL(writer.write(fr));
    ASSERT_NIL_P(writer.commit());
    ASSERT_NIL(writer.close());
}

/// @brief it should open a writer through the bus when the context has a bus.
TEST(CreateWriterFactory, OpensWriterThroughBus) {
    const auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto data = create_stored_channel(*client);
    const auto ctx = create_context(
        client,
        std::make_shared<Bus>(),
        std::make_shared<control::States>()
    );
    const auto factory = create_writer_factory(ctx, x::uuid::create());
    auto writer = ASSERT_NIL_P(
        factory->open_writer({.channels = {data.key}, .subject = TASK}, nullptr)
    );
    ASSERT_NIL(writer->close());
}

/// @brief it should spool the frames that the Core cannot take in segments with the
/// spool header of the context and the key of the task.
TEST(CreateWriterFactory, SpoolsWithTheHeaderOfTheContext) {
    auto direct = new_test_client();
    const auto data = create_stored_channel(direct);
    const auto cluster = ASSERT_NIL_P(
        x::uuid::UUID::parse(direct.connectivity->check().cluster_key)
    );
    CorePipe pipe(test_client_config().port);
    auto cfg = test_client_config();
    cfg.host = "127.0.0.1";
    cfg.port = pipe.port;
    const auto client = std::make_shared<synnax::Synnax>(cfg);
    const auto spool = open_temp_spool();
    constexpr synnax::rack::Key rack = 7;
    const auto ctx = create_context(
        client,
        std::make_shared<Bus>(),
        std::make_shared<control::States>(),
        rack,
        OutageConfig{.drain_timeout = 100 * x::telem::MILLISECOND},
        task::DEFAULT_CORE_WARNING_DELAY,
        spool,
        spool::Header{.cluster = cluster, .rack = rack, .version = "0.0.0-test"}
    );
    const auto task = x::uuid::create();
    const auto factory = create_writer_factory(ctx, task);
    auto writer = ASSERT_NIL_P(factory->open_writer(
        {.channels = {data.key}, .subject = TASK, .time_groups = {{data.key}}},
        nullptr
    ));
    pipe.pause();
    // A write that reaches the stream before the client sees the cut leaves the
    // forwarder as sent. A call on the same connection returns only once the client
    // sees it, so the writes after it go to the spool.
    ASSERT_OCCURRED_AS_P(client->channels.retrieve(data.key), freighter::UNREACHABLE);
    const auto start = x::telem::Timestamp::now();
    for (int i = 0; i < 3; i++) {
        x::telem::Frame fr;
        fr.emplace(data.key, x::telem::Series(static_cast<float>(i)));
        fr.emplace_time(0, x::telem::Series(start + i * x::telem::MILLISECOND));
        ASSERT_NIL(writer->write(fr));
    }
    ASSERT_NIL(writer->close());
    const auto keys = spool->segments();
    ASSERT_FALSE(keys.empty());
    const auto reader = ASSERT_NIL_P(spool->open_reader(keys.front()));
    EXPECT_EQ(reader->header.cluster, cluster);
    EXPECT_EQ(reader->header.rack, rack);
    EXPECT_EQ(reader->header.version, "0.0.0-test");
    EXPECT_EQ(reader->header.task, task);
}

/// @brief it should open a streamer that reads the frames of the bus when the context
/// has a bus.
TEST(CreateStreamerFactory, OpensStreamerThroughBus) {
    const auto client = std::make_shared<synnax::Synnax>(new_test_client());
    synnax::channel::Channel ch{
        .name = make_unique_channel_name("bypass_factory_virtual"),
        .data_type = x::telem::FLOAT32_T,
        .is_virtual = true,
    };
    ASSERT_NIL(client->channels.create(ch));
    const auto bus = std::make_shared<Bus>();
    const auto
        ctx = create_context(client, bus, std::make_shared<control::States>(), 7);
    const auto factory = create_streamer_factory(ctx, "factory_test");
    auto streamer = ASSERT_NIL_P(
        factory->open_streamer({.channels = {ch.key}}, nullptr)
    );
    x::telem::Frame fr;
    fr.emplace(ch.key, x::telem::Series(1.0f));
    bus->publish(fr);
    const auto read = ASSERT_NIL_P(streamer->read());
    ASSERT_EQ(read.size(), 1);
    EXPECT_EQ(read.channels->at(0), ch.key);
    streamer->close_send();
    ASSERT_NIL(streamer->close());
}

/// @brief opens Core writers through another factory, whose writes wait until the spec
/// allows them. lose fails the write that waits, and later writes and opens, as an
/// unreachable Core does.
class GatedCore final : public ::driver::pipeline::WriterFactory {
    std::shared_ptr<::driver::pipeline::WriterFactory> core;
    std::mutex mu;
    std::condition_variable cv;
    size_t credits = 0;
    bool lost = false;
    bool opens_held = false;

    class Writer final : public ::driver::pipeline::Writer {
        GatedCore &gate;
        std::unique_ptr<::driver::pipeline::Writer> core;

    public:
        Writer(GatedCore &gate, std::unique_ptr<::driver::pipeline::Writer> core):
            gate(gate), core(std::move(core)) {}

        x::errors::Error write(const x::telem::Frame &fr) override {
            {
                std::unique_lock lock(this->gate.mu);
                ++this->gate.started;
                this->gate.cv.wait(lock, [this] {
                    return this->gate.credits > 0 || this->gate.lost;
                });
                if (this->gate.lost) return freighter::UNREACHABLE;
                this->gate.credits--;
            }
            return this->gate.record(this->core->write(fr));
        }

        [[nodiscard]] x::errors::Error commit() override {
            return this->gate.record(this->core->commit());
        }

        x::errors::Error close() override {
            return this->gate.record(this->core->close());
        }
    };

    /// @returns err, and counts it in refused when the Core refused a frame as not
    /// valid.
    x::errors::Error record(const x::errors::Error &err) {
        if (err.matches(x::errors::VALIDATION)) ++this->refused;
        return err;
    }

public:
    /// @brief the writes that began, including one that waits.
    std::atomic<size_t> started = 0;
    /// @brief the opens that failed once the Core was lost.
    std::atomic<size_t> failed_opens = 0;
    /// @brief the writes, commits, and closes that the Core refused as not valid.
    std::atomic<size_t> refused = 0;

    explicit GatedCore(const std::shared_ptr<synnax::Synnax> &client):
        core(std::make_shared<::driver::pipeline::SynnaxWriterFactory>(client)) {}

    void allow(const size_t frames) {
        {
            std::lock_guard lock(this->mu);
            this->credits += frames;
        }
        this->cv.notify_all();
    }

    void lose() {
        {
            std::lock_guard lock(this->mu);
            this->lost = true;
        }
        this->cv.notify_all();
    }

    void restore() {
        std::lock_guard lock(this->mu);
        this->lost = false;
    }

    /// @brief makes each open wait until release_opens().
    void hold_opens() {
        std::lock_guard lock(this->mu);
        this->opens_held = true;
    }

    void release_opens() {
        {
            std::lock_guard lock(this->mu);
            this->opens_held = false;
        }
        this->cv.notify_all();
    }

    std::pair<std::unique_ptr<::driver::pipeline::Writer>, x::errors::Error>
    open_writer(
        const synnax::framer::WriterConfig &config,
        const std::shared_ptr<freighter::Canceler> &canceler
    ) override {
        {
            std::unique_lock lock(this->mu);
            this->cv.wait(lock, [this] { return !this->opens_held; });
            if (this->lost) {
                ++this->failed_opens;
                return {nullptr, freighter::UNREACHABLE};
            }
        }
        auto [writer, err] = this->core->open_writer(config, canceler);
        if (err) return {nullptr, err};
        return {std::make_unique<Writer>(*this, std::move(writer)), x::errors::NIL};
    }
};

/// @returns the values of data that the Core stores in bounds, in time order.
std::vector<float> stored_values(
    synnax::Synnax &client,
    const synnax::channel::Channel &data,
    const x::telem::TimeRange &bounds
) {
    std::vector<float> values;
    auto iter = ASSERT_NIL_P(
        client.telem.open_iterator({.channels = {data.key}, .bounds = bounds})
    );
    auto ok = ASSERT_NIL_P(iter.seek_ge(bounds.start));
    while (ok) {
        ok = ASSERT_NIL_P(iter.next());
        for (size_t i = 0; i < iter.value.size(); i++) {
            if (iter.value.channels->at(i) != data.key) continue;
            const auto &series = iter.value.series->at(i);
            for (size_t j = 0; j < series.size(); j++)
                values.push_back(series.at<float>(static_cast<int>(j)));
        }
    }
    EXPECT_NIL(iter.close());
    return values;
}

/// @brief it should store the frames of a spill at the front of the queue when the
/// spool refused all of them, so the spill holds them in memory and no segment gives
/// their time. The live writer that sends them opens with no start. The spill takes
/// frames until its thread meets the refusal, so it holds more than its first frame.
TEST(Forwarder, StoresTheFramesOfASpillThatTheSpoolRefused) {
    const auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto data = create_stored_channel(*client);
    const auto gate = std::make_shared<GatedCore>(client);
    const auto spool = open_temp_spool();
    const spool::Header header{
        .cluster = x::uuid::create(),
        .channels = {data.key},
        .data_types = {x::telem::FLOAT32_T},
        .time_groups = {{data.key}},
    };
    constexpr size_t frame_size = FRAME_OVERHEAD + 2 * SERIES_OVERHEAD +
                                  sizeof(std::int64_t) + sizeof(float);
    const auto budget = std::make_shared<Budget>(4 * frame_size);
    auto calls = std::make_shared<std::atomic<int>>(0);
    auto written = std::make_shared<std::atomic<int>>(0);
    auto writing = std::make_shared<std::atomic<bool>>(true);
    // More frames than one second of them, so the spec reads past the first second.
    constexpr int spilled = 2000;
    auto opened = std::make_shared<std::atomic<bool>>(false);
    const auto base = x::telem::Timestamp::now() - x::telem::MINUTE;
    const auto at = [&](const int i) {
        x::telem::Frame fr;
        fr.emplace(data.key, x::telem::Series(static_cast<float>(i)));
        fr.emplace_time(0, x::telem::Series(base + x::telem::MILLISECOND * i));
        return fr;
    };
    Forwarder forwarder(
        gate,
        {.channels = {data.key},
         .subject = control::testutil::writer_subject(
             {.key = "refused_spill", .name = "refused_spill"}
         ),
         .time_groups = {{data.key}}},
        {.budget = budget,
         .on_open = [opened] { *opened = true; },
         .breaker = {.base_interval = x::telem::HOUR},
         .spool = spool,
         .segment_header =
             [calls, header, written, writing] {
                 // The first call is the claim at the open, before the spill.
                 const auto call = (*calls)++;
                 if (call == 0)
                     return std::pair<spool::Header, x::errors::Error>{
                         header,
                         x::errors::NIL
                     };
                 // The second call is the first frame of the spill. The writes go on
                 // into the spill until the refusal.
                 if (call == 1)
                     while (*written < spilled && *writing)
                         std::this_thread::yield();
                 return std::pair<spool::Header, x::errors::Error>{{}, spool::FULL};
             }}
    );
    x::defer::defer release([&gate] { gate->allow(1'000'000); });
    ASSERT_EVENTUALLY_TRUE(opened->load());
    // Frames 0 to 3 fill the queue, frame 4 starts the spill that the spool refuses,
    // the frames up to the refusal go to the spill, and a write after it waits for the
    // Core.
    std::atomic<bool> stop = false;
    std::thread writes([&] {
        x::defer::defer ended([&writing] { *writing = false; });
        while (!stop) {
            ASSERT_NIL(forwarder.write(at(written->load())));
            ++*written;
        }
    });
    ASSERT_EVENTUALLY_EQ(budget->waiting(), 1);
    stop = true;
    forwarder.interrupt();
    writes.join();
    gate->allow(4);
    ASSERT_EVENTUALLY_EQ(gate->started.load(), 5);
    gate->lose();
    // A retry does nothing until the forwarder sees the loss.
    ASSERT_EVENTUALLY_TRUE(forwarder.retry() && gate->failed_opens.load() >= 1);
    gate->restore();
    gate->allow(1'000'000);
    ASSERT_TRUE(forwarder.retry());
    // A close in the backoff would stop the forwarder, so it waits for the reopen.
    ASSERT_EVENTUALLY_GE(gate->started.load(), 6);
    ASSERT_GE(written->load(), spilled);
    const auto want = upto(static_cast<size_t>(written->load()));
    const x::telem::TimeRange bounds{
        base,
        base + x::telem::MILLISECOND * static_cast<int64_t>(want.size())
    };
    // The close commits the frames that the live writer sent since its last commit.
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(forwarder.dropped().total(), 0);
    ASSERT_EQ(stored_values(*client, data, bounds), want);
}

/// @brief it should store every live frame that it sent after a frame that the Core
/// holds, though the Core reports the overlap only at the next commit.
TEST(Forwarder, StoresTheLiveFramesAfterAFrameThatTheCoreHolds) {
    const auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto data = create_stored_channel(*client);
    const auto base = x::telem::Timestamp::now() - x::telem::MINUTE;
    const auto at = [&](const int i) {
        x::telem::Frame fr;
        fr.emplace(data.key, x::telem::Series(static_cast<float>(i)));
        fr.emplace_time(0, x::telem::Series(base + x::telem::MILLISECOND * i));
        return fr;
    };
    {
        auto writer = ASSERT_NIL_P(
            client->telem.open_writer(timed_writer_config({data.key}, base))
        );
        ASSERT_NIL(writer.write(at(0)));
        ASSERT_NIL_P(writer.commit());
        ASSERT_NIL(writer.close());
    }
    const auto gate = std::make_shared<GatedCore>(client);
    const auto spool = open_temp_spool();
    const spool::Header header{
        .cluster = x::uuid::create(),
        .channels = {data.key},
        .data_types = {x::telem::FLOAT32_T},
        .time_groups = {{data.key}},
    };
    auto opened = std::make_shared<std::atomic<bool>>(false);
    Forwarder forwarder(
        gate,
        {.channels = {data.key},
         .subject = control::testutil::writer_subject(
             {.key = "held_live", .name = "held_live"}
         ),
         .time_groups = {{data.key}}},
        {.commit_frames = 10,
         .on_open = [opened] { *opened = true; },
         .breaker = {.base_interval = x::telem::HOUR},
         .spool = spool,
         .segment_header = fixed_header(header)}
    );
    x::defer::defer release([&gate] { gate->allow(1'000'000); });
    ASSERT_EVENTUALLY_TRUE(opened->load());
    // The frames wait in the queue, so the forwarder sends them together.
    constexpr int frames = 50;
    for (int i = 0; i < frames; i++)
        ASSERT_NIL(forwarder.write(at(i)));
    gate->allow(1'000'000);
    const auto want = upto(frames);
    const x::telem::TimeRange bounds{base, base + x::telem::SECOND};
    // The close commits the frames that the live writer sent since its last commit.
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(forwarder.dropped().total(), 0);
    ASSERT_EQ(stored_values(*client, data, bounds), want);
}

/// DIAGNOSTIC: closes forwarder and prints the time of the close, the drops, and the
/// size of each text that the spool still holds.
void diag_close(
    Forwarder &forwarder,
    ::driver::spool::Spool &spool,
    const std::vector<synnax::channel::Key> &keys
) {
    const auto began = std::chrono::steady_clock::now();
    ASSERT_NIL(forwarder.close());
    const auto took = std::chrono::duration_cast<std::chrono::milliseconds>(
                          std::chrono::steady_clock::now() - began
    )
                          .count();
    std::cerr << "DIAG close_ms=" << took << " dropped=" << forwarder.dropped().total()
              << " refused=" << forwarder.dropped().refused << " spool:";
    for (const auto seg: spool.segments()) {
        const auto reader = ASSERT_NIL_P(spool.open_reader(seg));
        std::cerr << " seg" << seg;
        while (true) {
            const auto [fr, err] = reader->read();
            if (err || !fr) break;
            for (size_t i = 0; i < fr->size(); i++)
                std::cerr << " ch"
                          << std::ranges::find(keys, fr->channels->at(i)) - keys.begin()
                          << "=" << fr->series->at(i).byte_size();
        }
    }
    std::cerr << std::endl;
}

/// @returns the texts of ch that the Core stores in bounds, in time order.
std::vector<std::string> stored_texts(
    synnax::Synnax &client,
    const synnax::channel::Channel &ch,
    const x::telem::TimeRange &bounds
) {
    std::vector<std::string> texts;
    auto iter = ASSERT_NIL_P(
        client.telem.open_iterator({.channels = {ch.key}, .bounds = bounds})
    );
    auto ok = ASSERT_NIL_P(iter.seek_ge(bounds.start));
    while (ok) {
        ok = ASSERT_NIL_P(iter.next());
        for (const auto &[key, series]: iter.value)
            if (key == ch.key)
                for (const auto &text: series.strings())
                    texts.push_back(text);
    }
    EXPECT_NIL(iter.close());
    return texts;
}

/// @brief it should drop and count only the frames whose text is too long for the Core
/// to receive, and go on with the frames around them, both while the Core is reachable
/// and in the backlog of an outage.
TEST(Forwarder, GoesOnAfterFramesThatAreTooLongForTheCore) {
    const auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto text = create_stored_channel(*client, x::telem::STRING_T);
    const auto base = x::telem::Timestamp::now() - x::telem::MINUTE;
    const auto gate = std::make_shared<GatedCore>(client);
    gate->allow(1'000'000);
    const auto opened = std::make_shared<std::atomic<bool>>(false);
    const auto diag_spool = open_temp_spool();
    Forwarder forwarder(
        gate,
        {.channels = {text.key},
         .subject = control::testutil::writer_subject(
             {.key = "too_long", .name = "too_long"}
         ),
         .time_groups = {{text.key}}},
        {.on_open = [opened] { *opened = true; },
         .breaker = {.base_interval = 5 * x::telem::MILLISECOND},
         .spool = diag_spool,
         .segment_header = fixed_header({
             .cluster = x::uuid::create(),
             .channels = {text.key},
             .data_types = {x::telem::STRING_T},
             .time_groups = {{text.key}},
         })}
    );
    ASSERT_EVENTUALLY_TRUE(opened->load());
    std::vector<std::string> want;
    int written = 0;
    const auto write = [&](const std::string &value) {
        x::telem::Frame fr;
        fr.emplace(text.key, x::telem::Series(value));
        fr.emplace_time(0, x::telem::Series(base + x::telem::MILLISECOND * written++));
        ASSERT_NIL(forwarder.write(fr));
    };
    // A good frame before and after a frame that is too long.
    // clang-tidy refuses a constructor with this length.
    std::string too_long;
    too_long.resize(34'000'000, 'a');
    const auto write_around = [&] {
        for (int i = 0; i < 3; i++) {
            const auto value = std::to_string(written);
            write(i == 1 ? too_long : value);
            if (i != 1) want.push_back(value);
        }
    };
    const auto wait_refused = [&](const size_t frames) {
        ASSERT_EVENTUALLY_EQ_WITH_TIMEOUT(
            forwarder.dropped().refused,
            frames,
            std::chrono::seconds(10),
            std::chrono::milliseconds(5)
        );
    };
    write_around();
    wait_refused(1);
    write_around();
    wait_refused(2);
    gate->lose();
    write_around();
    ASSERT_EVENTUALLY_GE(gate->failed_opens.load(), 1);
    write_around();
    gate->restore();
    wait_refused(4);
    write_around();
    wait_refused(5);
    diag_close(forwarder, *diag_spool, {text.key});
    ASSERT_EQ(forwarder.dropped().total(), 5);
    ASSERT_EQ(stored_texts(*client, text, {base, base + x::telem::SECOND}), want);
}

/// @brief it should store the time groups of a frame that fit in a message, and drop
/// and count only the group that does not fit alone, when the frame is too large for
/// the Core to receive.
TEST(Forwarder, StoresTheGroupsThatFitOfAFrameThatIsTooLongForTheCore) {
    const auto client = std::make_shared<synnax::Synnax>(new_test_client());
    std::vector<synnax::channel::Channel> channels;
    std::vector<synnax::channel::Key> keys;
    std::vector<std::vector<synnax::channel::Key>> groups;
    for (int i = 0; i < 4; i++) {
        channels.push_back(create_stored_channel(*client, x::telem::STRING_T));
        keys.push_back(channels.back().key);
        groups.push_back({keys.back()});
    }
    const auto base = x::telem::Timestamp::now() - x::telem::MINUTE;
    const auto warnings = std::make_shared<x::sync::List<std::string>>();
    const auto diag_spool = open_temp_spool();
    Forwarder forwarder(
        std::make_shared<::driver::pipeline::SynnaxWriterFactory>(client),
        {.channels = keys,
         .subject = control::testutil::writer_subject(
             {.key = "split", .name = "split"}
         ),
         .time_groups = groups},
        {.warn =
             [warnings](const std::string &message, const std::string &) {
                 warnings->push_back(message);
             },
         .spool = diag_spool,
         .segment_header = fixed_header({
             .cluster = x::uuid::create(),
             .channels = keys,
             .data_types = std::vector(4, x::telem::STRING_T),
             .time_groups = {groups.begin(), groups.end()},
         }),
         .read_stored = read_stored(client),
         .read_times = read_times(client)}
    );
    ASSERT_NIL(forwarder.opened());
    // The second group is over the limit alone. The others are over it together.
    const std::vector<size_t> sizes{12'000'000, 34'000'000, 12'000'000, 12'000'000};
    x::telem::Frame fr;
    for (size_t i = 0; i < sizes.size(); i++) {
        std::string text;
        text.resize(sizes[i], static_cast<char>('a' + i));
        fr.emplace(keys[i], x::telem::Series(text));
        fr.emplace_time(static_cast<std::uint32_t>(i), x::telem::Series(base));
    }
    ASSERT_NIL(forwarder.write(fr));
    ASSERT_EVENTUALLY_EQ_WITH_TIMEOUT(
        forwarder.dropped().refused,
        1,
        std::chrono::seconds(10),
        std::chrono::milliseconds(5)
    );
    diag_close(forwarder, *diag_spool, keys);
    EXPECT_EQ(forwarder.dropped().total(), 1);
    const auto shown = warnings->snapshot();
    EXPECT_NE(std::ranges::find(shown, "The Core refused frames"), shown.end());
    for (size_t i = 0; i < sizes.size(); i++) {
        SCOPED_TRACE(i);
        const auto texts = stored_texts(
            *client,
            channels[i],
            {base, base + x::telem::SECOND}
        );
        if (i == 1) {
            EXPECT_TRUE(texts.empty());
            continue;
        }
        ASSERT_EQ(texts.size(), 1);
        EXPECT_EQ(texts[0].size(), sizes[i]);
        EXPECT_EQ(texts[0].front(), static_cast<char>('a' + i));
    }
}

/// @brief two data channels in one time group, and frames of them that the specs below
/// write through a Forwarder whose filter drops the second channel.
struct DroppedPair {
    std::shared_ptr<synnax::Synnax> client;
    synnax::channel::Channel data;
    synnax::channel::Channel dropped;
    x::telem::Timestamp base = x::telem::Timestamp::now() - x::telem::MINUTE;

    DroppedPair():
        client(std::make_shared<synnax::Synnax>(new_test_client())),
        data(create_stored_channel(*this->client)),
        dropped(create_stored_channel(*this->client)) {}

    [[nodiscard]] std::vector<synnax::channel::Key> keys() const {
        return {this->data.key, this->dropped.key};
    }

    [[nodiscard]] spool::Header header() const {
        return {
            .cluster = x::uuid::create(),
            .channels = this->keys(),
            .data_types = {x::telem::FLOAT32_T, x::telem::FLOAT32_T},
            .time_groups = {this->keys()},
        };
    }

    /// @returns a filter that drops the second data channel.
    [[nodiscard]] Filter filter() const {
        return [key = this->dropped.key](const x::telem::Frame &fr) {
            return fr.keep([key](const std::uint32_t k) { return k != key; });
        };
    }

    [[nodiscard]] x::telem::Frame at(const int i) const {
        x::telem::Frame fr;
        fr.emplace(this->data.key, x::telem::Series(static_cast<float>(i)));
        fr.emplace(this->dropped.key, x::telem::Series(static_cast<float>(i)));
        fr.emplace_time(0, x::telem::Series(this->base + x::telem::MILLISECOND * i));
        return fr;
    }

    [[nodiscard]] x::telem::TimeRange bounds() const {
        return {this->base, this->base + x::telem::SECOND};
    }

    /// @brief checks that the Core stores frames 0 to frames - 1 of the data channel
    /// once forwarder closes, and that the forwarder dropped no frame.
    void assert_stored(Forwarder &forwarder, const int frames) const {
        const auto want = upto(frames);
        ASSERT_EVENTUALLY_EQ(
            stored_values(*this->client, this->data, this->bounds()).size(),
            want.size()
        );
        ASSERT_NIL(forwarder.close());
        ASSERT_EQ(stored_values(*this->client, this->data, this->bounds()), want);
        ASSERT_EQ(forwarder.dropped().total(), 0);
    }
};

constexpr size_t PAIR_FRAME_SIZE = FRAME_OVERHEAD + 3 * SERIES_OVERHEAD +
                                   sizeof(std::int64_t) + 2 * sizeof(float);

/// @brief it should store each frame when a spill frame that the spool refused and
/// that lacks a channel the authority filter dropped goes to the Core between the live
/// frames before and after it, through a writer of its own.
TEST(Forwarder, StoresAnUnstoredSpillFrameWithDroppedChannelsBetweenLiveFrames) {
    const DroppedPair pair;
    const auto gate = std::make_shared<GatedCore>(pair.client);
    const auto spool = open_temp_spool();
    auto calls = std::make_shared<std::atomic<int>>(0);
    auto opened = std::make_shared<std::atomic<bool>>(false);
    Forwarder forwarder(
        gate,
        {.channels = pair.keys(),
         .subject = control::testutil::writer_subject(
             {.key = "unstored_kept", .name = "unstored_kept"}
         ),
         .time_groups = {pair.keys()}},
        {.budget = std::make_shared<Budget>(4 * PAIR_FRAME_SIZE),
         .on_open = [opened] { *opened = true; },
         .breaker = {.base_interval = x::telem::HOUR},
         .spool = spool,
         .segment_header =
             [calls, header = pair.header()] {
                 // The first call is the claim at the open, before the spill.
                 if ((*calls)++ == 0)
                     return std::pair<spool::Header, x::errors::Error>{
                         header,
                         x::errors::NIL
                     };
                 return std::pair<spool::Header, x::errors::Error>{{}, spool::FULL};
             },
         .filter = pair.filter()}
    );
    x::defer::defer release([&gate] { gate->allow(1'000'000); });
    // The filter applies only while the Core is unreachable.
    ASSERT_EVENTUALLY_TRUE(opened->load());
    ASSERT_NIL(forwarder.write(pair.at(0)));
    ASSERT_EVENTUALLY_EQ(gate->started.load(), 1);
    constexpr int before = 20;
    // Once the spool refuses, the writes wait for the Core.
    std::thread writes([&] {
        for (int i = 1; i < before; i++)
            ASSERT_NIL(forwarder.write(pair.at(i)));
    });
    ASSERT_EVENTUALLY_GE(calls->load(), 2);
    gate->allow(1'000'000);
    writes.join();
    constexpr int frames = 30;
    for (int i = before; i < frames; i++)
        ASSERT_NIL(forwarder.write(pair.at(i)));
    ASSERT_NO_FATAL_FAILURE(pair.assert_stored(forwarder, frames));
    // The Core holds no sample of the dropped channel for the unstored frames.
    const auto dropped = stored_values(*pair.client, pair.dropped, pair.bounds());
    ASSERT_LT(dropped.size(), static_cast<size_t>(frames));
    ASSERT_TRUE(std::ranges::is_sorted(dropped));
}

/// @brief it should store each frame when a frame written before the first open lacks
/// a channel that the authority filter dropped, as the live writer opens on all
/// channels.
TEST(Forwarder, StoresAFrameWithDroppedChannelsQueuedBeforeTheOpen) {
    const DroppedPair pair;
    const auto gate = std::make_shared<GatedCore>(pair.client);
    gate->hold_opens();
    const auto spool = open_temp_spool();
    Forwarder forwarder(
        gate,
        {.channels = pair.keys(),
         .subject = control::testutil::writer_subject(
             {.key = "queued_kept", .name = "queued_kept"}
         ),
         .time_groups = {pair.keys()}},
        {.budget = std::make_shared<Budget>(4 * PAIR_FRAME_SIZE),
         .breaker = {.base_interval = x::telem::HOUR},
         .spool = spool,
         .segment_header = fixed_header(pair.header()),
         .filter = pair.filter()}
    );
    x::defer::defer release([&gate] {
        gate->release_opens();
        gate->allow(1'000'000);
    });
    // The filter applies while the Core is unreachable, as before the first open.
    ASSERT_NIL(forwarder.write(pair.at(0)));
    gate->release_opens();
    gate->allow(1'000'000);
    constexpr int frames = 10;
    for (int i = 1; i < frames; i++)
        ASSERT_NIL(forwarder.write(pair.at(i)));
    ASSERT_NO_FATAL_FAILURE(pair.assert_stored(forwarder, frames));
    // The forwarder survives one refusal by spooling its queue, but stops at a second
    // one within a minute.
    ASSERT_EQ(gate->refused.load(), 0);
}

/// @brief it should store each frame when a spill segment that lacks a channel the
/// authority filter dropped goes to the backlog writer, between the frames of the live
/// writer before it and those of the new live writer after it.
TEST(Forwarder, StoresASpillWithDroppedChannelsBetweenTwoLiveWriters) {
    const DroppedPair pair;
    const auto gate = std::make_shared<GatedCore>(pair.client);
    const auto spool = open_temp_spool();
    auto opened = std::make_shared<std::atomic<bool>>(false);
    Forwarder forwarder(
        gate,
        {.channels = pair.keys(),
         .subject = control::testutil::writer_subject(
             {.key = "backlog_kept", .name = "backlog_kept"}
         ),
         .time_groups = {pair.keys()}},
        {.budget = std::make_shared<Budget>(4 * PAIR_FRAME_SIZE),
         .on_open = [opened] { *opened = true; },
         .breaker = {.base_interval = x::telem::HOUR},
         .spool = spool,
         .segment_header = fixed_header(pair.header()),
         .filter = pair.filter()}
    );
    x::defer::defer release([&gate] { gate->allow(1'000'000); });
    // The filter applies only while the Core is unreachable.
    ASSERT_EVENTUALLY_TRUE(opened->load());
    ASSERT_NIL(forwarder.write(pair.at(0)));
    ASSERT_EVENTUALLY_EQ(gate->started.load(), 1);
    constexpr int before = 20;
    for (int i = 1; i < before; i++)
        ASSERT_NIL(forwarder.write(pair.at(i)));
    gate->allow(1'000'000);
    constexpr int frames = 30;
    for (int i = before; i < frames; i++)
        ASSERT_NIL(forwarder.write(pair.at(i)));
    ASSERT_NO_FATAL_FAILURE(pair.assert_stored(forwarder, frames));
    // The Core holds no sample of the dropped channel for the spilled frames.
    const auto dropped = stored_values(*pair.client, pair.dropped, pair.bounds());
    ASSERT_LT(dropped.size(), static_cast<size_t>(frames));
    ASSERT_TRUE(std::ranges::is_sorted(dropped));
    ASSERT_TRUE(spool->segments().empty());
}

/// @brief it should read the range of the stored data that holds a time, from the time
/// to the end of its series, and no range for a time before, between, or after the
/// stored data.
TEST(ReadStored, ReadsTheStoredRangeThatHoldsATime) {
    const auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto data = create_stored_channel(*client);
    const auto start = x::telem::Timestamp::now();
    ASSERT_NO_FATAL_FAILURE(write_seconds(*client, data, start, {1, 2, 3}));
    ASSERT_NO_FATAL_FAILURE(write_seconds(*client, data, start, {10, 11}));
    const auto read = read_stored(client);
    const auto at = [&](const int seconds) {
        return start + x::telem::SECOND * seconds;
    };
    const auto range = ASSERT_NIL_P(read({data.key}, at(2), nullptr));
    ASSERT_TRUE(range.has_value());
    const auto stored = range.value_or(x::telem::TimeRange{});
    ASSERT_EQ(stored.start, at(2));
    ASSERT_GT(stored.end, at(3));
    ASSERT_LT(stored.end, at(10));
    ASSERT_FALSE(ASSERT_NIL_P(read({data.key}, at(0), nullptr)).has_value());
    ASSERT_FALSE(ASSERT_NIL_P(read({data.key}, at(5), nullptr)).has_value());
    ASSERT_FALSE(ASSERT_NIL_P(read({data.key}, at(20), nullptr)).has_value());
}

/// @brief it should end a read with an error once its canceler is cancelled.
TEST(ReadStored, EndsACancelledRead) {
    const auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto data = create_stored_channel(*client);
    const auto canceler = std::make_shared<freighter::Canceler>();
    canceler->cancel();
    const auto [range, err] = read_stored(client)(
        {data.key},
        x::telem::Timestamp::now(),
        canceler
    );
    ASSERT_OCCURRED_AS(err, x::errors::CANCELLED);
    ASSERT_FALSE(range.has_value());
}

/// @brief it should read the times of the samples of a channel inside the bounds, in
/// order, across writes, and none for bounds between the stored data.
TEST(ReadTimes, ReadsTheTimesInsideTheBounds) {
    const auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto data = create_stored_channel(*client);
    const auto start = x::telem::Timestamp::now();
    const auto at = [&](const int seconds) {
        return start + x::telem::SECOND * seconds;
    };
    ASSERT_NO_FATAL_FAILURE(write_seconds(*client, data, start, {1, 2, 3}));
    ASSERT_NO_FATAL_FAILURE(write_seconds(*client, data, start, {10, 11}));
    const auto read = read_times(client);
    ASSERT_EQ(
        ASSERT_NIL_P(
            read({{data.key, {at(2), at(11)}}}, {{data.key, data.data_type}}, nullptr)
        ),
        (spool::StoredTimes{{data.key, {at(2), at(3), at(10)}}})
    );
}

/// @brief it should end a read with an error once its canceler is cancelled.
TEST(ReadTimes, EndsACancelledRead) {
    const auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto data = create_stored_channel(*client);
    const auto canceler = std::make_shared<freighter::Canceler>();
    canceler->cancel();
    const auto now = x::telem::Timestamp::now();
    const auto [times, err] = read_times(client)(
        {{data.key, {now, now + x::telem::SECOND}}},
        {{data.key, data.data_type}},
        canceler
    );
    ASSERT_OCCURRED_AS(err, x::errors::CANCELLED);
    ASSERT_TRUE(times.empty());
}

/// @brief it should send once each frame of a group that the Core lacks, and count no
/// drop, when the frames of the groups come apart at their own times and the Core holds
/// the times of the other group, as for an Arc that counts and copies a channel.
TEST(ForwarderTest, SendsAGroupThatTheCoreLacksInsideTheTimesOfAnother) {
    const auto client = std::make_shared<synnax::Synnax>(new_test_client());
    const auto counter = create_stored_channel(*client, x::telem::INT64_T);
    const auto copy = create_stored_channel(*client, x::telem::UINT8_T);
    const auto start = x::telem::Timestamp::now() - x::telem::HOUR;
    const auto count_at = [&](const int i) {
        return start + i * (10 * x::telem::MILLISECOND);
    };
    // The copy gets the four samples of a read each 40 ms.
    const auto copied_at = [&](const int i) {
        std::vector<x::telem::Timestamp> times;
        times.reserve(4);
        for (int s = 0; s < 4; s++)
            times.push_back(count_at(4 * i + s) + 1500 * x::telem::MICROSECOND);
        return times;
    };
    constexpr int copies = 50;
    std::vector<x::telem::Timestamp> counted;
    std::vector<x::telem::Timestamp> copied;
    const spool::Header header{
        .cluster = ASSERT_NIL_P(
            x::uuid::UUID::parse(client->connectivity->check().cluster_key)
        ),
        .channels = {counter.key, copy.key},
        .data_types = {x::telem::INT64_T, x::telem::UINT8_T},
        .task = x::uuid::create(),
        .time_groups = {{counter.key}, {copy.key}},
    };
    const auto spool = open_temp_spool();
    const auto writer = ASSERT_NIL_P(spool->open_writer(header));
    for (int i = 0; i < copies; i++) {
        for (int c = 4 * i; c < 4 * (i + 1); c++) {
            counted.push_back(count_at(c));
            x::telem::Frame fr;
            fr.emplace(counter.key, x::telem::Series(static_cast<std::int64_t>(c)));
            fr.emplace_time(0, x::telem::Series(count_at(c)));
            ASSERT_NIL(writer->write(fr));
        }
        const auto times = copied_at(i);
        copied.insert(copied.end(), times.begin(), times.end());
        x::telem::Frame fr;
        fr.emplace(copy.key, x::telem::Series(std::vector<std::uint8_t>(4, 1)));
        fr.emplace_time(1, x::telem::Series(times));
        ASSERT_NIL(writer->write(fr));
    }
    ASSERT_NIL(writer->close());
    // The Core holds 1 s of the counter, and the first frame of the copy.
    const auto store = [&](const synnax::channel::Key key,
                           const std::vector<x::telem::Timestamp> &times,
                           x::telem::Series values) {
        auto live = ASSERT_NIL_P(
            client->telem.open_writer(timed_writer_config({key}, times.front(), "live"))
        );
        x::telem::Frame fr;
        fr.emplace(key, std::move(values));
        fr.emplace_time(0, x::telem::Series(times));
        ASSERT_NIL(live.write(fr));
        ASSERT_NIL_P(live.commit());
        ASSERT_NIL(live.close());
    };
    store(
        counter.key,
        {counted.begin(), counted.begin() + 100},
        x::telem::Series(std::vector<std::int64_t>(100, 1))
    );
    store(copy.key, copied_at(0), x::telem::Series(std::vector<std::uint8_t>(4, 1)));
    const auto read = read_times(client);
    Forwarder forwarder(
        std::make_shared<::driver::pipeline::SynnaxWriterFactory>(client),
        {.channels = header.channels,
         .subject = control::testutil::writer_subject(
             {.key = header.task.to_string(), .name = "arc"}
         ),
         .time_groups = header.time_groups,
         .data_types =
             {{counter.key, x::telem::INT64_T}, {copy.key, x::telem::UINT8_T}}},
        {.drain_timeout = x::telem::MINUTE,
         .breaker = {.base_interval = x::telem::MILLISECOND},
         .spool = spool,
         .segment_header = fixed_header(header),
         .read_times = read}
    );
    // close() returns once the forwarder sent the backlog, and gives what is left at
    // the drain timeout to the drainer.
    ASSERT_NIL(forwarder.close());
    ASSERT_EQ(spool->segments(), std::vector<std::uint64_t>{});
    ASSERT_EQ(spool->bad_segments().size(), 0);
    const x::telem::TimeRange bounds{start, start + x::telem::MINUTE};
    ASSERT_EQ(
        ASSERT_NIL_P(read(
            {{copy.key, bounds}, {counter.key, bounds}},
            {{copy.key, copy.data_type}, {counter.key, counter.data_type}},
            nullptr
        )),
        (spool::StoredTimes{{copy.key, copied}, {counter.key, counted}})
    );
    ASSERT_EQ(forwarder.dropped().total(), 0);
}
}
