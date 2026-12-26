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
#include <numeric>
#include <string>
#include <vector>

#include "gtest/gtest.h"
#include "libplctag/lib/libplctag.h"

#include "x/cpp/testutil/testutil.h"

#include "driver/logix/testutil/controller.h"

namespace driver::logix::testutil {
namespace {
/// @brief the largest reply on a connection of 4002 bytes.
constexpr std::size_t LIMIT = 4000;
/// @brief bounds each library call. Only a hang or a tested silence reaches it.
constexpr int TIMEOUT_MS = 5000;

/// @brief one tag that libplctag reads and writes on a controller.
class Handle {
public:
    std::int32_t id;

    Handle(
        const Controller &controller,
        const std::string &name,
        const std::string &extra = "",
        const int timeout = TIMEOUT_MS
    ):
        id(plc_tag_create(
            ("protocol=ab-eip&plc=ControlLogix&gateway=127.0.0.1:" +
             std::to_string(controller.port()) + "&path=1,0&name=" + name + extra)
                .c_str(),
            timeout
        )) {}

    ~Handle() {
        if (this->id > 0) plc_tag_destroy(this->id);
    }

    Handle(const Handle &) = delete;
    Handle &operator=(const Handle &) = delete;
    Handle(Handle &&) = delete;
    Handle &operator=(Handle &&) = delete;

    [[nodiscard]] int read(const int timeout = TIMEOUT_MS) const {
        return plc_tag_read(this->id, timeout);
    }

