// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <chrono>
#include <cstdint>
#include <memory>
#include <string>
#include <thread>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/testutil/testutil.h"

#include "driver/errors/errors.h"
#include "driver/logix/connection/batch.h"
#include "driver/logix/connection/connection.h"
#include "driver/logix/errors/errors.h"
#include "driver/logix/testutil/controller.h"

namespace driver::logix::connection {
namespace {
using Bytes = std::vector<std::uint8_t>;

/// @returns the address of a simulated controller.
Config config_of(const testutil::Controller &controller) {
    return {.host = "127.0.0.1", .port = controller.port()};
}

/// @returns groups that no other client of this process uses.
std::vector<Group> take_groups(const std::size_t count) {
    static Groups groups;
    return groups.take(count);
}

/// @brief one controller, and a client with one connection to it.
class ClientTest : public testing::Test {
protected:
    testutil::Controller controller;
    Batch batch;
    std::unique_ptr<Client> client;

    void SetUp() override {
        this->controller.set<std::int32_t>("Count", 534);
        this->controller.start();
        this->client = std::make_unique<Client>(
            config_of(this->controller),
            this->batch,
            take_groups(1)
        );
    }

    /// @brief waits until the client gets no more timeouts, as a task does by retrying.
    void recover() {
        ASSERT_EVENTUALLY_NIL_WITH_TIMEOUT(
            this->client->wait(),
            std::chrono::seconds(20),
            std::chrono::milliseconds(10)
        );
    }
};
}

/// @brief it should take the address and path of the record, and the standard port when
/// the record has none.
TEST(FromController, Reads) {
    synnax::logix::controller::Controller record;
    record.address.host = "plc-1.local";
    record.path = "1,3";
    const auto config = ASSERT_NIL_P(from_controller(record));
    EXPECT_EQ(config, (Config{.host = "plc-1.local", .port = 44818, .path = "1,3"}));
    record.address.port = 5000;
    EXPECT_EQ(ASSERT_NIL_P(from_controller(record)).address(), "plc-1.local:5000");
}

/// @brief it should refuse a host that the library would misread.
TEST(FromController, BadHost) {
    for (const std::string host: {"", "::1", "10.0.0.5&debug=4", "10.0.0.5 "}) {
        SCOPED_TRACE(host);
        synnax::logix::controller::Controller record;
        record.address.host = host;
        const auto err = from_controller(record).second;
        ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
        EXPECT_EQ(err.data(), "\"" + host + "\" is not a host name or an IPv4 address");
    }
}

/// @brief it should give each caller its own groups, and start over at the limit.
TEST(Groups, Take) {
    Groups groups;
    EXPECT_EQ(groups.take(3), (std::vector<Group>{0, 1, 2}));
    EXPECT_EQ(groups.take(1), std::vector<Group>{3});
    EXPECT_EQ(groups.take(32765).back(), 0);
}

/// @brief it should read the value and type of a tag when the handle opens, and the
/// current value on each later read.
TEST_F(ClientTest, Read) {
    const auto handle = this->client->open("Count");
    ASSERT_NIL(this->client->wait());
    ASSERT_NIL(handle->error());
    EXPECT_EQ(handle->type(), (Bytes{0xC4, 0x00}));
    ASSERT_EQ(handle->size(), 4);
    Bytes data(4);
    ASSERT_TRUE(handle->get(data));
    EXPECT_EQ(data, (Bytes{0x16, 0x02, 0x00, 0x00}));
    this->controller.set<std::int32_t>("Count", 7);
    handle->read();
    ASSERT_NIL(this->client->wait());
    ASSERT_NIL(handle->error());
    ASSERT_TRUE(handle->get(data));
    EXPECT_EQ(data, (Bytes{0x07, 0x00, 0x00, 0x00}));
}

/// @brief it should write whole tags and single bits.
TEST_F(ClientTest, Write) {
    const auto count = this->client->open("Count");
    const auto bit = this->client->open("Count.4");
    ASSERT_NIL(this->client->wait());
    EXPECT_FALSE(count->set(Bytes{0x01}));
    ASSERT_TRUE(count->set(Bytes{0x01, 0x00, 0x00, 0x00}));
    count->write();
    ASSERT_NIL(this->client->wait());
    ASSERT_NIL(count->error());
    EXPECT_EQ(this->controller.get<std::int32_t>("Count"), std::vector{1});
    ASSERT_TRUE(bit->set_bit(true));
    bit->write();
    ASSERT_NIL(this->client->wait());
    ASSERT_NIL(bit->error());
    EXPECT_EQ(this->controller.get<std::int32_t>("Count"), std::vector{17});
}

/// @brief it should say why the controller refused each tag.
TEST_F(ClientTest, Refusals) {
    this->controller.set<std::int32_t>("Secret", 1);
    this->controller.deny("Secret");
    this->controller.set<std::int32_t>("Counts", std::vector<std::int32_t>(4));
    const auto missing = this->client->open("Missing");
    const auto denied = this->client->open("Secret");
    const auto past = this->client->open("Counts[2]", 3);
    ASSERT_NIL(this->client->wait());
    ASSERT_OCCURRED_AS(missing->error(), errors::REFUSED);
    EXPECT_EQ(
        missing->error().data(),
        "the controller has no tag or array element of this name"
    );
    ASSERT_OCCURRED_AS(denied->error(), errors::REFUSED);
    EXPECT_EQ(
        denied->error().data(),
        "the controller does not allow it: check External Access in the properties of "
        "the tag"
    );
    ASSERT_OCCURRED_AS(past->error(), errors::REFUSED);
    EXPECT_EQ(past->error().data(), "the index is past the end of the array");
}

/// @brief it should fail each request of a packet that the controller refuses, once and
/// on the same connection.
TEST_F(ClientTest, RefusedPacket) {
    constexpr std::size_t COUNT = 5;
    this->controller.refuse(testutil::Service::MULTIPLE);
    const auto alone = this->client->open("Count");
    ASSERT_NIL(this->client->wait());
    ASSERT_OCCURRED_AS(alone->error(), errors::REFUSED);
    EXPECT_EQ(
        alone->error().data(),
        "the controller refused the request (PLCTAG_ERR_UNSUPPORTED)"
    );
    EXPECT_EQ(this->controller.requests(testutil::Service::MULTIPLE), 1);
    std::vector<std::unique_ptr<Handle>> handles;
    handles.reserve(COUNT);
    for (std::size_t i = 0; i < COUNT; i++)
        handles.push_back(this->client->open("Count"));
    ASSERT_NIL(this->client->wait());
    for (const auto &handle: handles)
        ASSERT_OCCURRED_AS(handle->error(), errors::REFUSED);
    // The library chooses how many packets the requests share.
    EXPECT_LE(this->controller.requests(testutil::Service::MULTIPLE), 1 + COUNT);
    EXPECT_EQ(this->controller.accepted(), 1);
}

/// @brief it should refuse a reply that holds more data than its type can.
TEST_F(ClientTest, OversizedReply) {
    // The STRING type of a Logix controller, which always takes 88 bytes.
    constexpr std::uint16_t STRING = 0x0FCE;
    this->controller.set_structure("Fits", STRING, Bytes(88));
    this->controller.set_structure("Long", STRING, Bytes(92));
    const auto fits = this->client->open("Fits");
    const auto oversized = this->client->open("Long");
    ASSERT_NIL(this->client->wait());
    ASSERT_NIL(fits->error());
    EXPECT_EQ(fits->size(), 88);
    ASSERT_OCCURRED_AS(oversized->error(), errors::REFUSED);
}

/// @brief it should report a tag whose type changed instead of its data.
TEST_F(ClientTest, TypeChanged) {
    const auto handle = this->client->open("Count");
    ASSERT_NIL(this->client->wait());
    this->controller.set<float>("Count", 2.5F);
    handle->read();
    ASSERT_NIL(this->client->wait());
    ASSERT_OCCURRED_AS(handle->error(), errors::TYPE_CHANGED);
    EXPECT_EQ(handle->error().data(), "its type changed on the controller");
}

/// @brief it should say that a path leads to no controller, not that a tag is missing.
TEST_F(ClientTest, BadPath) {
    auto config = config_of(this->controller);
    config.path = "1,7";
    Client wrong(config, this->batch, take_groups(1));
    const auto handle = wrong.open("Count");
    ASSERT_NIL(wrong.wait());
    ASSERT_OCCURRED_AS(handle->error(), errors::BAD_PATH);
    EXPECT_EQ(
        handle->error().data(),
        "The device at " + config.address() +
            " has no controller at path 1,7. Check the slot of the controller."
    );
}

/// @brief it should blame the path for each later tag too. The library refuses these at
/// once, sometimes before it has finished creating them. Many threads make that likely.
TEST_F(ClientTest, BadPathAgain) {
    constexpr std::size_t THREADS = 8;
    constexpr std::size_t ROUNDS = 20;
    auto config = config_of(this->controller);
    config.path = "1,7";
    std::vector<std::thread> threads;
    threads.reserve(THREADS);
    for (const auto group: take_groups(THREADS))
        threads.emplace_back([&config, group] {
            Batch batch;
            Client wrong(config, batch, {group});
            const auto first = wrong.open("Count");
            ASSERT_NIL(wrong.wait());
            for (std::size_t round = 0; round < ROUNDS; round++) {
                std::vector<std::unique_ptr<Handle>> handles;
                for (std::size_t i = 1; i < TAGS_PER_CONNECTION; i++)
                    handles.push_back(wrong.open("Count"));
                ASSERT_NIL(wrong.wait());
                for (const auto &handle: handles)
                    ASSERT_OCCURRED_AS(handle->error(), errors::BAD_PATH);
            }
        });
    for (auto &thread: threads)
        thread.join();
}

/// @brief it should give up on a controller that is off, and read once it is on.
TEST_F(ClientTest, ControllerOff) {
    this->controller.stop();
    const auto handle = this->client->open("Count");
    const auto err = this->client->wait();
    ASSERT_OCCURRED_AS(err, errors::UNREACHABLE);
    EXPECT_TRUE(err.matches(driver::errors::TEMPORARY_HARDWARE_ERROR));
    EXPECT_EQ(
        err.data(),
        "No answer from " + config_of(this->controller).address() +
            ". Check that the controller is on, that the Driver can reach it, and that "
            "it has a free connection."
    );
    EXPECT_TRUE(handle->pending());
    this->controller.start();
    this->recover();
    ASSERT_NIL(handle->error());
}

/// @brief it should give up on a controller that stops answering, and read again on the
/// same handle once it answers.
TEST_F(ClientTest, ControllerSilent) {
    const auto handle = this->client->open("Count");
    ASSERT_NIL(this->client->wait());
    this->controller.set_silent(true);
    handle->read();
    ASSERT_OCCURRED_AS(this->client->wait(), errors::UNREACHABLE);
    this->controller.set_silent(false);
    this->recover();
    handle->read();
    ASSERT_NIL(this->client->wait());
    ASSERT_NIL(handle->error());
}

/// @brief it should connect once after a drop, also when a request starts while the
/// connection closes. Many connections make that overlap likely.
TEST_F(ClientTest, ReconnectsOnce) {
    constexpr std::size_t COUNT = 32;
    constexpr std::size_t DROPS = 5;
    std::vector<std::unique_ptr<Client>> clients;
    std::vector<std::unique_ptr<Handle>> handles;
    for (std::size_t i = 0; i < COUNT; i++) {
        clients.push_back(
            std::make_unique<Client>(
                config_of(this->controller),
                this->batch,
                take_groups(1)
            )
        );
        handles.push_back(clients.back()->open("Count"));
    }
    ASSERT_NIL(this->client->wait());
    ASSERT_EQ(this->controller.accepted(), COUNT);
    for (std::size_t drops = 1; drops <= DROPS; drops++) {
        this->controller.drop_connections();
        // The second read needs the new connection to outlast the first one.
        for (int i = 0; i < 2; i++) {
            for (const auto &handle: handles)
                handle->read();
            this->recover();
            for (const auto &handle: handles)
                ASSERT_NIL(handle->error());
        }
        ASSERT_EQ(this->controller.accepted(), (drops + 1) * COUNT);
    }
}

/// @brief it should end the wait for each handle that is gone, whether its first read
/// or a later one was in flight. The thread of the library can end a request too, and
/// many handles make that likely.
TEST_F(ClientTest, DropsRead) {
    constexpr std::size_t COUNT = 100;
    constexpr std::size_t ROUNDS = 5;
    for (std::size_t round = 0; round < ROUNDS; round++) {
        this->controller.set_silent(false);
        Client dropped(config_of(this->controller), this->batch, take_groups(1));
        std::vector<std::unique_ptr<Handle>> handles;
        handles.reserve(2 * COUNT);
        for (std::size_t i = 0; i < COUNT; i++)
            handles.push_back(dropped.open("Count"));
        ASSERT_NIL(dropped.wait());
        this->controller.set_silent(true);
        for (const auto &handle: handles)
            handle->read();
        for (std::size_t i = 0; i < COUNT; i++)
            handles.push_back(dropped.open("Count"));
        for (const auto &handle: handles)
            ASSERT_TRUE(handle->pending());
        handles.clear();
        ASSERT_NIL(dropped.wait(std::chrono::milliseconds(0)));
    }
}

/// @brief it should not send a write after its handle is gone.
TEST_F(ClientTest, DropsWrite) {
    auto handle = this->client->open("Count");
    ASSERT_NIL(this->client->wait());
    this->controller.stop();
    ASSERT_TRUE(handle->set(Bytes{0x01, 0x00, 0x00, 0x00}));
    handle->write();
    ASSERT_OCCURRED_AS(this->client->wait(), errors::UNREACHABLE);
    handle.reset();
    ASSERT_NIL(this->client->wait());
    this->controller.start();
    handle = this->client->open("Count");
    this->recover();
    ASSERT_NIL(handle->error());
    EXPECT_EQ(this->controller.get<std::int32_t>("Count"), std::vector{534});
    EXPECT_EQ(this->controller.requests(testutil::Service::WRITE_TAG), 0);
}

/// @brief it should end a wait with a shutdown error when the task stops.
TEST_F(ClientTest, Interrupt) {
    this->controller.set_silent(true);
    const auto handle = this->client->open("Count");
    std::thread other([&] {
        std::this_thread::sleep_for(std::chrono::milliseconds(20));
        this->batch.interrupt();
    });
    EXPECT_TRUE(this->client->wait().matches(driver::errors::NOMINAL_SHUTDOWN_ERROR));
    other.join();
    this->batch.resume();
}

/// @brief it should open the next connection when each one before it is full, and share
/// them evenly after that.
TEST_F(ClientTest, Connections) {
    Client wide(config_of(this->controller), this->batch, take_groups(2));
    std::vector<std::unique_ptr<Handle>> handles;
    const auto open = [&](const std::size_t count) {
        for (std::size_t i = 0; i < count; i++)
            handles.push_back(wide.open("Count"));
        return wide.wait();
    };
    ASSERT_NIL(open(TAGS_PER_CONNECTION));
    EXPECT_EQ(this->controller.connections(), 1);
    ASSERT_NIL(open(1));
    EXPECT_EQ(this->controller.connections(), 2);
    ASSERT_NIL(open(TAGS_PER_CONNECTION + 1));
    EXPECT_EQ(this->controller.connections(), 2);
    for (const auto &handle: handles)
        ASSERT_NIL(handle->error());
}

/// @brief it should read the product name and revision of the controller.
TEST_F(ClientTest, Identity) {
    const auto handle = this->client->open_identity();
    ASSERT_NIL(this->client->wait());
    ASSERT_NIL(handle->error());
    const auto identity = ASSERT_NIL_P(read_identity(*handle));
    EXPECT_EQ(identity.product, "1756-L83E/B");
    EXPECT_EQ(identity.major_revision, 33);
    EXPECT_EQ(identity.minor_revision, 11);
}

/// @brief it should not report an identity before the controller answers.
TEST_F(ClientTest, IdentityWhileOff) {
    this->controller.stop();
    const auto handle = this->client->open_identity();
    ASSERT_OCCURRED_AS(this->client->wait(), errors::UNREACHABLE);
    EXPECT_TRUE(handle->pending());
    this->controller.start();
    ASSERT_EVENTUALLY_FALSE_WITH_TIMEOUT(
        handle->pending(),
        std::chrono::seconds(20),
        std::chrono::milliseconds(10)
    );
    ASSERT_NIL(handle->error());
    EXPECT_EQ(ASSERT_NIL_P(read_identity(*handle)).product, "1756-L83E/B");
}

/// @brief it should list the tags of the controller and the members of a structure.
TEST_F(ClientTest, Lists) {
    constexpr std::uint16_t REAL = 0xCA;
    this->controller.list("", {{"Speed", REAL}});
    this->controller.set_layout(0x123, "Motor", {{"Torque", REAL}});
    const auto tags = this->client->open_tags();
    const auto members = this->client->open_members(0x123);
    ASSERT_NIL(this->client->wait());
    ASSERT_NIL(tags->error());
    ASSERT_NIL(members->error());
    EXPECT_NE(tags->text().find("\"Speed\""), std::string::npos);
    EXPECT_NE(members->text().find("\"Torque\""), std::string::npos);
}

/// @brief it should give up after the timeout of the caller.
TEST_F(ClientTest, WaitTimeout) {
    this->controller.set_silent(true);
    const auto handle = this->client->open("Count");
    const auto start = std::chrono::steady_clock::now();
    ASSERT_OCCURRED_AS(
        this->client->wait(std::chrono::milliseconds(50)),
        errors::UNREACHABLE
    );
    EXPECT_LT(std::chrono::steady_clock::now() - start, REQUEST_TIMEOUT);
}

/// @brief it should refuse data that is not an identity.
TEST_F(ClientTest, NotIdentity) {
    const auto handle = this->client->open("Count");
    ASSERT_NIL(this->client->wait());
    ASSERT_OCCURRED_AS_P(read_identity(*handle), errors::REFUSED);
}
}
