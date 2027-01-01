// Copyright 2026 Synnax Labs, Inc.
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
#include <csignal>
#include <cstdint>
#include <cstdlib>
#include <filesystem>
#include <fstream>
#include <functional>
#include <iterator>
#include <memory>
#include <mutex>
#include <optional>
#include <string>
#include <thread>
#include <variant>
#include <vector>

#include "absl/crc/crc32c.h"
#include "gmock/gmock.h"
#include "gtest/gtest.h"

#include "client/cpp/auth/auth.h"
#include "client/cpp/color/types.gen.h"
#include "client/cpp/errors/errors.h"
#include "client/cpp/ranger/proto.gen.h"
#include "freighter/cpp/testutil/testutil.h"
#include "x/cpp/color/color.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "core/pkg/transport/grpc/ranger/ranger.pb.h"
#include "core/pkg/transport/grpc/status/status.pb.h"
#include "driver/journal/journal.h"
#include "driver/outbox/outbox.h"
#include "driver/outbox/pb/call.pb.h"

namespace driver::outbox {
namespace {
const std::filesystem::path TESTDATA = "driver/outbox/testdata";

std::string read_file(const std::filesystem::path &path) {
    std::ifstream f(path, std::ios::binary);
    return {std::istreambuf_iterator<char>(f), std::istreambuf_iterator<char>()};
}

using Transport = freighter::testutil::UnaryClient<
    ::grpc::status::SetByKeyOrNameRequest,
    ::grpc::status::SetByKeyOrNameResponse>;

/// @brief returns a transport that answers with each error in order, and with the key
/// "key" when the error is nil.
std::shared_ptr<Transport> transport_of(const std::vector<x::errors::Error> &errors) {
    ::grpc::status::SetByKeyOrNameResponse res;
    res.set_key("key");
    return std::make_shared<Transport>(
        std::vector<::grpc::status::SetByKeyOrNameResponse>(errors.size(), res),
        errors
    );
}

/// @brief returns a status client whose transport answers as transport_of does.
synnax::status::Client statuses_of(const std::vector<x::errors::Error> &errors) {
    return synnax::status::Client(nullptr, nullptr, nullptr, transport_of(errors));
}

/// @brief returns a set of the status named key, which is message by default.
::grpc::status::SetByKeyOrNameRequest
set_of(const std::string &message, const std::string &key = "") {
    ::grpc::status::SetByKeyOrNameRequest req;
    req.set_key_or_name(key.empty() ? message : key);
    req.set_message(message);
    req.set_variant("info");
    req.set_time(42);
    return req;
}

/// @brief returns the payloads of the call records of the segment at path.
std::vector<std::string> payloads_of(const std::filesystem::path &path) {
    auto reader = ASSERT_NIL_P(
        journal::Reader::open(
            {.path = path, .magic = SEGMENT_MAGIC, .types = {HEADER_TYPE, CALL_TYPE}}
        )
    );
    std::vector<std::string> payloads;
    while (true) {
        auto record = ASSERT_NIL_P(reader->next());
        if (!record) return payloads;
        if (record->type == CALL_TYPE) payloads.push_back(record->payload);
    }
}

std::vector<std::string> messages_of(const Transport &transport) {
    std::vector<std::string> messages;
    for (const auto &req: transport.sent())
        messages.push_back(req.message());
    return messages;
}

using Creates = freighter::testutil::
    UnaryClient<::grpc::ranger::CreateRequest, ::grpc::ranger::CreateResponse>;
using Retrieves = freighter::testutil::
    UnaryClient<::grpc::ranger::RetrieveRequest, ::api::ranger::pb::RetrieveResponse>;
using Dispatches = freighter::testutil::
    UnaryClient<::grpc::ranger::DispatchRequest, google::protobuf::Empty>;

/// @brief the cluster of the v1 fixtures.
const auto V1_CLUSTER = x::uuid::UUID::parse("c1a5f0e2-7b34-4d19-9e86-2f0d3b6a8c47")
                            .first;

/// @brief returns the header record of a segment, without its checksum.
std::string header_of(const std::string &segment) {
    return segment.substr(
        journal::HEADER_SIZE + journal::RECORD_PREFIX_SIZE - 1,
        1 + HEADER_PAYLOAD_SIZE
    );
}

/// @brief the byte cap of the outboxes that specs fill.
constexpr std::uint64_t FULL_BYTES = 1024;

/// @brief returns a ranges client whose first create finds the Core unreachable.
synnax::ranger::Client unreachable_ranges() {
    return synnax::ranger::Client(
        nullptr,
        std::make_shared<Creates>(
            std::vector<::grpc::ranger::CreateResponse>(1),
            std::vector{freighter::UNREACHABLE}
        ),
        nullptr
    );
}

/// @brief returns a range with every field that a create carries set.
synnax::ranger::Range full_range() {
    return {
        .key = x::uuid::UUID::parse("2b6f1c43-3e33-4a4f-9a76-0d8c5d1e7a10").first,
        .name = "run",
        .time_range = x::telem::TimeRange(
            x::telem::Timestamp(10),
            x::telem::Timestamp(20)
        ),
        .color =
            synnax::color::FixedRef{
                .value = x::color::Color{.r = 1, .g = 2, .b = 3, .a = 4},
            },
        .labels = {x::uuid::UUID::parse("6a1e0d55-8f4b-4c51-b0c2-1f7e9a3d2c84").first},
        .parent = x::uuid::UUID::parse("9d3c7b21-5a6e-4f80-8b19-e4c2a7f05d36").first,
    };
}

/// @brief queues sets of new statuses until the outbox refuses one.
void fill(Outbox &outbox) {
    for (int i = 0; i < 1000; i++)
        if (outbox.set_status(set_of("s", std::to_string(i)), nullptr)) return;
    FAIL() << "the outbox did not fill";
}

/// @brief asserts that the create sends every field of full_range().
void expect_full_range(const ::service::ranger::pb::Range &pb) {
    const auto range = ASSERT_NIL_P(synnax::ranger::Range::from_proto(pb));
    const auto expected = full_range();
    EXPECT_EQ(range.key, expected.key);
    EXPECT_EQ(range.name, expected.name);
    EXPECT_EQ(range.time_range, expected.time_range);
    ASSERT_TRUE(range.color.has_value());
    const auto *fixed = std::get_if<synnax::color::FixedRef>(&range.color.value());
    ASSERT_NE(fixed, nullptr);
    const auto &want = std::get<synnax::color::FixedRef>(expected.color.value());
    EXPECT_EQ(fixed->value, want.value);
    EXPECT_EQ(range.labels, expected.labels);
    EXPECT_EQ(range.parent, expected.parent);
}
}

/// @brief a disk whose syncs fail while failing is set.
struct FailingDisk {
    std::atomic<bool> failing = false;
    std::atomic<int> failed_syncs = 0;

    /// @returns the on_sync hook of an outbox on the disk.
    std::function<x::errors::Error(const x::errors::Error &)> on_sync() {
        return [this](const x::errors::Error &err) {
            if (!this->failing) return err;
            ++this->failed_syncs;
            return x::errors::Error(journal::BASE_ERROR, "disk failed");
        };
    }

    /// @brief waits for the first failed sync.
    void wait_for_failed_sync() const {
        ASSERT_EVENTUALLY_GE_WITH_TIMEOUT(
            this->failed_syncs.load(),
            1,
            std::chrono::seconds(5),
            std::chrono::milliseconds(10)
        );
    }
};

/// @brief an on_write hook that stalls each write until release.
struct StalledWrite {
    std::mutex mu;
    std::condition_variable cv;
    bool stalled = false;
    bool released = false;

    /// @returns the on_write hook of an outbox whose writes stall.
    std::function<void(const x::errors::Error &)> on_write() {
        return [this](const x::errors::Error &) {
            std::unique_lock lock(this->mu);
            this->stalled = true;
            this->cv.notify_all();
            this->cv.wait(lock, [this] { return this->released; });
        };
    }

    /// @brief waits for a write to stall.
    void wait() {
        std::unique_lock lock(this->mu);
        ASSERT_TRUE(this->cv.wait_for(lock, std::chrono::seconds(5), [this] {
            return this->stalled;
        }));
    }

    /// @brief lets each stalled and later write through.
    void release() {
        {
            std::lock_guard lock(this->mu);
            this->released = true;
        }
        this->cv.notify_all();
    }
};

/// @brief range transports that accept one create of full_range and one end.
struct AcceptedRange {
    std::shared_ptr<Creates> creates;
    std::shared_ptr<Dispatches> dispatches;

    AcceptedRange() {
        ::grpc::ranger::CreateResponse created;
        *created.add_ranges() = ASSERT_NIL_P(full_range().to_proto());
        this->creates = std::make_shared<Creates>(
            std::vector{created},
            std::vector{x::errors::NIL}
        );
        this->dispatches = std::make_shared<Dispatches>(
            std::vector<google::protobuf::Empty>(1),
            std::vector{x::errors::NIL}
        );
    }

    [[nodiscard]] synnax::ranger::Client client() const {
        return synnax::ranger::Client(nullptr, this->creates, this->dispatches);
    }
};

class OutboxTest : public ::testing::Test {
protected:
    std::filesystem::path dir;
    /// @brief the cluster of the outboxes that the fixture opens.
    x::uuid::UUID cluster;

    void SetUp() override {
        this->dir = std::filesystem::temp_directory_path() /
                    ("outbox_test_" + x::uuid::create().to_string());
    }

    void TearDown() override { std::filesystem::remove_all(this->dir); }

    [[nodiscard]] std::unique_ptr<Outbox> open_outbox(
        const std::shared_ptr<Transport> &transport,
        const std::uint64_t max_bytes = Config{}.max_bytes,
        const x::telem::TimeSpan retry = x::telem::MILLISECOND
    ) const {
        Config cfg{
            .dir = this->dir,
            .cluster = this->cluster,
            .statuses = synnax::status::Client(nullptr, nullptr, nullptr, transport),
            .max_bytes = max_bytes,
        };
        cfg.retry.base_interval = retry;
        cfg.retry.max_interval = retry;
        return ASSERT_NIL_P(Outbox::open(cfg));
    }

    /// @brief opens an outbox that passes the result of each segment sync through
    /// on_sync.
    [[nodiscard]] std::unique_ptr<Outbox> open_with(
        const std::shared_ptr<Transport> &transport,
        const x::telem::TimeSpan retry,
        std::function<x::errors::Error(const x::errors::Error &)> on_sync
    ) const {
        Config cfg{
            .dir = this->dir,
            .statuses = synnax::status::Client(nullptr, nullptr, nullptr, transport),
            .on_sync = std::move(on_sync),
        };
        cfg.retry.base_interval = retry;
        cfg.retry.max_interval = retry;
        return ASSERT_NIL_P(Outbox::open(cfg));
    }

    /// @brief opens an outbox whose first send finds the Core unreachable, and that
    /// waits an hour before it retries.
    [[nodiscard]] std::unique_ptr<Outbox>
    open_unreachable(const std::uint64_t max_bytes = Config{}.max_bytes) const {
        return this->open_outbox(
            transport_of({freighter::UNREACHABLE}),
            max_bytes,
            x::telem::HOUR
        );
    }

    /// @brief opens an outbox whose first send of any kind finds the Core
    /// unreachable, and that waits an hour before it retries.
    [[nodiscard]] std::unique_ptr<Outbox> open_blocked(Config cfg) const {
        cfg.dir = this->dir;
        cfg.statuses = statuses_of({freighter::UNREACHABLE});
        cfg.ranges = unreachable_ranges();
        cfg.retry.base_interval = x::telem::HOUR;
        cfg.retry.max_interval = x::telem::HOUR;
        return ASSERT_NIL_P(Outbox::open(cfg));
    }

    /// @brief expects an outbox that open_blocked opens with cfg to count an end it
    /// took while full toward max_ends_when_full after a reopen.
    void expect_ends_when_full_kept_after_reopen(const Config &cfg) const {
        synnax::ranger::Range first;
        first.key = x::uuid::create();
        synnax::ranger::Range second;
        second.key = x::uuid::create();
        {
            const auto outbox = this->open_blocked(cfg);
            ASSERT_NIL(outbox->create_range(first, nullptr));
            ASSERT_NIL(outbox->create_range(second, nullptr));
            fill(*outbox);
            ASSERT_NIL(outbox->end_range(first.key, x::telem::Timestamp(1), nullptr));
        }
        const auto outbox = this->open_blocked(cfg);
        ASSERT_OCCURRED_AS(
            outbox->end_range(second.key, x::telem::Timestamp(1), nullptr),
            FULL
        );
    }

