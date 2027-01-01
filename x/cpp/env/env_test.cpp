// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <filesystem>
#include <fstream>
#include <optional>
#include <random>

#include "gtest/gtest.h"

#include "x/cpp/env/env.h"
#include "x/cpp/testutil/testutil.h"

namespace x::env {
class XEnvTest : public ::testing::Test {
protected:
    void SetUp() override {
        set("TEST_STRING", "hello");
        set("TEST_INT", "42");
        set("TEST_FLOAT", "3.14");
        set("TEST_INVALID_NUM", "not_a_number");
        set("TEST_UINT16", "65000");
    }

    void TearDown() override {
        unset("TEST_STRING");
        unset("TEST_INT");
        unset("TEST_FLOAT");
        unset("TEST_INVALID_NUM");
        unset("TEST_UINT16");
    }
};

/// @brief it should reject an integer that does not fit its type, not truncate it.
TEST_F(XEnvTest, RejectOutOfRangeInteger) {
    set("TEST_OUT_OF_RANGE", "74626");
    Parser parser;
    EXPECT_EQ(parser.field("TEST_OUT_OF_RANGE", static_cast<uint16_t>(100)), 100);
    EXPECT_EQ(
        parser.error().data(),
        "TEST_OUT_OF_RANGE: failed to convert TEST_OUT_OF_RANGE: value is not an "
        "integer in range"
    );
    unset("TEST_OUT_OF_RANGE");
}

/// @brief it should reject an integer followed by other text.
TEST_F(XEnvTest, RejectIntegerWithTrailingText) {
    set("TEST_TRAILING", "9090abc");
    Parser parser;
    EXPECT_EQ(parser.field("TEST_TRAILING", static_cast<uint16_t>(100)), 100);
    EXPECT_FALSE(parser.ok());
    unset("TEST_TRAILING");
}

/// @brief it should reject a float followed by other text, not read the number before
/// it.
TEST_F(XEnvTest, RejectFloatWithTrailingText) {
    set("TEST_TRAILING_FLOAT", "3h");
    Parser parser;
    EXPECT_EQ(parser.field("TEST_TRAILING_FLOAT", 10800.0), 10800.0);
    ASSERT_OCCURRED_AS(parser.error(), errors::VALIDATION);
    unset("TEST_TRAILING_FLOAT");
}

/// @brief it should read a float followed by whitespace.
TEST_F(XEnvTest, LoadFloatWithTrailingWhitespace) {
    set("TEST_TRAILING_SPACE_FLOAT", "30 \r");
    Parser parser;
    EXPECT_EQ(parser.field("TEST_TRAILING_SPACE_FLOAT", 10.0), 30.0);
    ASSERT_NIL(parser.error());
    unset("TEST_TRAILING_SPACE_FLOAT");
}

/// @brief it should tell an unset variable from one set to the default.
TEST_F(XEnvTest, LoadOptional) {
    Parser parser;
    const std::optional<bool> unset_default;
    EXPECT_EQ(parser.field("TEST_OPTIONAL_BOOL", unset_default), std::nullopt);
    set("TEST_OPTIONAL_BOOL", "false");
    EXPECT_EQ(parser.field("TEST_OPTIONAL_BOOL", unset_default), false);
    set("TEST_OPTIONAL_BOOL", "TRUE");
    EXPECT_EQ(parser.field("TEST_OPTIONAL_BOOL", unset_default), true);
    set("TEST_OPTIONAL_BOOL", "0");
    EXPECT_EQ(parser.field("TEST_OPTIONAL_BOOL", unset_default), false);
    unset("TEST_OPTIONAL_BOOL");
    ASSERT_NIL(parser.error());
}

/// @brief it should reject an optional bool that is not true, false, yes, no, 1, or 0.
TEST_F(XEnvTest, RejectInvalidOptionalBool) {
    set("TEST_OPTIONAL_BOOL", "on");
    Parser parser;
    EXPECT_EQ(parser.field("TEST_OPTIONAL_BOOL", std::optional<bool>()), std::nullopt);
    ASSERT_OCCURRED_AS(parser.error(), errors::VALIDATION);
    EXPECT_EQ(
        parser.error().data(),
        "TEST_OPTIONAL_BOOL: TEST_OPTIONAL_BOOL must be true, false, yes, no, 1, or 0"
    );
    unset("TEST_OPTIONAL_BOOL");
}

/// @brief it should load string values from environment variables.
TEST_F(XEnvTest, LoadString) {
    EXPECT_EQ(load("TEST_STRING", std::string("default")), "hello");
    EXPECT_EQ(load("NONEXISTENT_VAR", std::string("default")), "default");
}

/// @brief it should load integer values from environment variables.
TEST_F(XEnvTest, LoadInt) {
    EXPECT_EQ(load("TEST_INT", 0), 42);
    EXPECT_EQ(load("NONEXISTENT_VAR", 100), 100);
    EXPECT_EQ(load("TEST_INVALID_NUM", 100), 100);
}

/// @brief it should load float values from environment variables.
TEST_F(XEnvTest, LoadFloat) {
    EXPECT_FLOAT_EQ(load("TEST_FLOAT", 0.0f), 3.14f);
    EXPECT_FLOAT_EQ(load("NONEXISTENT_VAR", 1.5f), 1.5f);
    EXPECT_FLOAT_EQ(load("TEST_INVALID_NUM", 1.5f), 1.5f);
}

/// @brief it should load double values from environment variables.
TEST_F(XEnvTest, LoadDouble) {
    EXPECT_DOUBLE_EQ(load("TEST_FLOAT", 0.0), 3.14);
    EXPECT_DOUBLE_EQ(load("NONEXISTENT_VAR", 1.5), 1.5);
    EXPECT_DOUBLE_EQ(load("TEST_INVALID_NUM", 1.5), 1.5);
}

/// @brief it should load long values from environment variables.
TEST_F(XEnvTest, LoadLong) {
    EXPECT_EQ(load("TEST_INT", 0L), 42L);
    EXPECT_EQ(load("NONEXISTENT_VAR", 100L), 100L);
    EXPECT_EQ(load("TEST_INVALID_NUM", 100L), 100L);
}

/// @brief it should load uint16 values from environment variables.
TEST_F(XEnvTest, LoadUInt16) {
    EXPECT_EQ(
        load("TEST_UINT16", static_cast<uint16_t>(0)),
        static_cast<uint16_t>(65000)
    );
    EXPECT_EQ(
        load("NONEXISTENT_VAR", static_cast<uint16_t>(100)),
        static_cast<uint16_t>(100)
    );
    EXPECT_EQ(
        load("TEST_INVALID_NUM", static_cast<uint16_t>(100)),
        static_cast<uint16_t>(100)
    );
}

/// @brief it should load boolean values with true as default.
TEST_F(XEnvTest, LoadBooleanTrueDefault) {
    set("TEST_BOOL_TRUE", "true");
    EXPECT_EQ(load("TEST_BOOL_TRUE", false), true);

    set("TEST_BOOL_ONE", "1");
    EXPECT_EQ(load("TEST_BOOL_ONE", false), true);

    set("TEST_BOOL_ZERO", "0");
    EXPECT_EQ(load("TEST_BOOL_ZERO", true), false);

    set("TEST_BOOL_FALSE", "false");
    EXPECT_EQ(load("TEST_BOOL_FALSE", true), false);
}

/// @brief it should load boolean values with false as default.
TEST_F(XEnvTest, LoadBooleanFalseDefault) {
    set("TEST_BOOL_TRUE", "true");
    EXPECT_EQ(load("TEST_BOOL_TRUE", true), true);

    set("TEST_BOOL_ONE", "1");
    EXPECT_EQ(load("TEST_BOOL_ONE", true), true);

    set("TEST_BOOL_ZERO", "0");
    EXPECT_EQ(load("TEST_BOOL_ZERO", false), false);

    set("TEST_BOOL_FALSE", "false");
    EXPECT_EQ(load("TEST_BOOL_FALSE", false), false);
}

/// @brief it should read a bool in any case.
TEST_F(XEnvTest, LoadBooleanAnyCase) {
    Parser parser;
    set("TEST_BOOL_CASE", "FALSE");
    EXPECT_EQ(parser.field("TEST_BOOL_CASE", true), false);
    set("TEST_BOOL_CASE", "True");
    EXPECT_EQ(parser.field("TEST_BOOL_CASE", false), true);
    unset("TEST_BOOL_CASE");
    ASSERT_NIL(parser.error());
}

/// @brief it should reject a bool that is not true, false, yes, no, 1, or 0, not read
/// it as the opposite of the default.
TEST_F(XEnvTest, RejectInvalidBoolean) {
    set("TEST_BOOL_INVALID", "off");
    Parser parser;
    EXPECT_EQ(parser.field("TEST_BOOL_INVALID", true), true);
    ASSERT_OCCURRED_AS(parser.error(), errors::VALIDATION);
    EXPECT_EQ(
        parser.error().data(),
        "TEST_BOOL_INVALID: failed to convert TEST_BOOL_INVALID: must be true, false, "
        "yes, no, 1, or 0"
    );
    unset("TEST_BOOL_INVALID");
}

/// @brief it should read a bool with surrounding spaces, and yes or no.
TEST_F(XEnvTest, LoadBooleanPaddedYesNo) {
    Parser parser;
    set("TEST_BOOL_PAD", " true ");
    EXPECT_EQ(parser.field("TEST_BOOL_PAD", false), true);
    set("TEST_BOOL_PAD", "No");
    EXPECT_EQ(parser.field("TEST_BOOL_PAD", true), false);
    set("TEST_BOOL_PAD", "yes");
    EXPECT_EQ(parser.field("TEST_BOOL_PAD", std::optional<bool>()), true);
    unset("TEST_BOOL_PAD");
    ASSERT_NIL(parser.error());
}

/// @brief it should treat an empty bool as unset.
TEST_F(XEnvTest, EmptyBooleanIsUnset) {
    Parser parser;
    set("TEST_BOOL_EMPTY", " ");
    EXPECT_EQ(parser.field("TEST_BOOL_EMPTY", true), true);
    EXPECT_EQ(parser.field("TEST_BOOL_EMPTY", false), false);
    EXPECT_EQ(parser.field("TEST_BOOL_EMPTY", std::optional<bool>()), std::nullopt);
    unset("TEST_BOOL_EMPTY");
    ASSERT_NIL(parser.error());
}

/// @brief it should automatically convert variable names to screaming case.
TEST_F(XEnvTest, AutomaticCaseConversion) {
    set("HELLO_WORLD", "test_value");
    set("ANOTHER_TEST_VAR", "42");

    EXPECT_EQ(load("hello_world", std::string("default")), "test_value");
    EXPECT_EQ(load("another_test_var", 0), 42);

    EXPECT_EQ(load("HELLO_WORLD", std::string("default")), "test_value");
    EXPECT_EQ(load("ANOTHER_TEST_VAR", 0), 42);

    unset("HELLO_WORLD");
    unset("ANOTHER_TEST_VAR");
}

/// @brief it should handle mixed case variable names correctly.
TEST_F(XEnvTest, CaseConversionWithMixedCase) {
    set("MIXED_CASE_VALUE", "success");

    EXPECT_EQ(load("mixed_case_value", std::string("default")), "success");
    EXPECT_EQ(load("MIXED_CASE_VALUE", std::string("default")), "success");
    EXPECT_EQ(load("Mixed_Case_Value", std::string("default")), "success");

    unset("MIXED_CASE_VALUE");
}

/// @brief it should support prefixed environment variable loading.
TEST_F(XEnvTest, ParserWithPrefix) {
    set("APP_TEST_STRING", "prefixed");
    set("APP_TEST_INT", "123");

    Parser parser("app");
    EXPECT_EQ(parser.field("test_string", std::string("default")), "prefixed");
    EXPECT_EQ(parser.field("test_int", 0), 123);
    EXPECT_EQ(parser.field("nonexistent", std::string("default")), "default");

    Parser parser2("app_");
    EXPECT_EQ(parser2.field("test_string", std::string("default")), "prefixed");
    EXPECT_EQ(parser2.field("test_int", 0), 123);

    unset("APP_TEST_STRING");
    unset("APP_TEST_INT");
}

/// @brief it should handle mixed case prefixes correctly.
TEST_F(XEnvTest, ParserWithMixedCasePrefix) {
    set("MY_APP_TEST_VALUE", "mixed_case_prefix");

    Parser parser1("my_app");
    Parser parser2("MY_APP");
    Parser parser3("My_App");

    EXPECT_EQ(parser1.field("test_value", std::string("default")), "mixed_case_prefix");
    EXPECT_EQ(parser2.field("test_value", std::string("default")), "mixed_case_prefix");
    EXPECT_EQ(parser3.field("test_value", std::string("default")), "mixed_case_prefix");

    unset("MY_APP_TEST_VALUE");
}

/// @brief it should work correctly with an empty prefix.
TEST_F(XEnvTest, EmptyPrefix) {
    Parser parser("");
    EXPECT_EQ(parser.field("TEST_STRING", std::string("default")), "hello");
    EXPECT_EQ(parser.field("TEST_INT", 0), 42);
    EXPECT_EQ(parser.field("NONEXISTENT_VAR", std::string("default")), "default");
}

/// @brief it should support multiple parser instances with different prefixes.
TEST_F(XEnvTest, MultipleParserInstances) {
    set("APP1_VALUE", "first");
    set("APP2_VALUE", "second");

    Parser parser1("app1");
    Parser parser2("app2");

    EXPECT_EQ(parser1.field("value", std::string("default")), "first");
    EXPECT_EQ(parser2.field("value", std::string("default")), "second");

    unset("APP1_VALUE");
    unset("APP2_VALUE");
}

/// @brief it should return true from ok() when all conversions succeed.
TEST_F(XEnvTest, TestOk) {
    Parser parser("");
    parser.field("TEST_STRING", std::string("default"));
    parser.field("TEST_INT", 0);
    ASSERT_TRUE(parser.ok());
    ASSERT_NIL(parser.error());
}

/// @brief it should return a VALIDATION error on conversion failure.
TEST_F(XEnvTest, TestError) {
    Parser parser("");
    parser.field("TEST_INVALID_NUM", 0);
    ASSERT_FALSE(parser.ok());
    ASSERT_OCCURRED_AS(parser.error(), errors::VALIDATION);
    ASSERT_NE(parser.error().message().find("TEST_INVALID_NUM"), std::string::npos);
    ASSERT_NE(parser.error().message().find("failed to convert"), std::string::npos);
}

/// @brief it should accumulate errors via field_err with a message.
TEST_F(XEnvTest, TestFieldErr) {
    Parser parser("");
    ASSERT_TRUE(parser.ok());
    parser.field_err("host", "must not be empty");
    ASSERT_FALSE(parser.ok());
    ASSERT_OCCURRED_AS(parser.error(), errors::VALIDATION);
    ASSERT_EQ(parser.error().message(), "[sy.validation] host: must not be empty");
}

/// @brief it should accumulate errors via field_err with an existing error.
TEST_F(XEnvTest, TestFieldErrWithError) {
    Parser parser("");
    errors::Error err(errors::VALIDATION, "connection refused");
    parser.field_err("host", err);
    ASSERT_FALSE(parser.ok());
    ASSERT_OCCURRED_AS(parser.error(), errors::VALIDATION);
    ASSERT_EQ(parser.error().message(), "[sy.validation] host: connection refused");
}

/// @brief it should accumulate multiple conversion errors.
TEST_F(XEnvTest, TestMultipleConversionErrors) {
    set("BAD_INT", "not_a_number");
    set("BAD_FLOAT", "also_not_a_number");

    Parser parser("");
    parser.field("BAD_INT", 0);
    parser.field("BAD_FLOAT", 0.0);
    ASSERT_FALSE(parser.ok());
    ASSERT_EQ(parser.errors.size(), 2);

    unset("BAD_INT");
    unset("BAD_FLOAT");
}

/// @brief writes an environment file to a scratch path for each spec.
class LoadFileTest : public ::testing::Test {
protected:
    std::filesystem::path path;

