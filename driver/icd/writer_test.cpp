// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cmath>
#include <cstdint>
#include <limits>
#include <map>
#include <set>
#include <span>
#include <string>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/channel/types.gen.h"
#include "client/cpp/enumeration/types.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/payload/types.gen.h"
#include "x/cpp/telem/frame.h"
#include "x/cpp/telem/series.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/codec/binary.h"
#include "driver/codec/errors.h"
#include "driver/codec/json.h"
#include "driver/errors/errors.h"
#include "driver/icd/writer.h"

namespace driver::icd {
namespace {
/// @brief returns a delimited text field named name at position.
synnax::icd::DelimitedTextField
at(const std::string &name, const std::uint32_t position) {
    synnax::icd::DelimitedTextField f;
    f.key = x::uuid::create();
    f.name = name;
    f.position = position;
    return f;
}

/// @brief Config holds what Writer::create takes: the write, the ICD that holds its
/// message, its channels, and the enumerations of its fields.
struct Config {
    synnax::icd::WriteMessage wm;
    synnax::icd::ICD ic;
    std::map<synnax::channel::Key, synnax::channel::Channel> channels;
    codec::Enumerations enumerations;

    /// @brief adds f to the message.
    void add(const synnax::icd::TextField &f) {
        std::get<synnax::icd::TextPayload>(this->ic.messages[0].payload)
            .fields.push_back(f);
    }

    /// @brief adds f to the message.
    void add(const synnax::icd::JSONField &f) {
        std::get<synnax::icd::JSONPayload>(this->ic.messages[0].payload)
            .fields.push_back(f);
    }

    /// @brief adds f to the message.
    void add(const synnax::icd::BinaryField &f) {
        std::get<synnax::icd::BinaryPayload>(this->ic.messages[0].payload)
            .fields.push_back(f);
    }

    /// @brief adds f to the message and binds it to channel key of data type dt.
    template<typename Field>
    void bind(
        const Field &f,
        const synnax::channel::Key key,
        const x::telem::DataType &dt = x::telem::FLOAT64_T
    ) {
        this->add(f);
        synnax::icd::ChannelWriteBinding b;
        b.field = f.key;
        b.channel = key;
        this->wm.bindings.emplace_back(b);
        synnax::channel::Channel ch;
        ch.key = key;
        ch.data_type = dt;
        this->channels.insert_or_assign(key, ch);
    }

    /// @brief binds the field with key to value.
    void fix(const synnax::icd::FieldKey &key, const synnax::icd::WriteValue &value) {
        synnax::icd::ValueWriteBinding b;
        b.field = key;
        b.value = value;
        this->wm.bindings.emplace_back(b);
    }

