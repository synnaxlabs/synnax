// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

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
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"

#include "core/pkg/api/channel/pb/channel.pb.h"
#include "core/pkg/transport/grpc/framer/framer.pb.h"

namespace synnax::framer {
namespace {
/// @brief a writer stream that answers the open, and then ends with the given status.
class EndedStream final : public WriterStream {
    x::errors::Error status;
    mutable bool opened = false;
    bool answered = false;

public:
    explicit EndedStream(const x::errors::Error &status): status(status) {}

    std::pair<grpc::framer::WriterResponse, x::errors::Error> receive() override {
        if (this->answered) return {grpc::framer::WriterResponse(), this->status};
        this->answered = true;
        return {grpc::framer::WriterResponse(), x::errors::NIL};
    }

    bool read(grpc::framer::WriterResponse &) override { return false; }

    x::errors::Error send(grpc::framer::WriterRequest &) const override {
        if (this->opened) return freighter::STREAM_CLOSED;
        this->opened = true;
        return x::errors::NIL;
    }

    void close_send() override {}

    void cancel() override {}
};

/// @brief a writer transport that opens streams that end with the given status.
class EndedStreamClient final : public WriterClient {
    x::errors::Error status;

public:
    explicit EndedStreamClient(const x::errors::Error &status): status(status) {}

    void use(std::shared_ptr<freighter::Middleware>) override {}

    std::pair<std::unique_ptr<WriterStream>, x::errors::Error>
    stream(const std::string &) override {
        return {std::make_unique<EndedStream>(this->status), x::errors::NIL};
    }
};

/// @brief a client whose writers end with the given status after they open.
Client ended_client(const x::errors::Error &status) {
    return {
        nullptr,
        std::make_unique<EndedStreamClient>(status),
        nullptr,
        channel::Client()
    };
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
        this->cv.wait(lock, [this] { return this->ended || this->response_err; });
        if (this->ended) return false;
        res.mutable_error()->set_type(this->response_err.type());
        return true;
    }

    x::errors::Error send(grpc::framer::WriterRequest &) const override {
        return x::errors::NIL;
    }

    void close_send() override {}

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
    std::size_t refused = 0;
    mutable std::size_t sent = 0;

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

/// @brief a writer transport that opens one AnsweringStream.
class AnsweringStreamClient final : public WriterClient {
    std::size_t refused;

public:
    AnsweringStream *opened = nullptr;

    explicit AnsweringStreamClient(const std::size_t refused): refused(refused) {}

    void use(std::shared_ptr<freighter::Middleware>) override {}

    std::pair<std::unique_ptr<WriterStream>, x::errors::Error>
    stream(const std::string &) override {
        auto s = std::make_unique<AnsweringStream>();
        s->refused = this->refused;
        this->opened = s.get();
        return {std::move(s), x::errors::NIL};
    }
};

/// @brief a writer transport that opens one WatchedStream.
class WatchedStreamClient final : public WriterClient {
public:
    WatchedStream *opened = nullptr;

    void use(std::shared_ptr<freighter::Middleware>) override {}

    std::pair<std::unique_ptr<WriterStream>, x::errors::Error>
    stream(const std::string &) override {
        auto s = std::make_unique<WatchedStream>();
        this->opened = s.get();
        return {std::move(s), x::errors::NIL};
    }
};

/// @brief a writer stream that answers the open with clocks, keeps the frame of the
/// last write in written, and then ends.
class ClockStream final : public WriterStream {
    std::vector<std::uint32_t> clocks;
    std::shared_ptr<std::string> written;
    bool answered = false;

public:
    ClockStream(
        std::vector<std::uint32_t> clocks,
        std::shared_ptr<std::string> written
    ):
        clocks(std::move(clocks)), written(std::move(written)) {}

    std::pair<grpc::framer::WriterResponse, x::errors::Error> receive() override {
        grpc::framer::WriterResponse res;
        if (this->answered) return {res, freighter::ERR_EOF};
        this->answered = true;
        res.mutable_clocks()->Add(this->clocks.begin(), this->clocks.end());
        return {res, x::errors::NIL};
    }

