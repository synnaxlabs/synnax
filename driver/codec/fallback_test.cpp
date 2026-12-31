// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstddef>
#include <optional>
#include <set>
#include <string>

#include "gtest/gtest.h"

#include "x/cpp/errors/errors.h"
#include "x/cpp/testutil/testutil.h"

#include "driver/codec/errors.h"
#include "driver/codec/fallback.h"

namespace driver::codec {
namespace {
/// @returns the name of message i.
std::string name(const std::size_t i) {
    return "M" + std::to_string(i);
}
}

/// @brief it should give no message of a payload when no message has no rule.
TEST(Fallback, GivesNoMessageWithNoMessageWithNoRule) {
    const Fallback f;
    ASSERT_EQ(f.of(), std::nullopt);
}

/// @brief it should give the one message with no rule, whether or not a request names
/// it as its reply.
TEST(Fallback, GivesTheOneMessageWithNoRule) {
    Fallback f;
    ASSERT_NIL(f.add(2, {}, name, "identifier"));
    ASSERT_EQ(f.of(), std::size_t{2});
}

/// @brief it should give the reply that the request waits for in place of the one
/// message with no rule.
TEST(Fallback, GivesReplyInPlaceOfTheOneMessage) {
    Fallback f;
    ASSERT_NIL(f.add(2, {}, name, "identifier"));
    ASSERT_EQ(f.of(4), std::size_t{4});
}

/// @brief it should give no message of a payload when two messages that requests name
/// have no rule and no request waits.
TEST(Fallback, GivesNoMessageWhenTwoRepliesHaveNoRule) {
    Fallback f;
    const std::set<std::size_t> replies{1, 3};
    ASSERT_NIL(f.add(1, replies, name, "prefix"));
    ASSERT_NIL(f.add(3, replies, name, "prefix"));
    ASSERT_EQ(f.of(), std::nullopt);
}

/// @brief it should give the reply that the request waits for when two messages that
/// requests name have no rule.
TEST(Fallback, GivesReplyWhenTwoRepliesHaveNoRule) {
    Fallback f;
    const std::set<std::size_t> replies{1, 3};
    ASSERT_NIL(f.add(1, replies, name, "prefix"));
    ASSERT_NIL(f.add(3, replies, name, "prefix"));
    ASSERT_EQ(f.of(3), std::size_t{3});
}

/// @brief it should refuse a second message with no rule that no request names, and
/// name both messages and the rule.
TEST(Fallback, RefusesSecondMessageThatNoRequestNames) {
    Fallback f;
    const std::set<std::size_t> replies{0};
    ASSERT_NIL(f.add(0, replies, name, "match rule"));
    const auto err = f.add(1, replies, name, "match rule");
    ASSERT_OCCURRED_AS(err, CONFIG_ERROR);
    ASSERT_EQ(err.data(), "messages M0 and M1 both have no match rule");
}

/// @brief it should refuse a second message with no rule when no request names the
/// first.
TEST(Fallback, RefusesSecondMessageWhenNoRequestNamesTheFirst) {
    Fallback f;
    const std::set<std::size_t> replies{1};
    ASSERT_NIL(f.add(0, replies, name, "identifier"));
    ASSERT_OCCURRED_AS(f.add(1, replies, name, "identifier"), CONFIG_ERROR);
}
}
