// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "gtest/gtest.h"

#include "client/cpp/synnax.h"
#include "client/cpp/testutil/testutil.h"
#include "x/cpp/testutil/testutil.h"

namespace synnax::control {
/// @brief it should return the state of a channel a writer holds.
TEST(ControlTests, testRetrieveHeld) {
    auto client = new_test_client();
    const auto ch = create_virtual_channel(client);
    auto writer = ASSERT_NIL_P(client.telem.open_writer(
        synnax::framer::WriterConfig{
            std::vector{ch.key},
            x::telem::Timestamp::now(),
            std::vector{x::control::AUTHORITY_ABSOLUTE},
            x::control::WriterSubject{
                .name = "philadelphia",
                .source = x::control::Reference{.type = "task", .key = "42"},
            },
        }
    ));
    const auto states = ASSERT_NIL_P(client.control.retrieve(std::vector{ch.key}));
    ASSERT_EQ(states.size(), 1);
    ASSERT_EQ(states[0].resource, ch.key);
    ASSERT_EQ(states[0].subject.name, "philadelphia");
    ASSERT_EQ(states[0].subject.key, "42");
    ASSERT_EQ(writer.subject_key(), "42");
    ASSERT_EQ(states[0].subject.source.value().type, "task");
    ASSERT_EQ(states[0].subject.source.value().key, "42");
    ASSERT_EQ(states[0].subject.owner.value().type, "user");
    ASSERT_EQ(states[0].authority, x::control::AUTHORITY_ABSOLUTE);
    ASSERT_NIL(writer.close());
}

/// @brief it should omit a channel that no subject controls.
TEST(ControlTests, testRetrieveUnheld) {
    auto client = new_test_client();
    const auto ch = create_virtual_channel(client);
    const auto states = ASSERT_NIL_P(client.control.retrieve(std::vector{ch.key}));
    ASSERT_TRUE(states.empty());
}

/// @brief it should return the state of every controlled channel when no keys are
/// given.
TEST(ControlTests, testRetrieveAll) {
    auto client = new_test_client();
    const auto ch = create_virtual_channel(client);
    auto writer = ASSERT_NIL_P(client.telem.open_writer(
        synnax::framer::WriterConfig{
            std::vector{ch.key},
            x::telem::Timestamp::now(),
            std::vector{x::control::AUTHORITY_ABSOLUTE},
            x::control::WriterSubject{"denver"},
        }
    ));
    const auto states = ASSERT_NIL_P(client.control.retrieve());
    bool found = false;
    for (const auto &state: states)
        if (state.resource == ch.key) found = true;
    ASSERT_TRUE(found);
    ASSERT_NIL(writer.close());
}

/// @brief it should return CANCELLED from a retrieve whose canceler already cancelled.
TEST(ControlTests, testRetrieveCancelled) {
    const auto client = new_test_client();
    const auto canceler = std::make_shared<freighter::Canceler>();
    canceler->cancel();
    ASSERT_OCCURRED_AS_P(client.control.retrieve({1}, canceler), x::errors::CANCELLED);
}
}