    bool read(grpc::framer::WriterResponse &) override { return false; }

    x::errors::Error send(grpc::framer::WriterRequest &req) const override {
        if (req.command() == static_cast<std::int32_t>(WriterCommand::Write))
            *this->written = req.buffer();
        return x::errors::NIL;
    }

    void close_send() override {}

    void cancel() override {}
};

/// @brief a writer transport that opens one ClockStream.
class ClockStreamClient final : public WriterClient {
    std::vector<std::uint32_t> clocks;
    std::shared_ptr<std::string> written;

public:
    ClockStreamClient(
        std::vector<std::uint32_t> clocks,
        std::shared_ptr<std::string> written
    ):
        clocks(std::move(clocks)), written(std::move(written)) {}

    void use(std::shared_ptr<freighter::Middleware>) override {}

    std::pair<std::unique_ptr<WriterStream>, x::errors::Error>
    stream(const std::string &) override {
        return {
            std::make_unique<ClockStream>(this->clocks, this->written),
            x::errors::NIL
        };
    }
};

/// @brief a channel transport that returns one stored float32 channel with key 1.
class OneChannelRetrieve final : public channel::RetrieveClient {
public:
    void use(std::shared_ptr<freighter::Middleware>) override {}

    std::pair<::api::channel::pb::RetrieveResponse, x::errors::Error> send_with(
        const std::string &,
        grpc::channel::RetrieveRequest &,
        const freighter::SendOptions &
    ) override {
        ::api::channel::pb::RetrieveResponse res;
        auto *ch = res.add_channels();
        ch->set_key(1);
        ch->set_name("one");
        ch->set_data_type("float32");
        ch->set_concurrency(::x::control::pb::CONCURRENCY_EXCLUSIVE);
        return {res, x::errors::NIL};
    }
};

/// @brief a client whose Core has the stored channel 1, answers the open of a writer
/// with clocks, and puts the frame of its last write in written.
Client clock_client(
    const std::vector<std::uint32_t> &clocks,
    const std::shared_ptr<std::string> &written = std::make_shared<std::string>()
) {
    return {
        nullptr,
        std::make_unique<ClockStreamClient>(clocks, written),
        nullptr,
        channel::Client(std::make_shared<OneChannelRetrieve>(), nullptr)
    };
}
}

/// @brief it should send the time of a time_of writer under the one clock that the Core
/// sent for the open.
TEST(WriterStream, SendsTheTimeOfATimeOfWriterUnderItsClock) {
    const auto written = std::make_shared<std::string>();
    const auto client = clock_client({9}, written);
    auto writer = ASSERT_NIL_P(
        client.open_writer(WriterConfig{.channels = {1}, .time_of = 2})
    );
    x::telem::Frame frame(1, x::telem::Series(std::vector<float>{3, 4}));
    frame.emplace_time(0, x::telem::Series(std::vector<std::int64_t>{5, 6}));
    ASSERT_NIL(writer.write(frame));
    Codec codec({1}, {x::telem::FLOAT32_T});
    const auto got = ASSERT_NIL_P(codec.decode(
        reinterpret_cast<const std::uint8_t *>(written->data()),
        written->size()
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

/// @brief it should refuse the open of a time_of writer when the Core sends no clock
/// for it.
TEST(WriterStream, RefusesATimeOfWriterWithNoClock) {
    const auto client = clock_client({});
    const auto err = client.open_writer(WriterConfig{.channels = {1}, .time_of = 2})
                         .second;
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    EXPECT_EQ(
        err.data(),
        "the writer declares time_of, but the Core sent 0 clocks. A Core older than "
        "this client cannot take time_of"
    );
}

/// @brief it should return the status of a stream that the Core ended, not a closed
/// stream error, when a send fails.
TEST(WriterStream, ReturnsStatusOfEndedStream) {
    const auto client = ended_client(freighter::UNREACHABLE);
    auto writer = ASSERT_NIL_P(client.open_writer(WriterConfig{}));
    ASSERT_OCCURRED_AS_P(writer.commit(), freighter::UNREACHABLE);
    ASSERT_OCCURRED_AS(writer.close(), freighter::UNREACHABLE);
}

/// @brief it should return the failed send error when the Core ended the stream with
/// no error.
TEST(WriterStream, ReturnsSendErrorOfStreamEndedWithoutError) {
    const auto client = ended_client(freighter::ERR_EOF);
    auto writer = ASSERT_NIL_P(client.open_writer(WriterConfig{}));
    ASSERT_OCCURRED_AS_P(writer.commit(), freighter::STREAM_CLOSED);
    ASSERT_OCCURRED_AS(writer.close(), freighter::STREAM_CLOSED);
}

/// @brief it should keep a permanent error that the Core ended the stream with.
TEST(WriterStream, ReturnsPermanentErrorOfEndedStream) {
    const auto client = ended_client(x::errors::VALIDATION);
    auto writer = ASSERT_NIL_P(client.open_writer(WriterConfig{}));
    ASSERT_OCCURRED_AS_P(writer.commit(), x::errors::VALIDATION);
    ASSERT_OCCURRED_AS(writer.close(), x::errors::VALIDATION);
}

/// @brief it should leave finishing the stream to close on the writer's thread when a
/// wait on another thread sees the stream end during a write.
TEST(WriterStream, WaitLeavesFinishingToClose) {
    auto transport = std::make_unique<WatchedStreamClient>();
    auto *watched = transport.get();
    const Client client{nullptr, std::move(transport), nullptr, channel::Client()};
    auto writer = ASSERT_NIL_P(client.open_writer(WriterConfig{}));
    std::thread waiter([&writer] { writer.wait(); });
    ASSERT_NIL(writer.set_authority({}, {100}, false));
    watched->opened->end(freighter::UNREACHABLE);
    ASSERT_NIL(writer.set_authority({}, {50}, false));
    waiter.join();
    ASSERT_EQ(watched->opened->finishes, 0);
    ASSERT_OCCURRED_AS(writer.close(), freighter::UNREACHABLE);
    ASSERT_EQ(watched->opened->finishes, 1);
    ASSERT_EQ(watched->opened->finished_on, std::this_thread::get_id());
}

/// @brief it should end a wait when the Core sends an error response, and close should
/// return that error without finishing the stream.
TEST(WriterStream, WaitEndsOnAnErrorResponse) {
    auto transport = std::make_unique<WatchedStreamClient>();
    auto *watched = transport.get();
    const Client client{nullptr, std::move(transport), nullptr, channel::Client()};
    auto writer = ASSERT_NIL_P(client.open_writer(WriterConfig{}));
    std::thread waiter([&writer] { writer.wait(); });
    watched->opened->respond(x::errors::VALIDATION);
    waiter.join();
    ASSERT_OCCURRED_AS(writer.close(), x::errors::VALIDATION);
    ASSERT_EQ(watched->opened->finishes, 0);
}

/// @brief it should return the error of an error response from a later write, since
/// the Core refuses that write without a response.
TEST(WriterStream, WriteReturnsAnErrorResponseThatAWaitRead) {
    auto transport = std::make_unique<WatchedStreamClient>();
    auto *watched = transport.get();
    const Client client{nullptr, std::move(transport), nullptr, channel::Client()};
    auto writer = ASSERT_NIL_P(client.open_writer(WriterConfig{}));
    std::thread waiter([&writer] { writer.wait(); });
    watched->opened->respond(x::errors::VALIDATION);
    waiter.join();
    ASSERT_OCCURRED_AS(writer.write(x::telem::Frame{}), x::errors::VALIDATION);
    ASSERT_OCCURRED_AS(writer.close(), x::errors::VALIDATION);
}

/// @brief it should return the response to an acked set_authority, not the response
/// to an earlier set_authority without ack.
TEST(WriterStream, AckedSetAuthoritySkipsResponseOfUnackedOne) {
    auto transport = std::make_unique<AnsweringStreamClient>(2);
    auto *answering = transport.get();
    const Client client{nullptr, std::move(transport), nullptr, channel::Client()};
    auto writer = ASSERT_NIL_P(client.open_writer(WriterConfig{}));
    answering->opened->release();
    ASSERT_NIL(writer.set_authority({}, {100}, false));
    ASSERT_OCCURRED_AS(writer.set_authority({}, {50}, true), x::errors::VALIDATION);
}

/// @brief it should hand an acked set_authority its own response through a running
/// wait, not the response to an earlier set_authority without ack.
TEST(WriterStream, WaitSkipsResponseOfUnackedSetAuthority) {
    auto transport = std::make_unique<AnsweringStreamClient>(2);
    auto *answering = transport.get();
    const Client client{nullptr, std::move(transport), nullptr, channel::Client()};
    auto writer = ASSERT_NIL_P(client.open_writer(WriterConfig{}));
    auto *stream = answering->opened;
    std::thread waiter([&writer] { writer.wait(); });
    ASSERT_NIL(writer.set_authority({}, {100}, false));
    ASSERT_EVENTUALLY_GE(stream->read_count(), 1);
    auto acked = std::async(std::launch::async, [&writer] {
        return writer.set_authority({}, {50}, true);
    });
    ASSERT_EVENTUALLY_EQ(stream->sent_count(), 2);
    stream->release();
    ASSERT_OCCURRED_AS(acked.get(), x::errors::VALIDATION);
    waiter.join();
    ASSERT_OCCURRED_AS(writer.close(), x::errors::VALIDATION);
}

/// @brief it should hand an acked set_authority the end of the stream when wait()
/// reads the response and stops before the set_authority takes the read lock.
TEST(WriterStream, AckedSetAuthorityTakesEndOfStreamThatWaitRead) {
    auto transport = std::make_unique<AnsweringStreamClient>(1);
    auto *answering = transport.get();
    const Client client{nullptr, std::move(transport), nullptr, channel::Client()};
    auto writer = ASSERT_NIL_P(client.open_writer(WriterConfig{}));
    auto *stream = answering->opened;
    std::thread waiter([&writer] { writer.wait(); });
    ASSERT_EVENTUALLY_GE(stream->read_count(), 1);
    stream->hold_sends();
    auto acked = std::async(std::launch::async, [&writer] {
        return writer.set_authority({}, {50}, true);
    });
    ASSERT_EVENTUALLY_EQ(stream->sent_count(), 1);
    stream->release();
    waiter.join();
    stream->release_sends();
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

/// @brief it should end a writer open that waits on the channel retrieve of a Core that
/// does not answer once its canceler cancels.
TEST(WriterStream, CancelsRetrieveToSilentCore) {
    CorePipe pipe(test_client_config().port);
    pipe.hold();
    const auto client = unauthenticated_framer_client(pipe.port);
    const auto canceler = std::make_shared<freighter::Canceler>();
    auto opened = std::async(std::launch::async, [&] {
        return client.open_writer(WriterConfig{.channels = {1}}, canceler);
    });
    ASSERT_EVENTUALLY_TRUE(pipe.held() > 0);
    canceler->cancel();
    ASSERT_OCCURRED_AS_P(opened.get(), x::errors::CANCELLED);
}

/// @brief it should end a writer open that waits on a Core that does not answer once
/// its canceler cancels.
TEST(WriterStream, CancelsOpenToSilentCore) {
    CorePipe pipe(test_client_config().port);
    pipe.hold();
    const auto client = unauthenticated_framer_client(pipe.port);
    const auto canceler = std::make_shared<freighter::Canceler>();
    auto opened = std::async(std::launch::async, [&] {
        return client.open_writer(WriterConfig{}, canceler);
    });
    ASSERT_EVENTUALLY_TRUE(pipe.held() > 0);
    canceler->cancel();
    ASSERT_OCCURRED_AS_P(opened.get(), x::errors::CANCELLED);
}
}
