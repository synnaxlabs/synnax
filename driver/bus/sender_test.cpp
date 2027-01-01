// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <chrono>
#include <cstddef>
#include <cstdint>
#include <map>
#include <optional>
#include <span>
#include <string>
#include <tuple>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/bus/types.gen.h"
#include "client/cpp/channel/types.gen.h"
#include "client/cpp/enumeration/types.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/frame.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/bus/sender.h"
#include "driver/codec/json.h"
#include "driver/errors/errors.h"
#include "driver/transport/errors.h"
#include "driver/transport/transport.h"

namespace driver::bus {
namespace {
using Writes = std::vector<std::string>;

/// @brief Wire is a transport that keeps the bytes of each write.
class Wire final : public transport::Transport {
public:
    Writes writes;
    /// @brief kinds holds the frame kind of each write that kept its bytes.
    std::vector<transport::FrameKind> kinds;
    /// @brief attempts is the number of writes, including failed ones.
    std::size_t attempts = 0;
    /// @brief err is the error of each write, which then keeps no bytes.
    x::errors::Error err;
    /// @brief limit is the most bytes that one write takes. A larger write fails with
    /// VALIDATION, as a datagram socket refuses a datagram that is too large.
    std::size_t limit = SIZE_MAX;

    std::pair<transport::Chunk, x::errors::Error>
    read(x::telem::TimeSpan /*timeout*/) override {
        return {{}, x::errors::NIL};
    }

    x::errors::Error write(
        const std::span<const std::uint8_t> data,
        const transport::FrameKind kind,
        x::telem::TimeSpan /*timeout*/
    ) override {
        this->attempts++;
        if (this->err) return this->err;
        if (data.size() > this->limit)
            return x::errors::Error(x::errors::VALIDATION, "datagram too large");
        this->writes.emplace_back(data.begin(), data.end());
        this->kinds.push_back(kind);
        return x::errors::NIL;
    }
};

/// @returns t as an open transport, as transport::Connection::Guard::transport returns
/// it.
std::pair<transport::Transport *, x::errors::Error> open(Wire &t) {
    return {&t, x::errors::NIL};
}

/// @brief CLOSED is the error of a transport that closed.
const x::errors::Error CLOSED(transport::UNREACHABLE_ERROR, "the port closed");

/// @brief Steady is a steady clock that a spec moves by hand.
struct Steady {
    std::chrono::steady_clock::time_point time;

    [[nodiscard]] transport::Clock clock() {
        return [this] { return this->time; };
    }
};

/// @brief Config holds an ICD with one message, the target that sends it, the channels
/// of its fields, and the enumerations that they link.
struct Config {
    synnax::icd::ICD ic;
    synnax::bus::WriteTarget target;
    std::map<synnax::channel::Key, synnax::channel::Channel> channels;
    codec::Enumerations enumerations;

    explicit Config(
        const synnax::icd::Payload &payload = synnax::icd::TextPayload{},
        std::optional<synnax::icd::Framing> framing = synnax::icd::DelimitedFraming{}
    ) {
        this->ic.key = x::uuid::create();
        this->ic.name = "valves";
        this->ic.framing = std::move(framing);
        synnax::icd::Message m;
        m.key = x::uuid::create();
        m.name = "cmd";
        m.payload = payload;
        this->ic.messages = {m};
        this->target.icd = this->ic.key;
        this->target.message.message = m.key;
    }

    /// @brief adds f to the message and binds it to a float64 channel with key.
    template<typename Payload, typename Field>
    void bind(Field f, const synnax::channel::Key key) {
        f.key = x::uuid::create();
        std::get<Payload>(this->ic.messages[0].payload).fields.push_back(f);
        synnax::icd::ChannelWriteBinding b;
        b.field = f.key;
        b.channel = key;
        this->target.message.bindings.emplace_back(b);
        synnax::channel::Channel ch;
        ch.key = key;
        ch.data_type = x::telem::FLOAT64_T;
        this->channels.insert_or_assign(key, ch);
    }

    /// @brief adds a text field at position with default to the message, and binds it
    /// to channel key.
    void bind_text(
        const std::uint32_t position,
        const synnax::channel::Key key,
        const std::optional<double> default_ = std::nullopt
    ) {
        synnax::icd::DelimitedTextField f;
        f.name = std::string(1, static_cast<char>('a' + position));
        f.position = position;
        if (default_.has_value()) f.default_ = *default_;
        this->bind<synnax::icd::TextPayload>(f, key);
    }

