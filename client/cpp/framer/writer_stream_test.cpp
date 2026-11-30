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
#include <utility>

#include "gtest/gtest.h"

#include "client/cpp/framer/framer.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/testutil/testutil.h"

namespace synnax::framer {
namespace {
/// @brief a writer stream that answers the open, and then ends with the given status.
/// It stores the subject name of the open request in subject_name.
class EndedStream final : public WriterStream {
    x::errors::Error status;
    std::shared_ptr<std::string> subject_name;
    mutable bool opened = false;
    bool answered = false;

public:
    EndedStream(
        const x::errors::Error &status,
        std::shared_ptr<std::string> subject_name
    ):
        status(status), subject_name(std::move(subject_name)) {}

    std::pair<grpc::framer::WriterResponse, x::errors::Error> receive() override {
        if (this->answered) return {grpc::framer::WriterResponse(), this->status};
        this->answered = true;
        return {grpc::framer::WriterResponse(), x::errors::NIL};
    }

    x::errors::Error send(grpc::framer::WriterRequest &req) const override {
        if (this->opened) return freighter::STREAM_CLOSED;
        this->opened = true;
        *this->subject_name = req.config().control_subject().name();
        return x::errors::NIL;
    }

    void close_send() override {}
};

/// @brief a writer transport that opens streams that end with the given status.
class EndedStreamClient final : public WriterClient {
    x::errors::Error status;
    std::shared_ptr<std::string> subject_name;

public:
    EndedStreamClient(
        const x::errors::Error &status,
        std::shared_ptr<std::string> subject_name
    ):
        status(status), subject_name(std::move(subject_name)) {}

    void use(std::shared_ptr<freighter::Middleware>) override {}

    std::pair<std::unique_ptr<WriterStream>, x::errors::Error>
    stream(const std::string &) override {
        return {
            std::make_unique<EndedStream>(this->status, this->subject_name),
            x::errors::NIL
        };
    }
};

/// @brief a client whose writers end with the given status after they open. It
/// stores the subject name of each open request in subject_name.
Client ended_client(
    const x::errors::Error &status,
    std::shared_ptr<std::string> subject_name = std::make_shared<std::string>()
) {
    return {
        nullptr,
        std::make_unique<EndedStreamClient>(status, std::move(subject_name)),
        channel::Client()
    };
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

/// @brief it should name a writer opened without a subject name "C++ client".
TEST(WriterStream, NamesUnnamedSubject) {
    const auto name = std::make_shared<std::string>();
    const auto client = ended_client(freighter::ERR_EOF, name);
    auto writer = ASSERT_NIL_P(client.open_writer(WriterConfig{}));
    ASSERT_EQ(*name, "C++ client");
    ASSERT_OCCURRED_AS(writer.close(), freighter::STREAM_CLOSED);
}

/// @brief it should keep the subject name that the caller gives.
TEST(WriterStream, KeepsGivenSubjectName) {
    const auto name = std::make_shared<std::string>();
    const auto client = ended_client(freighter::ERR_EOF, name);
    auto writer = ASSERT_NIL_P(
        client.open_writer(WriterConfig{.subject = {.name = "press"}})
    );
    ASSERT_EQ(*name, "press");
    ASSERT_OCCURRED_AS(writer.close(), freighter::STREAM_CLOSED);
}
}
