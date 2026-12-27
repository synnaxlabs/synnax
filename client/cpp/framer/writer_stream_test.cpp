// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <atomic>
#include <condition_variable>
#include <deque>
#include <future>
#include <memory>
#include <mutex>
#include <string>
#include <thread>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/framer/framer.h"
#include "client/cpp/testutil/pipe.h"
#include "client/cpp/testutil/testutil.h"
#include "freighter/cpp/freighter.h"
#include "freighter/cpp/testutil/testutil.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/telem/uptime.h"
#include "x/cpp/testutil/testutil.h"

#include "core/pkg/transport/grpc/channel/channel.pb.h"
#include "core/pkg/transport/grpc/framer/framer.pb.h"

namespace synnax::framer {
namespace {
using Script = freighter::testutil::
    Script<grpc::framer::WriterRequest, grpc::framer::WriterResponse>;

/// @returns a client whose one writer uses transport.
Client writer_client(
    std::unique_ptr<WriterClient> transport,
    channel::Client channels = channel::Client()
) {
    return {nullptr, std::move(transport), nullptr, std::move(channels)};
}

/// @returns a client whose one writer uses stream.
Client writer_client(std::unique_ptr<WriterStream> stream) {
    return writer_client(
        std::make_unique<freighter::testutil::StreamClient<
            grpc::framer::WriterRequest,
            grpc::framer::WriterResponse>>(std::move(stream))
    );
}

/// @returns a client whose one writer opens, and then ends with status.
Client ended_client(const x::errors::Error &status) {
    return writer_client(
        freighter::testutil::scripted_client(
            std::make_shared<Script>(Script{
                .responses = {grpc::framer::WriterResponse()},
                .status = status,
                .takes = 1,
            })
        )
    );
}

/// @brief a writer stream that answers the open, then blocks reads until the test ends
/// it or sends an error response. It records the thread that finishes it.
class WatchedStream final : public WriterStream {
    std::mutex mu;
    std::condition_variable cv;
    x::errors::Error status;
    x::errors::Error response_err;
    bool ended = false;
    bool answered = false;

public:
    size_t finishes = 0;
    std::thread::id finished_on;
    /// @brief makes the stream ask for an echo, and then end, once the writer closes
    /// its sending end.
    bool ask_on_close = false;
    std::atomic<bool> send_closed = false;
    bool asked = false;
    mutable std::atomic<size_t> sends_after_close = 0;
    /// @brief true once wait() reads the stream.
    std::atomic<bool> reading = false;

    void end(const x::errors::Error &err) {
        {
            std::lock_guard lock(this->mu);
            this->status = err;
            this->ended = true;
        }
        this->cv.notify_all();
    }

    void respond(const x::errors::Error &err) {
        {
            std::lock_guard lock(this->mu);
            this->response_err = err;
        }
        this->cv.notify_all();
    }

    std::pair<grpc::framer::WriterResponse, x::errors::Error> receive() override {
        if (!this->answered) {
            this->answered = true;
            return {grpc::framer::WriterResponse(), x::errors::NIL};
        }
        std::unique_lock lock(this->mu);
        this->cv.wait(lock, [this] { return this->ended; });
        this->finishes++;
        this->finished_on = std::this_thread::get_id();
        return {grpc::framer::WriterResponse(), this->status};
    }

    bool read(grpc::framer::WriterResponse &res) override {
        std::unique_lock lock(this->mu);
        this->reading = true;
        this->cv.wait(lock, [this] { return this->ended || this->response_err; });
        if (this->ask_on_close && !std::exchange(this->asked, true)) {
            res.set_echo_requested(true);
            return true;
        }
        if (this->ended) return false;
        res.mutable_error()->set_type(this->response_err.type());
        return true;
    }

    x::errors::Error send(grpc::framer::WriterRequest &) const override {
        if (this->send_closed) this->sends_after_close++;
        return x::errors::NIL;
    }