    [[nodiscard]] std::pair<Sender, x::errors::Error> create(
        const bool datagram = false,
        transport::Clock now = std::chrono::steady_clock::now,
        const Header &header = nullptr
    ) const {
        return Sender::create(
            {this->target},
            {this->ic},
            this->channels,
            this->enumerations,
            datagram,
            std::move(now),
            header
        );
    }
};

/// @brief returns a config whose text field a at position 0 takes channel 2, and whose
/// field b at position 1 with default 5 takes channel 3.
Config setpoints() {
    Config cfg;
    cfg.bind_text(0, 2, 0);
    cfg.bind_text(1, 3, 5);
    return cfg;
}

/// @brief returns a config whose text field a at position 0 with default 0 takes
/// channel 2, and whose field b at position 1 with default 5 takes channel 3. It sends
/// every 100 ms.
Config periodic() {
    auto cfg = setpoints();
    cfg.target.period = 100 * x::telem::MILLISECOND;
    return cfg;
}

/// @brief returns a frame that holds s for channel key.
x::telem::Frame frame(const synnax::channel::Key key, x::telem::Series s) {
    return {key, std::move(s)};
}

/// @brief returns a frame that holds a for channel key and b for channel other.
x::telem::Frame frame(
    const synnax::channel::Key key,
    const double a,
    const synnax::channel::Key other,
    const double b
) {
    x::telem::Frame fr(2);
    fr.emplace(key, x::telem::Series(a));
    fr.emplace(other, x::telem::Series(b));
    return fr;
}

/// @brief returns a sender of two targets with no period. The fields of the first take
/// channels 2 and 3 and have no default, so that it waits for a command of each. The
/// field of channel 2 has a max of 10. The field of the other takes channel 4. When
/// waiting_last is true, the first target goes last.
std::pair<Sender, x::errors::Error> waiting_and_other(const bool waiting_last = false) {
    Config waiting;
    synnax::icd::DelimitedTextField a;
    a.name = "a";
    a.max = 10;
    waiting.bind<synnax::icd::TextPayload>(a, 2);
    waiting.bind_text(1, 3);
    Config other;
    other.bind_text(0, 4);
    auto channels = waiting.channels;
    channels.insert(other.channels.begin(), other.channels.end());
    std::vector targets{waiting.target, other.target};
    if (waiting_last) std::swap(targets[0], targets[1]);
    return Sender::create(targets, {waiting.ic, other.ic}, channels, {}, false);
}

/// @brief expects creating a sender of cfg on a stream to fail with text.
void assert_refuses(const Config &cfg, const std::string &text) {
    const auto err = cfg.create().second;
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    EXPECT_EQ(err.data(), text);
}
}

/// @brief it should send one message for each command on a target with no period.
TEST(Sender, SendsMessageForEachCommand) {
    auto s = ASSERT_NIL_P(setpoints().create());
    Wire t;
    ASSERT_TRUE(
        ASSERT_NIL_P(
            s.write(open(t), frame(2, x::telem::Series(std::vector<double>{1, 2})))
        )
            .empty()
    );
    ASSERT_EQ(t.writes, (Writes{"1,5\n", "2,5\n"}));
}

/// @brief it should send one message for a frame with commands on several channels.
TEST(Sender, SendsOneMessageForCommandsOnSeveralChannels) {
    auto s = ASSERT_NIL_P(setpoints().create());
    Wire t;
    x::telem::Frame fr(2);
    fr.emplace(2, x::telem::Series(1.0));
    fr.emplace(3, x::telem::Series(2.0));
    ASSERT_NIL_P(s.write(open(t), fr));
    ASSERT_EQ(t.writes, (Writes{"1,2\n"}));
}

/// @brief it should send nothing on send for a target with no period, and wait for no
/// target.
TEST(Sender, WaitsForeverWithNoPeriod) {
    auto s = ASSERT_NIL_P(setpoints().create());
    Wire t;
    ASSERT_FALSE(s.periodic());
    ASSERT_EQ(ASSERT_NIL_P(s.send(t)), x::telem::TimeSpan::max());
    ASSERT_TRUE(t.writes.empty());
}

/// @brief it should be periodic when any target has a period.
TEST(Sender, IsPeriodicWhenATargetHasAPeriod) {
    const auto once = setpoints();
    const auto every = periodic();
    auto s = ASSERT_NIL_P(
        Sender::create(
            {once.target, every.target},
            {once.ic, every.ic},
            {{2, once.channels.at(2)}, {3, once.channels.at(3)}},
            {},
            false
        )
    );
    ASSERT_TRUE(s.periodic());
}

/// @brief it should send the last command of each field once per period, and the
/// default of a field with no command yet.
TEST(Sender, SendsLastCommandsEachPeriod) {
    Steady clock;
    auto s = ASSERT_NIL_P(periodic().create(false, clock.clock()));
    Wire t;
    ASSERT_EQ(ASSERT_NIL_P(s.send(t)), 100 * x::telem::MILLISECOND);
    ASSERT_EQ(t.writes, (Writes{"0,5\n"}));
    ASSERT_NIL_P(
        s.write(open(t), frame(2, x::telem::Series(std::vector<double>{1, 2})))
    );
    ASSERT_EQ(t.writes.size(), 1U);
    clock.time += std::chrono::milliseconds(60);
    ASSERT_EQ(ASSERT_NIL_P(s.send(t)), 40 * x::telem::MILLISECOND);
    ASSERT_EQ(t.writes.size(), 1U);
    clock.time += std::chrono::milliseconds(40);
    ASSERT_NIL_P(s.send(t));
    ASSERT_EQ(t.writes, (Writes{"0,5\n", "2,5\n"}));
}

/// @brief it should send one message after a stall, not one for each missed period.
TEST(Sender, SkipsMissedPeriods) {
    Steady clock;
    auto s = ASSERT_NIL_P(periodic().create(false, clock.clock()));
    Wire t;
    ASSERT_NIL_P(s.send(t));
    clock.time += std::chrono::milliseconds(350);
    ASSERT_NIL_P(s.send(t));
    ASSERT_EQ(ASSERT_NIL_P(s.send(t)), 100 * x::telem::MILLISECOND);
    ASSERT_EQ(t.writes.size(), 2U);
}

/// @brief it should send nothing on a period until a field with no default has its
/// first command.
TEST(Sender, WaitsForFirstCommandOfFieldWithNoDefault) {
    Steady clock;
    Config cfg;
    cfg.bind_text(0, 2);
    cfg.target.period = 100 * x::telem::MILLISECOND;
    auto s = ASSERT_NIL_P(cfg.create(false, clock.clock()));
    Wire t;
    ASSERT_NIL_P(s.send(t));
    ASSERT_TRUE(t.writes.empty());
    ASSERT_NIL_P(s.write(open(t), frame(2, x::telem::Series(3.0))));
    ASSERT_TRUE(t.writes.empty());
    clock.time += std::chrono::milliseconds(100);
    ASSERT_NIL_P(s.send(t));
    ASSERT_EQ(t.writes, (Writes{"3\n"}));
}

/// @brief it should return the error of a closed transport for a command of a target
/// with a period, and go on with the command before it once the transport opens.
TEST(Sender, KeepsNoCommandOfPeriodicTargetWhileClosed) {
    Steady clock;
    auto s = ASSERT_NIL_P(periodic().create(false, clock.clock()));
    Wire t;
    ASSERT_NIL_P(s.write(open(t), frame(2, x::telem::Series(1.0))));
    const auto late = frame(2, x::telem::Series(std::vector<double>{3, 4}));
    ASSERT_OCCURRED_AS_P(
        s.write({nullptr, CLOSED}, late),
        transport::UNREACHABLE_ERROR
    );
    ASSERT_NIL_P(s.send(t));
    ASSERT_EQ(t.writes, (Writes{"1,5\n"}));
    ASSERT_NIL_P(s.write(open(t), late));
    clock.time += std::chrono::milliseconds(100);
    ASSERT_NIL_P(s.send(t));
    ASSERT_EQ(t.writes, (Writes{"1,5\n", "4,5\n"}));
}

/// @brief it should warn about a command that its field refuses while the transport is
/// closed, and return no error that has the caller send it again.
TEST(Sender, RefusesCommandOfPeriodicTargetWhileClosed) {
    Config cfg;
    synnax::icd::DelimitedTextField a;
    a.name = "a";
    a.max = 10;
    cfg.bind<synnax::icd::TextPayload>(a, 2);
    cfg.target.period = 100 * x::telem::MILLISECOND;
    auto s = ASSERT_NIL_P(cfg.create());
    const auto warning = ASSERT_NIL_P(
        s.write({nullptr, CLOSED}, frame(2, x::telem::Series(99.0)))
    );
    EXPECT_EQ(warning.message, "Skipped invalid command");
    EXPECT_EQ(s.refused(), std::vector<synnax::channel::Key>{2});
}

/// @brief it should return no error of a closed transport for a frame with no command
/// of a target with a period.
TEST(Sender, IgnoresOtherChannelsWhileClosed) {
    auto s = ASSERT_NIL_P(periodic().create());
    ASSERT_NIL_P(s.write({nullptr, CLOSED}, frame(9, x::telem::Series(1.0))));
}

/// @brief it should keep no command of a target with a period when another target
/// closes the transport in the same write, in either order of the targets.
TEST(Sender, KeepsNoPeriodicCommandOfWriteThatClosesTransport) {
    const auto every = periodic();
    Config once;
    once.bind_text(0, 4);
    auto channels = every.channels;
    channels.insert(once.channels.begin(), once.channels.end());
    for (const auto &targets:
         {std::vector{every.target, once.target},
          std::vector{once.target, every.target}}) {
        auto s = ASSERT_NIL_P(
            Sender::create(targets, {every.ic, once.ic}, channels, {}, false)
        );
        Wire t;
        t.err = CLOSED;
        ASSERT_OCCURRED_AS_P(
            s.write(open(t), frame(2, 3, 4, 7)),
            transport::UNREACHABLE_ERROR
        );
        t.err = x::errors::NIL;
        ASSERT_NIL_P(s.send(t));
        EXPECT_EQ(t.writes, (Writes{"0,5\n"}));
    }
}

/// @brief it should return the error of a closed transport when a target with no period
/// has a message to send, and not send its command later with another one.
TEST(Sender, ReturnsClosedErrorForTargetWithNoPeriod) {
    Config cfg;
    cfg.bind_text(0, 2);
    cfg.bind_text(1, 3, 0);
    auto s = ASSERT_NIL_P(cfg.create());
    Wire t;
    ASSERT_NIL_P(s.write(open(t), frame(2, x::telem::Series(5.0))));
    ASSERT_OCCURRED_AS_P(
        s.write({nullptr, CLOSED}, frame(2, x::telem::Series(1.0))),
        transport::UNREACHABLE_ERROR
    );
    ASSERT_NIL_P(s.write(open(t), frame(3, x::telem::Series(2.0))));
    ASSERT_EQ(t.writes, (Writes{"5,0\n", "5,2\n"}));
}

/// @brief it should drop each command of a first message that fails, and give back the
/// ones that waited for it.
TEST(Sender, GivesBackWaitingCommandsOfFailedMessage) {
    Config cfg;
    cfg.bind_text(0, 2);
    cfg.bind_text(1, 3);
    auto s = ASSERT_NIL_P(cfg.create());
    Wire t;
    ASSERT_NIL_P(s.write(open(t), frame(2, x::telem::Series(1.0))));
    x::telem::Frame taken;
    ASSERT_OCCURRED_AS_P(
        s.write({nullptr, CLOSED}, frame(3, x::telem::Series(5.0)), &taken),
        transport::UNREACHABLE_ERROR
    );
    ASSERT_EQ(taken.size(), 1U);
    EXPECT_EQ(taken.at<double>(2, 0), 1.0);
    ASSERT_NIL_P(s.write(open(t), frame(3, x::telem::Series(6.0))));
    EXPECT_TRUE(t.writes.empty());
    ASSERT_NIL_P(s.write(open(t), taken));
    EXPECT_EQ(t.writes, (Writes{"1,6\n"}));
}

/// @brief it should drop a command that waits for the first command of another field
/// when the message of another target in the same write fails, so that it goes out
/// only when the write is sent again.
TEST(Sender, DropsWaitingCommandWhenOtherTargetFails) {
    auto s = ASSERT_NIL_P(waiting_and_other());
    Wire t;
    t.err = CLOSED;
    const auto fr = frame(2, 1, 4, 7);
    x::telem::Frame taken;
    ASSERT_OCCURRED_AS_P(s.write(open(t), fr, &taken), transport::UNREACHABLE_ERROR);
    EXPECT_TRUE(taken.empty());
    t.err = x::errors::NIL;
    ASSERT_NIL_P(s.write(open(t), frame(3, x::telem::Series(5.0))));
    EXPECT_TRUE(t.writes.empty());
    ASSERT_NIL_P(s.write(open(t), fr));
    EXPECT_EQ(t.writes, (Writes{"1,5\n", "7\n"}));
}

/// @brief it should drop a command that waits for the first command of another field
/// when the transport is closed and another target has a message to send.
TEST(Sender, DropsWaitingCommandWhenClosed) {
    auto s = ASSERT_NIL_P(waiting_and_other());
    ASSERT_OCCURRED_AS_P(
        s.write({nullptr, CLOSED}, frame(2, 1, 4, 7)),
        transport::UNREACHABLE_ERROR
    );
    Wire t;
    ASSERT_NIL_P(s.write(open(t), frame(3, x::telem::Series(5.0))));
    EXPECT_TRUE(t.writes.empty());
}

/// @brief it should give back a command that waits in a target that a write skips
/// after an earlier target closes the transport, when the write has a command for the
/// target, and not send the command later with another one.
TEST(Sender, GivesBackWaitingCommandOfSkippedTarget) {
    auto s = ASSERT_NIL_P(waiting_and_other(true));
    Wire t;
    ASSERT_NIL_P(s.write(open(t), frame(2, x::telem::Series(1.0))));
    t.err = CLOSED;
    x::telem::Frame taken;
    ASSERT_OCCURRED_AS_P(
        s.write(open(t), frame(3, 5, 4, 7), &taken),
        transport::UNREACHABLE_ERROR
    );
    ASSERT_EQ(taken.size(), 1U);
    EXPECT_EQ(taken.at<double>(2, 0), 1.0);
    t.err = x::errors::NIL;
    ASSERT_NIL_P(s.write(open(t), frame(3, x::telem::Series(6.0))));
    EXPECT_TRUE(t.writes.empty());
}

/// @brief it should give back a command that waits for the first command of another
/// field when the message of another target fails and the write holds only a refused
/// command of its field, so that a write of the frame and the given back command sends
/// it later.
TEST(Sender, GivesBackWaitingCommandOfRefusedField) {
    auto s = ASSERT_NIL_P(waiting_and_other());
    Wire t;
    ASSERT_NIL_P(s.write(open(t), frame(2, x::telem::Series(1.0))));
    t.err = CLOSED;
    auto fr = frame(2, 99, 4, 7);
    x::telem::Frame taken;
    ASSERT_OCCURRED_AS_P(s.write(open(t), fr, &taken), transport::UNREACHABLE_ERROR);
    ASSERT_EQ(taken.size(), 1U);
    EXPECT_EQ(taken.at<double>(2, 0), 1.0);
    for (const auto &[channel, command]: taken)
        fr.emplace(channel, std::move(command));
    t.err = x::errors::NIL;
    ASSERT_NIL_P(s.write(open(t), fr));
    ASSERT_NIL_P(s.write(open(t), frame(3, x::telem::Series(5.0))));
    EXPECT_EQ(t.writes, (Writes{"7\n", "1,5\n"}));
}

/// @brief it should keep a command that waits for the first command of another field
/// when a write with no command for its target fails.
TEST(Sender, KeepsWaitingCommandOfTargetWithNoCommandInFailedWrite) {
    auto s = ASSERT_NIL_P(waiting_and_other());
    Wire t;
    ASSERT_NIL_P(s.write(open(t), frame(2, x::telem::Series(1.0))));
    t.err = CLOSED;
    x::telem::Frame taken;
    ASSERT_OCCURRED_AS_P(
        s.write(open(t), frame(4, x::telem::Series(7.0)), &taken),
        transport::UNREACHABLE_ERROR
    );
    EXPECT_TRUE(taken.empty());
    t.err = x::errors::NIL;
    ASSERT_NIL_P(s.write(open(t), frame(3, x::telem::Series(5.0))));
    EXPECT_EQ(t.writes, (Writes{"1,5\n"}));
}

/// @brief it should send the default of a field and make a target due at once after a
/// reset.
TEST(Sender, SendsDefaultAfterReset) {
    Steady clock;
    Config cfg;
    cfg.bind_text(0, 2, 7);
    cfg.target.period = 100 * x::telem::MILLISECOND;
    auto s = ASSERT_NIL_P(cfg.create(false, clock.clock()));
    Wire t;
    ASSERT_NIL_P(s.write(open(t), frame(2, x::telem::Series(3.0))));
    ASSERT_EQ(ASSERT_NIL_P(s.send(t)), 100 * x::telem::MILLISECOND);
    s.reset();
    ASSERT_EQ(ASSERT_NIL_P(s.send(t)), 100 * x::telem::MILLISECOND);
    ASSERT_EQ(t.writes, (Writes{"3\n", "7\n"}));
}

/// @brief it should drop a command that its field refuses with a warning, and send the
/// last good command of the field.
TEST(Sender, KeepsLastGoodCommandWhenFieldRefuses) {
    Steady clock;
    Config cfg;
    synnax::icd::DelimitedTextField a;
    a.name = "a";
    a.min = 0;
    a.max = 10;
    cfg.bind<synnax::icd::TextPayload>(a, 2);
    cfg.target.period = 100 * x::telem::MILLISECOND;
    auto s = ASSERT_NIL_P(cfg.create(false, clock.clock()));
    Wire t;
    ASSERT_TRUE(
        ASSERT_NIL_P(s.write(open(t), frame(2, x::telem::Series(4.0)))).empty()
    );
    const auto warning = ASSERT_NIL_P(
        s.write(open(t), frame(2, x::telem::Series(11.0)))
    );
    ASSERT_EQ(warning.message, "Skipped invalid command");
    ASSERT_EQ(warning.description, "message cmd: field a: 11 is above the max 10");
    ASSERT_NIL_P(s.send(t));
    ASSERT_EQ(t.writes, (Writes{"4\n"}));
}

/// @brief it should send each message in the framing of its ICD.
TEST(Sender, FramesMessage) {
    Config cfg{synnax::icd::JSONPayload{}, synnax::icd::CobsFraming{}};
    synnax::icd::FloatJSONField a;
    a.name = "a";
    a.pointer = "/a";
    cfg.bind<synnax::icd::JSONPayload>(a, 2);
    auto s = ASSERT_NIL_P(cfg.create());
    Wire t;
    ASSERT_NIL_P(s.write(open(t), frame(2, x::telem::Series(1.0))));
    ASSERT_EQ(t.writes, (Writes{std::string("\x08{\"a\":1}") + '\0'}));
}

/// @brief it should send the word of a command on a field with words.
TEST(Sender, SendsWordOfCommand) {
    const synnax::enumeration::Enumeration valve{
        .key = x::uuid::create(),
        .name = "Valve",
        .entries = {{.key = "open", .value = 1, .name = "Open"}},
    };
    Config cfg{synnax::icd::JSONPayload{}};
    synnax::icd::FloatJSONField pos;
    pos.name = "pos";
    pos.pointer = "/pos";
    pos.states = synnax::icd::States{
        .enumeration = valve.key,
        .words = {{.text = "OPEN", .entry = "open"}},
    };
    cfg.bind<synnax::icd::JSONPayload>(pos, 2);
    cfg.enumerations = {{valve.key, valve}};
    auto s = ASSERT_NIL_P(cfg.create());
    Wire t;
    ASSERT_NIL_P(s.write(open(t), frame(2, x::telem::Series(1.0))));
    ASSERT_EQ(t.writes, (Writes{"{\"pos\":\"OPEN\"}\n"}));
}

/// @brief it should frame a binary message as it frames text and JSON.
TEST(Sender, FramesBinaryMessage) {
    Config cfg{synnax::icd::BinaryPayload{}, synnax::icd::CobsFraming{}};
    synnax::icd::UnsignedBinaryField a;
    a.name = "a";
    cfg.bind<synnax::icd::BinaryPayload>(a, 2);
    auto s = ASSERT_NIL_P(cfg.create());
    Wire t;
    ASSERT_NIL_P(s.write(open(t), frame(2, x::telem::Series(0.0))));
    ASSERT_EQ(t.writes, (Writes{std::string("\x01\x01\x00", 3)}));
}

/// @brief it should send a binary message as binary, and a text or JSON message as
/// text, on each command and each period.
TEST(Sender, SendsInFrameKindOfMessage) {
    Config binary{synnax::icd::BinaryPayload{}, std::nullopt};
    synnax::icd::UnsignedBinaryField a;
    a.name = "a";
    a.default_ = x::payload::Unsigned{0};
    binary.bind<synnax::icd::BinaryPayload>(a, 2);
    binary.target.period = 100 * x::telem::MILLISECOND;
    Config json{synnax::icd::JSONPayload{}, std::nullopt};
    synnax::icd::FloatJSONField v;
    v.name = "v";
    v.pointer = "/v";
    json.bind<synnax::icd::JSONPayload>(v, 3);
    Config text{synnax::icd::TextPayload{}, std::nullopt};
    text.bind_text(0, 4);
    auto s = ASSERT_NIL_P(
        Sender::create(
            {binary.target, json.target, text.target},
            {binary.ic, json.ic, text.ic},
            {{2, binary.channels.at(2)},
             {3, json.channels.at(3)},
             {4, text.channels.at(4)}},
            {},
            true
        )
    );
    Wire t;
    ASSERT_NIL_P(s.send(t));
    x::telem::Frame fr(3, x::telem::Series(1.0));
    fr.emplace(4, x::telem::Series(2.0));
    ASSERT_NIL_P(s.write(open(t), fr));
    ASSERT_EQ(
        t.kinds,
        (std::vector{
            transport::FrameKind::BINARY,
            transport::FrameKind::TEXT,
            transport::FrameKind::TEXT,
        })
    );
}

/// @brief it should send a JSON message as text with no framing or a newline
/// delimiter, and as binary in a framing that adds bytes that are not UTF-8.
TEST(Sender, SendsTextOnlyInFramingThatKeepsText) {
    using transport::FrameKind;
    const std::vector<
        std::tuple<std::string, std::optional<synnax::icd::Framing>, FrameKind>>
        cases{
            {"no framing", std::nullopt, FrameKind::TEXT},
            {"newline",
             synnax::icd::DelimitedFraming{.delimiter = "\n"},
             FrameKind::TEXT},
            {"COBS", synnax::icd::CobsFraming{}, FrameKind::BINARY},
            {"SLIP", synnax::icd::SlipFraming{}, FrameKind::BINARY},
            {"0xFF",
             synnax::icd::DelimitedFraming{.delimiter = "\xFF"},
             FrameKind::BINARY},
    };
    for (const auto &[name, framing, kind]: cases) {
        SCOPED_TRACE(name);
        Config cfg{synnax::icd::JSONPayload{}, framing};
        synnax::icd::FloatJSONField v;
        v.name = "v";
        v.pointer = "/v";
        cfg.bind<synnax::icd::JSONPayload>(v, 2);
        auto s = ASSERT_NIL_P(cfg.create(true));
        Wire t;
        ASSERT_NIL_P(s.write(open(t), frame(2, x::telem::Series(1.0))));
        EXPECT_EQ(t.kinds, std::vector{kind});
    }
}

/// @brief it should return the error of a framing that cannot hold a message.
TEST(Sender, ReturnsFramingError) {
    Config cfg{synnax::icd::TextPayload{}, synnax::icd::FixedFraming{.length = 2}};
    cfg.bind_text(0, 2);
    auto s = ASSERT_NIL_P(cfg.create());
    Wire t;
    const auto err = s.write(open(t), frame(2, x::telem::Series(123.0))).second;
    ASSERT_OCCURRED_AS(err, x::errors::VALIDATION);
    EXPECT_EQ(err.data(), "the frame has 3 bytes, not the fixed length of 2");
    ASSERT_TRUE(t.writes.empty());
}

/// @brief it should send a datagram with no framing as the bare message.
TEST(Sender, SendsDatagramWithNoFraming) {
    Config cfg{synnax::icd::TextPayload{}, std::nullopt};
    cfg.bind_text(0, 2);
    auto s = ASSERT_NIL_P(cfg.create(true));
    Wire t;
    ASSERT_NIL_P(s.write(open(t), frame(2, x::telem::Series(1.0))));
    ASSERT_EQ(t.writes, (Writes{"1"}));
}

/// @brief it should return the error of the transport and send nothing more in the
/// write, and each target should go back to the last command that it sent.
TEST(Sender, ReturnsTransportErrorOfCommand) {
    const auto a = setpoints();
    const auto b = setpoints();
    auto s = ASSERT_NIL_P(
        Sender::create({a.target, b.target}, {a.ic, b.ic}, a.channels, {}, false)
    );
    Wire t;
    ASSERT_NIL_P(s.write(open(t), frame(2, x::telem::Series(5.0))));
    t.err = CLOSED;
    ASSERT_OCCURRED_AS_P(
        s.write(open(t), frame(2, x::telem::Series(1.0))),
        transport::UNREACHABLE_ERROR
    );
    ASSERT_EQ(t.attempts, 3U);
    t.err = x::errors::NIL;
    ASSERT_NIL_P(s.write(open(t), frame(3, x::telem::Series(2.0))));
    ASSERT_EQ(t.writes, (Writes{"5,5\n", "5,5\n", "5,2\n", "5,2\n"}));
}

/// @brief it should stop a send at the first error of the transport, so that it waits
/// for one write, and move each due target to its next period.
TEST(Sender, StopsSendAtTransportError) {
    Steady clock;
    const auto a = periodic();
    const auto b = periodic();
    auto s = ASSERT_NIL_P(
        Sender::create(
            {a.target, b.target},
            {a.ic, b.ic},
            a.channels,
            {},
            false,
            clock.clock()
        )
    );
    Wire t;
    t.err = CLOSED;
    ASSERT_EQ(
        ASSERT_OCCURRED_AS_P(s.send(t), transport::UNREACHABLE_ERROR),
        100 * x::telem::MILLISECOND
    );
    ASSERT_EQ(t.attempts, 1U);
    t.err = x::errors::NIL;
    ASSERT_NIL_P(s.send(t));
    ASSERT_EQ(t.attempts, 1U);
    clock.time += std::chrono::milliseconds(100);
    ASSERT_NIL_P(s.send(t));
    ASSERT_EQ(t.writes, (Writes{"0,5\n", "0,5\n"}));
}

/// @brief it should move a target that fails to its next period, send the due targets
/// after it, and return the error of the transport, or else the first error.
TEST(Sender, AdvancesTargetThatFails) {
    Steady clock;
    Config a{synnax::icd::TextPayload{}, synnax::icd::FixedFraming{.length = 2}};
    a.bind_text(0, 2, 123);
    a.target.period = 100 * x::telem::MILLISECOND;
    const auto b = periodic();
    auto s = ASSERT_NIL_P(
        Sender::create(
            {a.target, b.target},
            {a.ic, b.ic},
            b.channels,
            {},
            false,
            clock.clock()
        )
    );
    Wire t;
    ASSERT_EQ(
        ASSERT_OCCURRED_AS_P(s.send(t), x::errors::VALIDATION),
        100 * x::telem::MILLISECOND
    );
    ASSERT_EQ(t.writes, (Writes{"0,5\n"}));
    ASSERT_EQ(ASSERT_NIL_P(s.send(t)), 100 * x::telem::MILLISECOND);
    clock.time += std::chrono::milliseconds(100);
    ASSERT_OCCURRED_AS_P(s.send(t), x::errors::VALIDATION);
    ASSERT_EQ(t.writes, (Writes{"0,5\n", "0,5\n"}));
    t.err = CLOSED;
    clock.time += std::chrono::milliseconds(100);
    ASSERT_OCCURRED_AS_P(s.send(t), transport::UNREACHABLE_ERROR);
}

/// @brief it should send the commands of the other targets in a write after the
/// transport refuses the message of one target for its size.
TEST(Sender, WritesOtherTargetsAfterSizeRefusal) {
    Config a;
    a.bind_text(0, 2);
    Config b;
    b.bind_text(0, 3);
    auto channels = a.channels;
    channels.insert(b.channels.begin(), b.channels.end());
    auto s = ASSERT_NIL_P(
        Sender::create({a.target, b.target}, {a.ic, b.ic}, channels, {}, false)
    );
    Wire t;
    t.limit = 5;
    x::telem::Frame fr(2);
    fr.emplace(2, x::telem::Series(123456.0));
    fr.emplace(3, x::telem::Series(1.0));
    ASSERT_OCCURRED_AS_P(s.write(open(t), fr), x::errors::VALIDATION);
    ASSERT_EQ(t.writes, (Writes{"1\n"}));
}

/// @brief it should send the other due targets after the transport refuses the message
/// of one target for its size.
TEST(Sender, SendsOtherTargetsAfterSizeRefusal) {
    Steady clock;
    Config a;
    a.bind_text(0, 2, 123456);
    a.target.period = 100 * x::telem::MILLISECOND;
    const auto b = periodic();
    auto s = ASSERT_NIL_P(
        Sender::create(
            {a.target, b.target},
            {a.ic, b.ic},
            b.channels,
            {},
            false,
            clock.clock()
        )
    );
    Wire t;
    t.limit = 5;
    ASSERT_OCCURRED_AS_P(s.send(t), x::errors::VALIDATION);
    ASSERT_EQ(t.writes, (Writes{"0,5\n"}));
}

/// @brief it should refuse a target whose ICD does not exist.
TEST(Sender, RefusesMissingICD) {
    auto cfg = setpoints();
    const auto key = x::uuid::create();
    cfg.target.icd = key;
    assert_refuses(cfg, "ICD " + key.to_string() + " does not exist");
}

/// @brief it should refuse an ICD with no framing on a stream.
TEST(Sender, RefusesStreamICDWithNoFraming) {
    auto cfg = setpoints();
    cfg.ic.framing = std::nullopt;
    assert_refuses(cfg, "ICD valves has no framing to split the stream with");
}

/// @brief it should refuse an ICD whose framing fails to create, and name the ICD.
TEST(Sender, RefusesICDWhoseFramingFailsToCreate) {
    auto cfg = setpoints();
    cfg.ic.framing = synnax::icd::SyncFraming{.length_size = "three"};
    assert_refuses(cfg, "ICD valves: unknown length size three");
}

/// @brief it should refuse a target whose message the Writer refuses, with the error
/// of the Writer.
TEST(Sender, RefusesMessageThatWriterRefuses) {
    const Config cfg;
    assert_refuses(cfg, "message \"cmd\" has no fields");
}

/// @brief it should give the header the ICD and message of the target, and send each
/// payload through the Encode of the header in place of the framing of the ICD.
TEST(Sender, SendsThroughHeader) {
    std::vector<std::string> named;
    const Header header = [&named](
                              const synnax::icd::ICD &ic,
                              const synnax::icd::Message &msg
                          ) -> std::pair<Encode, x::errors::Error> {
        named.push_back(ic.name + "/" + msg.name);
        return {
            [](const std::span<const std::uint8_t> payload,
               std::vector<std::uint8_t> &out) {
                out.push_back('<');
                out.insert(out.end(), payload.begin(), payload.end());
                out.push_back('>');
                return x::errors::NIL;
            },
            x::errors::NIL,
        };
    };
    auto s = ASSERT_NIL_P(
        setpoints().create(false, std::chrono::steady_clock::now, header)
    );
    ASSERT_EQ(named, (std::vector<std::string>{"valves/cmd"}));
    Wire t;
    ASSERT_NIL_P(s.write(open(t), frame(2, x::telem::Series(std::vector<double>{1}))));
    ASSERT_EQ(t.writes, (Writes{"<1,5>"}));
}

/// @brief it should refuse a target whose header refuses its message, with the error
/// of the header as it is.
TEST(Sender, RefusesTargetThatHeaderRefuses) {
    const Header header =
        [](const synnax::icd::ICD &ic,
           const synnax::icd::Message &msg) -> std::pair<Encode, x::errors::Error> {
        return {
            nullptr,
            x::errors::Error(
                driver::errors::CONFIGURATION_ERROR,
                "message " + msg.name + " of ICD " + ic.name + " has no header"
            ),
        };
    };
    const auto
        err = setpoints().create(false, std::chrono::steady_clock::now, header).second;
    ASSERT_OCCURRED_AS(err, driver::errors::CONFIGURATION_ERROR);
    ASSERT_EQ(err.data(), "message cmd of ICD valves has no header");
}
}