    [[nodiscard]] std::filesystem::path segment() const {
        return this->dir / "0.calls";
    }

    /// @brief writes a segment that holds a header and one call record with the
    /// payload.
    void write_call(const std::string &payload) const {
        pb::Header header;
        header.set_cluster(std::string(x::uuid::UUID::size(), '\0'));
        this->write_records(
            {{.type = HEADER_TYPE, .payload = header.SerializeAsString()},
             {.type = CALL_TYPE, .payload = payload}}
        );
    }

    /// @brief writes a segment that holds records.
    void write_records(const std::vector<journal::Record> &records) const {
        std::filesystem::create_directories(this->dir);
        auto writer = ASSERT_NIL_P(
            journal::Writer::open({.path = this->segment(), .magic = SEGMENT_MAGIC})
        );
        for (const auto &record: records)
            ASSERT_NIL(writer->write(record));
        ASSERT_NIL(writer->close());
    }
};

/// @brief it should send queued calls in order and answer each with its result.
TEST_F(OutboxTest, SendsCallsInOrder) {
    const auto transport = transport_of({x::errors::NIL, x::errors::NIL});
    const auto outbox = this->open_outbox(transport);
    std::vector<std::string> keys;
    std::mutex mu;
    for (const auto *msg: {"first", "second"})
        ASSERT_NIL(outbox->set_status(
            set_of(msg),
            [&](const synnax::status::SetByKeyOrNameResult &res,
                const x::errors::Error &err) {
                ASSERT_NIL(err);
                std::lock_guard lock(mu);
                keys.push_back(res.key);
            }
        ));
    ASSERT_EVENTUALLY_EQ(outbox->size(), 0);
    ASSERT_EQ(messages_of(*transport), (std::vector<std::string>{"first", "second"}));
    ASSERT_EQ(transport->sent()[0].time(), 42);
    std::lock_guard lock(mu);
    ASSERT_EQ(keys, (std::vector<std::string>{"key", "key"}));
}

/// @brief it should give the error of on_resolved to the done callback of a set the
/// Core took.
TEST_F(OutboxTest, GivesResolveErrorToDone) {
    const auto save_err = x::errors::Error(BASE_ERROR, "disk full");
    Config cfg{
        .dir = this->dir,
        .statuses = statuses_of({x::errors::NIL}),
        .on_resolved = [save_err](const std::string &, const std::string &) {
            return save_err;
        },
    };
    const auto outbox = ASSERT_NIL_P(Outbox::open(cfg));
    std::mutex mu;
    x::errors::Error got;
    ASSERT_NIL(outbox->set_status(
        set_of("first"),
        [&](const synnax::status::SetByKeyOrNameResult &, const x::errors::Error &err) {
            std::lock_guard lock(mu);
            got = err;
        }
    ));
    ASSERT_EVENTUALLY_EQ(outbox->size(), 0);
    std::lock_guard lock(mu);
    ASSERT_OCCURRED_AS(got, BASE_ERROR);
}

/// @brief it should send the calls it held on disk after a reopen.
TEST_F(OutboxTest, SendsCallsAfterReopen) {
    {
        const auto outbox = this->open_unreachable();
        ASSERT_NIL(outbox->set_status(set_of("first"), nullptr));
        ASSERT_NIL(outbox->set_status(set_of("second"), nullptr));
    }
    const auto transport = transport_of({x::errors::NIL, x::errors::NIL});
    const auto outbox = this->open_outbox(transport);
    ASSERT_EVENTUALLY_EQ(outbox->size(), 0);
    ASSERT_EQ(messages_of(*transport), (std::vector<std::string>{"first", "second"}));
}

/// @brief it should send a set whose message is not valid UTF-8 after a reopen, with
/// U+FFFD in place of each invalid byte.
TEST_F(OutboxTest, SendsInvalidUTF8AfterReopen) {
    {
        const auto outbox = this->open_unreachable();
        ASSERT_NIL(outbox->set_status(set_of("Bad \xFF", "pump"), nullptr));
    }
    const auto transport = transport_of({x::errors::NIL});
    const auto outbox = this->open_outbox(transport);
    ASSERT_EVENTUALLY_EQ(outbox->size(), 0);
    ASSERT_EQ(messages_of(*transport), std::vector<std::string>{"Bad \xEF\xBF\xBD"});
}

/// @brief it should refuse a set whose key or variant is not valid UTF-8, and open
/// again with the calls it holds.
TEST_F(OutboxTest, RefusesSetWithInvalidUTF8Key) {
    {
        const auto outbox = this->open_unreachable();
        ASSERT_NIL(outbox->set_status(set_of("first"), nullptr));
        ASSERT_OCCURRED_AS(
            outbox->set_status(set_of("msg", "pump \xFF"), nullptr),
            x::errors::VALIDATION
        );
        auto req = set_of("msg");
        req.set_variant("info\xFF");
        ASSERT_OCCURRED_AS(outbox->set_status(req, nullptr), x::errors::VALIDATION);
    }
    const auto transport = transport_of({x::errors::NIL});
    const auto outbox = this->open_outbox(transport);
    ASSERT_EVENTUALLY_EQ(outbox->size(), 0);
    ASSERT_EQ(messages_of(*transport), std::vector<std::string>{"first"});
}

/// @brief it should refuse the create of a range whose name is not valid UTF-8, and
/// open again with the calls it holds.
TEST_F(OutboxTest, RefusesRangeWithInvalidUTF8Name) {
    {
        const auto outbox = this->open_blocked({});
        ASSERT_NIL(outbox->create_range(full_range(), nullptr));
        auto range = full_range();
        range.name = "run \xFF";
        ASSERT_OCCURRED_AS(outbox->create_range(range, nullptr), x::errors::VALIDATION);
    }
    const auto outbox = this->open_blocked({});
    EXPECT_EQ(outbox->size(), 1);
}

/// @brief it should keep a call whose send the stop of the Driver cancelled, and send
/// it after a reopen.
TEST_F(OutboxTest, SendsACancelledCallAfterReopen) {
    {
        const auto transport = transport_of({x::errors::CANCELLED});
        const auto outbox = this->open_outbox(
            transport,
            Config{}.max_bytes,
            x::telem::HOUR
        );
        ASSERT_NIL(outbox->set_status(set_of("first"), nullptr));
        ASSERT_EVENTUALLY_EQ(transport->sent().size(), 1);
    }
    const auto transport = transport_of({x::errors::NIL});
    const auto outbox = this->open_outbox(transport);
    ASSERT_EVENTUALLY_EQ(outbox->size(), 0);
    ASSERT_EQ(messages_of(*transport), (std::vector<std::string>{"first"}));
}

/// @brief it should not send a call again after a reopen once the Core took it.
TEST_F(OutboxTest, DoesNotResendSentCalls) {
    {
        const auto outbox = this->open_outbox(transport_of({x::errors::NIL}));
        ASSERT_NIL(outbox->set_status(set_of("first"), nullptr));
        ASSERT_EVENTUALLY_EQ(outbox->size(), 0);
    }
    const auto outbox = this->open_unreachable();
    ASSERT_EQ(outbox->size(), 0);
}

/// @brief it should send only the unsent calls of a partly sent segment after a reopen.
TEST_F(OutboxTest, SendsOnlyUnsentCallsAfterReopen) {
    {
        const auto outbox = this->open_outbox(
            transport_of({x::errors::NIL, freighter::UNREACHABLE}),
            Config{}.max_bytes,
            x::telem::HOUR
        );
        ASSERT_NIL(outbox->set_status(set_of("first"), nullptr));
        ASSERT_NIL(outbox->set_status(set_of("second"), nullptr));
        ASSERT_EVENTUALLY_EQ(outbox->size(), 1);
    }
    const auto transport = transport_of({x::errors::NIL});
    const auto outbox = this->open_outbox(transport);
    ASSERT_EVENTUALLY_EQ(outbox->size(), 0);
    ASSERT_EQ(messages_of(*transport), (std::vector<std::string>{"second"}));
}

/// @brief it should refuse to open when the saved offset is corrupt.
TEST_F(OutboxTest, RefusesCorruptOffset) {
    {
        const auto outbox = this->open_outbox(transport_of({x::errors::NIL}));
        ASSERT_NIL(outbox->set_status(set_of("first"), nullptr));
        ASSERT_EVENTUALLY_EQ(outbox->size(), 0);
    }
    auto offset = read_file(this->dir / "offset");
    offset[journal::HEADER_SIZE - 1] = static_cast<char>(
        ~offset[journal::HEADER_SIZE - 1]
    );
    {
        std::ofstream file(this->dir / "offset", std::ios::binary | std::ios::trunc);
        file.write(offset.data(), static_cast<std::streamsize>(offset.size()));
    }
    ASSERT_OCCURRED_AS_P(Outbox::open({.dir = this->dir}), journal::CORRUPT);
}

/// @brief it should send calls queued after a reopen that found every segment sent.
TEST_F(OutboxTest, SendsCallsQueuedAfterDrainedReopen) {
    {
        const auto outbox = this->open_outbox(transport_of({x::errors::NIL}));
        ASSERT_NIL(outbox->set_status(set_of("first"), nullptr));
        ASSERT_EVENTUALLY_EQ(outbox->size(), 0);
    }
    {
        const auto outbox = this->open_unreachable();
        ASSERT_NIL(outbox->set_status(set_of("second"), nullptr));
        ASSERT_NIL(outbox->set_status(set_of("third"), nullptr));
    }
    const auto transport = transport_of({x::errors::NIL, x::errors::NIL});
    const auto outbox = this->open_outbox(transport);
    ASSERT_EVENTUALLY_EQ(outbox->size(), 0);
    ASSERT_EQ(messages_of(*transport), (std::vector<std::string>{"second", "third"}));
}

/// @brief it should retry a call while the Core is unreachable.
TEST_F(OutboxTest, RetriesWhileUnreachable) {
    const auto transport = transport_of(
        {freighter::UNREACHABLE, freighter::UNREACHABLE, x::errors::NIL}
    );
    const auto outbox = this->open_outbox(transport);
    std::atomic<int> answers = 0;
    ASSERT_NIL(outbox->set_status(
        set_of("first"),
        [&](const synnax::status::SetByKeyOrNameResult &, const x::errors::Error &err) {
            ASSERT_NIL(err);
            ++answers;
        }
    ));
    ASSERT_EVENTUALLY_EQ(outbox->size(), 0);
    ASSERT_EQ(transport->sent().size(), 3);
    ASSERT_EQ(answers, 1);
    ASSERT_EQ(outbox->dropped(), 0);
}

/// @brief it should retry a call while the Core has no license.
TEST_F(OutboxTest, RetriesWhileUnlicensed) {
    const auto transport = transport_of(
        {synnax::errors::LICENSE_MISSING, x::errors::NIL}
    );
    const auto outbox = this->open_outbox(transport);
    ASSERT_NIL(outbox->set_status(set_of("first"), nullptr));
    ASSERT_EVENTUALLY_EQ(outbox->size(), 0);
    ASSERT_EQ(transport->sent().size(), 2);
    ASSERT_EQ(outbox->dropped(), 0);
}

/// @brief it should keep its calls while the Core refuses the login, and send them once
/// the login works.
TEST_F(OutboxTest, KeepsCallsWhileLoginRefused) {
    for (const auto &err:
         {synnax::auth::ERR_SESSION_REVOKED,
          synnax::auth::ERR_PASSWORD_CHANGED,
          synnax::auth::ERR_INVALID_CREDENTIALS}) {
        const auto transport = transport_of({err, x::errors::NIL});
        const auto outbox = this->open_outbox(transport);
        ASSERT_NIL(outbox->set_status(set_of("first"), nullptr));
        ASSERT_EVENTUALLY_EQ(outbox->size(), 0);
        ASSERT_EQ(
            messages_of(*transport),
            (std::vector<std::string>{"first", "first"})
        );
        ASSERT_EQ(outbox->dropped(), 0);
    }
}

/// @brief it should drop a call that the Core denies, as a retry cannot succeed.
TEST_F(OutboxTest, DropsDeniedCalls) {
    const auto transport = transport_of(
        {synnax::auth::ERR_ACCESS_DENIED, x::errors::NIL}
    );
    const auto outbox = this->open_outbox(transport);
    ASSERT_NIL(outbox->set_status(set_of("first"), nullptr));
    ASSERT_NIL(outbox->set_status(set_of("second"), nullptr));
    ASSERT_EVENTUALLY_EQ(outbox->size(), 0);
    ASSERT_EQ(messages_of(*transport), (std::vector<std::string>{"first", "second"}));
    ASSERT_EQ(outbox->dropped(), 1);
}

/// @brief it should drop and count a call that the Core rejects, and send the next.
TEST_F(OutboxTest, DropsRejectedCalls) {
    const auto transport = transport_of({x::errors::VALIDATION, x::errors::NIL});
    const auto outbox = this->open_outbox(transport);
    std::atomic<bool> rejected = false;
    ASSERT_NIL(outbox->set_status(
        set_of("first"),
        [&](const synnax::status::SetByKeyOrNameResult &, const x::errors::Error &err) {
            rejected = err.matches(x::errors::VALIDATION);
        }
    ));
    ASSERT_NIL(outbox->set_status(set_of("second"), nullptr));
    ASSERT_EVENTUALLY_EQ(outbox->size(), 0);
    ASSERT_EQ(messages_of(*transport), (std::vector<std::string>{"first", "second"}));
    ASSERT_TRUE(rejected);
    ASSERT_EQ(outbox->dropped(), 1);
}

/// @brief it should refuse and count calls when it is full.
TEST_F(OutboxTest, RefusesCallsWhenFull) {
    pb::Call call;
    auto *set = call.mutable_set_status();
    set->set_key_or_name(std::string(60, 'a'));
    set->set_message(std::string(60, 'a'));
    set->set_variant("info");
    set->set_time(42);
    const auto call_bytes = journal::RECORD_PREFIX_SIZE + call.ByteSizeLong();
    // Room for two calls, with or without the header of a new segment.
    const auto outbox = this->open_unreachable(
        2 * EMPTY_SEGMENT_SIZE + 2 * call_bytes + call_bytes / 2
    );
    ASSERT_NIL(outbox->set_status(set_of(std::string(60, 'a')), nullptr));
    ASSERT_NIL(outbox->set_status(set_of(std::string(60, 'b')), nullptr));
    const auto err = outbox->set_status(set_of(std::string(60, 'c')), nullptr);
    ASSERT_OCCURRED_AS(err, FULL);
    ASSERT_THAT(
        err.data(),
        ::testing::AllOf(
            ::testing::StartsWith("The Driver holds "),
            ::testing::EndsWith(
                " bytes of changes that the Core has not taken. Check the connection "
                "to the Core."
            )
        )
    );
    ASSERT_EQ(outbox->refused(), 1);
    ASSERT_EQ(outbox->size(), 2);
}
/// @brief it should take only the first end of a range it took a create of once full.
TEST_F(OutboxTest, TakesOneRangeEndWhenFull) {
    const auto outbox = this->open_blocked({.max_bytes = FULL_BYTES});
    synnax::ranger::Range queued;
    queued.key = x::uuid::create();
    ASSERT_NIL(outbox->create_range(queued, nullptr));
    fill(*outbox);
    synnax::ranger::Range refused;
    refused.key = x::uuid::create();
    ASSERT_OCCURRED_AS(outbox->create_range(refused, nullptr), FULL);
    const auto refused_before = outbox->refused();
    const auto size = outbox->size();
    ASSERT_NIL(outbox->end_range(queued.key, x::telem::Timestamp(1), nullptr));
    ASSERT_OCCURRED_AS(
        outbox->end_range(queued.key, x::telem::Timestamp(2), nullptr),
        FULL
    );
    ASSERT_OCCURRED_AS(
        outbox->end_range(refused.key, x::telem::Timestamp(1), nullptr),
        FULL
    );
    ASSERT_EQ(outbox->refused(), refused_before + 2);
    ASSERT_EQ(outbox->size(), size + 1);
}

/// @brief it should take the end of a range whose create it sent once full, for only
/// the last max_open_ranges ranges it took a create of.
TEST_F(OutboxTest, TakesEndOfSentCreateWhenFull) {
    synnax::ranger::Range first;
    first.key = x::uuid::create();
    synnax::ranger::Range second;
    second.key = x::uuid::create();
    std::vector<::grpc::ranger::CreateResponse> created(2);
    *created[0].add_ranges() = ASSERT_NIL_P(first.to_proto());
    *created[1].add_ranges() = ASSERT_NIL_P(second.to_proto());
    const auto creates = std::make_shared<Creates>(
        created,
        std::vector{x::errors::NIL, x::errors::NIL}
    );
    Config cfg{
        .dir = this->dir,
        .statuses = statuses_of({freighter::UNREACHABLE}),
        .ranges = synnax::ranger::Client(nullptr, creates, nullptr),
        .max_bytes = FULL_BYTES,
        .max_open_ranges = 1,
    };
    cfg.retry.base_interval = x::telem::HOUR;
    cfg.retry.max_interval = x::telem::HOUR;
    const auto outbox = ASSERT_NIL_P(Outbox::open(cfg));
    for (const auto &range: {first, second}) {
        ASSERT_NIL(outbox->create_range(range, nullptr));
        ASSERT_EVENTUALLY_EQ(outbox->size(), 0);
    }
    ASSERT_EQ(outbox->dropped(), 0);
    fill(*outbox);
    ASSERT_NIL(outbox->end_range(second.key, x::telem::Timestamp(1), nullptr));
    ASSERT_OCCURRED_AS(
        outbox->end_range(first.key, x::telem::Timestamp(1), nullptr),
        FULL
    );
}

/// @brief it should count the ends it took while full toward max_ends_when_full
/// after a reopen.
TEST_F(OutboxTest, KeepsEndsWhenFullAfterReopen) {
    this->expect_ends_when_full_kept_after_reopen(
        {.max_bytes = FULL_BYTES, .max_ends_when_full = 1}
    );
}

/// @brief it should count the ends it took while full of calls toward
/// max_ends_when_full after a reopen.
TEST_F(OutboxTest, KeepsEndsWhenFullOfCallsAfterReopen) {
    this->expect_ends_when_full_kept_after_reopen(
        {.max_calls = 4, .max_ends_when_full = 1}
    );
}

/// @brief it should refuse a range create with a message that says what to do when
/// range calls alone fill its files.
TEST_F(OutboxTest, RefusesCreateWhenRangeCallsFill) {
    const auto outbox = this->open_blocked({.max_bytes = FULL_BYTES});
    x::errors::Error err;
    for (int i = 0; i < 1000 && !err; i++) {
        synnax::ranger::Range range;
        range.key = x::uuid::create();
        range.name = "range";
        err = outbox->create_range(range, nullptr);
    }
    ASSERT_OCCURRED_AS(err, FULL);
    EXPECT_EQ(
        err.data(),
        "The Driver holds " + std::to_string(FULL_BYTES) +
            " bytes of changes that the Core has not taken. Check the connection to "
            "the Core."
    );
    EXPECT_EQ(outbox->refused(), 1);
}

/// @brief it should keep every range call when it compacts its files to the newest
/// set of each status, and send them all after a reopen.
TEST_F(OutboxTest, CompactsAndKeepsRangeCalls) {
    constexpr int ranges = 10;
    std::vector<synnax::ranger::Range> created;
    {
        const auto outbox = this->open_blocked({.max_bytes = 4096});
        for (int i = 0; i < 300; i++) {
            if (i % 30 == 0) {
                synnax::ranger::Range range;
                range.key = x::uuid::create();
                range.name = "range";
                ASSERT_EVENTUALLY_NIL_WITH_TIMEOUT(
                    outbox->create_range(range, nullptr),
                    std::chrono::seconds(30),
                    std::chrono::milliseconds(5)
                );
                created.push_back(range);
            }
            ASSERT_EVENTUALLY_NIL_WITH_TIMEOUT(
                outbox->set_status(set_of(std::to_string(i), "a"), nullptr),
                std::chrono::seconds(30),
                std::chrono::milliseconds(5)
            );
        }
    }
    ASSERT_EQ(created.size(), ranges);
    std::vector<::grpc::ranger::CreateResponse> responses(ranges);
    for (int i = 0; i < ranges; i++)
        *responses[i].add_ranges() = ASSERT_NIL_P(created[i].to_proto());
    const auto creates = std::make_shared<Creates>(
        responses,
        std::vector<x::errors::Error>(ranges, x::errors::NIL)
    );
    const auto transport = transport_of(
        std::vector<x::errors::Error>(ranges + 1, x::errors::NIL)
    );
    Config cfg{
        .dir = this->dir,
        .statuses = synnax::status::Client(nullptr, nullptr, nullptr, transport),
        .ranges = synnax::ranger::Client(nullptr, creates, nullptr),
    };
    const auto outbox = ASSERT_NIL_P(Outbox::open(cfg));
    ASSERT_EVENTUALLY_EQ(outbox->size(), 0);
    ASSERT_EQ(outbox->dropped(), 0);
    ASSERT_EQ(creates->requests.size(), ranges);
    for (int i = 0; i < ranges; i++)
        EXPECT_EQ(creates->requests[i].ranges(0).key(), created[i].key.to_string());
    EXPECT_EQ(messages_of(*transport).back(), "299");
}

/// @brief it should give each range call the deadline of the config.
TEST_F(OutboxTest, SendsRangeCallsWithDeadline) {
    const AcceptedRange range;
    const auto &creates = range.creates;
    const auto &dispatches = range.dispatches;
    Config cfg{
        .dir = this->dir,
        .ranges = range.client(),
    };
    const auto outbox = ASSERT_NIL_P(Outbox::open(cfg));
    const auto start = std::chrono::system_clock::now();
    ASSERT_NIL(outbox->create_range(full_range(), nullptr));
    ASSERT_NIL(outbox->end_range(full_range().key, x::telem::Timestamp(30), nullptr));
    ASSERT_EVENTUALLY_EQ(outbox->size(), 0);
    const auto deadline = start + Config{}.send_timeout.chrono();
    ASSERT_TRUE(creates->deadlines.at(0).has_value());
    EXPECT_GE(creates->deadlines[0].value(), deadline);
    ASSERT_TRUE(dispatches->deadlines.at(0).has_value());
    EXPECT_GE(dispatches->deadlines[0].value(), deadline);
}

/// @brief it should run a posted function on the send thread.
TEST_F(OutboxTest, RunsPostedFunctions) {
    const auto outbox = this->open_outbox(transport_of({}));
    std::atomic<bool> ran = false;
    outbox->post([&] { ran = true; });
    ASSERT_EVENTUALLY_TRUE(ran.load());
}

/// @brief it should send a create again when the Core rejects it and then cannot be
/// reached to retrieve its key.
TEST_F(OutboxTest, RetriesCreateWhileRetrieveUnreachable) {
    synnax::ranger::Range range;
    range.key = x::uuid::create();
    range.name = "range";
    const auto pb = ASSERT_NIL_P(range.to_proto());
    const auto creates = std::make_shared<freighter::testutil::UnaryClient<
        ::grpc::ranger::CreateRequest,
        ::grpc::ranger::CreateResponse>>(
        std::vector<::grpc::ranger::CreateResponse>(2),
        std::vector{x::errors::VALIDATION, x::errors::VALIDATION}
    );
    ::api::ranger::pb::RetrieveResponse found;
    *found.add_ranges() = pb;
    const auto retrieves = std::make_shared<freighter::testutil::UnaryClient<
        ::grpc::ranger::RetrieveRequest,
        ::api::ranger::pb::RetrieveResponse>>(
        std::vector{::api::ranger::pb::RetrieveResponse(), found},
        std::vector{freighter::UNREACHABLE, x::errors::NIL}
    );
    Config cfg{
        .dir = this->dir,
        .ranges = synnax::ranger::Client(retrieves, creates, nullptr),
    };
    cfg.retry.base_interval = x::telem::MILLISECOND;
    cfg.retry.max_interval = x::telem::MILLISECOND;
    const auto outbox = ASSERT_NIL_P(Outbox::open(cfg));
    std::atomic<bool> done = false;
    ASSERT_NIL(outbox->create_range(range, [&](const x::errors::Error &err) {
        EXPECT_NIL(err);
        done = true;
    }));
    ASSERT_EVENTUALLY_TRUE(done.load());
    ASSERT_EQ(creates->requests.size(), 2);
    ASSERT_EQ(retrieves->requests.size(), 2);
    ASSERT_EQ(outbox->dropped(), 0);
}

/// @brief it should keep range calls across a reopen.
TEST_F(OutboxTest, KeepsRangeCallsAfterReopen) {
    {
        const auto outbox = this->open_unreachable();
        ASSERT_NIL(outbox->set_status(set_of("first"), nullptr));
        synnax::ranger::Range range;
        range.key = x::uuid::create();
        ASSERT_NIL(outbox->create_range(range, nullptr));
        ASSERT_NIL(outbox->end_range(range.key, x::telem::Timestamp(1), nullptr));
    }
    const auto outbox = this->open_unreachable();
    ASSERT_EQ(outbox->size(), 3);
}

/// @brief it should send every field of a range create, and a range end.
TEST_F(OutboxTest, SendsRangeCalls) {
    const AcceptedRange range;
    const auto &creates = range.creates;
    const auto &dispatches = range.dispatches;
    Config cfg{
        .dir = this->dir,
        .ranges = range.client(),
    };
    const auto outbox = ASSERT_NIL_P(Outbox::open(cfg));
    std::atomic<int> done = 0;
    const auto count = [&](const x::errors::Error &err) {
        EXPECT_NIL(err);
        ++done;
    };
    ASSERT_NIL(outbox->create_range(full_range(), count));
    ASSERT_NIL(outbox->end_range(full_range().key, x::telem::Timestamp(30), count));
    ASSERT_EVENTUALLY_EQ(done.load(), 2);
    ASSERT_EQ(creates->requests.size(), 1);
    expect_full_range(creates->requests[0].ranges(0));
    ASSERT_EQ(dispatches->requests.size(), 1);
    ASSERT_EQ(dispatches->requests[0].key(), full_range().key.to_string());
}

/// @brief it should send the named color of a range create.
TEST_F(OutboxTest, SendsNamedRangeColor) {
    auto range = full_range();
    const synnax::color::NamedRef named{.key = x::uuid::create()};
    range.color = named;
    ::grpc::ranger::CreateResponse created;
    *created.add_ranges() = ASSERT_NIL_P(range.to_proto());
    const auto creates = std::make_shared<Creates>(
        std::vector{created},
        std::vector{x::errors::NIL}
    );
    Config cfg{
        .dir = this->dir,
        .ranges = synnax::ranger::Client(nullptr, creates, nullptr),
    };
    const auto outbox = ASSERT_NIL_P(Outbox::open(cfg));
    std::atomic<int> done = 0;
    ASSERT_NIL(outbox->create_range(range, [&](const x::errors::Error &err) {
        EXPECT_NIL(err);
        ++done;
    }));
    ASSERT_EVENTUALLY_EQ(done.load(), 1);
    ASSERT_EQ(creates->requests.size(), 1);
    const auto sent = ASSERT_NIL_P(
        synnax::ranger::Range::from_proto(creates->requests[0].ranges(0))
    );
    ASSERT_TRUE(sent.color.has_value());
    const auto *got = std::get_if<synnax::color::NamedRef>(&sent.color.value());
    ASSERT_NE(got, nullptr);
    EXPECT_EQ(got->key, named.key);
}

/// @brief it should drop a create that the Core rejects when no range has its key.
TEST_F(OutboxTest, DropsRejectedCreate) {
    const auto creates = std::make_shared<Creates>(
        std::vector<::grpc::ranger::CreateResponse>(1),
        std::vector{x::errors::VALIDATION}
    );
    const auto retrieves = std::make_shared<Retrieves>(
        std::vector<::api::ranger::pb::RetrieveResponse>(1),
        std::vector{x::errors::NIL}
    );
    Config cfg{
        .dir = this->dir,
        .ranges = synnax::ranger::Client(retrieves, creates, nullptr),
    };
    const auto outbox = ASSERT_NIL_P(Outbox::open(cfg));
    std::atomic<bool> done = false;
    ASSERT_NIL(outbox->create_range(full_range(), [&](const x::errors::Error &err) {
        EXPECT_TRUE(err.matches(x::errors::VALIDATION));
        done = true;
    }));
    ASSERT_EVENTUALLY_TRUE(done.load());
    ASSERT_EVENTUALLY_EQ(outbox->size(), 0);
    ASSERT_EQ(outbox->dropped(), 1);
}

/// @brief it should keep the calls before a call that a crash cut off, and count the
/// bytes it lost.
TEST_F(OutboxTest, KeepsCallsBeforeCutOffTail) {
    {
        const auto outbox = this->open_unreachable();
        for (const auto *msg: {"first", "second"})
            ASSERT_NIL(outbox->set_status(set_of(msg), nullptr));
    }
    const auto size = std::filesystem::file_size(this->segment());
    std::filesystem::resize_file(this->segment(), size - 3);
    const auto outbox = this->open_unreachable();
    ASSERT_EQ(outbox->size(), 1);
    ASSERT_EQ(outbox->cut(), 32);
    ASSERT_NIL(outbox->set_status(set_of("third"), nullptr));
    ASSERT_EQ(outbox->size(), 2);
}

/// @brief it should cut lost bytes from their segment, so a later open does not count
/// them again.
TEST_F(OutboxTest, CountsCutBytesOnce) {
    {
        const auto outbox = this->open_unreachable();
        for (const auto *msg: {"first", "second"})
            ASSERT_NIL(outbox->set_status(set_of(msg), nullptr));
    }
    const auto size = std::filesystem::file_size(this->segment());
    std::filesystem::resize_file(this->segment(), size - 3);
    std::uint64_t cut = 0;
    {
        const auto outbox = this->open_unreachable();
        cut = outbox->cut();
        ASSERT_EQ(cut, 32);
    }
    ASSERT_EQ(std::filesystem::file_size(this->segment()), size - 3 - cut);
    const auto outbox = this->open_unreachable();
    ASSERT_EQ(outbox->size(), 1);
    ASSERT_EQ(outbox->cut(), 0);
}

/// @brief it should cut and count a tail that a power loss left zero-filled.
TEST_F(OutboxTest, IgnoresZeroFilledTail) {
    {
        const auto outbox = this->open_unreachable();
        ASSERT_NIL(outbox->set_status(set_of("first"), nullptr));
    }
    {
        std::ofstream file(this->segment(), std::ios::binary | std::ios::app);
        const std::string zeros(64, '\0');
        file.write(zeros.data(), static_cast<std::streamsize>(zeros.size()));
    }
    const auto outbox = this->open_unreachable();
    ASSERT_EQ(outbox->size(), 1);
    ASSERT_EQ(outbox->cut(), 64);
}

/// @brief it should count a segment that a crash cut off in its file start as cut.
TEST_F(OutboxTest, CutsSegmentWithCutOffFileStart) {
    std::filesystem::create_directories(this->dir);
    std::ofstream(this->segment(), std::ios::binary).write(SEGMENT_MAGIC.data(), 5);
    const auto outbox = this->open_unreachable();
    ASSERT_EQ(outbox->size(), 0);
    ASSERT_EQ(outbox->cut(), 5);
    ASSERT_FALSE(std::filesystem::exists(this->segment()));
}

/// @brief it should refuse to open a segment from a newer format version.
TEST_F(OutboxTest, RefusesUnknownVersion) {
    std::filesystem::create_directories(this->dir);
    {
        std::string header(SEGMENT_MAGIC.data(), SEGMENT_MAGIC.size());
        header += std::string("\x02\x00", 2);
        header += std::string(journal::HEADER_SIZE - 14, '\0');
        const auto crc = static_cast<std::uint32_t>(absl::ComputeCrc32c(header));
        for (int i = 0; i < 4; i++)
            header.push_back(static_cast<char>(crc >> (8 * i)));
        std::ofstream(this->segment(), std::ios::binary) << header;
    }
    ASSERT_OCCURRED_AS_P(Outbox::open({.dir = this->dir}), journal::UNKNOWN_VERSION);
}

/// @brief it should refuse to open, and keep, a call that passes its checksum but does
/// not decode.
TEST_F(OutboxTest, RefusesUndecodableCall) {
    this->write_call(
        std::string(
            "\x0a\x05"
            "ab",
            4
        )
    );
    const auto size = std::filesystem::file_size(this->segment());
    ASSERT_OCCURRED_AS_P(Outbox::open({.dir = this->dir}), CORRUPT);
    ASSERT_EQ(std::filesystem::file_size(this->segment()), size);
}

/// @brief it should refuse to open, and keep, a range call whose key is not a UUID, so
/// the send thread never retries it forever.
TEST_F(OutboxTest, RefusesRangeCallWithInvalidKey) {
    pb::Call call;
    call.mutable_end_range()->set_key("not-a-key");
    this->write_call(call.SerializeAsString());
    const auto size = std::filesystem::file_size(this->segment());
    ASSERT_OCCURRED_AS_P(Outbox::open({.dir = this->dir}), CORRUPT);
    ASSERT_EQ(std::filesystem::file_size(this->segment()), size);
}

/// @brief it should refuse to open, and keep, a call of a kind it does not know.
TEST_F(OutboxTest, RefusesUnknownCallKind) {
    this->write_call(std::string("\x4a\x00", 2));
    const auto size = std::filesystem::file_size(this->segment());
    ASSERT_OCCURRED_AS_P(Outbox::open({.dir = this->dir}), UNKNOWN_VERSION);
    ASSERT_EQ(std::filesystem::file_size(this->segment()), size);
}

/// @brief it should refuse to open, and keep, calls whose cluster is not known.
TEST_F(OutboxTest, RefusesCallWithNoCluster) {
    this->write_records(
        {{.type = CALL_TYPE, .payload = pb::Call().SerializeAsString()}}
    );
    const auto size = std::filesystem::file_size(this->segment());
    const auto err = Outbox::open({.dir = this->dir}).second;
    ASSERT_OCCURRED_AS(err, CORRUPT);
    EXPECT_EQ(err.data(), "the file " + this->segment().string() + " has no cluster");
    ASSERT_EQ(std::filesystem::file_size(this->segment()), size);
}

/// @brief it should open when the Core took every call whose cluster is not known.
TEST_F(OutboxTest, OpensSentSegmentWithNoCluster) {
    this->write_records({{.type = CALL_TYPE, .payload = "sent"}});
    const auto size = std::filesystem::file_size(this->segment());
    ASSERT_NIL(
        ASSERT_NIL_P(journal::OffsetFile::open(this->dir / "offset", OFFSET_MAGIC))
            ->commit({.segment = 0, .pos = size})
    );
    const auto outbox = ASSERT_NIL_P(Outbox::open({.dir = this->dir}));
    ASSERT_EQ(outbox->size(), 0);
    ASSERT_EQ(outbox->deleted(), 0);
}

/// @brief it should refuse to open, and keep, a segment whose header has no valid
/// cluster.
TEST_F(OutboxTest, RefusesDamagedHeader) {
    pb::Header header;
    header.set_cluster("short");
    this->write_records({{.type = HEADER_TYPE, .payload = header.SerializeAsString()}});
    const auto size = std::filesystem::file_size(this->segment());
    ASSERT_OCCURRED_AS_P(Outbox::open({.dir = this->dir}), CORRUPT);
    ASSERT_EQ(std::filesystem::file_size(this->segment()), size);
}

/// @brief it should refuse to open, and keep, a segment with a record type it does not
/// know.
TEST_F(OutboxTest, RefusesUnknownRecordType) {
    this->write_records({{.type = 3, .payload = "new"}});
    const auto size = std::filesystem::file_size(this->segment());
    ASSERT_OCCURRED_AS_P(Outbox::open({.dir = this->dir}), journal::UNKNOWN_TYPE);
    ASSERT_EQ(std::filesystem::file_size(this->segment()), size);
}

/// @brief it should delete and count the calls of another cluster, and send only its
/// own.
TEST_F(OutboxTest, DeletesCallsOfAnotherCluster) {
    this->cluster = x::uuid::create();
    {
        const auto outbox = this->open_unreachable();
        ASSERT_NIL(outbox->set_status(set_of("first"), nullptr));
        ASSERT_NIL(outbox->set_status(set_of("second"), nullptr));
    }
    this->cluster = x::uuid::create();
    {
        const auto transport = transport_of({x::errors::NIL});
        const auto outbox = this->open_outbox(transport);
        ASSERT_EQ(outbox->deleted(), 2);
        ASSERT_EQ(outbox->size(), 0);
        ASSERT_FALSE(std::filesystem::exists(this->segment()));
        ASSERT_NIL(outbox->set_status(set_of("third"), nullptr));
        ASSERT_EVENTUALLY_EQ(outbox->size(), 0);
        ASSERT_EQ(messages_of(*transport), (std::vector<std::string>{"third"}));
    }
    const auto outbox = this->open_unreachable();
    ASSERT_EQ(outbox->deleted(), 0);
    ASSERT_EQ(outbox->size(), 0);
}

/// @brief it should not count a call that the other cluster took.
TEST_F(OutboxTest, CountsOnlyUnsentCallsOfAnotherCluster) {
    this->cluster = x::uuid::create();
    {
        const auto outbox = this->open_outbox(
            transport_of({x::errors::NIL, freighter::UNREACHABLE}),
            Config{}.max_bytes,
            x::telem::HOUR
        );
        ASSERT_NIL(outbox->set_status(set_of("first"), nullptr));
        ASSERT_NIL(outbox->set_status(set_of("second"), nullptr));
        ASSERT_EVENTUALLY_EQ(outbox->size(), 1);
    }
    this->cluster = x::uuid::create();
    ASSERT_EQ(this->open_unreachable()->deleted(), 1);
}

/// @brief it should count the sets of one status of another cluster once, over all of
/// its segments, and each range call.
TEST_F(OutboxTest, CountsOneSetPerStatusOfAnotherCluster) {
    const Config cfg{.cluster = x::uuid::create()};
    const auto range = full_range();
    // Each open starts a new segment.
    {
        const auto outbox = this->open_blocked(cfg);
        for (const auto *message: {"1", "2"})
            ASSERT_NIL(outbox->set_status(set_of(message, "a"), nullptr));
        ASSERT_NIL(outbox->create_range(range, nullptr));
    }
    const auto first = read_file(this->segment());
    {
        const auto outbox = this->open_blocked(cfg);
        ASSERT_NIL(outbox->set_status(set_of("3", "a"), nullptr));
        ASSERT_NIL(outbox->set_status(set_of("4", "b"), nullptr));
        ASSERT_NIL(outbox->end_range(range.key, x::telem::Timestamp(30), nullptr));
    }
    ASSERT_EQ(read_file(this->segment()), first);
    ASSERT_EQ(this->open_unreachable()->deleted(), 4);
}

/// @brief it should delete and count a call of another cluster that does not decode.
TEST_F(OutboxTest, CountsDamagedCallOfAnotherCluster) {
    this->write_call("not a call");
    this->cluster = x::uuid::create();
    ASSERT_EQ(this->open_unreachable()->deleted(), 1);
}

/// @brief it should keep its own calls next to a segment of another cluster that an
/// earlier open failed to remove.
TEST_F(OutboxTest, KeepsOwnCallsNextToAnotherCluster) {
    this->cluster = x::uuid::create();
    {
        const auto outbox = this->open_unreachable();
        ASSERT_NIL(outbox->set_status(set_of("other"), nullptr));
    }
    const auto left = read_file(this->segment());
    this->cluster = x::uuid::create();
    {
        const auto outbox = this->open_unreachable();
        ASSERT_NIL(outbox->set_status(set_of("own"), nullptr));
    }
    std::ofstream(this->segment(), std::ios::binary)
        .write(left.data(), static_cast<std::streamsize>(left.size()));
    const auto transport = transport_of({x::errors::NIL});
    const auto outbox = this->open_outbox(transport);
    ASSERT_EQ(outbox->deleted(), 1);
    ASSERT_EVENTUALLY_EQ(outbox->size(), 0);
    ASSERT_EQ(messages_of(*transport), (std::vector<std::string>{"own"}));
}

/// @brief it should keep a call while the check of the cluster fails, also with an
/// error that a send does not retry, and send it once the check passes.
TEST_F(OutboxTest, HoldsCallsUntilClusterCheckPasses) {
    const auto transport = transport_of({x::errors::NIL});
    std::atomic<int> checks = 0;
    std::atomic<std::size_t> sent_early = 0;
    Config cfg{
        .dir = this->dir,
        .check_cluster = [&]() -> x::errors::Error {
            sent_early += transport->sent().size();
            return ++checks < 3 ? x::errors::VALIDATION : x::errors::NIL;
        },
        .statuses = synnax::status::Client(nullptr, nullptr, nullptr, transport),
    };
    cfg.retry.base_interval = x::telem::MILLISECOND;
    cfg.retry.max_interval = x::telem::MILLISECOND;
    const auto outbox = ASSERT_NIL_P(Outbox::open(cfg));
    ASSERT_NIL(outbox->set_status(set_of("first"), nullptr));
    ASSERT_EVENTUALLY_EQ(outbox->size(), 0);
    ASSERT_EQ(checks, 3);
    ASSERT_EQ(sent_early, 0);
    ASSERT_EQ(outbox->dropped(), 0);
    ASSERT_EQ(messages_of(*transport), (std::vector<std::string>{"first"}));
}

/// @brief it should remove the temporary files that a crash left, and keep the rest.
TEST_F(OutboxTest, RemovesStaleTemporaryFiles) {
    {
        const auto outbox = this->open_unreachable();
        ASSERT_NIL(outbox->set_status(set_of("first"), nullptr));
    }
    for (const auto *name: {"0.calls.tmp.12", "offset.tmp.34"})
        std::ofstream(this->dir / name) << "partial";
    const auto outbox = this->open_unreachable();
    ASSERT_EQ(outbox->size(), 1);
    ASSERT_FALSE(std::filesystem::exists(this->dir / "0.calls.tmp.12"));
    ASSERT_FALSE(std::filesystem::exists(this->dir / "offset.tmp.34"));
    ASSERT_TRUE(std::filesystem::exists(this->segment()));
}

/// @brief it should refuse to open a directory that another outbox has open.
TEST_F(OutboxTest, RefusesLockedDirectory) {
    const auto outbox = this->open_unreachable();
    ASSERT_OCCURRED_AS_P(Outbox::open({.dir = this->dir}), x::fs::LOCKED);
}

/// @brief it should send the calls of a v1 segment.
TEST_F(OutboxTest, SendsV1Segment) {
    std::filesystem::create_directories(this->dir);
    std::filesystem::copy_file(TESTDATA / "v1_segment.bin", this->segment());
    this->cluster = V1_CLUSTER;
    const auto transport = transport_of({x::errors::NIL, x::errors::NIL});
    const auto outbox = this->open_outbox(transport);
    ASSERT_EVENTUALLY_EQ(outbox->size(), 0);
    ASSERT_EQ(messages_of(*transport), (std::vector<std::string>{"first", "second"}));
    ASSERT_EQ(outbox->cut(), 0);
    for (const auto &req: transport->sent()) {
        EXPECT_EQ(req.key_or_name(), req.message());
        EXPECT_EQ(req.variant(), "info");
        EXPECT_EQ(req.time(), 42);
    }
}

/// @brief it should send only the calls after a v1 offset.
TEST_F(OutboxTest, SendsV1SegmentFromV1Offset) {
    std::filesystem::create_directories(this->dir);
    std::filesystem::copy_file(TESTDATA / "v1_segment.bin", this->segment());
    std::filesystem::copy_file(TESTDATA / "v1_offset.bin", this->dir / "offset");
    this->cluster = V1_CLUSTER;
    const auto transport = transport_of({x::errors::NIL});
    const auto outbox = this->open_outbox(transport);
    ASSERT_EVENTUALLY_EQ(outbox->size(), 0);
    ASSERT_EQ(messages_of(*transport), (std::vector<std::string>{"second"}));
}

/// @brief it should write the v1 segment format.
TEST_F(OutboxTest, WritesV1Segment) {
    this->cluster = V1_CLUSTER;
    {
        const auto outbox = this->open_unreachable();
        ASSERT_NIL(outbox->set_status(set_of("first"), nullptr));
        ASSERT_NIL(outbox->set_status(set_of("second"), nullptr));
    }
    // Each file has its own salt, so only the bytes before it match the fixture.
    const auto written = read_file(this->segment());
    const auto fixture = read_file(TESTDATA / "v1_segment.bin");
    ASSERT_EQ(written.size(), fixture.size());
    ASSERT_EQ(written.substr(0, 12), fixture.substr(0, 12));
    ASSERT_EQ(written.substr(16, 12), fixture.substr(16, 12));
    ASSERT_EQ(header_of(written), header_of(fixture));
    ASSERT_EQ(payloads_of(this->segment()), payloads_of(TESTDATA / "v1_segment.bin"));
}

/// @brief it should send the v1 range calls, which every later Driver must read.
TEST_F(OutboxTest, SendsV1RangeSegment) {
    std::filesystem::create_directories(this->dir);
    std::filesystem::copy_file(TESTDATA / "v1_range_segment.bin", this->segment());
    const AcceptedRange range;
    const auto &creates = range.creates;
    const auto &dispatches = range.dispatches;
    Config cfg{
        .dir = this->dir,
        .cluster = V1_CLUSTER,
        .ranges = range.client(),
    };
    const auto outbox = ASSERT_NIL_P(Outbox::open(cfg));
    ASSERT_EVENTUALLY_EQ(outbox->size(), 0);
    ASSERT_EQ(outbox->dropped(), 0);
    ASSERT_EQ(creates->requests.size(), 1);
    expect_full_range(creates->requests[0].ranges(0));
    ASSERT_EQ(dispatches->requests.size(), 1);
    ASSERT_EQ(dispatches->requests[0].key(), full_range().key.to_string());
}

/// @brief it should write the v1 format of range calls.
TEST_F(OutboxTest, WritesV1RangeSegment) {
    {
        const auto creates = std::make_shared<Creates>(
            std::vector<::grpc::ranger::CreateResponse>(1),
            std::vector{freighter::UNREACHABLE}
        );
        Config cfg{
            .dir = this->dir,
            .cluster = V1_CLUSTER,
            .ranges = synnax::ranger::Client(nullptr, creates, nullptr),
        };
        cfg.retry.base_interval = x::telem::HOUR;
        cfg.retry.max_interval = x::telem::HOUR;
        const auto outbox = ASSERT_NIL_P(Outbox::open(cfg));
        ASSERT_NIL(outbox->create_range(full_range(), nullptr));
        ASSERT_NIL(
            outbox->end_range(full_range().key, x::telem::Timestamp(30), nullptr)
        );
    }
    // Each file has its own salt, so only the bytes before it match the fixture.
    const auto written = read_file(this->segment());
    const auto fixture = read_file(TESTDATA / "v1_range_segment.bin");
    ASSERT_EQ(written.size(), fixture.size());
    ASSERT_EQ(written.substr(0, 12), fixture.substr(0, 12));
    ASSERT_EQ(header_of(written), header_of(fixture));
    ASSERT_EQ(
        payloads_of(this->segment()),
        payloads_of(TESTDATA / "v1_range_segment.bin")
    );
}

/// @brief it should remove each segment once the Core took all of its calls.
TEST_F(OutboxTest, RemovesSentSegments) {
    constexpr std::size_t count = 1001;
    const auto transport = transport_of(
        std::vector<x::errors::Error>(count, x::errors::NIL)
    );
    const auto outbox = this->open_outbox(transport);
    for (std::size_t i = 0; i < count; i++)
        ASSERT_NIL(outbox->set_status(set_of(std::to_string(i)), nullptr));
    ASSERT_EVENTUALLY_EQ_WITH_TIMEOUT(
        outbox->size(),
        0,
        std::chrono::seconds(10),
        std::chrono::milliseconds(5)
    );
    // Windows denies a stat of a file that waits for its last handle to close. The sync
    // thread removes the segment only after it saves the send position.
    std::error_code ec;
    ASSERT_EVENTUALLY_FALSE_WITH_TIMEOUT(
        std::filesystem::exists(this->segment(), ec),
        std::chrono::seconds(10),
        std::chrono::milliseconds(5)
    );
    ASSERT_TRUE(std::filesystem::exists(this->dir / "1.calls"));
}

/// @brief it should hold a call whose write succeeded before a failed sync, keep the
/// next call that the failed segment cannot take in memory only, and write later calls
/// to a new segment.
TEST_F(OutboxTest, MovesToNewSegmentAfterFailedSync) {
    FailingDisk disk;
    std::atomic<int> failed_writes = 0;
    {
        Config cfg{
            .dir = this->dir,
            .statuses = statuses_of({freighter::UNREACHABLE}),
            .on_sync = disk.on_sync(),
            .on_write = [&](const x::errors::Error &err) {
                if (err) ++failed_writes;
            },
        };
        cfg.retry.base_interval = x::telem::HOUR;
        cfg.retry.max_interval = x::telem::HOUR;
        const auto outbox = ASSERT_NIL_P(Outbox::open(cfg));
        disk.failing = true;
        ASSERT_NIL(outbox->set_status(set_of("first"), nullptr));
        ASSERT_NO_FATAL_FAILURE(disk.wait_for_failed_sync());
        ASSERT_NIL(outbox->set_status(set_of("second"), nullptr));
        ASSERT_EVENTUALLY_EQ(failed_writes.load(), 1);
        ASSERT_NIL(outbox->set_status(set_of("third"), nullptr));
        ASSERT_EQ(outbox->size(), 3);
        disk.failing = false;
    }
    const auto transport = transport_of({x::errors::NIL, x::errors::NIL});
    const auto outbox = this->open_outbox(transport);
    ASSERT_EVENTUALLY_EQ(outbox->size(), 0);
    ASSERT_EQ(messages_of(*transport), (std::vector<std::string>{"first", "third"}));
}

/// @brief it should send a call whose write failed from memory, and open again after
/// the failed segment is sent.
TEST_F(OutboxTest, SendsCallWhoseWriteFailed) {
    FailingDisk disk;
    std::atomic<int> failed_writes = 0;
    {
        const auto transport = transport_of(
            std::vector<x::errors::Error>(3, x::errors::NIL)
        );
        Config cfg{
            .dir = this->dir,
            .statuses = synnax::status::Client(nullptr, nullptr, nullptr, transport),
            .on_sync = disk.on_sync(),
            .on_write = [&](const x::errors::Error &err) {
                if (err) ++failed_writes;
            },
        };
        const auto outbox = ASSERT_NIL_P(Outbox::open(cfg));
        disk.failing = true;
        ASSERT_NIL(outbox->set_status(set_of("first"), nullptr));
        ASSERT_NO_FATAL_FAILURE(disk.wait_for_failed_sync());
        ASSERT_NIL(outbox->set_status(set_of("second"), nullptr));
        ASSERT_EVENTUALLY_EQ(failed_writes.load(), 1);
        ASSERT_NIL(outbox->set_status(set_of("third"), nullptr));
        ASSERT_EVENTUALLY_EQ(outbox->size(), 0);
        ASSERT_EQ(
            messages_of(*transport),
            (std::vector<std::string>{"first", "second", "third"})
        );
        disk.failing = false;
    }
    const auto transport = transport_of(
        std::vector<x::errors::Error>(3, x::errors::NIL)
    );
    const auto outbox = this->open_outbox(transport);
    ASSERT_EVENTUALLY_EQ(outbox->size(), 0);
}

/// @brief it should report a failed write as a write fault, and clear it once it sent
/// the calls that the failed write left only in memory.
TEST_F(OutboxTest, ReportsWriteFaultUntilSent) {
    FailingDisk disk;
    std::mutex faults_mu;
    std::vector<x::errors::Error> faults;
    const auto faults_of = [&] {
        std::lock_guard lock(faults_mu);
        return faults;
    };
    const auto transport = transport_of(
        std::vector<x::errors::Error>(3, x::errors::NIL)
    );
    Config cfg{
        .dir = this->dir,
        .statuses = synnax::status::Client(nullptr, nullptr, nullptr, transport),
        .on_sync = disk.on_sync(),
        .on_write_fault = [&](const x::errors::Error &err) {
            std::lock_guard lock(faults_mu);
            faults.push_back(err);
        },
    };
    const auto outbox = ASSERT_NIL_P(Outbox::open(cfg));
    disk.failing = true;
    ASSERT_NIL(outbox->set_status(set_of("first"), nullptr));
    ASSERT_NO_FATAL_FAILURE(disk.wait_for_failed_sync());
    ASSERT_NIL(outbox->set_status(set_of("second"), nullptr));
    ASSERT_EVENTUALLY_GE(faults_of().size(), 1);
    const auto first = faults_of();
    ASSERT_OCCURRED_AS(first[0], journal::BASE_ERROR);
    disk.failing = false;
    ASSERT_NIL(outbox->set_status(set_of("third"), nullptr));
    ASSERT_EVENTUALLY_EQ(outbox->size(), 0);
    // The sync thread removes the sent segment at its next save.
    ASSERT_EVENTUALLY_EQ_WITH_TIMEOUT(
        faults_of().size(),
        2,
        std::chrono::seconds(5),
        std::chrono::milliseconds(10)
    );
    const auto got = faults_of();
    ASSERT_NIL(got[1]);
    ASSERT_EQ(
        messages_of(*transport),
        (std::vector<std::string>{"first", "second", "third"})
    );
}

/// @brief it should keep sending when it fails to save its offset, and send the calls
/// again after a reopen.
TEST_F(OutboxTest, KeepsSendingAfterFailedOffsetSave) {
    {
        const auto transport = transport_of({x::errors::NIL, x::errors::NIL});
        const auto outbox = this->open_outbox(transport);
        std::filesystem::create_directories(this->dir / "offset" / "blocker");
        ASSERT_NIL(outbox->set_status(set_of("first"), nullptr));
        ASSERT_EVENTUALLY_EQ(outbox->size(), 0);
        ASSERT_NIL(outbox->set_status(set_of("second"), nullptr));
        ASSERT_EVENTUALLY_EQ(outbox->size(), 0);
    }
    std::filesystem::remove_all(this->dir / "offset");
    const auto outbox = this->open_unreachable();
    ASSERT_EQ(outbox->size(), 2);
}

/// @brief it should never save an offset past the bytes of a segment that are on the
/// disk.
TEST_F(OutboxTest, SavesOffsetOnlyAfterSync) {
    FailingDisk disk;
    {
        const auto outbox = this->open_with(
            transport_of({x::errors::NIL}),
            x::telem::MILLISECOND,
            disk.on_sync()
        );
        disk.failing = true;
        ASSERT_NIL(outbox->set_status(set_of("first"), nullptr));
        ASSERT_EVENTUALLY_EQ(outbox->size(), 0);
    }
    const auto offset = ASSERT_NIL_P(
                            journal::OffsetFile::open(
                                this->dir / "offset",
                                OFFSET_MAGIC
                            )
    )
                            ->offset();
    ASSERT_TRUE(offset.has_value());
    EXPECT_EQ(offset.value().segment, 0);
    EXPECT_EQ(offset.value().pos, journal::HEADER_SIZE);
    const auto outbox = this->open_unreachable();
    ASSERT_EQ(outbox->size(), 1);
}

/// @brief it should sync a call to the disk while it waits to retry a send.
TEST_F(OutboxTest, SyncsDuringRetryWait) {
    std::atomic<int> syncs = 0;
    const auto outbox = this->open_with(
        transport_of({freighter::UNREACHABLE}),
        x::telem::HOUR,
        [&](const x::errors::Error &err) {
            ++syncs;
            return err;
        }
    );
    ASSERT_NIL(outbox->set_status(set_of("first"), nullptr));
    ASSERT_EVENTUALLY_GE_WITH_TIMEOUT(
        syncs.load(),
        1,
        std::chrono::seconds(5),
        std::chrono::milliseconds(10)
    );
}

/// @brief it should tell how to recover from a saved offset past the end of its
/// segment.
TEST_F(OutboxTest, RefusesOffsetPastSegmentEnd) {
    {
        const auto outbox = this->open_unreachable();
        ASSERT_NIL(outbox->set_status(set_of("first"), nullptr));
    }
    ASSERT_NIL(
        ASSERT_NIL_P(journal::OffsetFile::open(this->dir / "offset", OFFSET_MAGIC))
            ->commit({.segment = 0, .pos = 1000})
    );
    auto [outbox, err] = Outbox::open({.dir = this->dir});
    ASSERT_OCCURRED_AS(err, journal::CORRUPT);
    EXPECT_TRUE(err.message().contains("Delete"));
}

/// @brief it should treat only the errors of a Core refusal as rejections.
TEST(RejectedTest, ClassifiesErrors) {
    for (const auto &err:
         {x::errors::VALIDATION,
          x::errors::NOT_FOUND,
          x::errors::UNAUTHORIZED,
          x::errors::Error("sy.auth.access_denied", ""),
          x::errors::Error("sy.license.invalid", ""),
          x::errors::Error("arc.runtime", ""),
          freighter::RESOURCE_EXHAUSTED,
          x::errors::NOT_SUPPORTED})
        EXPECT_TRUE(rejected(err)) << err;
    for (const auto &err:
         {freighter::UNREACHABLE,
          x::errors::Error("sy.auth.expired_token", ""),
          synnax::errors::LICENSE_MISSING,
          synnax::errors::LICENSE_EXPIRED,
          x::errors::INTERNAL,
          x::errors::Error("Received RST_STREAM with error code 2", "")})
        EXPECT_FALSE(rejected(err)) << err;
}

/// @brief it should retry a call that fails with an error the Core did not type.
TEST_F(OutboxTest, RetriesUntypedErrors) {
    const auto transport = transport_of(
        {x::errors::Error("Received RST_STREAM with error code 2", ""), x::errors::NIL}
    );
    const auto outbox = this->open_outbox(transport);
    ASSERT_NIL(outbox->set_status(set_of("first"), nullptr));
    ASSERT_EVENTUALLY_EQ(outbox->size(), 0);
    ASSERT_EQ(transport->sent().size(), 2);
    ASSERT_EQ(outbox->dropped(), 0);
}

/// @brief it should report a call that keeps failing, and report again once it is sent.
TEST_F(OutboxTest, ReportsStuckCall) {
    std::mutex mu;
    std::vector<x::errors::Error> reports;
    Config cfg{
        .dir = this->dir,
        .statuses = synnax::status::Client(
            nullptr,
            nullptr,
            nullptr,
            transport_of(
                {freighter::UNREACHABLE, freighter::UNREACHABLE, x::errors::NIL}
            )
        ),
        .stuck_after = x::telem::TimeSpan(0),
        .on_stuck = [&](const x::errors::Error &err) {
            std::lock_guard lock(mu);
            reports.push_back(err);
        },
    };
    cfg.retry.base_interval = x::telem::MILLISECOND;
    cfg.retry.max_interval = x::telem::MILLISECOND;
    const auto outbox = ASSERT_NIL_P(Outbox::open(cfg));
    ASSERT_NIL(outbox->set_status(set_of("first"), nullptr));
    ASSERT_EVENTUALLY_EQ(outbox->size(), 0);
    std::lock_guard lock(mu);
    ASSERT_EQ(reports.size(), 2);
    EXPECT_TRUE(reports[0].matches(freighter::UNREACHABLE));
    EXPECT_NIL(reports[1]);
}

/// @brief it should give each send the deadline of the config.
TEST_F(OutboxTest, SendsWithDeadline) {
    const auto transport = transport_of({x::errors::NIL});
    const auto outbox = this->open_outbox(transport);
    const auto start = std::chrono::system_clock::now();
    ASSERT_NIL(outbox->set_status(set_of("first"), nullptr));
    ASSERT_EVENTUALLY_EQ(outbox->size(), 0);
    ASSERT_TRUE(transport->deadlines.at(0).has_value());
    EXPECT_GE(transport->deadlines[0].value(), start + Config{}.send_timeout.chrono());
}

/// @brief it should skip a set when a newer set of the same status is queued.
TEST_F(OutboxTest, SkipsReplacedSets) {
    const auto transport = transport_of(
        {freighter::UNREACHABLE, x::errors::NIL, x::errors::NIL}
    );
    const auto outbox = this->open_outbox(
        transport,
        Config{}.max_bytes,
        x::telem::SECOND
    );
    ASSERT_NIL(outbox->set_status(set_of("1", "a"), nullptr));
    ASSERT_EVENTUALLY_EQ(transport->sent().size(), 1);
    ASSERT_NIL(outbox->set_status(set_of("x", "b"), nullptr));
    ASSERT_NIL(outbox->set_status(set_of("2", "a"), nullptr));
    ASSERT_EVENTUALLY_EQ_WITH_TIMEOUT(
        outbox->size(),
        0,
        std::chrono::seconds(5),
        std::chrono::milliseconds(10)
    );
    ASSERT_EQ(messages_of(*transport), (std::vector<std::string>{"1", "x", "2"}));
}

/// @brief it should skip the replaced sets it loads after a reopen.
TEST_F(OutboxTest, SkipsReplacedSetsAfterReopen) {
    {
        const auto outbox = this->open_unreachable();
        for (const auto *msg: {"1", "2"})
            ASSERT_NIL(outbox->set_status(set_of(msg, "a"), nullptr));
        ASSERT_NIL(outbox->set_status(set_of("x", "b"), nullptr));
        ASSERT_NIL(outbox->set_status(set_of("3", "a"), nullptr));
    }
    const auto transport = transport_of({x::errors::NIL, x::errors::NIL});
    const auto outbox = this->open_outbox(transport);
    ASSERT_EVENTUALLY_EQ(outbox->size(), 0);
    ASSERT_EQ(messages_of(*transport), (std::vector<std::string>{"x", "3"}));
}

/// @brief it should compact its files to the newest set of each status before they
/// fill, and send only those sets after a reopen.
TEST_F(OutboxTest, CompactsToNewestSets) {
    constexpr std::uint64_t max_bytes = 4096;
    {
        const auto outbox = this->open_unreachable(max_bytes);
        for (int i = 0; i < 300; i++) {
            const auto set = set_of(std::to_string(i), i % 2 == 0 ? "a" : "b");
            ASSERT_EVENTUALLY_NIL_WITH_TIMEOUT(
                outbox->set_status(set, nullptr),
                std::chrono::seconds(30),
                std::chrono::milliseconds(5)
            );
        }
    }
    const auto transport = transport_of(
        std::vector<x::errors::Error>(3, x::errors::NIL)
    );
    const auto outbox = this->open_outbox(transport);
    ASSERT_EVENTUALLY_EQ(outbox->size(), 0);
    const auto messages = messages_of(*transport);
    ASSERT_GE(messages.size(), 2);
    EXPECT_EQ(messages[messages.size() - 2], "298");
    EXPECT_EQ(messages.back(), "299");
}

/// @brief it should send no set twice when a crash leaves the old segments next to the
/// compacted one.
TEST_F(OutboxTest, SkipsOldSegmentsAfterCrashInCompaction) {
    const auto aside = std::filesystem::path(this->dir.string() + "_aside");
    {
        const auto outbox = this->open_unreachable(4096);
        for (int i = 0; i < 300; i++) {
            if (i == 20) {
                std::filesystem::create_directories(aside);
                // The sync thread can remove a temp file during the copy.
                for (const auto &entry: std::filesystem::directory_iterator(this->dir))
                    if (entry.path().extension() == ".calls")
                        std::filesystem::copy_file(
                            entry.path(),
                            aside / entry.path().filename()
                        );
            }
            ASSERT_EVENTUALLY_NIL_WITH_TIMEOUT(
                outbox->set_status(set_of(std::to_string(i), "a"), nullptr),
                std::chrono::seconds(30),
                std::chrono::milliseconds(5)
            );
        }
    }
    for (const auto &entry: std::filesystem::directory_iterator(aside))
        if (entry.path().extension() == ".calls" &&
            !std::filesystem::exists(this->dir / entry.path().filename()))
            std::filesystem::copy_file(
                entry.path(),
                this->dir / entry.path().filename()
            );
    std::filesystem::remove_all(aside);
    const auto transport = transport_of({x::errors::NIL, x::errors::NIL});
    const auto outbox = this->open_outbox(transport);
    ASSERT_EVENTUALLY_EQ(outbox->size(), 0);
    ASSERT_EQ(messages_of(*transport), (std::vector<std::string>{"299"}));
}

/// @brief it should keep the calls of a compaction whose offset save failed after the
/// offset reached the disk.
TEST_F(OutboxTest, KeepsCompactionWhenOffsetSaveFails) {
    std::atomic<int> saves = 0;
    std::optional<journal::Offset> first;
    {
        Config cfg{
            .dir = this->dir,
            .statuses = statuses_of({freighter::UNREACHABLE}),
            .max_bytes = 4096,
            .on_save = [&](const x::errors::Error &err) {
                // The first save comes before the compaction writes its segment, and
                // the second ends the compaction.
                const auto n = ++saves;
                if (n == 2) return x::errors::Error(journal::BASE_ERROR, "disk failed");
                if (n == 1)
                    if (const auto f = journal::OffsetFile::open(
                                           this->dir / "offset",
                                           OFFSET_MAGIC
                        )
                                           .first)
                        first = f->offset();
                return err;
            },
        };
        cfg.retry.base_interval = x::telem::HOUR;
        cfg.retry.max_interval = x::telem::HOUR;
        const auto outbox = ASSERT_NIL_P(Outbox::open(cfg));
        ASSERT_NIL(outbox->set_status(set_of("keep"), nullptr));
        for (int i = 0; saves < 2; i++) {
            ASSERT_LT(i, 100000);
            (void) outbox->set_status(
                set_of(std::to_string(i), i % 2 == 0 ? "a" : "b"),
                nullptr
            );
            std::this_thread::sleep_for(std::chrono::microseconds(100));
        }
    }
    ASSERT_TRUE(first.has_value());
    EXPECT_EQ(first.value().segment, 0);
    EXPECT_EQ(first.value().pos, journal::HEADER_SIZE);
    const auto transport = transport_of(
        std::vector<x::errors::Error>(1000, x::errors::NIL)
    );
    const auto outbox = this->open_outbox(transport);
    ASSERT_EVENTUALLY_EQ(outbox->size(), 0);
    const auto messages = messages_of(*transport);
    ASSERT_FALSE(messages.empty());
    EXPECT_EQ(messages.front(), "keep");
}

/// @brief it should compact before newer sets of repeated statuses fill the room that
/// unique statuses leave.
TEST_F(OutboxTest, CompactsWithoutRefusingNewerSets) {
    constexpr std::uint64_t max_bytes = std::uint64_t{8} * 1000 * 1000;
    const auto outbox = this->open_unreachable(max_bytes);
    const auto message = std::string(1000, 'm');
    const auto call_bytes = journal::RECORD_PREFIX_SIZE + 1020;
    // The sets fill 9 MB without a compaction, and leave the compaction 2 MB of room,
    // because a slow disk slows it but not the pushes.
    const auto unique = std::uint64_t{4000} * 1000 / call_bytes;
    for (std::size_t i = 0; i < unique; i++)
        ASSERT_NIL(
            outbox->set_status(set_of(message, "u" + std::to_string(i)), nullptr)
        );
    for (int i = 0; i < 5000; i++) {
        ASSERT_NIL(
            outbox->set_status(set_of(message, "r" + std::to_string(i % 100)), nullptr)
        );
        std::this_thread::sleep_for(std::chrono::milliseconds(1));
    }
    EXPECT_EQ(outbox->refused(), 0);
}

/// @brief it should refuse a call larger than max_payload and keep taking calls.
TEST_F(OutboxTest, RefusesTooLargeCall) {
    const auto outbox = this->open_unreachable();
    ASSERT_OCCURRED_AS(
        outbox->set_status(set_of(std::string(Config{}.max_payload, 'a')), nullptr),
        journal::TOO_LARGE
    );
    ASSERT_EQ(outbox->size(), 0);
    ASSERT_NIL(outbox->set_status(set_of("first"), nullptr));
    ASSERT_EQ(outbox->size(), 1);
}

/// @brief it should remove the segment of a compaction that a crash stopped, and count
/// none of its bytes as lost.
TEST_F(OutboxTest, RemovesSegmentOfStoppedCompaction) {
    {
        const auto outbox = this->open_unreachable();
        for (const auto *msg: {"first", "second"})
            ASSERT_NIL(outbox->set_status(set_of(msg), nullptr));
    }
    ASSERT_NIL(
        ASSERT_NIL_P(journal::OffsetFile::open(this->dir / "offset", OFFSET_MAGIC))
            ->commit({.segment = 0, .pos = journal::HEADER_SIZE})
    );
    const auto partial = this->dir / "5.calls";
    {
        auto writer = ASSERT_NIL_P(
            journal::Writer::open(
                {.path = partial, .magic = SEGMENT_MAGIC, .flags = COMPACTED_FLAG}
            )
        );
        ASSERT_NIL(writer->write(
            {.type = CALL_TYPE, .payload = payloads_of(this->segment()).at(0)}
        ));
        ASSERT_NIL(writer->close());
    }
    std::ofstream(partial, std::ios::binary | std::ios::app).write("\x10\x00\x00", 3);
    const auto outbox = this->open_unreachable();
    ASSERT_EQ(outbox->size(), 2);
    ASSERT_EQ(outbox->cut(), 0);
    ASSERT_FALSE(std::filesystem::exists(partial));
}

/// @brief it should call on_create with its directory and each file it creates.
TEST_F(OutboxTest, CallsOnCreateForEveryFile) {
    std::mutex mu;
    std::vector<std::filesystem::path> created;
    const auto transport = transport_of(
        std::vector<x::errors::Error>(5, x::errors::NIL)
    );
    {
        Config cfg{
            .dir = this->dir / "data",
            .statuses = synnax::status::Client(nullptr, nullptr, nullptr, transport),
            .segment_calls = 2,
            .on_create = [&](const std::filesystem::path &path) {
                std::lock_guard lock(mu);
                created.push_back(path);
                return x::errors::NIL;
            },
        };
        const auto outbox = ASSERT_NIL_P(Outbox::open(cfg));
        for (int i = 0; i < 5; i++)
            ASSERT_NIL(outbox->set_status(set_of(std::to_string(i)), nullptr));
        ASSERT_EVENTUALLY_EQ(outbox->size(), 0);
    }
    std::lock_guard lock(mu);
    ASSERT_GE(created.size(), 2);
    EXPECT_EQ(created[0], this->dir);
    EXPECT_EQ(created[1], this->dir / "data");
    const auto was_created = [&](const std::filesystem::path &path) {
        return std::ranges::any_of(created, [&](const std::filesystem::path &c) {
            return c == path || c.string().starts_with(path.string() + ".tmp.");
        });
    };
    int files = 0;
    for (const auto &entry: std::filesystem::directory_iterator(this->dir / "data")) {
        files++;
        EXPECT_TRUE(was_created(entry.path())) << entry.path();
    }
    EXPECT_GE(files, 3);
}

/// @brief it should never wait for a spare segment, and keep writing to the full tail
/// until the sync thread opens one.
TEST_F(OutboxTest, NeverWaitsForSpare) {
    std::mutex mu;
    std::condition_variable cv;
    bool blocked = false;
    bool released = false;
    Config cfg{
        .dir = this->dir,
        .statuses = statuses_of({freighter::UNREACHABLE}),
        .segment_calls = 1,
        .sync_interval = 200 * x::telem::MILLISECOND,
        // The first spare holds the sync thread, so no spare opens.
        .on_create = [&](const std::filesystem::path &path) {
            if (!path.filename().string().starts_with("1.calls")) return x::errors::NIL;
            std::unique_lock lock(mu);
            blocked = true;
            cv.notify_all();
            cv.wait(lock, [&] { return released; });
            return x::errors::NIL;
        },
    };
    cfg.retry.base_interval = x::telem::HOUR;
    cfg.retry.max_interval = x::telem::HOUR;
    {
        const auto outbox = ASSERT_NIL_P(Outbox::open(cfg));
        {
            std::unique_lock lock(mu);
            cv.wait(lock, [&] { return blocked; });
        }
        const auto start = std::chrono::steady_clock::now();
        for (const auto *msg: {"first", "second", "third", "fourth"})
            ASSERT_NIL(outbox->set_status(set_of(msg), nullptr));
        EXPECT_LT(std::chrono::steady_clock::now() - start, cfg.sync_interval.chrono());
        EXPECT_EQ(outbox->size(), 4);
        std::lock_guard lock(mu);
        released = true;
        cv.notify_all();
    }
}

/// @brief it should refuse a call over max_calls, and compact replaced sets to make
/// room for newer ones.
TEST_F(OutboxTest, BoundsCallCount) {
    const auto open = [&](const std::filesystem::path &dir, const std::size_t max) {
        Config cfg{
            .dir = dir,
            .statuses = statuses_of({freighter::UNREACHABLE}),
            .max_calls = max,
        };
        cfg.retry.base_interval = x::telem::HOUR;
        cfg.retry.max_interval = x::telem::HOUR;
        return ASSERT_NIL_P(Outbox::open(cfg));
    };
    {
        const auto outbox = open(this->dir / "unique", 2);
        for (const auto *key: {"a", "b"})
            ASSERT_NIL(outbox->set_status(set_of(key), nullptr));
        ASSERT_OCCURRED_AS(outbox->set_status(set_of("c"), nullptr), FULL);
    }
    const auto outbox = open(this->dir / "repeated", 8);
    for (const auto *key: {"a", "b"})
        ASSERT_NIL(outbox->set_status(set_of(key), nullptr));
    for (int i = 0; i < 50; i++)
        ASSERT_EVENTUALLY_NIL_WITH_TIMEOUT(
            outbox->set_status(set_of(std::to_string(i), "d"), nullptr),
            std::chrono::seconds(10),
            std::chrono::milliseconds(5)
        );
    ASSERT_LE(outbox->size(), 8);
}

/// @brief it should send the newest set of each status once after a compaction and the
/// removal of the offset file.
TEST_F(OutboxTest, SendsNewestSetsAfterCompactionWithoutOffset) {
    {
        const auto outbox = this->open_unreachable(4096);
        for (int i = 0; i < 300; i++)
            ASSERT_EVENTUALLY_NIL_WITH_TIMEOUT(
                outbox->set_status(
                    set_of(std::to_string(i), i % 2 == 0 ? "a" : "b"),
                    nullptr
                ),
                std::chrono::seconds(30),
                std::chrono::milliseconds(5)
            );
    }
    std::filesystem::remove(this->dir / "offset");
    const auto transport = transport_of(
        std::vector<x::errors::Error>(300, x::errors::NIL)
    );
    const auto outbox = this->open_outbox(transport);
    ASSERT_EVENTUALLY_EQ(outbox->size(), 0);
    const auto messages = messages_of(*transport);
    ASSERT_GE(messages.size(), 2);
    EXPECT_EQ(std::ranges::count(messages, "298"), 1);
    EXPECT_EQ(std::ranges::count(messages, "299"), 1);
    EXPECT_EQ(messages[messages.size() - 2], "298");
    EXPECT_EQ(messages.back(), "299");
}

/// @brief it should fail a push at once while no segment can open, instead of a wait of
/// sync_interval for each push.
TEST_F(OutboxTest, FailsFastWhenNoSegmentOpens) {
    std::atomic<bool> failing = false;
    const auto fault = x::errors::Error(journal::BASE_ERROR, "disk full");
    Config cfg{
        .dir = this->dir,
        .statuses = statuses_of({freighter::UNREACHABLE}),
        .sync_interval = 2 * x::telem::SECOND,
        .on_sync = [&](const x::errors::Error &err) { return failing ? fault : err; },
        .on_create = [&](
                         const std::filesystem::path &
                     ) { return failing ? fault : x::errors::NIL; },
    };
    cfg.retry.base_interval = x::telem::HOUR;
    cfg.retry.max_interval = x::telem::HOUR;
    const auto outbox = ASSERT_NIL_P(Outbox::open(cfg));
    failing = true;
    // A spare that opened before the fault can take pushes until its sync fails.
    int errors = 0;
    for (int i = 0; errors < 3; i++) {
        ASSERT_LT(i, 100000);
        const auto start = std::chrono::steady_clock::now();
        if (const auto err = outbox->set_status(set_of(std::to_string(i)), nullptr)) {
            ASSERT_OCCURRED_AS(err, journal::BASE_ERROR);
            errors++;
        }
        ASSERT_LT(
            std::chrono::steady_clock::now() - start,
            std::chrono::milliseconds(500)
        );
        std::this_thread::sleep_for(std::chrono::milliseconds(5));
    }
    failing = false;
}

/// @brief it should run on_create again on the directories of an open whose hook
/// failed.
TEST_F(OutboxTest, RunsCreateHookAgainAfterFailure) {
    const auto dir = this->dir / "a" / "b";
    const auto failed = x::errors::Error(journal::BASE_ERROR, "chown failed");
    ASSERT_OCCURRED_AS_P(
        Outbox::open({
            .dir = dir,
            .on_create = [&](const std::filesystem::path &) { return failed; },
        }),
        journal::BASE_ERROR
    );
    EXPECT_FALSE(std::filesystem::exists(this->dir));
    std::mutex mu;
    std::vector<std::filesystem::path> created;
    const auto outbox = ASSERT_NIL_P(
        Outbox::open({
            .dir = dir,
            .on_create = [&](const std::filesystem::path &path) {
                std::lock_guard lock(mu);
                created.push_back(path);
                return x::errors::NIL;
            },
        })
    );
    std::lock_guard lock(mu);
    ASSERT_GE(created.size(), 3);
    EXPECT_EQ(created[0], this->dir);
    EXPECT_EQ(created[1], this->dir / "a");
    EXPECT_EQ(created[2], dir);
}

/// @brief it should compact and send a call that a larger max_payload of an earlier run
/// took.
TEST_F(OutboxTest, CompactsCallOverSmallerMaxPayload) {
    const auto big = std::string(2000, 'b');
    {
        const auto outbox = this->open_unreachable(4096);
        ASSERT_NIL(outbox->set_status(set_of(big, "big"), nullptr));
    }
    {
        Config cfg{
            .dir = this->dir,
            .statuses = statuses_of({freighter::UNREACHABLE}),
            .max_bytes = 4096,
            .max_payload = 1024,
        };
        cfg.retry.base_interval = x::telem::HOUR;
        cfg.retry.max_interval = x::telem::HOUR;
        const auto outbox = ASSERT_NIL_P(Outbox::open(cfg));
        for (int i = 0; i < 200; i++)
            ASSERT_EVENTUALLY_NIL_WITH_TIMEOUT(
                outbox->set_status(set_of(std::to_string(i), "small"), nullptr),
                std::chrono::seconds(10),
                std::chrono::milliseconds(5)
            );
        ASSERT_EVENTUALLY_FALSE(std::filesystem::exists(this->segment()));
    }
    const auto transport = transport_of(
        std::vector<x::errors::Error>(10, x::errors::NIL)
    );
    const auto outbox = this->open_outbox(transport);
    ASSERT_EVENTUALLY_EQ(outbox->size(), 0);
    const auto messages = messages_of(*transport);
    EXPECT_EQ(std::ranges::count(messages, big), 1);
    EXPECT_EQ(messages.back(), "199");
}

/// @brief it should take pushes again once the sync thread opens a segment after the
/// disk recovers from a fault, since a push never waits for that open.
TEST_F(OutboxTest, TakesPushesAfterFaultClears) {
    std::atomic<bool> failing = false;
    const auto fault = x::errors::Error(journal::BASE_ERROR, "disk full");
    Config cfg{
        .dir = this->dir,
        .statuses = statuses_of({freighter::UNREACHABLE}),
        .sync_interval = 2 * x::telem::SECOND,
        .on_sync = [&](const x::errors::Error &err) { return failing ? fault : err; },
        .on_create = [&](
                         const std::filesystem::path &
                     ) { return failing ? fault : x::errors::NIL; },
    };
    cfg.retry.base_interval = x::telem::HOUR;
    cfg.retry.max_interval = x::telem::HOUR;
    const auto outbox = ASSERT_NIL_P(Outbox::open(cfg));
    failing = true;
    int errors = 0;
    for (int i = 0; errors < 3; i++) {
        ASSERT_LT(i, 100000);
        if (const auto err = outbox->set_status(set_of(std::to_string(i)), nullptr)) {
            ASSERT_OCCURRED_AS(err, journal::BASE_ERROR);
            errors++;
        }
        std::this_thread::sleep_for(std::chrono::milliseconds(5));
    }
    failing = false;
    ASSERT_EVENTUALLY_NIL(outbox->set_status(set_of("recovered"), nullptr));
}

/// @brief it should return from a push while the write thread is stalled, and write
/// the calls in push order once the write returns.
TEST_F(OutboxTest, PushesWhileWriteStalls) {
    StalledWrite stall;
    constexpr int CALLS = 100;
    const auto transport = transport_of(
        std::vector<x::errors::Error>(CALLS + 1, x::errors::NIL)
    );
    Config cfg{
        .dir = this->dir,
        .statuses = synnax::status::Client(nullptr, nullptr, nullptr, transport),
        .on_write = stall.on_write(),
    };
    const auto outbox = ASSERT_NIL_P(Outbox::open(cfg));
    ASSERT_NIL(outbox->set_status(set_of("first"), nullptr));
    ASSERT_NO_FATAL_FAILURE(stall.wait());
    for (int i = 0; i < CALLS; i++) {
        const auto start = std::chrono::steady_clock::now();
        ASSERT_NIL(outbox->set_status(set_of(std::to_string(i)), nullptr));
        ASSERT_LT(
            std::chrono::steady_clock::now() - start,
            std::chrono::milliseconds(100)
        );
    }
    stall.release();
    ASSERT_EVENTUALLY_EQ(outbox->size(), 0);
    std::vector<std::string> expected{"first"};
    for (int i = 0; i < CALLS; i++)
        expected.push_back(std::to_string(i));
    ASSERT_EQ(messages_of(*transport), expected);
}

/// @brief it should refuse calls as full while the write thread holds
/// max_unwritten_bytes, and take calls again once the writes catch up.
TEST_F(OutboxTest, RefusesWhenWritesFallBehind) {
    StalledWrite stall;
    Config cfg{
        .dir = this->dir,
        .statuses = statuses_of({freighter::UNREACHABLE}),
        .max_unwritten_bytes = 256,
        .on_write = stall.on_write(),
    };
    cfg.retry.base_interval = x::telem::HOUR;
    cfg.retry.max_interval = x::telem::HOUR;
    const auto outbox = ASSERT_NIL_P(Outbox::open(cfg));
    ASSERT_NIL(outbox->set_status(set_of("first"), nullptr));
    ASSERT_NO_FATAL_FAILURE(stall.wait());
    x::errors::Error err;
    for (int i = 0; i < 100 && !err; i++)
        err = outbox->set_status(set_of(std::to_string(i)), nullptr);
    ASSERT_OCCURRED_AS(err, BEHIND);
    EXPECT_NE(err.data().find("not written to the disk"), std::string::npos);
    ASSERT_EQ(outbox->refused(), 1);
    stall.release();
    ASSERT_EVENTUALLY_NIL(outbox->set_status(set_of("after"), nullptr));
}

/// @brief it should take only the first end of a range it took a create of while the
/// write thread holds max_unwritten_bytes.
TEST_F(OutboxTest, TakesOneRangeEndWhenBehind) {
    StalledWrite stall;
    Config cfg{
        .dir = this->dir,
        .statuses = statuses_of({freighter::UNREACHABLE}),
        .ranges = unreachable_ranges(),
        .max_unwritten_bytes = 256,
        .on_write = stall.on_write(),
    };
    cfg.retry.base_interval = x::telem::HOUR;
    cfg.retry.max_interval = x::telem::HOUR;
    const auto outbox = ASSERT_NIL_P(Outbox::open(cfg));
    synnax::ranger::Range queued;
    queued.key = x::uuid::create();
    ASSERT_NIL(outbox->create_range(queued, nullptr));
    ASSERT_NO_FATAL_FAILURE(stall.wait());
    x::errors::Error err;
    for (int i = 0; i < 100 && !err; i++)
        err = outbox->set_status(set_of(std::to_string(i)), nullptr);
    ASSERT_OCCURRED_AS(err, BEHIND);
    synnax::ranger::Range refused;
    refused.key = x::uuid::create();
    ASSERT_OCCURRED_AS(outbox->create_range(refused, nullptr), BEHIND);
    const auto refused_before = outbox->refused();
    ASSERT_NIL(outbox->end_range(queued.key, x::telem::Timestamp(1), nullptr));
    ASSERT_OCCURRED_AS(
        outbox->end_range(queued.key, x::telem::Timestamp(2), nullptr),
        BEHIND
    );
    ASSERT_OCCURRED_AS(
        outbox->end_range(refused.key, x::telem::Timestamp(1), nullptr),
        BEHIND
    );
    ASSERT_EQ(outbox->refused(), refused_before + 2);
    stall.release();
}

/// @brief it should take a call larger than max_unwritten_bytes when nothing waits to
/// be written.
TEST_F(OutboxTest, TakesLargeCallWithNoUnwrittenCalls) {
    Config cfg{
        .dir = this->dir,
        .statuses = statuses_of({freighter::UNREACHABLE}),
        .max_unwritten_bytes = 64,
    };
    cfg.retry.base_interval = x::telem::HOUR;
    cfg.retry.max_interval = x::telem::HOUR;
    const auto outbox = ASSERT_NIL_P(Outbox::open(cfg));
    ASSERT_NIL(outbox->set_status(set_of(std::string(200, 'm')), nullptr));
    ASSERT_EQ(outbox->refused(), 0);
}

#ifndef _WIN32
using OutboxDeathTest = OutboxTest;

/// @brief it should keep every call that the write thread wrote when the process dies
/// before any sync.
TEST_F(OutboxDeathTest, KeepsWrittenCallsAfterKill) {
    constexpr int CALLS = 100;
    const auto push_and_kill = [&] {
        std::atomic<int> written = 0;
        Config cfg{
            .dir = this->dir,
            .statuses = statuses_of({freighter::UNREACHABLE}),
            .sync_interval = x::telem::HOUR,
            .on_write = [&](const x::errors::Error &err) {
                if (!err) ++written;
            },
        };
        cfg.retry.base_interval = x::telem::HOUR;
        cfg.retry.max_interval = x::telem::HOUR;
        const auto outbox = Outbox::open(cfg).first;
        for (int i = 0; i < CALLS; i++)
            if (outbox->set_status(set_of(std::to_string(i)), nullptr)) std::_Exit(1);
        while (written < CALLS)
            std::this_thread::sleep_for(std::chrono::milliseconds(1));
        std::raise(SIGKILL);
    };
    ASSERT_EXIT(push_and_kill(), ::testing::KilledBySignal(SIGKILL), "");
    const auto transport = transport_of(
        std::vector<x::errors::Error>(CALLS, x::errors::NIL)
    );
    const auto outbox = this->open_outbox(transport);
    ASSERT_EVENTUALLY_EQ(outbox->size(), 0);
    std::vector<std::string> expected;
    expected.reserve(CALLS);
    for (int i = 0; i < CALLS; i++)
        expected.push_back(std::to_string(i));
    ASSERT_EQ(messages_of(*transport), expected);
}
#endif
}