    void close_send() override {
        this->send_closed = true;
        if (this->ask_on_close) this->end(freighter::ERR_EOF);
    }

    void cancel() override { this->end(freighter::STREAM_CLOSED); }
};

/// @brief a writer stream that answers the open, and then, like the Core, answers each
/// request but a write with a response of its command. It refuses the request at
/// position refused with a VALIDATION error, and holds back the responses until
/// release. After hold_sends, a send that queues a response waits for release_sends
/// before it returns. It ends once the writer closes its sending end.
class AnsweringStream final : public WriterStream {
    mutable std::mutex mu;
    mutable std::condition_variable cv;
    mutable std::deque<grpc::framer::WriterResponse> responses;
    bool held = true;
    bool sends_held = false;
    bool closed = false;
    bool answered = false;
    std::size_t reads = 0;
    std::size_t refused;
    mutable std::size_t sent = 0;

    bool next(grpc::framer::WriterResponse &res) {
        std::unique_lock lock(this->mu);
        this->cv.wait(lock, [this] {
            return (!this->held && !this->responses.empty()) || this->closed;
        });
        if (this->held || this->responses.empty()) return false;
        res = this->responses.front();
        this->responses.pop_front();
        return true;
    }

public:
    explicit AnsweringStream(const std::size_t refused): refused(refused) {}

    void release() {
        {
            std::lock_guard lock(this->mu);
            this->held = false;
        }
        this->cv.notify_all();
    }

    void hold_sends() {
        std::lock_guard lock(this->mu);
        this->sends_held = true;
    }

    void release_sends() {
        {
            std::lock_guard lock(this->mu);
            this->sends_held = false;
        }
        this->cv.notify_all();
    }

    [[nodiscard]] std::size_t sent_count() const {
        std::lock_guard lock(this->mu);
        return this->sent;
    }

    /// @brief the calls to read that have started. Only wait() calls read.
    [[nodiscard]] std::size_t read_count() const {
        std::lock_guard lock(this->mu);
        return this->reads;
    }

    std::pair<grpc::framer::WriterResponse, x::errors::Error> receive() override {
        if (!this->answered) {
            this->answered = true;
            return {grpc::framer::WriterResponse(), x::errors::NIL};
        }
        grpc::framer::WriterResponse res;
        if (!this->next(res)) return {res, freighter::ERR_EOF};
        return {res, x::errors::NIL};
    }

    bool read(grpc::framer::WriterResponse &res) override {
        {
            std::lock_guard lock(this->mu);
            this->reads++;
        }
        return this->next(res);
    }

    x::errors::Error send(grpc::framer::WriterRequest &req) const override {
        {
            std::lock_guard lock(this->mu);
            if (req.command() == static_cast<std::int32_t>(WriterCommand::Open) ||
                req.command() == static_cast<std::int32_t>(WriterCommand::Write))
                return x::errors::NIL;
            this->sent++;
            grpc::framer::WriterResponse res;
            res.set_command(req.command());
            res.mutable_error()->set_type(
                this->sent == this->refused ? x::errors::VALIDATION.type()
                                            : x::errors::NIL.type()
            );
            this->responses.push_back(res);
        }
        this->cv.notify_all();
        std::unique_lock lock(this->mu);
        this->cv.wait(lock, [this] { return !this->sends_held; });
        return x::errors::NIL;
    }

    void close_send() override {
        {
            std::lock_guard lock(this->mu);
            this->closed = true;
        }
        this->cv.notify_all();
    }

