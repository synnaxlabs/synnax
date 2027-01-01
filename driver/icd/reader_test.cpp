// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <cmath>
#include <cstddef>
#include <cstdint>
#include <map>
#include <optional>
#include <string>
#include <utility>
#include <vector>

#include "gtest/gtest.h"
#include "nlohmann/json.hpp"

#include "client/cpp/channel/types.gen.h"
#include "client/cpp/enumeration/types.gen.h"
#include "client/cpp/icd/json.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/payload/number.h"
#include "x/cpp/telem/frame.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/codec/errors.h"
#include "driver/codec/json.h"
#include "driver/codec/testutil/fixture.h"
#include "driver/errors/errors.h"
#include "driver/icd/reader.h"

namespace driver::icd {
namespace {
const x::telem::Timestamp RECEIVED(1000);

using x::testutil::bytes;

/// @brief returns a channel of dt with key.
synnax::channel::Channel
channel(const synnax::channel::Key key, const x::telem::DataType &dt) {
    synnax::channel::Channel ch;
    ch.key = key;
    ch.data_type = dt;
    return ch;
}

/// @brief returns a virtual channel of dt with key.
synnax::channel::Channel
virtual_channel(const synnax::channel::Key key, const x::telem::DataType &dt) {
    auto ch = channel(key, dt);
    ch.is_virtual = true;
    return ch;
}

/// @brief returns the times of the time group at position group in fr, in
/// nanoseconds, or none when fr has no time for it.
std::vector<std::int64_t> times(const x::telem::Frame &fr, const std::uint32_t group) {
    std::vector<std::int64_t> out;
    if (fr.times == nullptr) return out;
    for (const auto &t: *fr.times)
        if (t.group == group) {
            const auto v = t.series.values<std::int64_t>();
            out.insert(out.end(), v.begin(), v.end());
        }
    return out;
}

/// @brief returns the number of times that fr holds.
std::size_t time_count(const x::telem::Frame &fr) {
    return fr.times == nullptr ? 0 : fr.times->size();
}

synnax::icd::FloatJSONField float_field(const std::string &name) {
    synnax::icd::FloatJSONField f;
    f.key = x::uuid::create();
    f.name = name;
    f.pointer = "/" + name;
    return f;
}

synnax::icd::TimestampJSONField time_field(const std::string &name = "t") {
    synnax::icd::TimestampJSONField f;
    f.key = x::uuid::create();
    f.name = name;
    f.pointer = "/" + name;
    f.time_format = "unix_ns";
    return f;
}

/// @brief returns a delimited text field named name at position.
synnax::icd::DelimitedTextField
delimited(const std::string &name, const std::uint32_t position) {
    synnax::icd::DelimitedTextField f;
    f.key = x::uuid::create();
    f.name = name;
    f.position = position;
    return f;
}

/// @brief returns an unsigned binary field named name in the byte at offset that the
/// multiplexor mux selects with value, or that no multiplexor selects.
synnax::icd::UnsignedBinaryField byte_field(
    const std::string &name,
    const std::uint16_t offset,
    const std::optional<synnax::icd::FieldKey> mux = std::nullopt,
    const std::int32_t value = 0
) {
    synnax::icd::UnsignedBinaryField f;
    f.key = x::uuid::create();
    f.name = name;
    f.start_bit = offset * 8;
    f.multiplexor = mux;
    if (mux.has_value()) f.multiplex_values = {value};
    return f;
}

/// @brief Config holds what Reader::create takes: the reads, the ICD that holds their
/// messages, their channels, and the enumerations of their fields.
struct Config {
    std::vector<synnax::icd::ReadMessage> reads;
    synnax::icd::ICD ic;
    std::map<synnax::channel::Key, synnax::channel::Channel> channels;
    codec::Enumerations enumerations;

    /// @brief adds f to the first message, whose payload is a Payload, and binds it to
    /// ch.
    template<typename Payload = synnax::icd::JSONPayload, typename Field>
    void bind(const Field &f, const synnax::channel::Channel &ch) {
        std::get<Payload>(this->ic.messages[0].payload).fields.push_back(f);
        this->reads[0].bindings.push_back(
            {.field = synnax::icd::base(f).key, .channel = ch.key}
        );
        this->channels.insert_or_assign(ch.key, ch);
    }

    /// @brief adds the reads, messages, and channels of other.
    void join(const Config &other) {
        this->reads.insert(this->reads.end(), other.reads.begin(), other.reads.end());
        this->ic.messages.insert(
            this->ic.messages.end(),
            other.ic.messages.begin(),
            other.ic.messages.end()
        );
        this->channels.insert(other.channels.begin(), other.channels.end());
        this->enumerations.insert(other.enumerations.begin(), other.enumerations.end());
    }

    /// @brief adds f to the first message, whose payload is JSON, and makes it the
    /// time field with no binding.
    void time(const synnax::icd::TimestampJSONField &f) {
        std::get<synnax::icd::JSONPayload>(this->ic.messages[0].payload)
            .fields.emplace_back(f);
        this->reads[0].time = f.key;
    }