    void SetUp() override {
        const auto *info = ::testing::UnitTest::GetInstance()->current_test_info();
        path = std::filesystem::temp_directory_path() /
               (std::string(info->name()) + "_" +
                std::to_string(std::random_device()()) + ".env");
    }

    void TearDown() override {
        std::filesystem::remove(path);
        unset("FILE_ONLY");
        unset("FILE_AND_ENV");
        unset("QUOTED");
        unset("SPACED");
    }

    void write(const std::string &contents) const {
        std::ofstream file(path);
        file << contents;
    }
};

/// @brief it should set variables named by the file.
TEST_F(LoadFileTest, SetsVariables) {
    write("FILE_ONLY=/tmp/ca.crt\n");
    ASSERT_NIL(load_file(path.string()));
    EXPECT_EQ(load("FILE_ONLY", std::string("")), "/tmp/ca.crt");
}

/// @brief it should keep a variable the environment already holds.
TEST_F(LoadFileTest, EnvironmentOverridesFile) {
    set("FILE_AND_ENV", "from_env");
    write("FILE_AND_ENV=from_file\n");
    ASSERT_NIL(load_file(path.string()));
    EXPECT_EQ(load("FILE_AND_ENV", std::string("")), "from_env");
}

/// @brief it should ignore blank lines, comments, and lines with no '='.
TEST_F(LoadFileTest, IgnoresNonAssignments) {
    write("\n# a comment\nnot an assignment\n  FILE_ONLY = /tmp/ca.crt  \n");
    ASSERT_NIL(load_file(path.string()));
    EXPECT_EQ(load("FILE_ONLY", std::string("")), "/tmp/ca.crt");
}

/// @brief it should remove one layer of quotes from a value.
TEST_F(LoadFileTest, Unquotes) {
    write("QUOTED=\"/tmp/ca.crt\"\nSPACED='/tmp/my ca.crt'\n");
    ASSERT_NIL(load_file(path.string()));
    EXPECT_EQ(load("QUOTED", std::string("")), "/tmp/ca.crt");
    EXPECT_EQ(load("SPACED", std::string("")), "/tmp/my ca.crt");
}

/// @brief it should treat a file that does not exist as empty.
TEST_F(LoadFileTest, MissingFileIsNotAnError) {
    ASSERT_NIL(load_file((path.string() + ".missing")));
    EXPECT_EQ(load("FILE_ONLY", std::string("default")), "default");
}

/// @brief it should return the error of a file that is too large.
TEST_F(LoadFileTest, UnreadableFileIsAnError) {
    write("FILE_ONLY=/tmp/ca.crt\n");
    std::filesystem::resize_file(path, fs::MAX_READ_SIZE + 1);
    ASSERT_OCCURRED_AS(load_file(path.string()), fs::READ_ERROR);
    EXPECT_EQ(load("FILE_ONLY", std::string("default")), "default");
}
}