    void cancel() override {}
};

/// @returns a script that answers the open with clocks.
std::shared_ptr<Script> clock_script(const std::vector<std::uint32_t> &clocks) {
    grpc::framer::WriterResponse res;
    res.mutable_clocks()->Add(clocks.begin(), clocks.end());
    return std::make_shared<Script>(Script{.responses = {res}});
}

/// @returns a client whose Core has the float32 channel 1, and whose one writer plays
/// script.
Client time_of_client(const std::shared_ptr<Script> &script) {
    return writer_client(
        freighter::testutil::scripted_client(script),
        channel::Client(
            channel_retrieve({{.key = 1, .data_type = x::telem::FLOAT32_T}}),
            nullptr
        )
    );
}
}

/// @brief it should send the time of a time_of writer under the one clock that the Core
/// sent for the open.
TEST(WriterStream, SendsTheTimeOfATimeOfWriterUnderItsClock) {
    const auto script = clock_script({9});
    const auto client = time_of_client(script);
    auto writer = ASSERT_NIL_P(
        client.open_writer(WriterConfig{.channels = {1}, .time_of = 2})
    );
    x::telem::Frame frame(1, x::telem::Series(std::vector<float>{3, 4}));
    frame.emplace_time(0, x::telem::Series(std::vector<std::int64_t>{5, 6}));
    ASSERT_NIL(writer.write(frame));
    ASSERT_EQ(script->requests.size(), 2);
    const auto &written = script->requests[1];
    ASSERT_EQ(written.command(), static_cast<std::int32_t>(WriterCommand::Write));
    Codec codec({1}, {x::telem::FLOAT32_T});
    const auto got = ASSERT_NIL_P(codec.decode(
        reinterpret_cast<const std::uint8_t *>(written.buffer().data()),
        written.buffer().size()
    ));
    ASSERT_NE(got.times, nullptr);
    ASSERT_EQ(got.times->size(), 1);
    const auto &time = got.times->at(0).series;
    EXPECT_EQ(time.clock, 9);
    EXPECT_EQ(time.values<std::int64_t>(), (std::vector<std::int64_t>{5, 6}));
    ASSERT_EQ(got.size(), 1);
    EXPECT_EQ(got.series->at(0).values<float>(), (std::vector<float>{3, 4}));
    ASSERT_NIL(writer.close());
}

/// @brief it should answer each echo request with its uptime, both while it waits for a
/// reply and in wait(), and take none as the reply to a command.
TEST(WriterStream, AnswersEchoRequests) {
    grpc::framer::WriterResponse ask, committed;
    ask.set_echo_requested(true);
    committed.set_command(static_cast<std::int32_t>(WriterCommand::Commit));
    committed.mutable_error()->set_type(x::errors::NIL.type());
    const auto script = std::make_shared<Script>(
        Script{.responses = {grpc::framer::WriterResponse(), ask, committed, ask}}
    );
    const auto client = time_of_client(script);
    const auto before = x::telem::uptime();
    auto writer = ASSERT_NIL_P(client.open_writer(WriterConfig{.channels = {1}}));
    EXPECT_TRUE(script->requests[0].config().answers_echoes());
    ASSERT_NIL_P(writer.commit());
    ASSERT_EQ(script->requests.size(), 3);
    writer.wait();
    ASSERT_EQ(script->requests.size(), 4);
    const auto after = x::telem::uptime();
    // A later uptime can be slightly lower.
    const auto slack = x::telem::SECOND;
    for (size_t i = 2; i < 4; i++) {
        const auto &echo = script->requests[i];
        EXPECT_TRUE(echo.echo());
        EXPECT_FALSE(echo.has_config());
        EXPECT_GE(echo.sent(), (before - slack).nanoseconds());
        EXPECT_LE(echo.sent(), (after + slack).nanoseconds());
    }
    ASSERT_NIL(writer.close());
}

/// @brief it should not answer an echo request that wait() reads after close closed the
/// sending end, since a stream takes no send after that.
TEST(WriterStream, WaitSendsNoEchoAfterClose) {
    auto stream = std::make_unique<WatchedStream>();
    auto *watched = stream.get();
    watched->ask_on_close = true;
    const auto client = writer_client(std::move(stream));
    auto writer = ASSERT_NIL_P(client.open_writer(WriterConfig{}));
    std::thread waiter([&writer] { writer.wait(); });
    ASSERT_EVENTUALLY_TRUE(watched->reading.load());
    ASSERT_NIL(writer.close());
    waiter.join();
    EXPECT_EQ(watched->sends_after_close, 0);
}

/// @brief it should close with no error when an echo request is still unread.
TEST(WriterStream, CloseSkipsAnEchoRequest) {
    grpc::framer::WriterResponse ask;
    ask.set_echo_requested(true);
    const auto script = std::make_shared<Script>(
        Script{.responses = {grpc::framer::WriterResponse(), ask}}
    );
    const auto client = time_of_client(script);
    auto writer = ASSERT_NIL_P(client.open_writer(WriterConfig{.channels = {1}}));
    ASSERT_NIL(writer.close());
    EXPECT_TRUE(script->responses.empty());
}

/// @brief it should send the time of each write, and the ages once a series waited.
TEST(WriterStream, SendsTheAgesOfAWaitingFrame) {
    const auto script = std::make_shared<Script>(
        Script{.responses = {grpc::framer::WriterResponse()}}
    );
    const auto client = writer_client(
        freighter::testutil::scripted_client(script),
        channel::Client(
            channel_retrieve(
                {{.key = 1, .data_type = x::telem::FLOAT32_T},
                 {.key = 2, .data_type = x::telem::FLOAT32_T},
                 {.key = 3, .data_type = x::telem::FLOAT32_T}}
            ),
            nullptr
        )
    );
    auto writer = ASSERT_NIL_P(client.open_writer(WriterConfig{.channels = {1, 2, 3}}));
    const auto before = x::telem::uptime();
    const auto add = [](x::telem::Frame &fr,
                        const channel::Key key,
                        const x::telem::TimeSpan event_time) {
        x::telem::Series s(std::vector<float>{1});
        s.event_time = event_time;
        fr.emplace(key, std::move(s));
    };
    x::telem::Frame fresh;
    add(fresh, 1, before);
    // The host may pause, so a fresh frame may reach the age that a request names.
    ASSERT_NIL(writer.write(fresh));
    x::telem::Frame waited;
    add(waited, 1, before - 7 * x::telem::SECOND);
    add(waited, 2, before - 9 * x::telem::SECOND);
    add(waited, 2, before - 3 * x::telem::SECOND);
    add(waited, 3, x::telem::TimeSpan(0));
    ASSERT_NIL(writer.write(waited));
    x::telem::Frame unknown;
    add(unknown, 1, x::telem::TimeSpan(0));
    ASSERT_NIL(writer.write(unknown));
    const auto after = x::telem::uptime();

    ASSERT_EQ(script->requests.size(), 4);
    // A later uptime can be slightly lower.
    const auto slack = x::telem::SECOND;
    for (size_t i = 1; i < 3; i++) {
        const auto sent = script->requests[i].sent();
        EXPECT_GE(sent, (before - slack).nanoseconds());
        EXPECT_LE(sent, (after + slack).nanoseconds());
    }
    const auto &req = script->requests[2];
    const auto since = req.sent() - before.nanoseconds();
    ASSERT_EQ(req.ages_size(), 3);
    EXPECT_EQ(req.ages().at(1), since + (7 * x::telem::SECOND).nanoseconds());
    EXPECT_EQ(req.ages().at(2), since + (3 * x::telem::SECOND).nanoseconds());
    EXPECT_LT(req.ages().at(3), 0);
    EXPECT_EQ(script->requests[3].sent(), 0);
    EXPECT_EQ(script->requests[3].ages_size(), 0);
    ASSERT_NIL(writer.close());
}

/// @brief it should refuse the open of a time_of writer when the Core sends no clock
/// for it.
TEST(WriterStream, RefusesATimeOfWriterWithNoClock) {
    const auto client = time_of_client(clock_script({}));
    const auto err = client.open_writer(WriterConfig{.channels = {1}, .time_of = 2})
                         .second;
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    EXPECT_EQ(
        err.data(),
        "the writer declares time_of, but the Core sent 0 clocks. A Core older than "
        "this client cannot take time_of"
    );
}

/// @brief it should return the status that the Core ended the stream with when a send
/// fails, and the error of the send when the Core ended it with no error.
TEST(WriterStream, ReturnsStatusOfEndedStream) {
    const std::vector<std::pair<x::errors::Error, x::errors::Error>> cases = {
        {freighter::UNREACHABLE, freighter::UNREACHABLE},
        {x::errors::VALIDATION, x::errors::VALIDATION},
        {freighter::ERR_EOF, freighter::STREAM_CLOSED},
    };
    for (const auto &[status, want]: cases) {
        SCOPED_TRACE(status.message());
        const auto client = ended_client(status);
        auto writer = ASSERT_NIL_P(client.open_writer(WriterConfig{}));
        ASSERT_OCCURRED_AS_P(writer.commit(), want);
        ASSERT_OCCURRED_AS(writer.close(), want);
    }
}

/// @brief it should leave finishing the stream to close on the writer's thread when a
/// wait on another thread sees the stream end during a write.
TEST(WriterStream, WaitLeavesFinishingToClose) {
    auto stream = std::make_unique<WatchedStream>();
    auto *watched = stream.get();
    const auto client = writer_client(std::move(stream));
    auto writer = ASSERT_NIL_P(client.open_writer(WriterConfig{}));
    std::thread waiter([&writer] { writer.wait(); });
    ASSERT_NIL(writer.set_authority({}, {100}, false));
    watched->end(freighter::UNREACHABLE);
    ASSERT_NIL(writer.set_authority({}, {50}, false));
    waiter.join();
    ASSERT_EQ(watched->finishes, 0);
    ASSERT_OCCURRED_AS(writer.close(), freighter::UNREACHABLE);
    ASSERT_EQ(watched->finishes, 1);
    ASSERT_EQ(watched->finished_on, std::this_thread::get_id());
}

/// @brief it should end a wait when the Core sends an error response, and return that
/// error from a later write, which the Core refuses without a response, and from close,
/// with or without that write, without finishing the stream.
TEST(WriterStream, WaitEndsOnAnErrorResponse) {
    for (const bool writes: {true, false}) {
        SCOPED_TRACE(writes);
        auto stream = std::make_unique<WatchedStream>();
        auto *watched = stream.get();
        const auto client = writer_client(std::move(stream));
        auto writer = ASSERT_NIL_P(client.open_writer(WriterConfig{}));
        std::thread waiter([&writer] { writer.wait(); });
        watched->respond(x::errors::VALIDATION);
        waiter.join();
        if (writes)
            ASSERT_OCCURRED_AS(writer.write(x::telem::Frame{}), x::errors::VALIDATION);
        ASSERT_OCCURRED_AS(writer.close(), x::errors::VALIDATION);
        ASSERT_EQ(watched->finishes, 0);
    }
}

/// @brief it should return the response to an acked set_authority, not the response
/// to an earlier set_authority without ack.
TEST(WriterStream, AckedSetAuthoritySkipsResponseOfUnackedOne) {
    auto stream = std::make_unique<AnsweringStream>(2);
    auto *answering = stream.get();
    const auto client = writer_client(std::move(stream));
    auto writer = ASSERT_NIL_P(client.open_writer(WriterConfig{}));
    answering->release();
    ASSERT_NIL(writer.set_authority({}, {100}, false));
    ASSERT_OCCURRED_AS(writer.set_authority({}, {50}, true), x::errors::VALIDATION);
}

/// @brief it should hand an acked set_authority its own response through a running
/// wait, not the response to an earlier set_authority without ack.
TEST(WriterStream, WaitSkipsResponseOfUnackedSetAuthority) {
    auto stream = std::make_unique<AnsweringStream>(2);
    auto *answering = stream.get();
    const auto client = writer_client(std::move(stream));
    auto writer = ASSERT_NIL_P(client.open_writer(WriterConfig{}));
    std::thread waiter([&writer] { writer.wait(); });
    ASSERT_NIL(writer.set_authority({}, {100}, false));
    ASSERT_EVENTUALLY_GE(answering->read_count(), 1);
    auto acked = std::async(std::launch::async, [&writer] {
        return writer.set_authority({}, {50}, true);
    });
    ASSERT_EVENTUALLY_EQ(answering->sent_count(), 2);
    answering->release();
    ASSERT_OCCURRED_AS(acked.get(), x::errors::VALIDATION);
    waiter.join();
    ASSERT_OCCURRED_AS(writer.close(), x::errors::VALIDATION);
}

/// @brief it should hand an acked set_authority the end of the stream when wait()
/// reads the response and stops before the set_authority takes the read lock.
TEST(WriterStream, AckedSetAuthorityTakesEndOfStreamThatWaitRead) {
    auto stream = std::make_unique<AnsweringStream>(1);
    auto *answering = stream.get();
    const auto client = writer_client(std::move(stream));
    auto writer = ASSERT_NIL_P(client.open_writer(WriterConfig{}));
    std::thread waiter([&writer] { writer.wait(); });
    ASSERT_EVENTUALLY_GE(answering->read_count(), 1);
    answering->hold_sends();
    auto acked = std::async(std::launch::async, [&writer] {
        return writer.set_authority({}, {50}, true);
    });
    ASSERT_EVENTUALLY_EQ(answering->sent_count(), 1);
    answering->release();
    waiter.join();
    answering->release_sends();
    ASSERT_OCCURRED_AS(acked.get(), x::errors::VALIDATION);
    ASSERT_OCCURRED_AS(writer.close(), x::errors::VALIDATION);
}

/// @brief it should open the writer stream with the canceler, so a cancelled canceler
/// fails the open.
TEST(WriterStream, OpensStreamWithCanceler) {
    const auto client = ended_client(freighter::ERR_EOF);
    const auto canceler = std::make_shared<freighter::Canceler>();
    canceler->cancel();
    ASSERT_OCCURRED_AS_P(
        client.open_writer(WriterConfig{}, canceler),
        x::errors::CANCELLED
    );
}

/// @brief it should end a writer open that waits on a Core that does not answer once
/// its canceler cancels, at the channel retrieve and, with no channels, at the stream.
TEST(WriterStream, CancelsOpenToSilentCore) {
    for (const auto &channels: std::vector<std::vector<channel::Key>>{{1}, {}}) {
        SCOPED_TRACE(channels.size());
        CorePipe pipe(test_client_config().port);
        pipe.hold();
        const auto client = unauthenticated_framer_client(pipe.port);
        const auto canceler = std::make_shared<freighter::Canceler>();
        auto opened = std::async(std::launch::async, [&] {
            return client.open_writer(WriterConfig{.channels = channels}, canceler);
        });
        ASSERT_EVENTUALLY_TRUE(pipe.held() > 0);
        canceler->cancel();
        ASSERT_OCCURRED_AS_P(opened.get(), x::errors::CANCELLED);
    }
}

/// @brief it should take one authority for every key, or one for each key.
TEST(WriterStream, ChecksTheCountOfAuthorities) {
    ASSERT_NIL(validate_authorities({}, {}));
    ASSERT_NIL(validate_authorities({}, {200}));
    ASSERT_NIL(validate_authorities({1, 2, 3}, {200}));
    ASSERT_NIL(validate_authorities({1, 2, 3}, {100, 200, 255}));
    ASSERT_OCCURRED_AS(
        validate_authorities({1, 2, 3}, {100, 200}),
        x::errors::VALIDATION
    );
    ASSERT_OCCURRED_AS(validate_authorities({}, {100, 200}), x::errors::VALIDATION);
}
}