    [[nodiscard]] std::pair<Reader, x::errors::Error>
    create(const std::uint32_t first_group = 0) const {
        return Reader::create(
            {{.ic = this->ic, .reads = this->reads}},
            this->channels,
            this->enumerations,
            first_group
        );
    }
};

/// @brief returns a config that reads a message named name with payload and no
/// bindings.
Config message(const std::string &name, const synnax::icd::Payload &payload) {
    synnax::icd::Message m;
    m.key = x::uuid::create();
    m.name = name;
    m.payload = payload;
    Config e{.reads = {{.message = m.key}}};
    e.ic.name = "sensors";
    e.ic.messages = {m};
    return e;
}

/// @brief returns a config that reads a JSON message named name whose field v writes
/// to ch.
Config reading(
    const std::string &name = "reading",
    const synnax::channel::Channel &ch = channel(2, x::telem::FLOAT64_T)
) {
    auto e = message(name, synnax::icd::JSONPayload{});
    e.bind(float_field("v"), ch);
    return e;
}

/// @brief returns a config whose field v writes to channel 2, and whose field w writes
/// to channel 3.
Config two_channels() {
    auto e = reading();
    e.bind(float_field("w"), channel(3, x::telem::FLOAT64_T));
    return e;
}

/// @brief returns a config whose field v writes to channel 2, and whose field t gives
/// the time.
Config timed() {
    auto e = reading();
    e.time(time_field());
    return e;
}

/// @brief returns a config that reads the documents whose type is type, as a message
/// named type whose field v writes to ch.
Config matching(
    const std::string &type,
    const synnax::channel::Channel &ch = channel(2, x::telem::FLOAT64_T)
) {
    auto e = reading(type, ch);
    synnax::icd::StringJSONMatch match;
    match.pointer = "/type";
    match.value = type;
    std::get<synnax::icd::JSONPayload>(e.ic.messages[0].payload).match = match;
    return e;
}

/// @brief returns a config that reads a binary message named frame whose first byte v
/// writes to channel 2.
Config frame() {
    auto e = message("frame", synnax::icd::BinaryPayload{});
    e.bind<synnax::icd::BinaryPayload>(
        byte_field("v", 0),
        channel(2, x::telem::FLOAT64_T)
    );
    return e;
}

/// @brief returns a config that reads a binary message named frame with the CAN
/// identifier id, whose first byte v writes to channel 2.
Config can_frame(const std::uint32_t id) {
    auto e = frame();
    synnax::icd::CANIdentifier can;
    can.id = id;
    std::get<synnax::icd::BinaryPayload>(e.ic.messages[0].payload).identifier = can;
    return e;
}

/// @brief returns a config that reads a binary message named frame with a multiplexor
/// in its first byte, and returns the key of the multiplexor.
std::pair<Config, synnax::icd::FieldKey> multiplexed() {
    auto e = message("frame", synnax::icd::BinaryPayload{});
    const auto mux = byte_field("mux", 0);
    std::get<synnax::icd::BinaryPayload>(e.ic.messages[0].payload)
        .fields.emplace_back(mux);
    return {e, mux.key};
}

/// @brief returns a config that reads a binary message named frame in two time groups:
/// its second byte writes to channel 2 when its first byte is 1, and its third byte
/// always writes to channel 3.
Config two_groups() {
    auto [e, mux] = multiplexed();
    e.bind<synnax::icd::BinaryPayload>(
        byte_field("a", 1, mux, 1),
        channel(2, x::telem::FLOAT64_T)
    );
    e.bind<synnax::icd::BinaryPayload>(
        byte_field("b", 2),
        channel(3, x::telem::FLOAT64_T)
    );
    return e;
}
}

/// @brief it should read a binary frame into the channels of its message, timed by
/// its arrival.
TEST(Reader, ReadsBinaryMessage) {
    auto r = ASSERT_NIL_P(frame().create());
    x::telem::Frame fr(2);
    const std::vector<std::uint8_t> payload{7};
    ASSERT_EQ(ASSERT_NIL_P(r.read(payload, RECEIVED, fr)), 0U);
    ASSERT_EQ(*fr.channels, (std::vector<std::uint32_t>{2}));
    ASSERT_EQ(times(fr, 0), (std::vector{RECEIVED.nanoseconds()}));
    ASSERT_EQ(fr.at<double>(2, 0), 7.0);
}

/// @brief it should read a CAN frame into the channels of the message of its
/// identifier.
TEST(Reader, ReadsCANFrameOfItsIdentifier) {
    auto r = ASSERT_NIL_P(can_frame(0x123).create());
    x::telem::Frame fr(2);
    const std::vector<std::uint8_t> payload{7};
    ASSERT_EQ(ASSERT_NIL_P(r.read(0x123, false, payload, RECEIVED, fr)), 0U);
    ASSERT_EQ(*fr.channels, (std::vector<std::uint32_t>{2}));
    ASSERT_EQ(times(fr, 0), (std::vector{RECEIVED.nanoseconds()}));
    ASSERT_EQ(fr.at<double>(2, 0), 7.0);
}

/// @brief it should add nothing for a CAN frame whose identifier matches no message.
TEST(Reader, ReturnsNothingForCANFrameOfOtherIdentifier) {
    auto r = ASSERT_NIL_P(can_frame(0x123).create());
    x::telem::Frame fr(2);
    const std::vector<std::uint8_t> payload{7};
    ASSERT_FALSE(ASSERT_NIL_P(r.read(0x124, false, payload, RECEIVED, fr)).has_value());
    ASSERT_FALSE(ASSERT_NIL_P(r.read(0x123, true, payload, RECEIVED, fr)).has_value());
    ASSERT_TRUE(fr.empty());
    ASSERT_EQ(time_count(fr), 0U);
}

/// @brief it should reject a CAN frame when its messages are not binary.
TEST(Reader, RejectsCANFrameForMessagesThatAreNotBinary) {
    auto r = ASSERT_NIL_P(reading().create());
    x::telem::Frame fr(2);
    const std::vector<std::uint8_t> payload{7};
    ASSERT_OCCURRED_AS_P(
        r.read(0x123, false, payload, RECEIVED, fr),
        x::errors::VALIDATION
    );
    ASSERT_TRUE(fr.empty());
}

/// @brief it should read a text line into the channels of its message.
TEST(Reader, ReadsTextMessage) {
    auto e = message("line", synnax::icd::TextPayload{});
    e.bind<synnax::icd::TextPayload>(
        delimited("v", 1),
        channel(2, x::telem::FLOAT64_T)
    );
    auto r = ASSERT_NIL_P(e.create());
    x::telem::Frame fr(2);
    ASSERT_EQ(ASSERT_NIL_P(r.read(bytes("oven, 21.5"), RECEIVED, fr)), 0U);
    ASSERT_EQ(*fr.channels, (std::vector<std::uint32_t>{2}));
    ASSERT_EQ(fr.at<double>(2, 0), 21.5);
}

/// @brief it should write the time and the channels of a group only when the
/// multiplexors of the frame select their fields.
TEST(Reader, WritesOnlySelectedGroups) {
    auto [e, mux] = multiplexed();
    e.bind<synnax::icd::BinaryPayload>(
        byte_field("a", 1, mux, 1),
        channel(2, x::telem::FLOAT64_T)
    );
    e.bind<synnax::icd::BinaryPayload>(
        byte_field("b", 1, mux, 2),
        channel(3, x::telem::FLOAT64_T)
    );
    auto r = ASSERT_NIL_P(e.create());
    x::telem::Frame first(2);
    ASSERT_NIL_P(r.read(std::vector<std::uint8_t>{1, 7}, RECEIVED, first));
    ASSERT_EQ(*first.channels, (std::vector<std::uint32_t>{2}));
    ASSERT_EQ(times(first, 0), (std::vector{RECEIVED.nanoseconds()}));
    ASSERT_EQ(time_count(first), 1U);
    ASSERT_EQ(first.at<double>(2, 0), 7.0);
    x::telem::Frame second(2);
    ASSERT_NIL_P(r.read(std::vector<std::uint8_t>{2, 9}, RECEIVED, second));
    ASSERT_EQ(*second.channels, (std::vector<std::uint32_t>{3}));
    ASSERT_EQ(times(second, 1), (std::vector{RECEIVED.nanoseconds()}));
    ASSERT_EQ(time_count(second), 1U);
    ASSERT_EQ(second.at<double>(3, 0), 9.0);
}

/// @brief it should write a multiplexed field that has a default in every frame.
TEST(Reader, WritesMultiplexedFieldWithDefault) {
    auto [e, mux] = multiplexed();
    auto a = byte_field("a", 1, mux, 1);
    a.default_ = x::payload::Unsigned{5};
    e.bind<synnax::icd::BinaryPayload>(a, channel(2, x::telem::FLOAT64_T));
    e.bind<synnax::icd::BinaryPayload>(
        byte_field("b", 2),
        channel(3, x::telem::FLOAT64_T)
    );
    auto r = ASSERT_NIL_P(e.create());
    x::telem::Frame fr(3);
    ASSERT_NIL_P(r.read(std::vector<std::uint8_t>{2, 7, 9}, RECEIVED, fr));
    ASSERT_EQ(*fr.channels, (std::vector<std::uint32_t>{2, 3}));
    ASSERT_EQ(fr.at<double>(2, 0), 5.0);
    ASSERT_EQ(fr.at<double>(3, 0), 9.0);
}

/// @brief it should add no series for a virtual channel whose field the multiplexors of
/// a frame do not select.
TEST(Reader, AddsNoSeriesForUnselectedVirtualChannel) {
    auto [e, mux] = multiplexed();
    e.bind<synnax::icd::BinaryPayload>(
        byte_field("a", 1, mux, 1),
        virtual_channel(2, x::telem::FLOAT64_T)
    );
    e.bind<synnax::icd::BinaryPayload>(
        byte_field("b", 2),
        channel(3, x::telem::FLOAT64_T)
    );
    auto r = ASSERT_NIL_P(e.create());
    x::telem::Frame fr(2);
    ASSERT_NIL_P(r.read(std::vector<std::uint8_t>{2, 7, 9}, RECEIVED, fr));
    ASSERT_EQ(*fr.channels, (std::vector<std::uint32_t>{3}));
}

/// @brief it should reject a time field that is not a timestamp field.
TEST(Reader, RejectsTimeFieldThatIsNotTimestamp) {
    auto e = message("frame", synnax::icd::BinaryPayload{});
    const auto t = byte_field("t", 0);
    e.bind<synnax::icd::BinaryPayload>(t, channel(1, x::telem::TIMESTAMP_T));
    e.reads[0].time = t.key;
    const auto err = e.create().second;
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    ASSERT_EQ(err.data(), "message frame: the time field t must be a timestamp field");
}

/// @brief it should reject a binary field on a timestamp channel.
TEST(Reader, RejectsBinaryFieldOnTimestampChannel) {
    auto e = message("frame", synnax::icd::BinaryPayload{});
    e.bind<synnax::icd::BinaryPayload>(
        byte_field("t", 0),
        channel(1, x::telem::TIMESTAMP_T)
    );
    const auto err = e.create().second;
    ASSERT_OCCURRED_AS(err, codec::CONFIG_ERROR);
    ASSERT_EQ(
        err.data(),
        "message frame: field t: cannot write unsigned values to timestamp channels"
    );
}

/// @brief it should group and read a multiplexed message as the Core does, whose Source
/// spec reads the same fixture.
TEST(Reader, ReadsMultiplexedMessageAsTheCoreDoes) {
    const auto doc = nlohmann::json::parse(
        codec::testutil::read_fixture(
            "core/pkg/service/icd/testdata/read/multiplexed.json"
        )
    );
    x::json::Parser parser(doc["message"]);
    const auto msg = synnax::icd::Message::parse(parser);
    ASSERT_NIL(parser.error());
    ASSERT_FALSE(doc["cases"].empty());
    for (const auto &c: doc["cases"]) {
        SCOPED_TRACE(c["name"].get<std::string>());
        Config e{.reads = {{.message = msg.key}}};
        e.ic.name = "bus";
        e.ic.messages = {msg};
        for (const auto &b: c["bindings"]) {
            auto ch = channel(
                b["channel"].get<synnax::channel::Key>(),
                x::telem::FLOAT64_T
            );
            ch.is_virtual = b["virtual"].get<bool>();
            e.reads[0].bindings.push_back({
                .field = ASSERT_NIL_P(
                    x::uuid::UUID::parse(b["field"].get<std::string>())
                ),
                .channel = ch.key,
            });
            e.channels.insert_or_assign(ch.key, ch);
        }
        auto r = ASSERT_NIL_P(e.create());
        const auto groups = r.time_groups();
        ASSERT_EQ(groups, c["groups"].get<std::vector<std::vector<std::uint32_t>>>());
        // One frame takes each payload at a time of its own, so a group that took the
        // time of a payload that does not select it would hold one too many.
        x::telem::Frame all(e.channels.size());
        std::vector<std::vector<std::int64_t>> expected(groups.size());
        auto at = RECEIVED;
        for (const auto &p: c["payloads"]) {
            SCOPED_TRACE(p["hex"].get<std::string>());
            const auto payload = codec::testutil::bytes_at(p.dump(), "/hex");
            x::telem::Frame fr(e.channels.size());
            ASSERT_NIL_P(r.read(payload, at, fr));
            auto written = *fr.channels;
            std::ranges::sort(written);
            ASSERT_EQ(written, p["channels"].get<std::vector<std::uint32_t>>());
            ASSERT_NIL_P(r.read(payload, at, all, c["payloads"].size()));
            for (std::size_t g = 0; g < groups.size(); g++)
                if (std::ranges::contains(written, groups[g][0]))
                    expected[g].push_back(at.nanoseconds());
            at = at + x::telem::SECOND;
        }
        for (std::size_t g = 0; g < groups.size(); g++)
            ASSERT_EQ(times(all, static_cast<std::uint32_t>(g)), expected[g]);
    }
}

/// @brief it should time the groups of a message as the Core does, whose Source spec
/// reads the same fixture.
TEST(Reader, StampsGroupsOfMessageAsTheCoreDoes) {
    using Written = std::vector<
        std::pair<std::vector<synnax::channel::Key>, std::vector<std::int64_t>>>;
    const auto parse_key = [](const nlohmann::json &j) {
        return ASSERT_NIL_P(x::uuid::UUID::parse(j.get<std::string>()));
    };
    const auto doc = nlohmann::json::parse(
        codec::testutil::read_fixture("core/pkg/service/icd/testdata/read/time.json")
    );
    x::json::Parser parser(doc["message"]);
    const auto msg = synnax::icd::Message::parse(parser);
    ASSERT_NIL(parser.error());
    ASSERT_FALSE(doc["cases"].empty());
    for (const auto &c: doc["cases"]) {
        SCOPED_TRACE(c["name"].get<std::string>());
        Config e{.reads = {{.message = msg.key}}};
        e.ic.name = "plant";
        e.ic.messages = {msg};
        if (c.contains("time")) e.reads[0].time = parse_key(c["time"]);
        for (const auto &b: c["bindings"]) {
            synnax::channel::Channel ch;
            ch.key = b["channel"].get<synnax::channel::Key>();
            ch.data_type = x::telem::DataType(b["data_type"].get<std::string>());
            ch.is_virtual = b["virtual"].get<bool>();
            e.reads[0].bindings.push_back(
                {.field = parse_key(b["field"]), .channel = ch.key}
            );
            e.channels.insert_or_assign(ch.key, ch);
        }
        for (const auto &p: c["payloads"]) {
            const auto payload = p["json"].get<std::string>();
            SCOPED_TRACE(payload);
            // A new reader for each payload, since one drops a time that it wrote.
            auto r = ASSERT_NIL_P(e.create());
            x::telem::Frame fr(e.channels.size());
            ASSERT_NIL_P(r.read(bytes(payload), RECEIVED, fr));
            Written written;
            const auto groups = r.time_groups();
            for (std::size_t g = 0; g < groups.size(); g++)
                if (auto t = times(fr, static_cast<std::uint32_t>(g)); !t.empty())
                    written.emplace_back(groups[g], std::move(t));
            Written expected;
            for (const auto &g: p["groups"])
                expected.emplace_back(
                    g["channels"].get<std::vector<synnax::channel::Key>>(),
                    std::vector{
                        g["time"].is_null() ? RECEIVED.nanoseconds()
                                            : g["time"].get<std::int64_t>()
                    }
                );
            ASSERT_EQ(written, expected);
        }
    }
}

/// @brief it should add one sample for each channel of a message, timed by the time
/// the response arrived.
TEST(Reader, StampsSamplesOnArrival) {
    auto r = ASSERT_NIL_P(reading().create());
    x::telem::Frame fr(2);
    ASSERT_NIL_P(r.read(bytes(R"({"v": 1.5})"), RECEIVED, fr));
    ASSERT_EQ(*fr.channels, (std::vector<std::uint32_t>{2}));
    ASSERT_EQ(times(fr, 0), (std::vector{RECEIVED.nanoseconds()}));
    ASSERT_EQ(fr.series->at(0).values<double>(), (std::vector{1.5}));
}

/// @brief it should read a string field into a string channel.
TEST(Reader, ReadsStringField) {
    auto e = message("reading", synnax::icd::JSONPayload{});
    synnax::icd::StringJSONField f;
    f.key = x::uuid::create();
    f.name = "s";
    f.pointer = "/s";
    e.bind(f, channel(2, x::telem::STRING_T));
    auto r = ASSERT_NIL_P(e.create());
    x::telem::Frame fr(2);
    ASSERT_NIL_P(r.read(bytes(R"({"s": "outlet valve open"})"), RECEIVED, fr));
    ASSERT_EQ(
        fr.series->at(0).strings(),
        (std::vector<std::string>{"outlet valve open"})
    );
}

/// @brief it should read the word of a field as the value of its entry.
TEST(Reader, ReadsWordAsValueOfEntry) {
    const synnax::enumeration::Enumeration valve{
        .key = x::uuid::create(),
        .name = "Valve",
        .entries = {{.key = "open", .value = 1, .name = "Open"}},
    };
    auto e = message("reading", synnax::icd::JSONPayload{});
    auto f = float_field("pos");
    f.states = synnax::icd::States{
        .enumeration = valve.key,
        .words = {{.text = "OPEN", .entry = "open"}},
    };
    e.bind(f, channel(2, x::telem::FLOAT64_T));
    e.enumerations = {{valve.key, valve}};
    auto r = ASSERT_NIL_P(e.create());
    x::telem::Frame fr(2);
    ASSERT_NIL_P(r.read(bytes(R"({"pos": "OPEN"})"), RECEIVED, fr));
    ASSERT_EQ(fr.series->at(0).values<double>(), (std::vector{1.0}));
}

/// @brief it should add the samples of a read to the series and the time that the
/// frame holds.
TEST(Reader, AppendsToSeriesInFrame) {
    auto r = ASSERT_NIL_P(frame().create());
    x::telem::Frame fr;
    const auto later = RECEIVED + x::telem::NANOSECOND;
    ASSERT_NIL_P(r.read(std::vector<std::uint8_t>{7}, RECEIVED, fr, 2));
    ASSERT_NIL_P(r.read(std::vector<std::uint8_t>{9}, later, fr, 2));
    ASSERT_EQ(*fr.channels, (std::vector<std::uint32_t>{2}));
    ASSERT_EQ(time_count(fr), 1U);
    ASSERT_EQ(times(fr, 0), (std::vector{RECEIVED.nanoseconds(), later.nanoseconds()}));
    ASSERT_EQ(fr.series->at(0).values<double>(), (std::vector{7.0, 9.0}));
}

/// @brief it should add the samples of a read to the series and the times of a frame
/// that holds them in another order than the frame of the read before.
TEST(Reader, AppendsToSeriesInReorderedFrame) {
    auto r = ASSERT_NIL_P(two_groups().create());
    x::telem::Frame first;
    ASSERT_NIL_P(r.read(std::vector<std::uint8_t>{1, 1, 2}, RECEIVED, first, 2));
    ASSERT_EQ(*first.channels, (std::vector<std::uint32_t>{2, 3}));
    ASSERT_EQ((*first.times)[0].group, 0U);
    x::telem::Frame fr;
    fr.emplace(3, x::telem::Series(x::telem::FLOAT64_T, 2));
    fr.emplace(2, x::telem::Series(x::telem::FLOAT64_T, 2));
    fr.emplace_time(1, x::telem::Series(x::telem::TIMESTAMP_T, 2));
    fr.emplace_time(0, x::telem::Series(x::telem::TIMESTAMP_T, 2));
    const auto later = RECEIVED + x::telem::NANOSECOND;
    ASSERT_NIL_P(r.read(std::vector<std::uint8_t>{1, 3, 4}, later, fr, 2));
    ASSERT_EQ(*fr.channels, (std::vector<std::uint32_t>{3, 2}));
    ASSERT_EQ(fr.series->at(0).values<double>(), (std::vector{4.0}));
    ASSERT_EQ(fr.series->at(1).values<double>(), (std::vector{3.0}));
    ASSERT_EQ(time_count(fr), 2U);
    ASSERT_EQ(
        (*fr.times)[0].series.values<std::int64_t>(),
        (std::vector{later.nanoseconds()})
    );
    ASSERT_EQ(
        (*fr.times)[1].series.values<std::int64_t>(),
        (std::vector{later.nanoseconds()})
    );
}

/// @brief it should give the stored channels of a message one time, the arrival, when
/// the message has no time field, though it holds a timestamp field.
TEST(Reader, StampsChannelsTogetherOnArrival) {
    auto e = two_channels();
    e.bind(float_field("x"), virtual_channel(5, x::telem::FLOAT64_T));
    e.bind(time_field("u"), channel(6, x::telem::TIMESTAMP_T));
    auto r = ASSERT_NIL_P(e.create());
    ASSERT_EQ(
        r.time_groups(),
        (std::vector<std::vector<synnax::channel::Key>>{{2, 3, 6}})
    );
    x::telem::Frame fr(4);
    ASSERT_NIL_P(r.read(bytes(R"({"v": 1, "w": 2, "x": 3, "u": 7})"), RECEIVED, fr));
    ASSERT_EQ(*fr.channels, (std::vector<std::uint32_t>{2, 3, 5, 6}));
    ASSERT_EQ(time_count(fr), 1U);
    ASSERT_EQ(times(fr, 0), (std::vector{RECEIVED.nanoseconds()}));
    ASSERT_EQ(fr.at<double>(5, 0), 3.0);
    ASSERT_EQ(fr.at<std::int64_t>(6, 0), 7);
}

/// @brief it should time a message with a time field that writes a channel, and write
/// the field to that channel too. Another timestamp field is only data.
TEST(Reader, StampsChannelsWithTimeFieldOnChannel) {
    auto e = two_channels();
    const auto t = time_field();
    e.bind(t, channel(6, x::telem::TIMESTAMP_T));
    e.bind(time_field("u"), channel(7, x::telem::TIMESTAMP_T));
    e.reads[0].time = t.key;
    auto r = ASSERT_NIL_P(e.create());
    ASSERT_EQ(r.channels(), (std::vector<synnax::channel::Key>{2, 3, 6, 7}));
    ASSERT_EQ(
        r.time_groups(),
        (std::vector<std::vector<synnax::channel::Key>>{{2, 3, 6, 7}})
    );
    x::telem::Frame fr(4);
    ASSERT_NIL_P(r.read(bytes(R"({"v": 1, "w": 2, "t": 5, "u": 9})"), RECEIVED, fr));
    ASSERT_EQ(*fr.channels, (std::vector<std::uint32_t>{2, 3, 6, 7}));
    ASSERT_EQ(times(fr, 0), (std::vector<std::int64_t>{5}));
    ASSERT_EQ(fr.at<std::int64_t>(6, 0), 5);
    ASSERT_EQ(fr.at<std::int64_t>(7, 0), 9);
}

/// @brief it should time a message with a time field that no binding names.
TEST(Reader, StampsChannelsWithUnboundTimeField) {
    auto e = two_channels();
    e.time(time_field());
    auto r = ASSERT_NIL_P(e.create());
    ASSERT_EQ(r.channels(), (std::vector<synnax::channel::Key>{2, 3}));
    x::telem::Frame fr(2);
    ASSERT_NIL_P(r.read(bytes(R"({"v": 1, "w": 2, "t": 5})"), RECEIVED, fr));
    ASSERT_EQ(*fr.channels, (std::vector<std::uint32_t>{2, 3}));
    ASSERT_EQ(time_count(fr), 1U);
    ASSERT_EQ(times(fr, 0), (std::vector<std::int64_t>{5}));
}

/// @brief it should time the groups of two messages in one frame each with its own
/// time.
TEST(Reader, StampsGroupsOfTwoMessagesWithTheirOwnTimes) {
    auto e = matching("status");
    e.time(time_field());
    auto other = matching("other", channel(3, x::telem::FLOAT64_T));
    other.time(time_field());
    e.join(other);
    auto r = ASSERT_NIL_P(e.create());
    ASSERT_EQ(
        r.time_groups(),
        (std::vector<std::vector<synnax::channel::Key>>{{2}, {3}})
    );
    x::telem::Frame fr;
    ASSERT_NIL_P(
        r.read(bytes(R"({"type": "status", "v": 1, "t": 5})"), RECEIVED, fr, 2)
    );
    ASSERT_NIL_P(
        r.read(bytes(R"({"type": "other", "v": 2, "t": 6})"), RECEIVED, fr, 2)
    );
    ASSERT_NIL_P(
        r.read(bytes(R"({"type": "status", "v": 3, "t": 7})"), RECEIVED, fr, 2)
    );
    ASSERT_EQ(*fr.channels, (std::vector<std::uint32_t>{2, 3}));
    ASSERT_EQ(times(fr, 0), (std::vector<std::int64_t>{5, 7}));
    ASSERT_EQ(times(fr, 1), (std::vector<std::int64_t>{6}));
    ASSERT_EQ(fr.series->at(0).values<double>(), (std::vector{1.0, 3.0}));
}

/// @brief it should time the channel of a time field that is the only field of a read.
TEST(Reader, StampsReadOfOnlyTime) {
    auto e = message("reading", synnax::icd::JSONPayload{});
    const auto t = time_field();
    e.bind(t, channel(1, x::telem::TIMESTAMP_T));
    e.reads[0].time = t.key;
    auto r = ASSERT_NIL_P(e.create());
    ASSERT_EQ(r.time_groups(), (std::vector<std::vector<synnax::channel::Key>>{{1}}));
    x::telem::Frame fr(1);
    ASSERT_NIL_P(r.read(bytes(R"({"t": 5})"), RECEIVED, fr));
    ASSERT_EQ(*fr.channels, (std::vector<std::uint32_t>{1}));
    ASSERT_EQ(fr.at<std::int64_t>(1, 0), 5);
    ASSERT_EQ(times(fr, 0), (std::vector<std::int64_t>{5}));
}

/// @brief it should number its time groups from the first group it takes.
TEST(Reader, NumbersGroupsFromFirstGroup) {
    auto r = ASSERT_NIL_P(two_groups().create(3));
    x::telem::Frame fr(2);
    ASSERT_NIL_P(r.read(std::vector<std::uint8_t>{1, 1, 2}, RECEIVED, fr));
    ASSERT_EQ(time_count(fr), 2U);
    ASSERT_EQ(times(fr, 3), (std::vector{RECEIVED.nanoseconds()}));
    ASSERT_EQ(times(fr, 4), (std::vector{RECEIVED.nanoseconds()}));
}

/// @brief it should drop the group of a time at or before the last one it wrote, and
/// list the drop with the time since that write.
TEST(Reader, DropsTimeThatDoesNotIncrease) {
    auto r = ASSERT_NIL_P(timed().create());
    x::telem::Frame first(2);
    ASSERT_NIL_P(r.read(bytes(R"({"v": 1, "t": 5})"), RECEIVED, first));
    ASSERT_TRUE(r.drops().empty());
    for (const auto *payload: {R"({"v": 2, "t": 5})", R"({"v": 3, "t": 4})"}) {
        x::telem::Frame fr(2);
        ASSERT_EQ(
            ASSERT_NIL_P(r.read(bytes(payload), RECEIVED + x::telem::SECOND, fr)),
            0U
        );
        ASSERT_EQ(fr.size(), 0);
        ASSERT_EQ(time_count(fr), 0U);
        ASSERT_TRUE(r.failures().empty());
        ASSERT_EQ(r.drops().size(), 1);
        ASSERT_EQ(r.drops()[0].name, "t");
        ASSERT_EQ(r.drops()[0].stalled, x::telem::SECOND);
    }
    x::telem::Frame fr(2);
    ASSERT_NIL_P(r.read(bytes(R"({"v": 4, "t": 6})"), RECEIVED, fr));
    ASSERT_TRUE(r.drops().empty());
    ASSERT_EQ(times(fr, 0), (std::vector<std::int64_t>{6}));
    ASSERT_EQ(fr.at<double>(2, 0), 4.0);
}

/// @brief it should warn about a time only once it has not increased for the delay,
/// and name its field.
TEST(Reader, WarnsWhenTimeStalls) {
    auto r = ASSERT_NIL_P(timed().create());
    x::telem::Frame first(2);
    ASSERT_NIL_P(r.read(bytes(R"({"v": 1, "t": 5})"), RECEIVED, first));
    ASSERT_EQ(r.stall_warning(), "");
    x::telem::Frame early(2);
    ASSERT_NIL_P(
        r.read(bytes(R"({"v": 1, "t": 5})"), RECEIVED + x::telem::SECOND, early)
    );
    ASSERT_EQ(r.stall_warning(), "");
    x::telem::Frame fr(2);
    ASSERT_NIL_P(
        r.read(bytes(R"({"v": 1, "t": 5})"), RECEIVED + STALL_WARNING_DELAY, fr)
    );
    ASSERT_EQ(
        r.stall_warning(),
        "The timestamps of t have not increased for 5s or more, so the Driver "
        "drops their samples. Check that the device updates its clock"
    );
}

/// @brief it should write the next time of a group after a reset, whatever its value.
TEST(Reader, WritesTimeAfterReset) {
    auto r = ASSERT_NIL_P(timed().create());
    x::telem::Frame first(2);
    ASSERT_NIL_P(r.read(bytes(R"({"v": 1, "t": 5})"), RECEIVED, first));
    r.reset();
    x::telem::Frame fr(2);
    ASSERT_NIL_P(r.read(bytes(R"({"v": 2, "t": 3})"), RECEIVED, fr));
    ASSERT_TRUE(r.drops().empty());
    ASSERT_EQ(times(fr, 0), (std::vector<std::int64_t>{3}));
}

/// @brief it should list its channels, and leave the virtual ones out of its groups.
TEST(Reader, ListsChannelsAndGroups) {
    auto e = two_groups();
    e.bind<synnax::icd::BinaryPayload>(
        byte_field("x", 3),
        virtual_channel(5, x::telem::FLOAT64_T)
    );
    const auto r = ASSERT_NIL_P(e.create());
    ASSERT_EQ(r.channels(), (std::vector<synnax::channel::Key>{2, 3, 5}));
    ASSERT_EQ(
        r.time_groups(),
        (std::vector<std::vector<synnax::channel::Key>>{{2}, {3}})
    );
}

/// @brief it should write no time for virtual channels.
TEST(Reader, WritesNoTimeForVirtualChannels) {
    auto r = ASSERT_NIL_P(
        reading("reading", virtual_channel(2, x::telem::FLOAT64_T)).create()
    );
    ASSERT_TRUE(r.time_groups().empty());
    x::telem::Frame fr(1);
    ASSERT_NIL_P(r.read(bytes(R"({"v": 3})"), RECEIVED, fr));
    ASSERT_EQ(*fr.channels, (std::vector<std::uint32_t>{2}));
    ASSERT_EQ(time_count(fr), 0U);
}

/// @brief it should write only the virtual channels when a value of a stored one does
/// not convert, and list the field in its failures with its channel.
TEST(Reader, DropsGroupWhenValueDoesNotConvert) {
    auto e = two_channels();
    e.bind(float_field("x"), virtual_channel(5, x::telem::FLOAT64_T));
    auto r = ASSERT_NIL_P(e.create());
    x::telem::Frame fr(3);
    ASSERT_EQ(
        ASSERT_NIL_P(r.read(bytes(R"({"v": 1, "w": {}, "x": 3})"), RECEIVED, fr)),
        0U
    );
    ASSERT_EQ(*fr.channels, (std::vector<std::uint32_t>{5}));
    ASSERT_EQ(time_count(fr), 0U);
    ASSERT_EQ(r.failures().size(), 1U);
    ASSERT_EQ(r.failures()[0].channel, 3U);
    ASSERT_EQ(r.failures()[0].field, "/w");
    ASSERT_FALSE(r.failures()[0].missing);
    ASSERT_OCCURRED_AS(r.failures()[0].error, x::errors::VALIDATION);
    ASSERT_EQ(
        r.failures()[0].error.data(),
        "field w: expected a number or boolean, got an object"
    );
}

/// @brief it should drop the group of a time field that writes a channel when the field
/// does not decode, and list the failure with that channel.
TEST(Reader, DropsGroupOfTimeFieldThatDoesNotDecode) {
    auto e = reading();
    const auto t = time_field();
    e.bind(t, channel(6, x::telem::TIMESTAMP_T));
    e.reads[0].time = t.key;
    auto r = ASSERT_NIL_P(e.create());
    x::telem::Frame fr(2);
    ASSERT_NIL_P(r.read(bytes(R"({"v": 1})"), RECEIVED, fr));
    ASSERT_TRUE(fr.empty());
    ASSERT_EQ(time_count(fr), 0U);
    ASSERT_EQ(r.failures().size(), 1U);
    ASSERT_EQ(r.failures()[0].channel, 6U);
    ASSERT_EQ(r.failures()[0].field, "/t");
}

/// @brief it should drop the group of a time field with no binding when the field does
/// not decode, keep its virtual channels, and list the failure with no channel and the
/// name of the field.
TEST(Reader, DropsGroupOfUnboundTimeFieldThatDoesNotDecode) {
    auto e = two_channels();
    e.bind(float_field("x"), virtual_channel(5, x::telem::FLOAT64_T));
    e.time(time_field());
    auto r = ASSERT_NIL_P(e.create());
    x::telem::Frame fr(3);
    ASSERT_EQ(
        ASSERT_NIL_P(r.read(bytes(R"({"v": 1, "w": 2, "x": 3})"), RECEIVED, fr)),
        0U
    );
    ASSERT_EQ(*fr.channels, (std::vector<std::uint32_t>{5}));
    ASSERT_EQ(time_count(fr), 0U);
    ASSERT_EQ(r.failures().size(), 1U);
    ASSERT_EQ(r.failures()[0].channel, 0U);
    ASSERT_EQ(r.failures()[0].field, "/t");
    ASSERT_TRUE(r.failures()[0].missing);
    ASSERT_EQ(r.failures()[0].error.data(), "field t: no value at /t");
}

/// @brief it should not decode a time field that times no group, so a payload that
/// leaves it out lists no failure.
TEST(Reader, IgnoresTimeFieldThatTimesNoGroup) {
    auto e = reading("reading", virtual_channel(2, x::telem::FLOAT64_T));
    e.time(time_field());
    auto r = ASSERT_NIL_P(e.create());
    x::telem::Frame fr(1);
    ASSERT_NIL_P(r.read(bytes(R"({"v": 3})"), RECEIVED, fr));
    ASSERT_EQ(*fr.channels, (std::vector<std::uint32_t>{2}));
    ASSERT_TRUE(r.failures().empty());
}

/// @brief it should drop the group of a text field that has no value, and list the
/// field in its failures.
TEST(Reader, DropsGroupOfTextFieldWithNoValue) {
    auto e = message("line", synnax::icd::TextPayload{});
    e.bind<synnax::icd::TextPayload>(
        delimited("v", 1),
        channel(2, x::telem::FLOAT64_T)
    );
    e.bind<synnax::icd::TextPayload>(
        delimited("w", 2),
        channel(3, x::telem::FLOAT64_T)
    );
    auto r = ASSERT_NIL_P(e.create());
    x::telem::Frame fr(4);
    ASSERT_EQ(ASSERT_NIL_P(r.read(bytes("oven, 21.5"), RECEIVED, fr)), 0U);
    ASSERT_TRUE(fr.empty());
    ASSERT_EQ(r.failures().size(), 1U);
    ASSERT_EQ(r.failures()[0].channel, 3U);
    ASSERT_EQ(r.failures()[0].field, "w");
    ASSERT_TRUE(r.failures()[0].missing);
    ASSERT_EQ(r.failures()[0].error.data(), "field w: no value at position 2");
}

/// @brief it should write the other group when a binary frame is too short for a field
/// of one, and list the field in its failures.
TEST(Reader, WritesOtherGroupWhenFrameIsTooShortForField) {
    auto r = ASSERT_NIL_P(two_groups().create());
    x::telem::Frame fr(2);
    const std::vector<std::uint8_t> payload{1, 7};
    ASSERT_EQ(ASSERT_NIL_P(r.read(payload, RECEIVED, fr)), 0U);
    ASSERT_EQ(*fr.channels, (std::vector<std::uint32_t>{2}));
    ASSERT_EQ(fr.at<double>(2, 0), 7.0);
    ASSERT_EQ(r.failures().size(), 1U);
    ASSERT_EQ(r.failures()[0].channel, 3U);
    ASSERT_TRUE(r.failures()[0].missing);
    ASSERT_EQ(
        r.failures()[0].error.data(),
        "field b: the payload has 2 bytes and the field needs 3"
    );
}

/// @brief it should drop only a virtual channel whose value does not convert.
TEST(Reader, DropsOnlyVirtualChannelWhoseValueDoesNotConvert) {
    auto e = reading();
    e.bind(float_field("x"), virtual_channel(5, x::telem::FLOAT64_T));
    auto r = ASSERT_NIL_P(e.create());
    x::telem::Frame fr(3);
    ASSERT_NIL_P(r.read(bytes(R"({"v": 1, "x": {}})"), RECEIVED, fr));
    ASSERT_EQ(*fr.channels, (std::vector<std::uint32_t>{2}));
}

/// @brief it should write NaN for a float field that does not decode, and keep its
/// group.
TEST(Reader, FillsFloatFieldThatDoesNotDecode) {
    auto e = reading();
    e.bind(float_field("w"), channel(3, x::telem::FLOAT32_T));
    auto r = ASSERT_NIL_P(e.create());
    x::telem::Frame fr(4);
    ASSERT_NIL_P(r.read(bytes(R"({"v": {}})"), RECEIVED, fr, 1, true));
    ASSERT_EQ(*fr.channels, (std::vector<std::uint32_t>{2, 3}));
    ASSERT_EQ(time_count(fr), 1U);
    ASSERT_TRUE(std::isnan(fr.at<double>(2, 0)));
    ASSERT_TRUE(std::isnan(fr.at<float>(3, 0)));
    ASSERT_EQ(r.failures().size(), 2U);
}

/// @brief it should drop the group of a field on a channel that is not a float when the
/// field does not decode, even with NaN fill.
TEST(Reader, DropsGroupOfNonFloatFieldWithFill) {
    auto e = reading();
    synnax::icd::IntegerJSONField w;
    w.key = x::uuid::create();
    w.name = "w";
    w.pointer = "/w";
    e.bind(w, channel(3, x::telem::INT64_T));
    auto r = ASSERT_NIL_P(e.create());
    x::telem::Frame fr(2);
    ASSERT_NIL_P(r.read(bytes(R"({"v": 1})"), RECEIVED, fr, 1, true));
    ASSERT_TRUE(fr.empty());
    ASSERT_EQ(r.failures()[0].channel, 3U);
    ASSERT_TRUE(r.failures()[0].missing);
    ASSERT_EQ(r.failures()[0].error.data(), "field w: no value at /w");
}

/// @brief it should write nothing for an invalid value of a field that skips them, list
/// no failure, and write the other field, with and without NaN fill.
TEST(Reader, SkipsInvalidValueAlone) {
    for (const std::string w:
         {"",
          R"(,"w":null)",
          R"(,"w":"")",
          R"(,"w":{})",
          R"(,"w":"off")",
          R"(,"w":"NaN")"})
        for (const bool nan_filled: {false, true}) {
            SCOPED_TRACE(w + (nan_filled ? " with NaN fill" : ""));
            auto e = two_channels();
            e.reads[0].bindings[1].invalid_skipped = true;
            auto r = ASSERT_NIL_P(e.create());
            x::telem::Frame fr(2);
            ASSERT_NIL_P(
                r.read(bytes(R"({"v":1)" + w + "}"), RECEIVED, fr, 1, nan_filled)
            );
            ASSERT_EQ(*fr.channels, (std::vector<std::uint32_t>{2}));
            ASSERT_EQ(fr.at<double>(2, 0), 1.0);
            ASSERT_EQ(times(fr, 0), (std::vector{RECEIVED.nanoseconds()}));
            ASSERT_EQ(time_count(fr), 1U);
            ASSERT_TRUE(r.failures().empty());
        }
}

/// @brief it should skip an invalid value of a field on an integer channel.
TEST(Reader, SkipsInvalidIntegerAlone) {
    auto e = reading();
    synnax::icd::IntegerJSONField w;
    w.key = x::uuid::create();
    w.name = "w";
    w.pointer = "/w";
    e.bind(w, channel(3, x::telem::INT64_T));
    e.reads[0].bindings[1].invalid_skipped = true;
    auto r = ASSERT_NIL_P(e.create());
    x::telem::Frame fr(2);
    ASSERT_NIL_P(r.read(bytes(R"({"v": 1, "w": "NaN"})"), RECEIVED, fr));
    ASSERT_EQ(*fr.channels, (std::vector<std::uint32_t>{2}));
    ASSERT_TRUE(r.failures().empty());
}

/// @brief it should write a valid value of a field that skips invalid ones in a time
/// group of its own, with the time of the message.
TEST(Reader, WritesValidValueOfSkippingFieldInItsOwnGroup) {
    auto e = two_channels();
    e.time(time_field());
    e.reads[0].bindings[0].invalid_skipped = true;
    e.bind(float_field("x"), channel(4, x::telem::FLOAT64_T));
    auto r = ASSERT_NIL_P(e.create());
    ASSERT_EQ(
        r.time_groups(),
        (std::vector<std::vector<synnax::channel::Key>>{{2}, {3, 4}})
    );
    x::telem::Frame fr(3);
    ASSERT_NIL_P(r.read(bytes(R"({"t": 5, "v": 1, "w": 2, "x": 3})"), RECEIVED, fr));
    ASSERT_EQ(*fr.channels, (std::vector<std::uint32_t>{2, 3, 4}));
    ASSERT_EQ(times(fr, 0), (std::vector<std::int64_t>{5}));
    ASSERT_EQ(times(fr, 1), (std::vector<std::int64_t>{5}));
}

/// @brief it should still list the failure of a field that does not skip, and write a
/// skipping field beside it.
TEST(Reader, ListsFailureBesideSkippingField) {
    auto e = two_channels();
    e.reads[0].bindings[1].invalid_skipped = true;
    auto r = ASSERT_NIL_P(e.create());
    x::telem::Frame fr(2);
    ASSERT_NIL_P(r.read(bytes(R"({"w": 2})"), RECEIVED, fr));
    ASSERT_EQ(*fr.channels, (std::vector<std::uint32_t>{3}));
    ASSERT_EQ(r.failures().size(), 1U);
    ASSERT_EQ(r.failures()[0].field, "/v");
}

/// @brief it should skip a NaN of a virtual channel.
TEST(Reader, SkipsInvalidValueOfVirtualChannel) {
    auto e = reading();
    e.bind(float_field("x"), virtual_channel(5, x::telem::FLOAT32_T));
    e.reads[0].bindings[1].invalid_skipped = true;
    auto r = ASSERT_NIL_P(e.create());
    x::telem::Frame fr(2);
    ASSERT_NIL_P(r.read(bytes(R"({"v": 1, "x": "NaN"})"), RECEIVED, fr));
    ASSERT_EQ(*fr.channels, (std::vector<std::uint32_t>{2}));
    ASSERT_TRUE(r.failures().empty());
}

/// @brief it should list the failure of the time field and drop its groups, though the
/// binding of the field skips invalid values.
TEST(Reader, NeverSkipsTimeField) {
    auto e = reading();
    const auto t = time_field();
    e.bind(t, channel(6, x::telem::TIMESTAMP_T));
    e.reads[0].time = t.key;
    e.reads[0].bindings[1].invalid_skipped = true;
    auto r = ASSERT_NIL_P(e.create());
    ASSERT_EQ(r.time_groups().size(), 1U);
    x::telem::Frame fr(2);
    ASSERT_NIL_P(r.read(bytes(R"({"v": 1})"), RECEIVED, fr));
    ASSERT_TRUE(fr.empty());
    ASSERT_EQ(r.failures().size(), 1U);
    ASSERT_EQ(r.failures()[0].field, "/t");
    ASSERT_TRUE(r.unseen().empty());
}

/// @brief it should not count a payload whose multiplexor does not select a field as
/// an invalid value of the field.
TEST(Reader, LeavesOutUnselectedFieldFromUnseen) {
    auto e = two_groups();
    e.reads[0].bindings[0].invalid_skipped = true;
    auto r = ASSERT_NIL_P(e.create());
    x::telem::Frame fr(2);
    const std::vector<std::uint8_t> other{2, 7, 9};
    ASSERT_NIL_P(r.read(other, RECEIVED, fr));
    ASSERT_EQ(*fr.channels, (std::vector<std::uint32_t>{3}));
    ASSERT_TRUE(r.unseen().empty());
}

/// @brief it should name each skipped field until the field has a valid value, and not
/// after.
TEST(Reader, NamesSkippedFieldsWithNoValidValueYet) {
    auto e = two_channels();
    for (auto &b: e.reads[0].bindings)
        b.invalid_skipped = true;
    auto r = ASSERT_NIL_P(e.create());
    ASSERT_TRUE(r.unseen().empty());
    x::telem::Frame fr(8);
    ASSERT_NIL_P(r.read(bytes("{}"), RECEIVED, fr, 4));
    ASSERT_EQ(r.unseen(), (std::vector<std::string>{"/v", "/w"}));
    ASSERT_NIL_P(r.read(bytes(R"({"v": 1})"), RECEIVED, fr, 4));
    ASSERT_EQ(r.unseen(), (std::vector<std::string>{"/w"}));
    ASSERT_NIL_P(r.read(bytes(R"({"w": 1})"), RECEIVED, fr, 4));
    ASSERT_NIL_P(r.read(bytes("{}"), RECEIVED, fr, 4));
    ASSERT_TRUE(r.unseen().empty());
}

/// @brief it should name a field once when it writes to two channels.
TEST(Reader, NamesSkippedFieldOfTwoChannelsOnce) {
    auto e = reading();
    e.reads[0].bindings[0].invalid_skipped = true;
    auto second = e.reads[0].bindings[0];
    second.channel = 3;
    e.reads[0].bindings.push_back(second);
    e.channels.emplace(3, channel(3, x::telem::FLOAT64_T));
    auto r = ASSERT_NIL_P(e.create());
    x::telem::Frame fr(2);
    ASSERT_NIL_P(r.read(bytes("{}"), RECEIVED, fr));
    ASSERT_EQ(r.unseen(), (std::vector<std::string>{"/v"}));
}

/// @brief it should name the message of each skipped field when it reads two messages.
TEST(Reader, NamesMessageOfSkippedField) {
    auto e = matching("status");
    e.join(matching("other", channel(3, x::telem::FLOAT64_T)));
    for (auto &rm: e.reads)
        rm.bindings[0].invalid_skipped = true;
    auto r = ASSERT_NIL_P(e.create());
    x::telem::Frame fr(2);
    ASSERT_NIL_P(r.read(bytes(R"({"type": "status"})"), RECEIVED, fr));
    ASSERT_NIL_P(r.read(bytes(R"({"type": "other"})"), RECEIVED, fr));
    ASSERT_EQ(r.unseen(), (std::vector<std::string>{"/v of status", "/v of other"}));
}

/// @brief it should describe the fields in one sentence, and count the fields past the
/// limit.
TEST(UnseenNote, DescribesFieldsInOneSentence) {
    const std::string start = "Waiting for the first valid value of ";
    EXPECT_EQ(unseen_note({}), "");
    EXPECT_EQ(unseen_note({"a"}), start + "a.");
    EXPECT_EQ(unseen_note({"a", "b"}), start + "a and b.");
    EXPECT_EQ(unseen_note({"a", "b", "c"}), start + "a, b, and c.");
    std::vector<std::string> names{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j"};
    EXPECT_EQ(unseen_note(names), start + "a, b, c, d, e, f, g, h, i, and j.");
    names.insert(names.end(), {"k", "l"});
    EXPECT_EQ(unseen_note(names), start + "a, b, c, d, e, f, g, h, i, j, and 2 more.");
}

/// @brief it should forget the valid and the skipped values of before a reset.
TEST(Reader, ForgetsSkippedFieldsOnReset) {
    auto e = two_channels();
    for (auto &b: e.reads[0].bindings)
        b.invalid_skipped = true;
    auto r = ASSERT_NIL_P(e.create());
    x::telem::Frame fr(4);
    ASSERT_NIL_P(r.read(bytes(R"({"v": 1})"), RECEIVED, fr, 2));
    ASSERT_EQ(r.unseen(), (std::vector<std::string>{"/w"}));
    r.reset_unseen();
    ASSERT_TRUE(r.unseen().empty());
    ASSERT_NIL_P(r.read(bytes(R"({"w": 1})"), RECEIVED, fr, 2));
    ASSERT_EQ(r.unseen(), (std::vector<std::string>{"/v"}));
}

/// @brief it should read a field with a scale as float64, whatever number type its
/// channel holds.
TEST(Reader, ReadsScaledFieldAsFloat64) {
    auto e = reading("reading", channel(2, x::telem::INT16_T));
    e.reads[0].bindings[0].scale = x::uuid::create();
    auto r = ASSERT_NIL_P(e.create());
    x::telem::Frame fr(1);
    ASSERT_NIL_P(r.read(bytes(R"({"v": 2.5})"), RECEIVED, fr));
    ASSERT_EQ(fr.at<double>(2, 0), 2.5);
}

/// @brief it should write NaN for a field with a scale that does not decode only when
/// its channel holds floats, because an integer channel has no NaN.
TEST(Reader, FillsScaledFieldOfFloatChannelOnly) {
    for (const auto &dt: {x::telem::FLOAT32_T, x::telem::INT16_T}) {
        auto e = reading("reading", channel(2, dt));
        e.reads[0].bindings[0].scale = x::uuid::create();
        auto r = ASSERT_NIL_P(e.create());
        x::telem::Frame fr(1);
        ASSERT_NIL_P(r.read(bytes(R"({"v": {}})"), RECEIVED, fr, 1, true));
        if (dt == x::telem::INT16_T)
            EXPECT_TRUE(fr.empty());
        else
            EXPECT_TRUE(std::isnan(fr.at<double>(2, 0)));
    }
}

/// @brief it should read a response as the message whose match rule it meets, or else
/// as the message with no rule.
TEST(Reader, ReadsMatchedMessage) {
    auto e = matching("status");
    e.join(reading("other", channel(3, x::telem::FLOAT64_T)));
    auto r = ASSERT_NIL_P(e.create());
    x::telem::Frame matched(2);
    ASSERT_NIL_P(r.read(bytes(R"({"type": "status", "v": 5})"), RECEIVED, matched));
    ASSERT_EQ(*matched.channels, (std::vector<std::uint32_t>{2}));
    ASSERT_EQ(times(matched, 0), (std::vector{RECEIVED.nanoseconds()}));
    ASSERT_EQ(matched.at<double>(2, 0), 5.0);
    x::telem::Frame fallback(2);
    ASSERT_NIL_P(r.read(bytes(R"({"type": "event", "v": 4})"), RECEIVED, fallback));
    ASSERT_EQ(*fallback.channels, (std::vector<std::uint32_t>{3}));
    ASSERT_EQ(times(fallback, 1), (std::vector{RECEIVED.nanoseconds()}));
}

/// @brief it should add nothing to the frame when the value of its only group does not
/// convert.
TEST(Reader, AddsNothingWhenValueOfOnlyGroupDoesNotConvert) {
    auto r = ASSERT_NIL_P(reading().create());
    x::telem::Frame fr(2);
    ASSERT_EQ(ASSERT_NIL_P(r.read(bytes(R"({"v": {}})"), RECEIVED, fr)), 0U);
    ASSERT_TRUE(fr.empty());
    ASSERT_EQ(time_count(fr), 0U);
    ASSERT_EQ(r.failures().size(), 1U);
}

/// @brief it should list no failures after a read of a payload that belongs to no
/// message.
TEST(Reader, ListsNoFailuresAfterReadOfNoMessage) {
    auto r = ASSERT_NIL_P(matching("status").create());
    x::telem::Frame fr(2);
    ASSERT_NIL_P(r.read(bytes(R"({"type": "status", "v": {}})"), RECEIVED, fr));
    ASSERT_EQ(r.failures().size(), 1U);
    ASSERT_NIL_P(r.read(bytes(R"({"type": "event", "v": 1})"), RECEIVED, fr));
    ASSERT_TRUE(r.failures().empty());
}

/// @brief it should add nothing for a payload that belongs to no message.
TEST(Reader, ReturnsNothingForPayloadOfNoMessage) {
    auto r = ASSERT_NIL_P(matching("status").create());
    x::telem::Frame fr(2);
    const auto msg = ASSERT_NIL_P(
        r.read(bytes(R"({"type": "event", "v": 1})"), RECEIVED, fr)
    );
    ASSERT_FALSE(msg.has_value());
    ASSERT_TRUE(fr.empty());
}

/// @brief it should read nothing when it holds no messages.
TEST(Reader, ReadsNothingWithNoMessages) {
    auto r = ASSERT_NIL_P(Config{}.create());
    x::telem::Frame fr;
    ASSERT_FALSE(ASSERT_NIL_P(r.read(bytes("{}"), RECEIVED, fr)).has_value());
}

/// @brief it should reject a read of a message that the ICD does not hold.
TEST(Reader, RejectsMessageNotInICD) {
    auto e = reading();
    e.reads[0].message = x::uuid::create();
    const auto err = e.create().second;
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    ASSERT_EQ(err.data(), "the ICD sensors does not have the message");
}

/// @brief it should reject two reads of one message.
TEST(Reader, RejectsMessageReadTwice) {
    auto e = reading();
    e.reads.push_back(e.reads[0]);
    const auto err = e.create().second;
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    ASSERT_EQ(err.data(), "message reading is read twice");
}

/// @brief it should reject two messages of different formats.
TEST(Reader, RejectsMessagesOfDifferentFormats) {
    auto e = reading();
    e.join(frame());
    const auto err = e.create().second;
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    ASSERT_EQ(err.data(), "messages reading and frame have different formats");
}

/// @brief it should reject a read that reads no fields of its message.
TEST(Reader, RejectsReadOfNoFields) {
    auto e = reading();
    e.reads[0].bindings.clear();
    const auto err = e.create().second;
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    ASSERT_EQ(err.data(), "the task reads no fields of message \"reading\"");
}

/// @brief it should reject a read of a message with no fields.
TEST(Reader, RejectsMessageWithNoFields) {
    auto e = reading();
    e.reads[0].bindings.clear();
    std::visit([](auto &p) { p.fields.clear(); }, e.ic.messages[0].payload);
    const auto err = e.create().second;
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    ASSERT_EQ(err.data(), "message \"reading\" has no fields");
}

/// @brief it should reject a binding whose channel does not exist.
TEST(Reader, RejectsChannelThatDoesNotExist) {
    auto e = reading();
    e.channels.clear();
    const auto err = e.create().second;
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    ASSERT_EQ(err.data(), "message reading: channel 2 does not exist");
}

/// @brief it should reject a time field that its message does not hold.
TEST(Reader, RejectsTimeFieldThatDoesNotExist) {
    auto e = reading();
    const auto key = x::uuid::create();
    e.reads[0].time = key;
    const auto err = e.create().second;
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    ASSERT_EQ(
        err.data(),
        "message reading: the time field " + key.to_string() + " does not exist"
    );
}

/// @brief it should reject a time field that takes a constant default.
TEST(Reader, RejectsTimeFieldWithDefault) {
    auto e = reading();
    auto t = time_field();
    t.default_ = synnax::icd::ConstantTimestampDefault{.value = x::telem::Timestamp(5)};
    e.time(t);
    const auto err = e.create().second;
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    ASSERT_EQ(
        err.data(),
        "message reading: the time field t cannot take a constant default"
    );
}

/// @brief it should accept a time field with a now default, which a read ignores.
TEST(Reader, AcceptsTimeFieldWithNowDefault) {
    auto e = timed();
    auto &fields = std::get<synnax::icd::JSONPayload>(e.ic.messages[0].payload).fields;
    std::get<synnax::icd::TimestampJSONField>(fields.back())
        .default_ = synnax::icd::NowTimestampDefault{};
    ASSERT_NIL_P(e.create());
}

/// @brief it should reject two messages that write to the same channel.
TEST(Reader, RejectsMessagesThatShareChannel) {
    const auto ch = virtual_channel(2, x::telem::FLOAT64_T);
    auto e = matching("status", ch);
    e.join(reading("other", ch));
    const auto err = e.create().second;
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    ASSERT_EQ(err.data(), "messages status and other write to the same channel 2");
}

/// @brief it should reject a message that binds two fields to one channel.
TEST(Reader, RejectsChannelBoundTwice) {
    auto e = reading();
    e.bind(float_field("w"), channel(2, x::telem::FLOAT64_T));
    const auto err = e.create().second;
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    ASSERT_EQ(err.data(), "message reading writes to channel 2 twice");
}

/// @brief it should reject a binding that the decoder rejects.
TEST(Reader, RejectsBindingTheDecoderRejects) {
    auto e = reading();
    e.channels.at(2).data_type = x::telem::STRING_T;
    const auto err = e.create().second;
    ASSERT_OCCURRED_AS(err, codec::CONFIG_ERROR);
    ASSERT_EQ(
        err.data(),
        "message reading: field v: cannot write float values to string channels"
    );
}
}