    [[nodiscard]] int write(const int timeout = TIMEOUT_MS) const {
        return plc_tag_write(this->id, timeout);
    }
};
}

/// @brief it should answer the Read Tag example of 1756-PM020 byte for byte.
TEST(Controller, testReadTagExample) {
    Controller controller;
    controller.set<std::int32_t>("TotalCount", 534);
    const Bytes request{
        0x4C,
        0x06,
        0x91,
        0x0A,
        0x54,
        0x6F,
        0x74,
        0x61,
        0x6C,
        0x43,
        0x6F,
        0x75,
        0x6E,
        0x74,
        0x01,
        0x00
    };
    const Bytes expected{0xCC, 0x00, 0x00, 0x00, 0xC4, 0x00, 0x16, 0x02, 0x00, 0x00};
    EXPECT_EQ(controller.answer(request, LIMIT), expected);
    EXPECT_EQ(controller.requests(Service::READ_TAG), 1);
    EXPECT_EQ(controller.paths(), std::vector<std::string>{"totalcount"});
}

/// @brief it should answer the Write Tag example of 1756-PM020 and store the value.
TEST(Controller, testWriteTagExample) {
    Controller controller;
    controller.set<std::int32_t>("CartonSize", 0);
    const Bytes request{0x4D, 0x06, 0x91, 0x0A, 0x43, 0x61, 0x72, 0x74,
                        0x6F, 0x6E, 0x53, 0x69, 0x7A, 0x65, 0xC4, 0x00,
                        0x01, 0x00, 0x0E, 0x00, 0x00, 0x00};
    const Bytes expected{0xCD, 0x00, 0x00, 0x00};
    EXPECT_EQ(controller.answer(request, LIMIT), expected);
    EXPECT_EQ(controller.get<std::int32_t>("CartonSize"), std::vector{14});
}

/// @brief it should answer the Read Modify Write Tag example of 1756-PM020, which sets
/// bit 2 and resets bit 5.
TEST(Controller, testReadModifyWriteTagExample) {
    Controller controller;
    controller.set<std::int32_t>("ControlWord", 0b100001);
    const Bytes request{0x4E, 0x07, 0x91, 0x0B, 0x43, 0x6F, 0x6E, 0x74, 0x72,
                        0x6F, 0x6C, 0x57, 0x6F, 0x72, 0x64, 0x00, 0x04, 0x00,
                        0x04, 0x00, 0x00, 0x00, 0xDF, 0xFF, 0xFF, 0xFF};
    const Bytes expected{0xCE, 0x00, 0x00, 0x00};
    EXPECT_EQ(controller.answer(request, LIMIT), expected);
    EXPECT_EQ(controller.get<std::int32_t>("ControlWord"), std::vector{0b000101});
}

/// @brief it should say what product it is.
TEST(Controller, testIdentity) {
    Controller controller({.product = "5069-L306ER/A"});
    const Bytes request{0x01, 0x02, 0x20, 0x01, 0x24, 0x01};
    const auto answer = controller.answer(request, LIMIT);
    ASSERT_EQ(answer.size(), 33);
    EXPECT_EQ((Bytes(answer.begin(), answer.begin() + 4)), (Bytes{0x81, 0, 0, 0}));
    EXPECT_EQ((Bytes(answer.begin() + 10, answer.begin() + 12)), (Bytes{33, 11}));
    EXPECT_EQ(answer[18], 13);
    EXPECT_EQ(std::string(answer.begin() + 19, answer.begin() + 32), "5069-L306ER/A");
}

/// @brief it should answer the Multiple Service Packet example of 1756-PM020.
TEST(Controller, testMultipleServicePacketExample) {
    Controller controller;
    controller.set<std::int32_t>("parts", 42);
    controller.set<std::int32_t>("ControlWord", 476);
    const Bytes request{0x0A, 0x02, 0x20, 0x02, 0x24, 0x01, 0x02, 0x00, 0x06,
                        0x00, 0x12, 0x00, 0x4C, 0x04, 0x91, 0x05, 0x70, 0x61,
                        0x72, 0x74, 0x73, 0x00, 0x01, 0x00, 0x4C, 0x07, 0x91,
                        0x0B, 0x43, 0x6F, 0x6E, 0x74, 0x72, 0x6F, 0x6C, 0x57,
                        0x6F, 0x72, 0x64, 0x00, 0x01, 0x00};
    const Bytes expected{0x8A, 0x00, 0x00, 0x00, 0x02, 0x00, 0x06, 0x00, 0x10, 0x00,
                         0xCC, 0x00, 0x00, 0x00, 0xC4, 0x00, 0x2A, 0x00, 0x00, 0x00,
                         0xCC, 0x00, 0x00, 0x00, 0xC4, 0x00, 0xDC, 0x01, 0x00, 0x00};
    EXPECT_EQ(controller.answer(request, LIMIT), expected);
    EXPECT_EQ(controller.requests(Service::MULTIPLE), 1);
    EXPECT_EQ(controller.requests(Service::READ_TAG), 2);
}

/// @brief it should report one failed request of a packet without failing the others.
TEST(Controller, testMultipleServicePacketWithFailure) {
    Controller controller;
    controller.set<std::int32_t>("b", 7);
    const Bytes request{0x0A, 0x02, 0x20, 0x02, 0x24, 0x01, 0x02, 0x00, 0x06, 0x00,
                        0x0E, 0x00, 0x4C, 0x02, 0x91, 0x01, 0x61, 0x00, 0x01, 0x00,
                        0x4C, 0x02, 0x91, 0x01, 0x62, 0x00, 0x01, 0x00};
    const Bytes expected{0x8A, 0x00, 0x1E, 0x00, 0x02, 0x00, 0x06, 0x00, 0x0C,
                         0x00, 0xCC, 0x00, 0x05, 0x01, 0x00, 0x00, 0xCC, 0x00,
                         0x00, 0x00, 0xC4, 0x00, 0x07, 0x00, 0x00, 0x00};
    EXPECT_EQ(controller.answer(request, LIMIT), expected);
}

/// @brief it should answer each refused request with the status that 1756-PM020 names.
TEST(Controller, testRefusals) {
    Controller controller;
    controller.set("a", std::vector<std::int32_t>{1, 2});
    controller.set<std::int32_t>("d", 3);
    controller.deny("d");
    const auto expect = [&](const Bytes &request, const Bytes &reply) {
        EXPECT_EQ(controller.answer(request, LIMIT), reply);
    };
    // A tag that does not exist.
    expect({0x4C, 0x02, 0x91, 0x01, 0x7A, 0x00, 0x01, 0x00}, {0xCC, 0, 5, 1, 0, 0});
    // An index past the end of the array.
    expect(
        {0x4C, 0x03, 0x91, 0x01, 0x61, 0x00, 0x28, 0x02, 0x01, 0x00},
        {0xCC, 0, 5, 1, 0, 0}
    );
    // An unknown path segment.
    expect({0x4C, 0x01, 0x55, 0x00, 0x01, 0x00}, {0xCC, 0, 4, 1, 0, 0});
    // A count past the end of the array.
    expect(
        {0x4C, 0x02, 0x91, 0x01, 0x61, 0x00, 0x03, 0x00},
        {0xCC, 0, 0xFF, 1, 0x05, 0x21}
    );
    // A request with no count, and one with a byte too many.
    expect({0x4C, 0x02, 0x91, 0x01, 0x61, 0x00}, {0xCC, 0, 0x13, 0});
    expect({0x4C, 0x02, 0x91, 0x01, 0x61, 0x00, 1, 0, 0}, {0xCC, 0, 0x15, 0});
    // A tag without external access.
    expect({0x4C, 0x02, 0x91, 0x01, 0x64, 0x00, 0x01, 0x00}, {0xCC, 0, 0x0F, 0});
    // A write of a REAL to a DINT.
    expect(
        {0x4D, 0x02, 0x91, 0x01, 0x61, 0x00, 0xCA, 0x00, 0x01, 0x00, 0, 0, 0, 0},
        {0xCD, 0, 0xFF, 1, 0x07, 0x21}
    );
    // A mask larger than the element.
    expect({0x4E, 0x02, 0x91, 0x01, 0x61, 0x00, 0x08, 0x00}, {0xCE, 0, 3, 0});
    // An unknown service.
    expect({0x4B, 0x02, 0x91, 0x01, 0x61, 0x00}, {0xCB, 0, 8, 0});
    EXPECT_EQ(controller.get<std::int32_t>("a"), (std::vector{1, 2}));
}

/// @brief it should split a read that does not fit the reply on a whole element.
TEST(Controller, testFragmentedRead) {
    Controller controller;
    controller.set("a", std::vector<std::int32_t>{1, 2, 3});
    const Bytes first{0x52, 0x02, 0x91, 0x01, 0x61, 0x00, 0x03, 0x00, 0, 0, 0, 0};
    const Bytes partial{0xD2, 0, 6, 0, 0xC4, 0, 1, 0, 0, 0, 2, 0, 0, 0};
    EXPECT_EQ(controller.answer(first, 17), partial);
    const Bytes second{0x52, 0x02, 0x91, 0x01, 0x61, 0x00, 0x03, 0x00, 8, 0, 0, 0};
    const Bytes rest{0xD2, 0, 0, 0, 0xC4, 0, 3, 0, 0, 0};
    EXPECT_EQ(controller.answer(second, 17), rest);
}

/// @brief it should refuse a tag whose values do not fit its dimensions.
TEST(Controller, testInvalidDimensions) {
    Controller controller;
    EXPECT_THROW(
        controller.set("a", std::vector<float>{1, 2, 3}, {2, 2}),
        std::invalid_argument
    );
    EXPECT_THROW(
        controller.set_bits("b", std::vector<bool>(33)),
        std::invalid_argument
    );
}

/// @brief it should serve every kind of address to a real client.
TEST(Controller, testServesLibrary) {
    Controller controller;
    controller.set("Rate", 2.5f);
    controller.set<std::int16_t>("Program:Main.Count", -3);
    controller.set("Motors[1].Temperatures", std::vector<double>{1.5, 2.5, 3.5});
    controller.set("Grid", std::vector<std::int32_t>{1, 2, 3, 4, 5, 6}, {2, 3});
    controller.start();

    const Handle rate(controller, "rate");
    ASSERT_EQ(rate.read(), PLCTAG_STATUS_OK);
    EXPECT_EQ(plc_tag_get_float32(rate.id, 0), 2.5f);
    const Handle count(controller, "Program:Main.Count");
    ASSERT_EQ(count.read(), PLCTAG_STATUS_OK);
    EXPECT_EQ(plc_tag_get_int16(count.id, 0), -3);
    const Handle member(controller, "Motors[1].Temperatures[1]", "&elem_count=2");
    ASSERT_EQ(member.read(), PLCTAG_STATUS_OK);
    EXPECT_EQ(plc_tag_get_float64(member.id, 0), 2.5);
    EXPECT_EQ(plc_tag_get_float64(member.id, 8), 3.5);
    const Handle grid(controller, "Grid[1,1]");
    ASSERT_EQ(grid.read(), PLCTAG_STATUS_OK);
    EXPECT_EQ(plc_tag_get_int32(grid.id, 0), 5);
    EXPECT_EQ(controller.connections(), 1);
}

/// @brief it should serve an array that needs more than one packet, both ways.
TEST(Controller, testServesLargeArray) {
    Controller controller;
    std::vector<std::int32_t> values(5000);
    // NOLINTNEXTLINE(modernize-use-ranges): macOS libc++ has no std::ranges::iota.
    std::iota(values.begin(), values.end(), 0);
    controller.set("Block", values);
    controller.start();
    const Handle block(controller, "Block", "&elem_count=5000");
    ASSERT_EQ(block.read(), PLCTAG_STATUS_OK);
    for (int i = 0; i < 5000; i++) {
        ASSERT_EQ(plc_tag_get_int32(block.id, i * 4), i);
        plc_tag_set_int32(block.id, i * 4, -i);
        values[i] = -i;
    }
    ASSERT_EQ(block.write(), PLCTAG_STATUS_OK);
    EXPECT_EQ(controller.get<std::int32_t>("Block"), values);
    EXPECT_GT(controller.requests(Service::READ_TAG_FRAGMENTED), 1);
    EXPECT_GT(controller.requests(Service::WRITE_TAG_FRAGMENTED), 1);
}

/// @brief it should serve a BOOL array as 32-bit words, and change one bit of a word.
TEST(Controller, testServesBoolArray) {
    Controller controller;
    std::vector<bool> bits(64);
    bits[33] = true;
    controller.set_bits("Bits", bits);
    controller.start();
    const Handle words(controller, "Bits", "&elem_count=2");
    ASSERT_EQ(words.read(), PLCTAG_STATUS_OK);
    EXPECT_EQ(plc_tag_get_uint32(words.id, 0), 0);
    EXPECT_EQ(plc_tag_get_uint32(words.id, 4), 2);
    const Handle bit(controller, "Bits[1].4");
    ASSERT_EQ(bit.read(), PLCTAG_STATUS_OK);
    ASSERT_EQ(plc_tag_set_bit(bit.id, 0, 1), PLCTAG_STATUS_OK);
    ASSERT_EQ(bit.write(), PLCTAG_STATUS_OK);
    bits[36] = true;
    EXPECT_EQ(controller.get_bits("Bits"), bits);
    EXPECT_EQ(controller.requests(Service::READ_MODIFY_WRITE), 1);
}

/// @brief it should take smaller connections when it refuses large ones.
TEST(Controller, testRefusesLargeConnections) {
    for (const std::uint16_t size: {504, 1000}) {
        Controller controller(Config{.max_connection_size = size});
        controller.set<std::int32_t>("Rate", 9);
        controller.start();
        const Handle rate(controller, "Rate");
        ASSERT_EQ(rate.read(), PLCTAG_STATUS_OK);
        EXPECT_EQ(plc_tag_get_int32(rate.id, 0), 9);
        EXPECT_EQ(controller.connections(), 1);
    }
}

/// @brief it should refuse a connection to another slot.
TEST(Controller, testRefusesWrongSlot) {
    Controller controller(Config{.slot = 2});
    controller.set<std::int32_t>("Rate", 9);
    controller.start();
    const Handle rate(controller, "Rate", "", 1000);
    EXPECT_LT(rate.id, 0);
    EXPECT_EQ(controller.connections(), 0);
    EXPECT_GE(controller.accepted(), 1);
}

/// @brief it should keep its port and its tags over a stop and a start.
TEST(Controller, testReturnsAfterStop) {
    Controller controller;
    controller.set<std::int32_t>("Rate", 1);
    controller.start();
    const auto port = controller.port();
    const Handle rate(controller, "Rate");
    ASSERT_EQ(rate.read(), PLCTAG_STATUS_OK);
    controller.stop();
    EXPECT_EQ(controller.connections(), 0);
    EXPECT_NE(rate.read(200), PLCTAG_STATUS_OK);
    controller.set<std::int32_t>("Rate", 2);
    controller.start();
    EXPECT_EQ(controller.port(), port);
    ASSERT_EVENTUALLY_EQ(rate.read(500), PLCTAG_STATUS_OK);
    EXPECT_EQ(plc_tag_get_int32(rate.id, 0), 2);
}

/// @brief it should let a client connect again after it drops the connections.
TEST(Controller, testDropConnections) {
    Controller controller;
    controller.set<std::int32_t>("Rate", 1);
    controller.start();
    const Handle rate(controller, "Rate");
    ASSERT_EQ(rate.read(), PLCTAG_STATUS_OK);
    controller.drop_connections();
    EXPECT_EQ(controller.connections(), 0);
    ASSERT_EVENTUALLY_EQ(rate.read(500), PLCTAG_STATUS_OK);
    EXPECT_EQ(controller.accepted(), 2);
}

/// @brief it should answer nothing while it is silent, and not act on a request then.
TEST(Controller, testSilent) {
    Controller controller;
    controller.set<std::int32_t>("Rate", 1);
    controller.start();
    const Handle rate(controller, "Rate");
    ASSERT_EQ(rate.read(), PLCTAG_STATUS_OK);
    controller.set_silent(true);
    plc_tag_set_int32(rate.id, 0, 5);
    EXPECT_EQ(rate.write(200), PLCTAG_ERR_TIMEOUT);
    controller.set_silent(false);
    // The library waits 2 s for a reply before it connects again.
    ASSERT_EVENTUALLY_EQ_WITH_TIMEOUT(
        rate.read(500),
        PLCTAG_STATUS_OK,
        std::chrono::seconds(10),
        std::chrono::milliseconds(10)
    );
    EXPECT_EQ(plc_tag_get_int32(rate.id, 0), 1);
}

/// @brief it should delay each answer.
TEST(Controller, testDelay) {
    Controller controller;
    controller.set<std::int32_t>("Rate", 1);
    controller.start();
    const Handle rate(controller, "Rate");
    ASSERT_EQ(rate.read(), PLCTAG_STATUS_OK);
    controller.set_delay(std::chrono::milliseconds(50));
    const auto start = std::chrono::steady_clock::now();
    ASSERT_EQ(rate.read(), PLCTAG_STATUS_OK);
    EXPECT_GE(std::chrono::steady_clock::now() - start, std::chrono::milliseconds(50));
}

/// @brief a read should fail with a type error after a tag changes type, instead of
/// returning the bytes of the new type as the old one. This checks our patch to
/// libplctag.
TEST(Controller, testLibraryNoticesTypeChange) {
    Controller controller;
    controller.set<std::int32_t>("Rate", 7);
    controller.start();
    const Handle old(controller, "Rate");
    ASSERT_EQ(old.read(), PLCTAG_STATUS_OK);
    controller.set("Rate", 2.5f);
    EXPECT_EQ(old.read(), PLCTAG_ERR_NO_MATCH);
    const Handle fresh(controller, "Rate");
    ASSERT_EQ(fresh.read(), PLCTAG_STATUS_OK);
    EXPECT_EQ(plc_tag_get_float32(fresh.id, 0), 2.5f);
}
}
