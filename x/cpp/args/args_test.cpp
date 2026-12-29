// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdint>
#include <limits>
#include <optional>
#include <string>
#include <utility>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/args/args.h"
#include "x/cpp/testutil/testutil.h"

namespace x::args {
class ArgsTest : public ::testing::Test {
protected:
    static std::pair<int, char **> make_args(const std::vector<std::string> &args) {
        auto *argv = new char *[args.size()];
        for (size_t i = 0; i < args.size(); i++) {
            argv[i] = new char[args[i].size() + 1];
            strcpy(argv[i], args[i].c_str());
        }
        return {static_cast<int>(args.size()), argv};
    }

    static void cleanup(const int argc, char **argv) {
        for (int i = 0; i < argc; i++)
            delete[] argv[i];
        delete[] argv;
    }

    Parser parser{0, nullptr};
};

/// @brief it should correctly parse a required string argument.
TEST_F(ArgsTest, TestRequiredStringHappyPath) {
    auto [argc, argv] = make_args({"program", "--name", "test"});
    parser = Parser(argc, argv);
    const auto name = parser.field<std::string>("--name");
    ASSERT_NIL(parser.error());
    ASSERT_EQ(name, "test");
    cleanup(argc, argv);
}

/// @brief it should return an error when a required string argument is missing.
TEST_F(ArgsTest, TestRequiredStringMissing) {
    auto [argc, argv] = make_args({"program"});
    parser = Parser(argc, argv);
    parser.field<std::string>("--name");
    ASSERT_OCCURRED_AS(parser.error(), errors::VALIDATION);
    ASSERT_EQ(
        parser.error().message(),
        "[sy.validation] --name: required argument not found"
    );
    cleanup(argc, argv);
}

/// @brief it should correctly parse a required integer argument.
TEST_F(ArgsTest, TestRequiredIntegerHappyPath) {
    auto [argc, argv] = make_args({"program", "--count", "42"});
    parser = Parser(argc, argv);
    const auto count = parser.field<int>("--count");
    ASSERT_NIL(parser.error());
    ASSERT_EQ(count, 42);
    cleanup(argc, argv);
}

/// @brief it should return an error when an integer argument has an invalid format.
TEST_F(ArgsTest, TestRequiredIntegerInvalidFormat) {
    auto [argc, argv] = make_args({"program", "--count", "not_a_number"});
    parser = Parser(argc, argv);
    const auto count = parser.field<int>("--count");
    ASSERT_EQ(count, 0);
    ASSERT_OCCURRED_AS(parser.error(), errors::VALIDATION);
    ASSERT_EQ(parser.error().message(), "[sy.validation] --count: Invalid value");
    cleanup(argc, argv);
}

/// @brief it should return an error when an integer argument does not fit the type.
TEST_F(ArgsTest, TestIntegerOutOfRange) {
    parser = Parser(std::vector<std::string>{"program", "--port", "70000"});
    parser.field<std::uint16_t>("--port", 9090);
    ASSERT_OCCURRED_AS(parser.error(), errors::VALIDATION);
    ASSERT_EQ(
        parser.error().message(),
        "[sy.validation] --port: must be between 0 and 65535"
    );
}

/// @brief it should return an error when an unsigned argument is negative.
TEST_F(ArgsTest, TestUnsignedNegative) {
    parser = Parser(std::vector<std::string>{"program", "--max-retries", "-1"});
    parser.field<std::uint32_t>("--max-retries", 5);
    ASSERT_OCCURRED_AS(parser.error(), errors::VALIDATION);
    ASSERT_EQ(
        parser.error().message(),
        "[sy.validation] --max-retries: must be between 0 and 4294967295"
    );
}

/// @brief it should return an error when an integer argument has trailing text.
TEST_F(ArgsTest, TestIntegerTrailingText) {
    parser = Parser(std::vector<std::string>{"program", "--count", "42abc"});
    const auto count = parser.field<int>("--count");
    ASSERT_EQ(count, 0);
    ASSERT_OCCURRED_AS(parser.error(), errors::VALIDATION);
    ASSERT_EQ(parser.error().message(), "[sy.validation] --count: Invalid value");
}

/// @brief it should return an error when an integer in a list has trailing text.
TEST_F(ArgsTest, TestIntegerListTrailingText) {
    parser = Parser(std::vector<std::string>{"program", "--numbers=1,2x,3"});
    const auto numbers = parser.field<std::vector<int>>("numbers");
    ASSERT_TRUE(numbers.empty());
    ASSERT_OCCURRED_AS(parser.error(), errors::VALIDATION);
}

/// @brief it should parse an unsigned 64-bit argument at its maximum.
TEST_F(ArgsTest, TestUint64Max) {
    parser = Parser(std::vector<std::string>{"program", "--n", "18446744073709551615"});
    const auto n = parser.field<std::uint64_t>("--n");
    ASSERT_NIL(parser.error());
    ASSERT_EQ(n, std::numeric_limits<std::uint64_t>::max());
}

/// @brief it should return an error when an unsigned 64-bit argument is too large.
TEST_F(ArgsTest, TestUint64OutOfRange) {
    parser = Parser(std::vector<std::string>{"program", "--n", "18446744073709551616"});
    parser.field<std::uint64_t>("--n");
    ASSERT_OCCURRED_AS(parser.error(), errors::VALIDATION);
    ASSERT_EQ(
        parser.error().message(),
        "[sy.validation] --n: must be between 0 and 18446744073709551615"
    );
}

/// @brief it should return an error when a floating-point argument has trailing text.
TEST_F(ArgsTest, TestFloatTrailingText) {
    parser = Parser(std::vector<std::string>{"program", "--timeout", "30m"});
    const auto timeout = parser.field<double>("--timeout");
    ASSERT_EQ(timeout, 0);
    ASSERT_OCCURRED_AS(parser.error(), errors::VALIDATION);
    ASSERT_EQ(parser.error().message(), "[sy.validation] --timeout: Invalid value");
}

/// @brief it should return an error when a number in a floating-point list has
/// trailing text.
TEST_F(ArgsTest, TestFloatListTrailingText) {
    parser = Parser(std::vector<std::string>{"program", "--values=1.5,2.5x"});
    const auto values = parser.field<std::vector<double>>("values");
    ASSERT_TRUE(values.empty());
    ASSERT_OCCURRED_AS(parser.error(), errors::VALIDATION);
}

/// @brief it should return the default value when an optional argument is missing.
TEST_F(ArgsTest, TestOptionalWithDefault) {
    auto [argc, argv] = make_args({"program"});
    parser = Parser(argc, argv);
    const auto count = parser.field<int>("--count", 100);
    ASSERT_NIL(parser.error());
    ASSERT_EQ(count, 100);
    cleanup(argc, argv);
}

/// @brief it should tell a missing argument from one set to the default.
TEST_F(ArgsTest, TestOptionalType) {
    const std::optional<bool> unset;
    parser = Parser(std::vector<std::string>{"program"});
    ASSERT_EQ(parser.field("--secure", unset), std::nullopt);
    parser = Parser(std::vector<std::string>{"program", "--secure", "false"});
    ASSERT_EQ(parser.field("--secure", unset), false);
    parser = Parser(std::vector<std::string>{"program", "--secure", "true"});
    ASSERT_EQ(parser.field("--secure", unset), true);
    ASSERT_NIL(parser.error());
}

/// @brief it should use the provided value over the default for optional arguments.
TEST_F(ArgsTest, TestOptionalWithValue) {
    auto [argc, argv] = make_args({"program", "--count", "42"});
    parser = Parser(argc, argv);
    const auto count = parser.field<int>("--count", 100);
    ASSERT_NIL(parser.error());
    ASSERT_EQ(count, 42);
    cleanup(argc, argv);
}

/// @brief it should correctly parse boolean flags.
TEST_F(ArgsTest, TestFlag) {
    auto [argc, argv] = make_args({"program", "--verbose"});
    parser = Parser(argc, argv);
    ASSERT_TRUE(parser.flag("--verbose"));
    ASSERT_FALSE(parser.flag("--quiet"));
    cleanup(argc, argv);
}

/// @brief it should correctly parse multiple arguments of different types.
TEST_F(ArgsTest, TestMultipleArguments) {
    auto [argc, argv] = make_args(
        {"program", "--name", "test", "--count", "42", "--verbose"}
    );
    parser = Parser(argc, argv);
    const auto name = parser.field<std::string>("--name");
    const auto count = parser.field<int>("--count");
    const auto verbose = parser.flag("--verbose");
    ASSERT_NIL(parser.error());
    ASSERT_EQ(name, "test");
    ASSERT_EQ(count, 42);
    ASSERT_TRUE(verbose);
    cleanup(argc, argv);
}

/// @brief it should return a validation error when a required argument is missing.
TEST_F(ArgsTest, TestError) {
    auto [argc, argv] = make_args({"program"});
    parser = Parser(argc, argv);
    ASSERT_NIL(parser.error());
    parser.field<std::string>("--name");
    ASSERT_OCCURRED_AS(parser.error(), errors::VALIDATION);
    ASSERT_EQ(
        parser.error().message(),
        "[sy.validation] --name: required argument not found"
    );
    cleanup(argc, argv);
}

/// @brief it should correctly parse file path arguments with dashes.
TEST_F(ArgsTest, Regression) {
    auto parser = Parser(
        std::vector<std::string>{
            "program",
            "--state-file",
            "/tmp/rack-config-test/state.json"
        }
    );
    const std::string value = parser.field("--state-file", "");
    ASSERT_EQ(value, "/tmp/rack-config-test/state.json");
}

/// @brief it should correctly parse string arguments using equals format.
TEST_F(ArgsTest, TestEqualsFormatString) {
    auto [argc, argv] = make_args({"program", "--name=test"});
    parser = Parser(argc, argv);
    const auto name = parser.field<std::string>("--name");
    ASSERT_NIL(parser.error());
    ASSERT_EQ(name, "test");
    cleanup(argc, argv);
}

/// @brief it should correctly parse integer arguments using equals format.
TEST_F(ArgsTest, TestEqualsFormatInteger) {
    auto [argc, argv] = make_args({"program", "--count=42"});
    parser = Parser(argc, argv);
    const auto count = parser.field<int>("--count");
    ASSERT_NIL(parser.error());
    ASSERT_EQ(count, 42);
    cleanup(argc, argv);
}

/// @brief it should correctly parse optional arguments using equals format.
TEST_F(ArgsTest, TestEqualsFormatOptional) {
    auto [argc, argv] = make_args({"program", "--value=123"});
    parser = Parser(argc, argv);
    const auto value = parser.field<int>("--value", 100);
    ASSERT_NIL(parser.error());
    ASSERT_EQ(value, 123);
    cleanup(argc, argv);
}

/// @brief it should return an error for invalid integer values in equals format.
TEST_F(ArgsTest, TestEqualsFormatInvalid) {
    auto [argc, argv] = make_args({"program", "--count=not_a_number"});
    parser = Parser(argc, argv);
    const auto count = parser.field<int>("--count");
    ASSERT_EQ(count, 0);
    ASSERT_OCCURRED_AS(parser.error(), errors::VALIDATION);
    ASSERT_EQ(parser.error().message(), "[sy.validation] --count: Invalid value");
    cleanup(argc, argv);
}

/// @brief it should correctly parse a mix of space and equals format arguments.
TEST_F(ArgsTest, TestMixedFormatArguments) {
    auto [argc, argv] = make_args(
        {"program", "--name=test", "--count", "42", "--verbose", "--debug=true"}
    );
    parser = Parser(argc, argv);
    const auto name = parser.field<std::string>("--name");
    const auto count = parser.field<int>("--count");
    const auto verbose = parser.flag("--verbose");
    const auto debug = parser.field<bool>("--debug");

    ASSERT_NIL(parser.error());
    ASSERT_EQ(name, "test");
    ASSERT_EQ(count, 42);
    ASSERT_TRUE(verbose);
    ASSERT_TRUE(debug);
    cleanup(argc, argv);
}

/// @brief it should correctly handle different prefix styles for arguments.
TEST_F(ArgsTest, TestPrefixHandling) {
    auto [argc, argv] = make_args(
        {"program", "--long-flag", "-v", "--unprefixed=value", "-f", "file.txt"}
    );
    parser = Parser(argc, argv);

    ASSERT_TRUE(parser.flag("--long-flag"));
    ASSERT_TRUE(parser.flag("long-flag"));
    ASSERT_TRUE(parser.flag("-v"));
    ASSERT_TRUE(parser.flag("v"));
    ASSERT_EQ(parser.field<std::string>("-f"), "file.txt");
    ASSERT_EQ(parser.field<std::string>("unprefixed"), "value");

    ASSERT_NIL(parser.error());
    cleanup(argc, argv);
}

/// @brief it should correctly parse single letter flags with various prefixes.
TEST_F(ArgsTest, TestSingleLetterFlags) {
    auto [argc, argv] = make_args({"program", "-v", "--f", "-x=true", "-y=3"});
    parser = Parser(argc, argv);

    ASSERT_TRUE(parser.flag("v"));
    ASSERT_TRUE(parser.flag("-v"));
    ASSERT_TRUE(parser.flag("--v"));
    ASSERT_TRUE(parser.flag("f"));
    ASSERT_TRUE(parser.flag("-f"));
    ASSERT_TRUE(parser.flag("--f"));
    ASSERT_FALSE(parser.flag("x"));
    ASSERT_EQ(parser.field<int>("y"), 3);

    ASSERT_NIL(parser.error());
    cleanup(argc, argv);
}

/// @brief it should not read a name of more than one letter after one dash.
TEST_F(ArgsTest, TestSingleDashLongName) {
    parser = Parser(
        std::vector<std::string>{"program", "-port", "1", "-host=a", "-debug"}
    );
    EXPECT_EQ(parser.field<int>("port", 9090), 9090);
    EXPECT_EQ(parser.field<std::string>("host", "localhost"), "localhost");
    EXPECT_FALSE(parser.flag("--debug"));
    ASSERT_NIL(parser.error());
}

/// @brief it should accept every argument that a call read, in each form.
TEST_F(ArgsTest, TestRejectUnreadAcceptsRead) {
    parser = Parser(
        std::vector<std::string>{
            "program",
            "start",
            "--port",
            "9091",
            "--host=a",
            "-s",
            "--offset",
            "-1",
            "-f=b",
            "--debug",
        }
    );
    EXPECT_EQ(parser.at(1, "missing"), "start");
    EXPECT_EQ(parser.field<int>("port"), 9091);
    EXPECT_EQ(parser.field<std::string>("host"), "a");
    EXPECT_TRUE(parser.flag("--standalone", "-s"));
    EXPECT_EQ(parser.field<int>("offset"), -1);
    EXPECT_EQ(parser.field<std::string>("f"), "b");
    EXPECT_TRUE(parser.flag("debug"));
    parser.reject_unread();
    ASSERT_NIL(parser.error());
}

/// @brief it should reject the first argument that no call read, or that has the wrong
/// form, with no value in the error.
TEST_F(ArgsTest, TestRejectUnread) {
    const std::vector<std::pair<std::vector<std::string>, std::string>> cases = {
        {{"-port", "9091"}, "-port: unknown option, use --port"},
        {{"-port=9091"}, "-port: unknown option, use --port"},
        {{"-debug"}, "-debug: unknown option, use --debug"},
        {{"--prot=9091"}, "--prot: unknown option"},
        {{"--api_key", "secret"}, "--api_key: unknown option"},
        {{"-x"}, "-x: unknown option"},
        {{"--debug=false"}, "--debug: takes no value"},
        {{"--debug", "false"}, "--debug: unexpected argument after it"},
        {{"--api-key", "secret", "more"}, "--api-key: unexpected argument after it"},
        {{"extra"}, "the command: unexpected argument after it"},
        {{"--port"}, "--port: needs a value"},
    };
    for (const auto &[given, expected]: cases) {
        std::vector<std::string> argv{"program"};
        argv.insert(argv.end(), given.begin(), given.end());
        parser = Parser(argv);
        parser.field<std::string>("port", "");
        parser.field<std::string>("api_key", "");
        EXPECT_EQ(parser.flag("debug"), given[0] == "--debug");
        parser.reject_unread();
        ASSERT_EQ(parser.errors.size(), 1) << given[0];
        EXPECT_EQ(parser.error().data(), expected);
    }
}

/// @brief it should handle null pointer arguments gracefully.
TEST_F(ArgsTest, TestNullPointerHandling) {
    parser = Parser(0, nullptr);
    EXPECT_TRUE(parser.argv.empty());
    ASSERT_NIL(parser.error());

    const auto required_str = parser.field<std::string>("test");
    EXPECT_TRUE(required_str.empty());
    ASSERT_OCCURRED_AS(parser.error(), errors::VALIDATION);
    ASSERT_EQ(
        parser.error().message(),
        "[sy.validation] test: required argument not found"
    );

    parser.errors.clear();

    const auto optional_str = parser.field<std::string>("test", "default");
    EXPECT_EQ(optional_str, "default");
    ASSERT_NIL(parser.error());

    EXPECT_FALSE(parser.flag("test"));
    ASSERT_NIL(parser.error());

    char *dummy_argv[] = {nullptr};
    parser = Parser(0, dummy_argv);
    EXPECT_TRUE(parser.argv.empty());
    ASSERT_NIL(parser.error());
}

/// @brief it should handle unusual argument names and edge cases.
TEST_F(ArgsTest, TestWeirdArgumentNames) {
    auto [argc, argv] = make_args(
        {"program",
         "---triple-dash",
         "----quad-dash=value",
         "--weird@#$%chars",
         "--spaces in value",
         "--unicode-☺=smiley",
         "--empty=",
         "---=direct",
         "--chain=one--chain=two",
         "--duplicate=first",
         "--duplicate=second",
         "=standalone-equals",
         "--=empty-name",
         "--no-value=",
         "--==double-equals",
         "--missing-equals-dash--next-arg",
         "--space = value",
         "--=-",
         "----",
         "- -",
         "--"}
    );
    parser = Parser(argc, argv);

    ASSERT_FALSE(parser.flag("triple-dash"));
    ASSERT_TRUE(parser.flag("---triple-dash"));
    ASSERT_EQ(parser.field<std::string>("quad-dash"), "");
    ASSERT_EQ(parser.field<std::string>("----quad-dash"), "value");
    ASSERT_TRUE(parser.flag("weird@#$%chars"));
    ASSERT_EQ(parser.field<std::string>("spaces"), "");
    ASSERT_EQ(parser.field<std::string>("unicode-☺"), "smiley");
    ASSERT_EQ(parser.field<std::string>("empty"), "");
    ASSERT_EQ(parser.field<std::string>("---"), "direct");
    ASSERT_EQ(parser.field<std::string>("chain"), "one--chain=two");
    ASSERT_FALSE(parser.flag("=standalone-equals"));
    ASSERT_EQ(parser.field<std::string>(""), "standalone-equals");
    ASSERT_EQ(parser.field<std::string>("=double-equals"), "");
    ASSERT_TRUE(parser.flag("missing-equals-dash--next-arg"));
    ASSERT_EQ(parser.field<std::string>("space"), "");
    ASSERT_EQ(parser.field<std::string>("-"), "-");
    ASSERT_TRUE(parser.flag("----"));
    ASSERT_FALSE(parser.flag("- -"));
    ASSERT_TRUE(parser.flag("--"));

    EXPECT_FALSE(parser.ok());
    cleanup(argc, argv);
}

/// @brief it should use the last value when duplicate arguments are provided.
TEST_F(ArgsTest, TestDuplicateArguments) {
    auto [argc, argv] = make_args(
        {"program",
         "--name",
         "first",
         "--name=second",
         "--count",
         "10",
         "--count",
         "20",
         "--verbose",
         "--verbose=false",
         "--verbose"}
    );
    parser = Parser(argc, argv);

    const auto name = parser.field<std::string>("name");
    const auto count = parser.field<int>("count");
    const auto verbose = parser.flag("verbose");

    ASSERT_NIL(parser.error());
    ASSERT_EQ(name, "second");
    ASSERT_EQ(count, 20);
    ASSERT_TRUE(verbose);
    cleanup(argc, argv);
}

/// @brief it should normalize dashes and underscores in argument names.
TEST_F(ArgsTest, TestRegressionDash) {
    auto [argc, argv] = make_args({
        "program",
        "--correct-skew=true",
    });
    parser = Parser(argc, argv);

    const auto correct_skew = parser.field<bool>("correct_skew");
    ASSERT_NIL(parser.error());
    ASSERT_TRUE(correct_skew);
    cleanup(argc, argv);
}

/// @brief it should read a bool in any case, and yes or no.
TEST_F(ArgsTest, TestBoolAnyCase) {
    parser = Parser(std::vector<std::string>{"program", "--correct-skew", "TRUE"});
    ASSERT_TRUE(parser.field<bool>("correct_skew", false));
    parser = Parser(std::vector<std::string>{"program", "--secure=No"});
    ASSERT_EQ(parser.field("secure", std::optional<bool>()), false);
    parser = Parser(std::vector<std::string>{"program", "--secure=yes"});
    ASSERT_EQ(parser.field("secure", std::optional<bool>()), true);
    ASSERT_NIL(parser.error());
}

/// @brief it should reject a bool that is not true, false, yes, no, 1, or 0.
TEST_F(ArgsTest, TestRejectInvalidBool) {
    parser = Parser(std::vector<std::string>{"program", "--correct-skew", "off"});
    parser.field<bool>("correct_skew", true);
    ASSERT_OCCURRED_AS(parser.error(), errors::VALIDATION);
    ASSERT_EQ(
        parser.error().data(),
        "correct_skew: must be true, false, yes, no, 1, or 0"
    );
}

/// @brief it should correctly parse comma-separated vector arguments.
TEST_F(ArgsTest, TestVectorArguments) {
    auto [argc, argv] = make_args(
        {"program",
         "--strings=dog,cat,ferret",
         "--numbers=1,2,3,4,5",
         "--doubles=1.5,2.7,3.14"}
    );
    parser = Parser(argc, argv);

    auto strings = parser.field<std::vector<std::string>>("strings");
    ASSERT_NIL(parser.error());
    ASSERT_EQ(strings, (std::vector<std::string>{"dog", "cat", "ferret"}));

    auto numbers = parser.field<std::vector<int>>("numbers");
    ASSERT_NIL(parser.error());
    ASSERT_EQ(numbers.size(), 5);
    ASSERT_EQ(numbers[0], 1);
    ASSERT_EQ(numbers[4], 5);

    auto doubles = parser.field<std::vector<double>>("doubles");
    ASSERT_NIL(parser.error());
    ASSERT_EQ(doubles.size(), 3);
    ASSERT_DOUBLE_EQ(doubles[0], 1.5);
    ASSERT_DOUBLE_EQ(doubles[1], 2.7);
    ASSERT_DOUBLE_EQ(doubles[2], 3.14);

    std::vector<int> default_vec = {1, 2, 3};
    auto optional_nums = parser.field<std::vector<int>>("missing", default_vec);
    ASSERT_NIL(parser.error());
    ASSERT_EQ(optional_nums, default_vec);

    cleanup(argc, argv);
}

/// @brief it should return true from ok() when no errors are present.
TEST_F(ArgsTest, TestOk) {
    auto [argc, argv] = make_args({"program", "--name", "test"});
    parser = Parser(argc, argv);
    ASSERT_TRUE(parser.ok());
    parser.field<std::string>("--missing");
    ASSERT_FALSE(parser.ok());
    cleanup(argc, argv);
}

/// @brief it should accumulate errors via field_err with a message.
TEST_F(ArgsTest, TestFieldErr) {
    parser = Parser(std::vector<std::string>{"program"});
    ASSERT_TRUE(parser.ok());
    parser.field_err("host", "must not be empty");
    ASSERT_FALSE(parser.ok());
    ASSERT_OCCURRED_AS(parser.error(), errors::VALIDATION);
    ASSERT_EQ(parser.error().message(), "[sy.validation] host: must not be empty");
}

/// @brief it should accumulate errors via field_err with an existing error.
TEST_F(ArgsTest, TestFieldErrWithError) {
    parser = Parser(std::vector<std::string>{"program"});
    errors::Error err(errors::VALIDATION, "connection refused");
    parser.field_err("host", err);
    ASSERT_FALSE(parser.ok());
    ASSERT_OCCURRED_AS(parser.error(), errors::VALIDATION);
    ASSERT_EQ(parser.error().message(), "[sy.validation] host: connection refused");
}

/// @brief it should accumulate multiple errors from different sources.
TEST_F(ArgsTest, TestMultipleErrors) {
    auto [argc, argv] = make_args({"program", "--count", "not_a_number"});
    parser = Parser(argc, argv);
    parser.field<std::string>("--name");
    parser.field<int>("--count");
    parser.field_err("host", "must not be empty");
    ASSERT_FALSE(parser.ok());
    ASSERT_EQ(parser.errors.size(), 3);
    cleanup(argc, argv);
}

/// @brief it should read a toggle with and without a value, and the last one wins.
TEST_F(ArgsTest, TestToggle) {
    const std::vector<std::pair<std::vector<std::string>, std::optional<bool>>> cases =
        {
            {{"program"}, std::nullopt},
            {{"program", "-fast"}, std::nullopt},
            {{"program", "--faster"}, std::nullopt},
            {{"program", "--fast"}, true},
            {{"program", "--fast=true"}, true},
            {{"program", "--fast=false"}, false},
            {{"program", "--fast", "--fast=false"}, false},
            {{"program", "--fast=false", "--fast"}, true},
    };
    for (const auto &[argv, expected]: cases) {
        auto p = Parser(argv);
        EXPECT_EQ(p.toggle("fast"), expected) << argv.back();
        EXPECT_NIL(p.error());
    }
}

/// @brief it should bind an error to a toggle whose value is not a boolean.
TEST_F(ArgsTest, TestToggleInvalid) {
    parser = Parser(std::vector<std::string>{"program", "--fast=maybe"});
    parser.toggle("fast");
    ASSERT_OCCURRED_AS(parser.error(), errors::VALIDATION);
}

/// @brief it should accept a toggle that was read, and never take the next argument for
/// its value.
TEST_F(ArgsTest, TestRejectUnreadToggle) {
    for (const auto &[argv, expected]:
         std::vector<std::pair<std::vector<std::string>, std::string>>{
             {{"program", "--fast"}, ""},
             {{"program", "--fast=false", "--name", "a"}, ""},
             {{"program", "--fast", "--name", "a"}, ""},
             {{"program", "--fast", "false"}, "--fast: unexpected argument after it"},
         }) {
        auto p = Parser(argv);
        p.toggle("fast");
        p.field("name", "");
        p.reject_unread();
        EXPECT_EQ(p.error().data(), expected);
    }
}
}
