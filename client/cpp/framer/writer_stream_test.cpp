// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <future>
#include <memory>
#include <string>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/framer/framer.h"
#include "client/cpp/testutil/pipe.h"
#include "client/cpp/testutil/testutil.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/testutil/testutil.h"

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

    std::pair<grpc::framer::WriterRequest, x::errors::Error>
    send(grpc::framer::WriterRequest &&req) const override {
        if (this->opened) return {std::move(req), freighter::STREAM_CLOSED};
        this->opened = true;
        return {grpc::framer::WriterRequest(), x::errors::NIL};
    }

    void close_send() override {}
};

/// @brief a writer stream that records each request it sends, and gives back a request
/// that holds a config and another command, as a stream that reuses requests may.
class RecordingStream final : public WriterStream {
    std::shared_ptr<std::vector<grpc::framer::WriterRequest>> sent;
    bool answered = false;

public:
    explicit RecordingStream(
        const std::shared_ptr<std::vector<grpc::framer::WriterRequest>> &sent
    ):
        sent(sent) {}

    std::pair<grpc::framer::WriterResponse, x::errors::Error> receive() override {
        if (this->answered) return {grpc::framer::WriterResponse(), freighter::ERR_EOF};
        this->answered = true;
        return {grpc::framer::WriterResponse(), x::errors::NIL};
    }

    std::pair<grpc::framer::WriterRequest, x::errors::Error>
    send(grpc::framer::WriterRequest &&req) const override {
        this->sent->push_back(std::move(req));
        grpc::framer::WriterRequest spent;
        spent.set_command(99);
        spent.mutable_config()->add_keys(42);
        return {std::move(spent), x::errors::NIL};
    }

    void close_send() override {}
};

/// @brief a channel transport that returns one float32 channel with key 1.
class OneChannelRetrieve final : public channel::RetrieveClient {
public:
    void use(std::shared_ptr<freighter::Middleware>) override {}

    std::pair<::api::channel::pb::RetrieveResponse, x::errors::Error>
    send(const std::string &, grpc::channel::RetrieveRequest &) override {
        ::api::channel::pb::RetrieveResponse res;
        auto *ch = res.add_channels();
        ch->set_key(1);
        ch->set_name("one");
        ch->set_data_type("float32");
        ch->set_virtual_(true);
        ch->set_concurrency(::x::control::pb::CONCURRENCY_SHARED);
        return {res, x::errors::NIL};
    }
};

/// @brief a writer transport that opens RecordingStreams.
class RecordingStreamClient final : public WriterClient {
    std::shared_ptr<std::vector<grpc::framer::WriterRequest>> sent;

public:
    explicit RecordingStreamClient(
        const std::shared_ptr<std::vector<grpc::framer::WriterRequest>> &sent
    ):
        sent(sent) {}

    void use(std::shared_ptr<freighter::Middleware>) override {}

    std::pair<std::unique_ptr<WriterStream>, x::errors::Error>
    stream(const std::string &) override {
        return {std::make_unique<RecordingStream>(this->sent), x::errors::NIL};
    }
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
    return {nullptr, std::make_unique<EndedStreamClient>(status), channel::Client()};
}
}

/// @brief it should clear a request that a send gives back before a write refills it.
TEST(WriterStream, ClearsReusedRequestBeforeWrite) {
    const auto sent = std::make_shared<std::vector<grpc::framer::WriterRequest>>();
    const Client client(
        nullptr,
        std::make_unique<RecordingStreamClient>(sent),
        channel::Client(std::make_shared<OneChannelRetrieve>(), nullptr)
    );
    auto writer = ASSERT_NIL_P(client.open_writer(WriterConfig{.channels = {1}}));
    const x::telem::Frame fr(1, x::telem::Series(1.0f));
    ASSERT_NIL(writer.write(fr));
    ASSERT_NIL(writer.write(fr));
    ASSERT_EQ(sent->size(), 3);
    for (size_t i = 1; i < sent->size(); i++) {
        EXPECT_FALSE((*sent)[i].has_config());
        EXPECT_NE((*sent)[i].command(), 99);
    }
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