    [[nodiscard]] std::pair<Writer, x::errors::Error> create() const {
        return Writer::create(this->wm, this->ic, this->channels, this->enumerations);
    }
};

/// @brief returns a config whose text message cmd has no fields.
Config message() {
    synnax::icd::Message m;
    m.key = x::uuid::create();
    m.name = "cmd";
    m.payload = synnax::icd::TextPayload{};
    Config c{.wm = {.message = m.key}};
    c.ic.name = "valves";
    c.ic.messages = {m};
    return c;
}

/// @brief returns a config whose JSON message cmd has no fields.
Config json_message() {
    auto c = message();
    c.ic.messages[0].payload = synnax::icd::JSONPayload{};
    return c;
}

/// @brief returns a config whose binary message cmd has no fields.
Config binary_message() {
    auto c = message();
    c.ic.messages[0].payload = synnax::icd::BinaryPayload{};
    return c;
}

/// @brief returns a binary field of type Field named name, in the byte at offset.
template<typename Field>
Field byte(const std::string &name, const std::uint16_t offset) {
    Field f;
    f.key = x::uuid::create();
    f.name = name;
    f.start_bit = offset * 8;
    return f;
}

/// @brief returns the value of each field of the binary message of c in each payload,
/// read back by a decoder.
std::vector<std::vector<double>>
decoded(const Config &c, const std::vector<std::string> &payloads) {
    codec::BinaryMessage m{
        .name = "cmd",
        .payload = std::get<synnax::icd::BinaryPayload>(c.ic.messages[0].payload),
    };
    for (const auto &f: m.payload.fields)
        m.bindings.push_back(
            {.field = synnax::icd::base(f).key, .data_type = x::telem::FLOAT64_T}
        );
    auto dec = ASSERT_NIL_P(codec::Binary::create({m}));
    std::vector<std::vector<double>> out;
    for (const auto &p: payloads) {
        const std::vector<std::uint8_t> bytes(p.begin(), p.end());
        EXPECT_EQ(ASSERT_NIL_P(dec.decode(bytes)), 0U);
        auto &values = out.emplace_back();
        for (const auto &s: dec.samples(0))
            values.push_back(s.at<double>(0));
    }
    return out;
}

/// @brief returns a JSON field of type Field named name, at the pointer /name.
template<typename Field>
Field field(const std::string &name) {
    Field f;
    f.key = x::uuid::create();
    f.name = name;
    f.pointer = "/" + name;
    return f;
}

/// @brief returns a config whose field a at position 0 takes channel 2, and whose field
/// b at position 1 takes channel 3.
Config setpoints() {
    auto c = message();
    c.bind(at("a", 0), 2);
    c.bind(at("b", 1), 3);
    return c;
}

/// @brief returns a frame that holds s for channel key.
x::telem::Frame frame(const synnax::channel::Key key, x::telem::Series s) {
    return {key, std::move(s)};
}

/// @brief returns a frame that holds s for channel key and t for channel other.
x::telem::Frame frame(
    const synnax::channel::Key key,
    x::telem::Series s,
    const synnax::channel::Key other,
    x::telem::Series t
) {
    x::telem::Frame fr(2);
    fr.emplace(key, std::move(s));
    fr.emplace(other, std::move(t));
    return fr;
}

/// @brief returns the payloads that w sends for fr, and expects no error.
std::vector<std::string> sent(Writer &w, const x::telem::Frame &fr) {
    std::vector<std::string> out;
    const auto [error, refused, _] = w.write(fr, [&](std::span<const std::uint8_t> p) {
        out.emplace_back(p.begin(), p.end());
        return x::errors::NIL;
    });
    EXPECT_NIL(error);
    EXPECT_NIL(refused);
    return out;
}

/// @brief expects w to send payloads for fr and to refuse a command with text.
void assert_refuses_command(
    Writer &w,
    const x::telem::Frame &fr,
    const std::vector<std::string> &payloads,
    const std::string &text
) {
    std::vector<std::string> out;
    const auto [error, refused, _] = w.write(fr, [&](std::span<const std::uint8_t> p) {
        out.emplace_back(p.begin(), p.end());
        return x::errors::NIL;
    });
    EXPECT_NIL(error);
    ASSERT_OCCURRED_AS(refused, x::errors::VALIDATION);
    EXPECT_EQ(refused.data(), text);
    EXPECT_EQ(out, payloads);
}

/// @brief expects creating a writer for c to fail with text.
void assert_refuses(const Config &c, const std::string &text) {
    const auto err = c.create().second;
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    EXPECT_EQ(err.data(), text);
}
}

/// @brief it should send one payload for each row of commands, with the last command of
/// a channel that has fewer.
TEST(Writer, WriteRows) {
    auto w = ASSERT_NIL_P(setpoints().create());
    EXPECT_EQ(
        sent(
            w,
            frame(
                2,
                x::telem::Series(std::vector<double>{1, 2, 3}),
                3,
                x::telem::Series(10.0)
            )
        ),
        (std::vector<std::string>{"1,10", "2,10", "3,10"})
    );
    EXPECT_EQ(
        sent(w, frame(3, x::telem::Series(20.0))),
        (std::vector<std::string>{"3,20"})
    );
}

/// @brief it should send nothing until each field with no default has a command.
TEST(Writer, WaitForCommands) {
    auto w = ASSERT_NIL_P(setpoints().create());
    EXPECT_TRUE(sent(w, frame(2, x::telem::Series(1.0))).empty());
    EXPECT_EQ(
        sent(w, frame(3, x::telem::Series(2.0))),
        (std::vector<std::string>{"1,2"})
    );
}

/// @brief it should send the default of a field with no command yet, and the value of a
/// value binding.
TEST(Writer, SendDefaults) {
    auto c = message();
    c.bind(at("a", 0), 2);
    auto b = at("b", 1);
    b.default_ = 5;
    c.add(b);
    const auto d = at("d", 2);
    c.add(d);
    c.fix(d.key, synnax::icd::FloatWriteValue{.value = 7});
    auto w = ASSERT_NIL_P(c.create());
    EXPECT_EQ(
        sent(w, frame(2, x::telem::Series(1.0))),
        (std::vector<std::string>{"1,5,7"})
    );
}

/// @brief it should take the commands of a channel from each of its series in a frame,
/// in frame order.
TEST(Writer, JoinSeriesOfOneChannel) {
    auto w = ASSERT_NIL_P(setpoints().create());
    x::telem::Frame fr(3);
    fr.emplace(2, x::telem::Series(1.0));
    fr.emplace(3, x::telem::Series(10.0));
    fr.emplace(2, x::telem::Series(2.0));
    EXPECT_EQ(sent(w, fr), (std::vector<std::string>{"1,10", "2,10"}));
}

/// @brief it should ignore the channels of other messages.
TEST(Writer, IgnoreOtherChannels) {
    auto w = ASSERT_NIL_P(setpoints().create());
    EXPECT_TRUE(sent(w, frame(9, x::telem::Series(1.0))).empty());
}

/// @brief it should drop a command outside the limits of its field, or one that its
/// field cannot hold, and keep the last good command of the field.
TEST(Writer, DropRefusedCommands) {
    auto c = message();
    auto a = at("a", 0);
    a.min = 0;
    a.max = 10;
    c.bind(a, 2);
    c.bind(at("b", 1), 3);
    auto w = ASSERT_NIL_P(c.create());
    EXPECT_EQ(
        sent(w, frame(2, x::telem::Series(5.0), 3, x::telem::Series(1.0))),
        (std::vector<std::string>{"5,1"})
    );
    assert_refuses_command(
        w,
        frame(2, x::telem::Series(11.0)),
        {},
        "message cmd: field a: 11 is above the max 10"
    );
    assert_refuses_command(
        w,
        frame(2, x::telem::Series(-1.0), 3, x::telem::Series(2.0)),
        {"5,2"},
        "message cmd: field a: -1 is below the min 0"
    );
    assert_refuses_command(
        w,
        frame(2, x::telem::Series(std::nan(""))),
        {},
        "message cmd: field a: NaN is not finite"
    );
    assert_refuses_command(
        w,
        frame(3, x::telem::Series(std::numeric_limits<double>::infinity())),
        {},
        "message cmd: field b: Infinity is not finite"
    );
    assert_refuses_command(
        w,
        frame(
            2,
            x::telem::Series(12.0),
            3,
            x::telem::Series(std::numeric_limits<double>::infinity())
        ),
        {},
        "message cmd: field a: 12 is above the max 10"
    );
    EXPECT_EQ(
        sent(w, frame(3, x::telem::Series(3.0))),
        (std::vector<std::string>{"5,3"})
    );
}

/// @brief it should send nothing after the first error of send, and send the last
/// command that went out, not the one that failed, with a later command of another
/// field.
TEST(Writer, StopOnSendError) {
    auto w = ASSERT_NIL_P(setpoints().create());
    EXPECT_EQ(
        sent(w, frame(2, x::telem::Series(0.0), 3, x::telem::Series(0.0))),
        (std::vector<std::string>{"0,0"})
    );
    int calls = 0;
    const auto [error, refused, _] = w.write(
        frame(2, x::telem::Series(std::vector<double>{1, 2}), 3, x::telem::Series(1.0)),
        [&](std::span<const std::uint8_t>) {
            calls++;
            return x::errors::Error(x::errors::VALIDATION, "closed");
        }
    );
    ASSERT_OCCURRED_AS(error, x::errors::VALIDATION);
    EXPECT_EQ(error.data(), "closed");
    EXPECT_NIL(refused);
    EXPECT_EQ(calls, 1);
    EXPECT_EQ(
        sent(w, frame(3, x::telem::Series(5.0))),
        (std::vector<std::string>{"0,5"})
    );
}

/// @returns an error, as a transport that is closed does.
x::errors::Error fail(std::span<const std::uint8_t>) {
    return {x::errors::VALIDATION, "closed"};
}

/// @brief it should send the default of a field whose only command failed to send, or
/// with no default, wait for a new command of the field.
TEST(Writer, DropOnlyCommandOfField) {
    auto c = message();
    auto a = at("a", 0);
    a.default_ = 7;
    c.bind(a, 2);
    c.bind(at("b", 1), 3);
    auto w = ASSERT_NIL_P(c.create());
    ASSERT_OCCURRED_AS(
        w.write(frame(2, x::telem::Series(1.0), 3, x::telem::Series(1.0)), fail).error,
        x::errors::VALIDATION
    );
    EXPECT_TRUE(sent(w, frame(2, x::telem::Series(2.0))).empty());
    EXPECT_EQ(
        sent(w, frame(3, x::telem::Series(5.0))),
        (std::vector<std::string>{"2,5"})
    );
    w.reset();
    ASSERT_OCCURRED_AS(
        w.write(frame(2, x::telem::Series(1.0), 3, x::telem::Series(1.0)), fail).error,
        x::errors::VALIDATION
    );
    EXPECT_EQ(
        sent(w, frame(3, x::telem::Series(5.0))),
        (std::vector<std::string>{"7,5"})
    );
}

/// @brief it should send each command of a field after a failed send of a command of a
/// narrower data type than its channel.
TEST(Writer, SendCommandsAfterFailedNarrowCommand) {
    auto w = ASSERT_NIL_P(setpoints().create());
    ASSERT_OCCURRED_AS(
        w.write(
             frame(2, x::telem::Series(std::uint8_t{9}), 3, x::telem::Series(1.0)),
             fail
        )
            .error,
        x::errors::VALIDATION
    );
    EXPECT_TRUE(sent(w, frame(3, x::telem::Series(5.0))).empty());
    EXPECT_EQ(
        sent(w, frame(2, x::telem::Series(1.0))),
        (std::vector<std::string>{"1,5"})
    );
    EXPECT_EQ(
        sent(w, frame(2, x::telem::Series(2.0))),
        (std::vector<std::string>{"2,5"})
    );
}

/// @brief it should drop each command that only the failed payload held, the ones that
/// waited for it included, give back the latest that waited, and keep a command that no
/// payload held yet.
TEST(Writer, DropEachCommandOfFirstPayload) {
    auto c = message();
    c.bind(at("a", 0), 2);
    c.bind(at("b", 1), 3);
    auto w = ASSERT_NIL_P(c.create());
    EXPECT_TRUE(sent(w, frame(2, x::telem::Series(1.0))).empty());
    EXPECT_TRUE(sent(w, frame(2, x::telem::Series(2.0))).empty());
    x::telem::Frame taken;
    ASSERT_OCCURRED_AS(
        w.write(frame(3, x::telem::Series(5.0)), fail, &taken).error,
        x::errors::VALIDATION
    );
    ASSERT_EQ(taken.size(), 1U);
    EXPECT_EQ(taken.at<double>(2, 0), 2.0);
    EXPECT_TRUE(sent(w, frame(3, x::telem::Series(6.0))).empty());
    EXPECT_EQ(
        sent(w, frame(2, x::telem::Series(3.0))),
        (std::vector<std::string>{"3,6"})
    );
}

/// @brief it should give back no command of a channel in the frame of a failed payload,
/// since a write of the frame again holds it.
TEST(Writer, GiveBackNoCommandOfFrame) {
    auto w = ASSERT_NIL_P(setpoints().create());
    const auto fr = frame(
        2,
        x::telem::Series(1.0),
        3,
        x::telem::Series(std::vector{std::nan(""), 6.0})
    );
    x::telem::Frame taken;
    ASSERT_OCCURRED_AS(w.write(fr, fail, &taken).error, x::errors::VALIDATION);
    EXPECT_TRUE(taken.empty());
    EXPECT_TRUE(sent(w, frame(3, x::telem::Series(7.0))).empty());
    EXPECT_EQ(
        sent(w, frame(2, x::telem::Series(2.0))),
        (std::vector<std::string>{"2,7"})
    );
}

/// @brief it should give back a command that waited for a failed payload when the frame
/// holds only a refused command of its field, since a write of the frame again does not
/// hold it.
TEST(Writer, GiveBackWaitingCommandOfRefusedField) {
    auto c = message();
    auto a = at("a", 0);
    a.min = 0;
    a.max = 10;
    c.bind(a, 2);
    c.bind(at("b", 1), 3);
    auto w = ASSERT_NIL_P(c.create());
    EXPECT_TRUE(sent(w, frame(2, x::telem::Series(1.0))).empty());
    const auto fr = frame(2, x::telem::Series(99.0), 3, x::telem::Series(5.0));
    x::telem::Frame taken;
    ASSERT_OCCURRED_AS(w.write(fr, fail, &taken).error, x::errors::VALIDATION);
    ASSERT_EQ(taken.size(), 1U);
    EXPECT_EQ(taken.at<double>(2, 0), 1.0);
    EXPECT_TRUE(sent(w, frame(3, x::telem::Series(6.0))).empty());
    EXPECT_EQ(
        sent(w, frame(2, x::telem::Series(2.0))),
        (std::vector<std::string>{"2,6"})
    );
}

/// @brief it should drop each command that waits for the first command of another
/// field, give back the ones of channels with no command in the frame, and keep the
/// commands that a payload held.
TEST(Writer, DropWaitingCommands) {
    auto c = message();
    c.bind(at("a", 0), 2);
    c.bind(at("b", 1), 3);
    c.bind(at("d", 2), 4);
    auto w = ASSERT_NIL_P(c.create());
    EXPECT_TRUE(sent(w, frame(2, x::telem::Series(1.0))).empty());
    const auto fr = frame(3, x::telem::Series(5.0));
    EXPECT_TRUE(sent(w, fr).empty());
    x::telem::Frame taken;
    w.drop_waiting(fr, &taken);
    ASSERT_EQ(taken.size(), 1U);
    EXPECT_EQ(taken.at<double>(2, 0), 1.0);
    EXPECT_TRUE(sent(w, frame(4, x::telem::Series(9.0))).empty());
    EXPECT_EQ(
        sent(w, frame(2, x::telem::Series(2.0), 3, x::telem::Series(6.0))),
        (std::vector<std::string>{"2,6,9"})
    );
    w.drop_waiting(frame(2, x::telem::Series(3.0)), &taken);
    EXPECT_EQ(taken.size(), 1U);
    EXPECT_EQ(
        sent(w, frame(4, x::telem::Series(1.0))),
        (std::vector<std::string>{"2,6,1"})
    );
}

/// @brief it should go back to the command that the last sent payload held when a
/// payload that a newer command waited for fails.
TEST(Writer, GoBackPastWaitingCommand) {
    auto c = binary_message();
    const auto m = byte<synnax::icd::UnsignedBinaryField>("m", 0);
    auto a = byte<synnax::icd::UnsignedBinaryField>("a", 1);
    a.multiplexor = m.key;
    a.multiplex_values = {0};
    auto b = byte<synnax::icd::UnsignedBinaryField>("b", 2);
    b.multiplexor = m.key;
    b.multiplex_values = {1};
    c.bind(m, 2);
    c.bind(a, 3);
    c.bind(b, 4);
    auto w = ASSERT_NIL_P(c.create());
    EXPECT_EQ(
        sent(w, frame(2, x::telem::Series(0.0), 3, x::telem::Series(5.0))),
        (std::vector<std::string>{std::string("\x00\x05\x00", 3)})
    );
    EXPECT_TRUE(sent(w, frame(2, x::telem::Series(1.0))).empty());
    ASSERT_OCCURRED_AS(
        w.write(frame(4, x::telem::Series(7.0)), fail).error,
        x::errors::VALIDATION
    );
    EXPECT_EQ(
        sent(w, frame(3, x::telem::Series(6.0))),
        (std::vector<std::string>{std::string("\x00\x06\x00", 3)})
    );
}

/// @brief it should forget every command on a reset, the older ones included.
TEST(Writer, ForgetCommandsOnReset) {
    auto w = ASSERT_NIL_P(setpoints().create());
    ASSERT_NIL(w.keep(frame(2, x::telem::Series(1.0))).refused);
    ASSERT_NIL(w.keep(frame(3, x::telem::Series(2.0))).refused);
    w.reset();
    EXPECT_TRUE(sent(w, frame(3, x::telem::Series(5.0))).empty());
    EXPECT_EQ(
        sent(w, frame(2, x::telem::Series(6.0))),
        (std::vector<std::string>{"6,5"})
    );
}

/// @brief it should go back to the row that went out before the row that failed.
TEST(Writer, GoBackToLastSentRow) {
    auto w = ASSERT_NIL_P(setpoints().create());
    int calls = 0;
    const auto [error, refused, _] = w.write(
        frame(
            2,
            x::telem::Series(std::vector<double>{1, 2, 3}),
            3,
            x::telem::Series(1.0)
        ),
        [&](std::span<const std::uint8_t>) {
            return ++calls == 3 ? x::errors::Error(x::errors::VALIDATION, "closed")
                                : x::errors::NIL;
        }
    );
    ASSERT_OCCURRED_AS(error, x::errors::VALIDATION);
    EXPECT_EQ(
        sent(w, frame(3, x::telem::Series(5.0))),
        (std::vector<std::string>{"2,5"})
    );
}

/// @brief it should send the commands that it restores, and keep them apart from later
/// ones.
TEST(Writer, RestoreFields) {
    auto w = ASSERT_NIL_P(setpoints().create());
    ASSERT_NIL(
        w.keep(frame(2, x::telem::Series(1.0), 3, x::telem::Series(2.0))).refused
    );
    auto fields = w.fields();
    ASSERT_NIL(
        w.keep(frame(2, x::telem::Series(7.0), 3, x::telem::Series(8.0))).refused
    );
    w.restore(std::move(fields));
    EXPECT_EQ(
        sent(w, frame(3, x::telem::Series(5.0))),
        (std::vector<std::string>{"1,5"})
    );
}

/// @brief it should leave out of the sent fields a command that no payload has held,
/// and give the fields that the last payload held once one holds it.
TEST(Writer, SentFieldsLeaveOutWaitingCommand) {
    auto c = message();
    c.bind(at("a", 0), 2);
    c.bind(at("b", 1), 3);
    auto w = ASSERT_NIL_P(c.create());
    EXPECT_TRUE(sent(w, frame(2, x::telem::Series(1.0))).empty());
    EXPECT_EQ(w.fields()[0].at<double>(0), 1.0);
    EXPECT_EQ(w.sent_fields()[0].size(), 0U);
    auto before = w.fields();
    w.restore(w.sent_fields());
    EXPECT_TRUE(sent(w, frame(3, x::telem::Series(5.0))).empty());
    w.restore(std::move(before));
    EXPECT_EQ(
        sent(w, frame(3, x::telem::Series(5.0))),
        (std::vector<std::string>{"1,5"})
    );
    const auto fields = w.sent_fields();
    EXPECT_EQ(fields[0].at<double>(0), 1.0);
    EXPECT_EQ(fields[1].at<double>(0), 5.0);
}

/// @brief it should tell a frame with a channel of its fields from one with none.
TEST(Writer, BindsItsChannels) {
    const auto w = ASSERT_NIL_P(setpoints().create());
    EXPECT_TRUE(w.binds(frame(3, x::telem::Series(1.0))));
    EXPECT_TRUE(w.binds(frame(4, x::telem::Series(1.0), 2, x::telem::Series(1.0))));
    EXPECT_FALSE(w.binds(frame(4, x::telem::Series(1.0))));
}

/// @brief it should give the channels with a new command in the last payload, without a
/// channel whose command it refused.
TEST(Writer, CommandedChannelsOfLastPayload) {
    auto w = ASSERT_NIL_P(setpoints().create());
    std::vector<std::set<synnax::channel::Key>> commanded;
    const auto [error, refused, _] = w.write(
        frame(
            2,
            x::telem::Series(std::vector<double>{1, 2, NAN}),
            3,
            x::telem::Series(std::vector<double>{5, NAN, 7})
        ),
        [&](std::span<const std::uint8_t>) {
            commanded.push_back(w.commanded());
            return x::errors::NIL;
        }
    );
    EXPECT_NIL(error);
    ASSERT_OCCURRED_AS(refused, x::errors::VALIDATION);
    EXPECT_EQ(
        commanded,
        (std::vector<std::set<synnax::channel::Key>>{{2, 3}, {2}, {3}})
    );
}

/// @brief it should keep the last good command of each field with no send, and drop a
/// command that its field refuses.
TEST(Writer, KeepCommands) {
    auto c = message();
    auto a = at("a", 0);
    a.max = 10;
    c.bind(a, 2);
    c.bind(at("b", 1), 3);
    auto w = ASSERT_NIL_P(c.create());
    const auto good = w.keep(frame(2, x::telem::Series(std::vector<double>{1, 2})));
    ASSERT_NIL(good.refused);
    EXPECT_TRUE(good.refused_channels.empty());
    const auto bad = w.keep(frame(
        2,
        x::telem::Series(std::vector<double>{11, 12}),
        3,
        x::telem::Series(4.0)
    ));
    ASSERT_OCCURRED_AS(bad.refused, x::errors::VALIDATION);
    EXPECT_EQ(bad.refused.data(), "message cmd: field a: 11 is above the max 10");
    EXPECT_EQ(bad.refused_channels, std::vector<synnax::channel::Key>{2});
    EXPECT_EQ(
        sent(w, frame(3, x::telem::Series(5.0))),
        (std::vector<std::string>{"2,5"})
    );
}

/// @brief it should keep no command of a frame while the transport is closed, and
/// return its error only for a frame with a good command.
TEST(Writer, KeepNoCommandWhileClosed) {
    auto c = message();
    auto a = at("a", 0);
    a.max = 10;
    c.bind(a, 2);
    c.bind(at("b", 1), 3);
    auto w = ASSERT_NIL_P(c.create());
    ASSERT_NIL(w.keep(frame(2, x::telem::Series(1.0), 3, x::telem::Series(2.0))).error);
    const x::errors::Error closed("closed");
    const auto good = w.keep(
        frame(
            2,
            x::telem::Series(std::vector<double>{3, 4, 11}),
            3,
            x::telem::Series(5.0)
        ),
        closed
    );
    ASSERT_OCCURRED_AS(good.error, closed);
    EXPECT_EQ(good.refused_channels, std::vector<synnax::channel::Key>{2});
    const auto bad = w.keep(frame(2, x::telem::Series(12.0)), closed);
    ASSERT_NIL(bad.error);
    ASSERT_OCCURRED_AS(bad.refused, x::errors::VALIDATION);
    EXPECT_EQ(
        sent(w, frame(3, x::telem::Series(6.0))),
        (std::vector<std::string>{"1,6"})
    );
}

/// @brief it should encode the last good command of each field, and send nothing until
/// each field with no default has a command.
TEST(Writer, EncodeLastCommands) {
    auto c = message();
    c.bind(at("a", 0), 2);
    auto b = at("b", 1);
    b.default_ = 5;
    c.bind(b, 3);
    auto w = ASSERT_NIL_P(c.create());
    std::vector<std::string> out;
    const auto send = [&](std::span<const std::uint8_t> p) {
        out.emplace_back(p.begin(), p.end());
        return x::errors::NIL;
    };
    ASSERT_NIL(w.encode(send));
    EXPECT_TRUE(out.empty());
    ASSERT_NIL(w.keep(frame(2, x::telem::Series(1.0))).refused);
    ASSERT_NIL(w.encode(send));
    ASSERT_NIL(w.encode(send));
    EXPECT_EQ(out, (std::vector<std::string>{"1,5", "1,5"}));
}

/// @brief it should refuse a value that decodes outside the limits of its field.
TEST(Writer, RefuseValueOutsideLimits) {
    auto c = message();
    c.bind(at("a", 0), 2);
    auto scaled = at("s", 1);
    scaled.scale = 5;
    scaled.max = 10;
    c.add(scaled);
    c.fix(scaled.key, synnax::icd::FloatWriteValue{.value = 3});
    assert_refuses(
        c,
        "message cmd: field s: 3 decodes to 15, which is above the max 10"
    );
    auto fixed = message();
    fixed.bind(at("a", 0), 2);
    auto low = at("l", 1);
    low.min = 0;
    fixed.add(low);
    fixed.fix(low.key, synnax::icd::FloatWriteValue{.value = -2});
    assert_refuses(fixed, "message cmd: field l: -2 is below the min 0");
}

/// @brief it should accept a value that decodes to a limit of its field after float64
/// rounding.
TEST(Writer, AcceptValueThatRoundsToLimit) {
    auto c = message();
    c.bind(at("a", 0), 2);
    auto tenths = at("t", 1);
    tenths.scale = 0.1;
    tenths.max = 0.3;
    c.add(tenths);
    c.fix(tenths.key, synnax::icd::FloatWriteValue{.value = 3});
    auto w = ASSERT_NIL_P(c.create());
    EXPECT_EQ(
        sent(w, frame(2, x::telem::Series(1.0))),
        (std::vector<std::string>{"1,3"})
    );
}

/// @brief it should refuse a write of a binary message whose only field is its
/// identifier, since the write sets that field itself.
TEST(Writer, RefusesMessageWithOnlyItsIdentifierField) {
    auto c = binary_message();
    const auto id = byte<synnax::icd::UnsignedBinaryField>("id", 0);
    c.add(id);
    std::get<synnax::icd::BinaryPayload>(c.ic.messages[0].payload)
        .identifier = synnax::icd::FieldIdentifier{
        .field = id.key,
        .value = synnax::icd::UnsignedRawValue{.value = 1},
    };
    assert_refuses(c, "message \"cmd\" has only its identifier field");
}

/// @brief it should refuse a write of a message that does not exist, of a message with
/// no fields, of a message that puts no field on a channel, and of a channel that does
/// not exist.
TEST(Writer, RefuseInvalidMessage) {
    auto missing = setpoints();
    missing.wm.message = x::uuid::create();
    assert_refuses(missing, "the ICD valves does not have the message");
    assert_refuses(message(), "message \"cmd\" has no fields");
    auto unbound = message();
    auto f = at("a", 0);
    unbound.add(f);
    unbound.fix(f.key, synnax::icd::FloatWriteValue{.value = 1});
    assert_refuses(unbound, "message \"cmd\" has no field on a channel");
    auto lost = setpoints();
    lost.channels.erase(3);
    assert_refuses(lost, "message cmd: channel 3 does not exist");
}

/// @brief it should refuse a value binding to a field that does not exist, a second
/// binding of a field, a value not of its field's kind, and what the encoder refuses.
TEST(Writer, RefuseInvalidBindings) {
    auto missing = setpoints();
    const auto key = x::uuid::create();
    missing.fix(key, synnax::icd::FloatWriteValue{.value = 1});
    assert_refuses(
        missing,
        "message cmd: field " + key.to_string() + " does not exist"
    );
    auto twice = setpoints();
    const auto a = synnax::icd::base(
        std::get<synnax::icd::TextPayload>(twice.ic.messages[0].payload).fields[0]
    );
    twice.fix(a.key, synnax::icd::FloatWriteValue{.value = 1});
    assert_refuses(twice, "message cmd: field a has more than one binding");
    auto kind = message();
    kind.bind(at("a", 0), 2);
    const auto b = at("b", 1);
    kind.add(b);
    kind.fix(b.key, synnax::icd::IntegerWriteValue{.value = 1});
    assert_refuses(
        kind,
        "message cmd: field b of kind float needs a value of its kind"
    );
    auto open = setpoints();
    open.add(at("c", 2));
    const auto err = open.create().second;
    ASSERT_OCCURRED_AS(err, codec::CONFIG_ERROR);
    EXPECT_EQ(err.data(), "message cmd: field c: needs a channel or a default");
}

/// @brief it should send one JSON document for each row of commands, with the last
/// command of a channel that has fewer, a string command included.
TEST(Writer, WriteJSONDocuments) {
    auto c = json_message();
    c.bind(field<synnax::icd::FloatJSONField>("a"), 2);
    c.bind(field<synnax::icd::StringJSONField>("s"), 3, x::telem::STRING_T);
    auto w = ASSERT_NIL_P(c.create());
    EXPECT_EQ(
        sent(
            w,
            frame(
                2,
                x::telem::Series(std::vector<double>{1, 2}),
                3,
                x::telem::Series(std::string("on"))
            )
        ),
        (std::vector<std::string>{R"({"a":1,"s":"on"})", R"({"a":2,"s":"on"})"})
    );
    EXPECT_EQ(
        sent(w, frame(2, x::telem::Series(3.0))),
        (std::vector<std::string>{R"({"a":3,"s":"on"})"})
    );
}

/// @brief it should send the value of a value binding of each kind as its field's
/// default.
TEST(Writer, SendJSONValues) {
    auto c = json_message();
    c.bind(field<synnax::icd::FloatJSONField>("a"), 2);
    const auto f = field<synnax::icd::FloatJSONField>("f");
    const auto i = field<synnax::icd::IntegerJSONField>("i");
    const auto u = field<synnax::icd::UnsignedJSONField>("u");
    const auto s = field<synnax::icd::StringJSONField>("s");
    const auto b = field<synnax::icd::BooleanJSONField>("b");
    auto t = field<synnax::icd::TimestampJSONField>("t");
    t.time_format = "iso8601";
    const auto j = field<synnax::icd::JSONJSONField>("j");
    const auto id = field<synnax::icd::UUIDJSONField>("id");
    const auto by = field<synnax::icd::BytesJSONField>("by");
    for (const synnax::icd::JSONField &x: {
             synnax::icd::JSONField(f),
             synnax::icd::JSONField(i),
             synnax::icd::JSONField(u),
             synnax::icd::JSONField(s),
             synnax::icd::JSONField(b),
             synnax::icd::JSONField(t),
             synnax::icd::JSONField(j),
             synnax::icd::JSONField(id),
             synnax::icd::JSONField(by),
         })
        c.add(x);
    const auto key = ASSERT_NIL_P(
        x::uuid::UUID::parse("2f1e8c0a-6b3d-4e7f-9a5c-1d2e3f405162")
    );
    c.fix(f.key, synnax::icd::FloatWriteValue{.value = 1.5});
    c.fix(i.key, synnax::icd::IntegerWriteValue{.value = -2});
    c.fix(u.key, synnax::icd::UnsignedWriteValue{.value = 3});
    c.fix(s.key, synnax::icd::StringWriteValue{.value = "psi"});
    c.fix(b.key, synnax::icd::BooleanWriteValue{.value = true});
    c.fix(
        t.key,
        synnax::icd::TimestampWriteValue{.value = x::telem::Timestamp(x::telem::SECOND)}
    );
    c.fix(j.key, synnax::icd::JSONWriteValue{.value = R"({"k":[1]})"});
    c.fix(id.key, synnax::icd::UUIDWriteValue{.value = key});
    c.fix(by.key, synnax::icd::BytesWriteValue{.value = "AQI="});
    auto w = ASSERT_NIL_P(c.create());
    EXPECT_EQ(
        sent(w, frame(2, x::telem::Series(1.0))),
        (std::vector<std::string>{
            R"({"a":1,"f":1.5,"i":-2,"u":3,"s":"psi","b":true,)"
            R"("t":"1970-01-01T00:00:01Z","j":{"k":[1]},)"
            R"("id":"2f1e8c0a-6b3d-4e7f-9a5c-1d2e3f405162","by":"AQI="})"
        })
    );
}

/// @brief it should refuse a value of another kind than its JSON field, and a value
/// that the encoder refuses as a default.
TEST(Writer, RefuseInvalidJSONValues) {
    auto kind = json_message();
    kind.bind(field<synnax::icd::FloatJSONField>("a"), 2);
    const auto i = field<synnax::icd::IntegerJSONField>("i");
    kind.add(i);
    kind.fix(i.key, synnax::icd::FloatWriteValue{.value = 1});
    assert_refuses(
        kind,
        "message cmd: field i of kind integer needs a value of its kind"
    );
    auto text = json_message();
    text.bind(field<synnax::icd::FloatJSONField>("a"), 2);
    const auto s = field<synnax::icd::StringJSONField>("s");
    text.add(s);
    text.fix(s.key, synnax::icd::JSONWriteValue{.value = "1"});
    assert_refuses(
        text,
        "message cmd: field s of kind string needs a value of its kind"
    );
    auto invalid = json_message();
    invalid.bind(field<synnax::icd::FloatJSONField>("a"), 2);
    const auto j = field<synnax::icd::JSONJSONField>("j");
    invalid.add(j);
    invalid.fix(j.key, synnax::icd::JSONWriteValue{.value = "{"});
    const auto err = invalid.create().second;
    ASSERT_OCCURRED_AS(err, codec::CONFIG_ERROR);
    EXPECT_EQ(err.data(), "message cmd: field j: default: must be valid JSON");
}

/// @brief it should refuse a value of a number JSON field that decodes outside the min
/// and max of the field.
TEST(Writer, RefuseJSONValueOutsideLimits) {
    auto integer = json_message();
    integer.bind(field<synnax::icd::FloatJSONField>("a"), 2);
    auto i = field<synnax::icd::IntegerJSONField>("i");
    i.max = 100;
    integer.add(i);
    integer.fix(i.key, synnax::icd::IntegerWriteValue{.value = 500});
    assert_refuses(integer, "message cmd: field i: 500 is above the max 100");
    auto scaled = json_message();
    scaled.bind(field<synnax::icd::FloatJSONField>("a"), 2);
    auto u = field<synnax::icd::UnsignedJSONField>("u");
    u.scale = 5;
    u.max = 10;
    scaled.add(u);
    scaled.fix(u.key, synnax::icd::UnsignedWriteValue{.value = 3});
    assert_refuses(
        scaled,
        "message cmd: field u: 3 decodes to 15, which is above the max 10"
    );
    auto low = json_message();
    low.bind(field<synnax::icd::FloatJSONField>("a"), 2);
    auto f = field<synnax::icd::FloatJSONField>("f");
    f.min = 0;
    low.add(f);
    low.fix(f.key, synnax::icd::FloatWriteValue{.value = -2});
    assert_refuses(low, "message cmd: field f: -2 is below the min 0");
}

/// @brief it should send the word of a fixed value of a field with words, check the
/// value against the min and max with no scale, and refuse a value that no word has.
TEST(Writer, SendWordOfFixedValue) {
    synnax::enumeration::Enumeration valve{
        .key = x::uuid::create(),
        .name = "Valve",
        .entries = {
            {.key = "closed", .value = 0, .name = "Closed"},
            {.key = "open", .value = 1, .name = "Open"},
        },
    };
    auto pos = field<synnax::icd::IntegerJSONField>("pos");
    pos.scale = 10;
    pos.max = 5;
    pos.states = synnax::icd::States{
        .enumeration = valve.key,
        .words = {
            {.text = "SHUT", .entry = "closed"},
            {.text = "OPEN", .entry = "open"}
        },
    };
    const auto config = [&](const std::int64_t value) {
        auto c = json_message();
        c.enumerations = {{valve.key, valve}};
        c.bind(field<synnax::icd::FloatJSONField>("a"), 2);
        c.add(pos);
        c.fix(pos.key, synnax::icd::IntegerWriteValue{.value = value});
        return c;
    };
    auto w = ASSERT_NIL_P(config(1).create());
    EXPECT_EQ(
        sent(w, frame(2, x::telem::Series(1.0))),
        (std::vector<std::string>{R"({"a":1,"pos":"OPEN"})"})
    );
    const auto err = config(3).create().second;
    ASSERT_OCCURRED_AS(err, codec::CONFIG_ERROR);
    EXPECT_EQ(err.data(), "message cmd: field pos: default: no word has the value 3");
}

/// @brief it should drop a command that its JSON field cannot hold, and keep the last
/// good command of the field.
TEST(Writer, DropRefusedJSONCommands) {
    auto c = json_message();
    c.bind(field<synnax::icd::FloatJSONField>("a"), 2);
    auto w = ASSERT_NIL_P(c.create());
    EXPECT_EQ(
        sent(w, frame(2, x::telem::Series(1.0))),
        (std::vector<std::string>{R"({"a":1})"})
    );
    assert_refuses_command(
        w,
        frame(2, x::telem::Series(std::vector<double>{std::nan(""), 2})),
        {R"({"a":2})"},
        "message cmd: field a: NaN is not a JSON number"
    );
}

/// @brief it should send one binary payload for each row of commands, with the last
/// command of a channel that has fewer.
TEST(Writer, WriteBinaryPayloads) {
    auto c = binary_message();
    c.bind(byte<synnax::icd::UnsignedBinaryField>("a", 0), 2);
    c.bind(byte<synnax::icd::IntegerBinaryField>("b", 1), 3);
    auto w = ASSERT_NIL_P(c.create());
    EXPECT_EQ(
        decoded(
            c,
            sent(
                w,
                frame(
                    2,
                    x::telem::Series(std::vector<double>{1, 2, 3}),
                    3,
                    x::telem::Series(-10.0)
                )
            )
        ),
        (std::vector<std::vector<double>>{{1, -10}, {2, -10}, {3, -10}})
    );
    EXPECT_EQ(
        decoded(c, sent(w, frame(3, x::telem::Series(20.0)))),
        (std::vector<std::vector<double>>{{3, 20}})
    );
}

/// @brief it should send the default of a binary field with no command yet, and the
/// value of a value binding of each binary kind.
TEST(Writer, SendBinaryDefaultsAndValues) {
    auto c = binary_message();
    c.bind(byte<synnax::icd::UnsignedBinaryField>("a", 0), 2);
    auto d = byte<synnax::icd::UnsignedBinaryField>("d", 1);
    d.default_ = 5;
    c.add(d);
    const auto u = byte<synnax::icd::UnsignedBinaryField>("u", 2);
    c.add(u);
    c.fix(u.key, synnax::icd::UnsignedWriteValue{.value = 7});
    const auto i = byte<synnax::icd::IntegerBinaryField>("i", 3);
    c.add(i);
    c.fix(i.key, synnax::icd::IntegerWriteValue{.value = -8});
    auto f = byte<synnax::icd::FloatBinaryField>("f", 4);
    f.bit_length = 32;
    c.add(f);
    c.fix(f.key, synnax::icd::FloatWriteValue{.value = 1.5});
    auto w = ASSERT_NIL_P(c.create());
    EXPECT_EQ(
        decoded(c, sent(w, frame(2, x::telem::Series(1.0)))),
        (std::vector<std::vector<double>>{{1, 5, 7, -8, 1.5}})
    );
}

/// @brief it should refuse a binary value that is not of its field's kind, or that
/// decodes outside the limits of its field.
TEST(Writer, RefuseInvalidBinaryValues) {
    auto kind = binary_message();
    kind.bind(byte<synnax::icd::UnsignedBinaryField>("a", 0), 2);
    const auto b = byte<synnax::icd::UnsignedBinaryField>("b", 1);
    kind.add(b);
    kind.fix(b.key, synnax::icd::FloatWriteValue{.value = 1});
    assert_refuses(
        kind,
        "message cmd: field b of kind unsigned needs a value of its kind"
    );
    auto limits = binary_message();
    limits.bind(byte<synnax::icd::UnsignedBinaryField>("a", 0), 2);
    auto s = byte<synnax::icd::UnsignedBinaryField>("s", 1);
    s.scale = 5;
    s.max = 10;
    limits.add(s);
    limits.fix(s.key, synnax::icd::UnsignedWriteValue{.value = 3});
    assert_refuses(
        limits,
        "message cmd: field s: 3 decodes to 15, which is above the max 10"
    );
    auto nan = binary_message();
    nan.bind(byte<synnax::icd::UnsignedBinaryField>("a", 0), 2);
    auto f = byte<synnax::icd::FloatBinaryField>("f", 1);
    f.bit_length = 32;
    f.max = 10;
    nan.add(f);
    nan.fix(f.key, synnax::icd::FloatWriteValue{.value = std::nan("")});
    assert_refuses(nan, "message cmd: field f: NaN is outside the limits");
}

/// @brief it should drop a binary command outside the limits of its field, or one that
/// its field cannot hold, and keep the last good command of the field.
TEST(Writer, DropRefusedBinaryCommands) {
    auto c = binary_message();
    auto a = byte<synnax::icd::UnsignedBinaryField>("a", 0);
    a.min = 0;
    a.max = 10;
    c.bind(a, 2);
    c.bind(byte<synnax::icd::UnsignedBinaryField>("b", 1), 3);
    auto w = ASSERT_NIL_P(c.create());
    EXPECT_EQ(
        decoded(c, sent(w, frame(2, x::telem::Series(5.0), 3, x::telem::Series(1.0)))),
        (std::vector<std::vector<double>>{{5, 1}})
    );
    assert_refuses_command(
        w,
        frame(2, x::telem::Series(11.0)),
        {},
        "message cmd: field a: 11 is above the max 10"
    );
    std::vector<std::string> out;
    const auto [error, refused, _] = w.write(
        frame(2, x::telem::Series(-1.0), 3, x::telem::Series(256.0)),
        [&](std::span<const std::uint8_t> p) {
            out.emplace_back(p.begin(), p.end());
            return x::errors::NIL;
        }
    );
    EXPECT_NIL(error);
    ASSERT_OCCURRED_AS(refused, x::errors::VALIDATION);
    EXPECT_EQ(refused.data(), "message cmd: field a: -1 is out of range for 8 bits");
    EXPECT_TRUE(out.empty());
    EXPECT_EQ(
        decoded(c, sent(w, frame(3, x::telem::Series(2.0)))),
        (std::vector<std::vector<double>>{{5, 2}})
    );
}

/// @brief it should read each text command by the data type of its series, so that a
/// command of the old type and of a new type after a type change each send its value.
TEST(Writer, ReadTextCommandsByTheirSeriesType) {
    auto c = message();
    c.bind(at("a", 0), 2, x::telem::FLOAT32_T);
    auto w = ASSERT_NIL_P(c.create());
    EXPECT_EQ(
        sent(w, frame(2, x::telem::Series(1.5F))),
        (std::vector<std::string>{"1.5"})
    );
    EXPECT_EQ(
        sent(w, frame(2, x::telem::Series(std::int64_t{-7}))),
        (std::vector<std::string>{"-7"})
    );
    EXPECT_EQ(
        sent(w, frame(2, x::telem::Series(std::uint8_t{9}))),
        (std::vector<std::string>{"9"})
    );
}

/// @brief it should read each JSON command by the data type of its series, and convert
/// a command for a field that is not a number to the data type of its channel.
TEST(Writer, ReadJSONCommandsByTheirSeriesType) {
    auto c = json_message();
    c.bind(field<synnax::icd::FloatJSONField>("a"), 2, x::telem::FLOAT32_T);
    c.bind(field<synnax::icd::StringJSONField>("s"), 3, x::telem::STRING_T);
    auto w = ASSERT_NIL_P(c.create());
    EXPECT_EQ(
        sent(
            w,
            frame(2, x::telem::Series(1.5F), 3, x::telem::Series(std::string("on")))
        ),
        (std::vector<std::string>{R"({"a":1.5,"s":"on"})"})
    );
    EXPECT_EQ(
        sent(w, frame(2, x::telem::Series(std::int64_t{7}))),
        (std::vector<std::string>{R"({"a":7,"s":"on"})"})
    );
    const auto id = x::uuid::create();
    x::telem::Series ids(x::telem::UUID_T, 1);
    ids.write(id.data(), 1);
    EXPECT_EQ(
        sent(w, frame(3, std::move(ids))),
        (std::vector<std::string>{R"({"a":7,"s":")" + id.to_string() + R"("})"})
    );
}

/// @brief it should read each binary command by the data type of its series, and
/// refuse a command that its field cannot hold.
TEST(Writer, ReadBinaryCommandsByTheirSeriesType) {
    auto c = binary_message();
    c.bind(byte<synnax::icd::IntegerBinaryField>("a", 0), 2, x::telem::FLOAT32_T);
    auto w = ASSERT_NIL_P(c.create());
    EXPECT_EQ(
        decoded(c, sent(w, frame(2, x::telem::Series(-3.0F)))),
        (std::vector<std::vector<double>>{{-3}})
    );
    EXPECT_EQ(
        decoded(c, sent(w, frame(2, x::telem::Series(std::int64_t{-100})))),
        (std::vector<std::vector<double>>{{-100}})
    );
    EXPECT_EQ(
        decoded(c, sent(w, frame(2, x::telem::Series(std::uint8_t{7})))),
        (std::vector<std::vector<double>>{{7}})
    );
    assert_refuses_command(
        w,
        frame(2, x::telem::Series(std::int64_t{200})),
        {},
        "message cmd: field a: 200 is out of range for 8 bits"
    );
}

/// @brief it should refuse a uuid command for a number field in each format, as after a
/// type change of its channel to uuid, instead of throwing.
TEST(Writer, RefuseUUIDCommandsForNumberFields) {
    const auto id = x::uuid::create();
    const auto uuids = [&id] {
        x::telem::Series s(x::telem::UUID_T, 1);
        s.write(id.data(), 1);
        return frame(2, std::move(s));
    };
    const auto text = "message cmd: field a: \"" + id.to_string() +
                      "\" is not a number";
    auto b = binary_message();
    b.bind(byte<synnax::icd::IntegerBinaryField>("a", 0), 2, x::telem::FLOAT32_T);
    auto bw = ASSERT_NIL_P(b.create());
    assert_refuses_command(bw, uuids(), {}, text);
    auto t = message();
    t.bind(at("a", 0), 2, x::telem::FLOAT32_T);
    auto tw = ASSERT_NIL_P(t.create());
    assert_refuses_command(tw, uuids(), {}, text);
    auto j = json_message();
    j.bind(field<synnax::icd::FloatJSONField>("a"), 2, x::telem::FLOAT32_T);
    auto jw = ASSERT_NIL_P(j.create());
    assert_refuses_command(jw, uuids(), {}, text);
}

/// @brief it should round a fractional command for an integer field to the nearest
/// integer in JSON and binary, from a float channel and after a type change.
TEST(Writer, RoundFractionalCommandsForIntegerFields) {
    const auto commands = [] {
        return frame(2, x::telem::Series(1.5), 3, x::telem::Series(1.5));
    };
    auto j = json_message();
    j.bind(field<synnax::icd::IntegerJSONField>("a"), 2, x::telem::FLOAT64_T);
    j.bind(field<synnax::icd::IntegerJSONField>("b"), 3, x::telem::INT32_T);
    auto jw = ASSERT_NIL_P(j.create());
    EXPECT_EQ(sent(jw, commands()), (std::vector<std::string>{R"({"a":2,"b":2})"}));
    auto b = binary_message();
    b.bind(byte<synnax::icd::IntegerBinaryField>("a", 0), 2, x::telem::FLOAT64_T);
    b.bind(byte<synnax::icd::IntegerBinaryField>("b", 1), 3, x::telem::INT32_T);
    auto bw = ASSERT_NIL_P(b.create());
    EXPECT_EQ(
        decoded(b, sent(bw, commands())),
        (std::vector<std::vector<double>>{{2, 2}})
    );
}

/// @brief it should send a multiplexed binary message once each field that the
/// multiplexor selects has a command, and not wait for a field that it does not select.
TEST(Writer, WaitOnlyForSelectedBinaryFields) {
    auto c = binary_message();
    const auto m = byte<synnax::icd::UnsignedBinaryField>("m", 0);
    auto a = byte<synnax::icd::UnsignedBinaryField>("a", 1);
    a.multiplexor = m.key;
    a.multiplex_values = {0};
    auto b = byte<synnax::icd::UnsignedBinaryField>("b", 2);
    b.multiplexor = m.key;
    b.multiplex_values = {1};
    c.bind(m, 2);
    c.bind(a, 3);
    c.bind(b, 4);
    auto w = ASSERT_NIL_P(c.create());
    EXPECT_EQ(
        sent(w, frame(2, x::telem::Series(0.0), 3, x::telem::Series(5.0))),
        (std::vector<std::string>{std::string("\x00\x05\x00", 3)})
    );
    EXPECT_TRUE(sent(w, frame(2, x::telem::Series(1.0))).empty());
    EXPECT_EQ(
        sent(w, frame(4, x::telem::Series(7.0))),
        (std::vector<std::string>{std::string("\x01\x00\x07", 3)})
    );
}

/// @returns the payload of the request that c sends, and expects no error.
std::string requested(const Config &c) {
    auto request = ASSERT_NIL_P(Request::create(c.wm, c.ic, c.enumerations));
    std::vector<std::uint8_t> payload;
    EXPECT_NIL(request.encode(payload));
    return {payload.begin(), payload.end()};
}

/// @brief expects creating the request of c to fail with text.
void assert_refuses_request(const Config &c, const std::string &text) {
    const auto err = Request::create(c.wm, c.ic, c.enumerations).second;
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    EXPECT_EQ(err.data(), text);
}

/// @brief it should encode a request from the values of its value bindings and the
/// defaults of its other fields.
TEST(Request, EncodeValuesAndDefaults) {
    auto c = message();
    std::get<synnax::icd::TextPayload>(c.ic.messages[0].payload).prefix = "READ";
    const auto ch = at("channel", 1);
    c.add(ch);
    auto n = at("count", 2);
    n.default_ = 5;
    c.add(n);
    c.fix(ch.key, synnax::icd::FloatWriteValue{.value = 3});
    EXPECT_EQ(requested(c), "READ,3,5");
}

/// @brief it should encode a binary request from the defaults of its fields.
TEST(Request, EncodeBinaryDefaults) {
    auto c = binary_message();
    auto a = byte<synnax::icd::UnsignedBinaryField>("a", 0);
    a.default_ = 0xAA;
    c.add(a);
    const auto b = byte<synnax::icd::UnsignedBinaryField>("b", 1);
    c.add(b);
    c.fix(b.key, synnax::icd::UnsignedWriteValue{.value = 1});
    EXPECT_EQ(requested(c), std::string("\xAA\x01", 2));
}

/// @brief it should refuse a request that puts a field on a channel.
TEST(Request, RefuseChannelBinding) {
    auto c = message();
    c.bind(at("a", 0), 2);
    assert_refuses_request(
        c,
        "message cmd: field a of a request takes a value, not a channel"
    );
}

/// @brief it should refuse a request of a message that the ICD does not have.
TEST(Request, RefuseMissingMessage) {
    auto c = message();
    c.wm.message = x::uuid::create();
    assert_refuses_request(c, "the ICD valves does not have the message");
}

/// @brief it should refuse a request with a text field that has no value and no
/// default, and say that the field needs a value, not a channel.
TEST(Request, RefuseTextFieldWithNoValue) {
    auto c = message();
    c.add(at("a", 0));
    assert_refuses_request(c, "message cmd: field a: needs a value or a default");
}

/// @brief it should refuse a request with a binary field that has no value and no
/// default, and say that the field needs a value, not a channel.
TEST(Request, RefuseBinaryFieldWithNoValue) {
    auto c = binary_message();
    auto a = byte<synnax::icd::UnsignedBinaryField>("a", 0);
    a.default_ = 1;
    c.add(a);
    c.add(byte<synnax::icd::UnsignedBinaryField>("b", 1));
    assert_refuses_request(c, "message cmd: field b: needs a value or a default");
}

/// @brief it should refuse a request with a JSON field that has no value and no
/// default, and say that the field needs a value, not a channel.
TEST(Request, RefuseJSONFieldWithNoValue) {
    auto c = json_message();
    c.add(field<synnax::icd::FloatJSONField>("a"));
    assert_refuses_request(c, "message cmd: field a: needs a value or a default");
}

/// @brief it should keep the words of a write for a field with no channel and no
/// default, since a write task fills a field with a channel.
TEST(Writer, KeepChannelWordsForUnfilledField) {
    auto c = json_message();
    c.bind(field<synnax::icd::FloatJSONField>("a"), 2);
    c.add(field<synnax::icd::FloatJSONField>("b"));
    const auto err = c.create().second;
    ASSERT_OCCURRED_AS(err, codec::UNFILLED);
    EXPECT_EQ(err.data(), "message cmd: field b: needs a channel or a default");
}

/// @brief it should refuse a value that a field cannot hold.
TEST(Request, RefuseValueOutsideBounds) {
    auto c = message();
    auto low = at("l", 0);
    low.min = 0;
    c.add(low);
    c.fix(low.key, synnax::icd::FloatWriteValue{.value = -2});
    assert_refuses_request(c, "message cmd: field l: -2 is below the min 0");
}
}
