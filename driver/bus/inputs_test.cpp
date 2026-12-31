// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <string>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/bus/types.gen.h"
#include "client/cpp/icd/types.gen.h"
#include "x/cpp/json/json.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/bus/inputs.h"
#include "driver/icd/retrieve.h"

namespace driver::bus {
namespace {
/// @brief InputsTest holds an ICD with the messages Reply and Other, which the entry
/// reads into the channels 1 and 2, and two requests: Ask, which Reply answers, and
/// Set, which names no reply.
class InputsTest : public ::testing::Test {
protected:
    synnax::icd::FieldKey field = x::uuid::create();
    synnax::icd::FieldKey sensor = x::uuid::create();
    synnax::icd::Message reply = message(this->field);
    synnax::icd::Message other = message(this->field);
    synnax::icd::Message ask = message(this->sensor);
    synnax::icd::Message set = message(this->sensor);
    synnax::bus::ReadEntry entry;

    void SetUp() override {
        this->ask.replies = {this->reply.key};
        this->entry.icd = x::uuid::create();
        this->entry.messages = {
            {.message = this->reply.key,
             .bindings = {{.field = this->field, .channel = 1}}},
            {.message = this->other.key,
             .bindings = {{.field = this->field, .channel = 2}}},
        };
    }

    /// @returns a binary message with one field.
    static synnax::icd::Message message(const synnax::icd::FieldKey &field) {
        synnax::icd::UnsignedBinaryField f;
        f.key = field;
        synnax::icd::Message m;
        m.key = x::uuid::create();
        m.payload = synnax::icd::BinaryPayload{.fields = {f}};
        return m;
    }

    /// @returns the message m with its field set to value.
    [[nodiscard]] synnax::icd::WriteMessage
    sends(const synnax::icd::Message &m, const double value) const {
        synnax::icd::ValueWriteBinding b;
        b.field = this->sensor;
        b.value = synnax::icd::FloatWriteValue{.value = value};
        return {.message = m.key, .bindings = {b}};
    }

    /// @returns the settings of the inputs of entries, in binding order.
    [[nodiscard]] std::vector<x::json::json> settings(
        const std::vector<synnax::bus::ReadEntry> &entries,
        const std::string &device = "device"
    ) const {
        synnax::icd::ICD ic;
        ic.key = this->entry.icd;
        ic.messages = {this->reply, this->other, this->ask, this->set};
        const icd::Resources resources{
            .icds = {ic},
            .channels = {{1, {.key = 1}}, {2, {.key = 2}}},
        };
        std::vector<x::json::json> out;
        for (const auto &input: inputs_of(entries, resources, device))
            out.push_back(input.settings);
        return out;
    }
};
}

/// @brief it should give each input other settings on another device.
TEST_F(InputsTest, SettingsHoldTheDevice) {
    const auto before = this->settings({this->entry});
    ASSERT_EQ(before.size(), 2);
    const auto after = this->settings({this->entry}, "other");
    EXPECT_NE(after[0], before[0]);
    EXPECT_NE(after[1], before[1]);
}

/// @brief it should give only the input of the reply other settings when a value of its
/// request changes.
TEST_F(InputsTest, SettingsHoldTheRequestThatTheMessageAnswers) {
    this->entry.requests = {{.key = "ask", .message = this->sends(this->ask, 1)}};
    const auto before = this->settings({this->entry});
    this->entry.requests[0].message = this->sends(this->ask, 2);
    const auto after = this->settings({this->entry});
    EXPECT_NE(after[0], before[0]);
    EXPECT_EQ(after[1], before[1]);
}

/// @brief it should keep the settings when only the rate of a request changes.
TEST_F(InputsTest, SettingsHoldNoRate) {
    this->entry.requests = {{.key = "ask", .message = this->sends(this->ask, 1)}};
    const auto before = this->settings({this->entry});
    this->entry.requests[0].rate = 10 * x::telem::HERTZ;
    EXPECT_EQ(this->settings({this->entry}), before);
}

/// @brief it should give every input other settings when the start request, or a
/// request that names no reply, changes.
TEST_F(InputsTest, SettingsHoldTheRequestsThatNameNoReply) {
    this->entry.start_request = this->sends(this->set, 1);
    this->entry.requests = {{.key = "set", .message = this->sends(this->set, 1)}};
    const auto before = this->settings({this->entry});
    auto started = this->entry;
    started.start_request = this->sends(this->set, 2);
    auto polled = this->entry;
    polled.requests[0].message = this->sends(this->set, 2);
    for (const auto &changed: {started, polled}) {
        const auto after = this->settings({changed});
        EXPECT_NE(after[0], before[0]);
        EXPECT_NE(after[1], before[1]);
    }
}

/// @brief it should find a request in another entry of the same ICD, because the reader
/// takes the reply for any entry of the ICD.
TEST_F(InputsTest, SettingsHoldTheRequestOfAnotherEntry) {
    synnax::bus::ReadEntry asks{
        .icd = this->entry.icd,
        .requests = {{.key = "ask", .message = this->sends(this->ask, 1)}},
    };
    const auto before = this->settings({this->entry, asks});
    asks.requests[0].message = this->sends(this->ask, 2);
    const auto after = this->settings({this->entry, asks});
    EXPECT_NE(after[0], before[0]);
    EXPECT_EQ(after[1], before[1]);
}
}
