// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <deque>
#include <memory>
#include <string>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/framer/framer.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/testutil/testutil.h"

#include "core/pkg/transport/grpc/framer/framer.pb.h"

namespace synnax::framer {
namespace {
/// @brief what a scripted iterator stream holds: the responses it returns in order,
/// the status it returns after them, the number of requests sent to it, and whether
/// each request asks for contiguous alignments.
struct Script {
    std::deque<grpc::framer::IteratorResponse> responses;
    x::errors::Error status = freighter::ERR_EOF;
    int sent = 0;
    std::vector<bool> contiguous;
};

grpc::framer::IteratorResponse ack(const bool ok) {
    grpc::framer::IteratorResponse res;
    res.set_variant(static_cast<std::int32_t>(IteratorResponseVariant::Ack));
    res.set_ack(ok);
    return res;
}

grpc::framer::IteratorResponse data(const std::string &buffer) {
    grpc::framer::IteratorResponse res;
    res.set_variant(static_cast<std::int32_t>(IteratorResponseVariant::Data));
    res.set_buffer(buffer);
    return res;
}

/// @returns a data response whose proto frame holds channel 1, timed by clock 9, and
/// the series of clock 9 at at.
grpc::framer::IteratorResponse clocked(const std::int64_t at) {
    x::telem::Frame fr(2);
    auto data = x::telem::Series(1.5f);
    data.clock = 9;
    auto time = x::telem::Series(x::telem::Timestamp(at));
    time.clock = 9;
    fr.emplace(1, std::move(data));
    fr.emplace(9, std::move(time));
    grpc::framer::IteratorResponse res;
    res.set_variant(static_cast<std::int32_t>(IteratorResponseVariant::Data));
    *res.mutable_frame() = fr.to_proto();
    return res;
}

class ScriptedStream final : public IteratorStream {
    std::shared_ptr<Script> script;

public:
    explicit ScriptedStream(std::shared_ptr<Script> script):
        script(std::move(script)) {}

    std::pair<grpc::framer::IteratorResponse, x::errors::Error> receive() override {
        if (this->script->responses.empty())
            return {grpc::framer::IteratorResponse(), this->script->status};
        auto res = this->script->responses.front();
        this->script->responses.pop_front();
        return {res, x::errors::NIL};
    }

    bool read(grpc::framer::IteratorResponse &res) override {
        if (this->script->responses.empty()) return false;
        res = this->script->responses.front();
        this->script->responses.pop_front();
        return true;
    }

    x::errors::Error send(grpc::framer::IteratorRequest &req) const override {
        this->script->sent++;
        this->script->contiguous.push_back(req.contiguous());
        return x::errors::NIL;
    }

    void close_send() override {}

    void cancel() override {}
};

class ScriptedClient final : public IteratorClient {
    std::shared_ptr<Script> script;

public:
    explicit ScriptedClient(std::shared_ptr<Script> script):
        script(std::move(script)) {}

    void use(std::shared_ptr<freighter::Middleware>) override {}

    std::pair<std::unique_ptr<IteratorStream>, x::errors::Error>
    stream(const std::string &) override {
        return {std::make_unique<ScriptedStream>(this->script), x::errors::NIL};
    }
};

Client scripted_client(const std::shared_ptr<Script> &script) {
    return {
        nullptr,
        nullptr,
        std::make_unique<ScriptedClient>(script),
        channel::Client(),
    };
}

const IteratorConfig CONFIG{.channels = {1}};
}

/// @brief it should fail an open with a cancelled canceler.
TEST(IteratorStream, OpenWithCancelledCanceler) {
    const auto script = std::make_shared<Script>();
    const auto client = scripted_client(script);
    const auto canceler = std::make_shared<freighter::Canceler>();
    canceler->cancel();
    ASSERT_OCCURRED_AS_P(client.open_iterator(CONFIG, canceler), x::errors::CANCELLED);
}

/// @brief it should ask for contiguous alignments on the open, the only request that
/// takes them.
TEST(IteratorStream, OpenAsksForContiguousAlignments) {
    const auto script = std::make_shared<Script>();
    script->responses.push_back(ack(true));
    script->responses.push_back(ack(true));
    const auto client = scripted_client(script);
    auto iter = ASSERT_NIL_P(client.open_iterator(CONFIG));
    ASSERT_NIL_P(iter.next());
    ASSERT_EQ(script->contiguous, std::vector<bool>({true, false}));
}

/// @brief it should return the error that ended the stream from the call and from
/// close.
TEST(IteratorStream, CloseReturnsStreamError) {
    const auto script = std::make_shared<Script>();
    script->responses.push_back(ack(true));
    script->status = x::errors::VALIDATION;
    const auto client = scripted_client(script);
    auto iter = ASSERT_NIL_P(client.open_iterator(CONFIG));
    ASSERT_OCCURRED_AS_P(iter.next(), x::errors::VALIDATION);
    ASSERT_OCCURRED_AS(iter.close(), x::errors::VALIDATION);
}

/// @brief it should stop after a frame that does not decode, so that a later call
/// cannot read the responses to the failed request.
TEST(IteratorStream, StopsAfterFrameThatDoesNotDecode) {
    const auto script = std::make_shared<Script>();
    script->responses.push_back(ack(true));
    script->responses.push_back(data(std::string("\x01\x02", 2)));
    script->responses.push_back(ack(true));
    const auto client = scripted_client(script);
    auto iter = ASSERT_NIL_P(client.open_iterator(CONFIG));
    ASSERT_OCCURRED_AS_P(iter.next(), x::errors::DECODE);
    const auto sent = script->sent;
    ASSERT_OCCURRED_AS_P(iter.next(), x::errors::DECODE);
    EXPECT_EQ(script->sent, sent);
    EXPECT_TRUE(iter.value.empty());
    ASSERT_OCCURRED_AS(iter.close(), x::errors::DECODE);
}

/// @brief it should keep only the channels that the read names from proto frames, and
/// keep the time of the clock that it does not name from each response.
TEST(IteratorStream, KeepsTheTimesOfAClockThatItDoesNotName) {
    const auto script = std::make_shared<Script>();
    script->responses.push_back(ack(true));
    script->responses.push_back(clocked(5));
    script->responses.push_back(clocked(6));
    script->responses.push_back(ack(true));
    const auto client = scripted_client(script);
    auto iter = ASSERT_NIL_P(client.open_iterator(CONFIG));
    ASSERT_TRUE(ASSERT_NIL_P(iter.next()));
    EXPECT_EQ(*iter.value.channels, (std::vector<std::uint32_t>{1, 1}));
    ASSERT_NE(iter.value.times, nullptr);
    ASSERT_EQ(iter.value.times->size(), 2);
    EXPECT_EQ(iter.value.times->at(0).series.at<std::int64_t>(0), 5);
    EXPECT_EQ(iter.value.times->at(1).series.at<std::int64_t>(0), 6);
}
}
