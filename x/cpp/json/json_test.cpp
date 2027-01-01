// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <array>
#include <cstddef>
#include <cstdint>
#include <optional>
#include <string>
#include <unordered_map>
#include <vector>

#include "gtest/gtest.h"

#include "x/cpp/json/json.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

namespace x::json {
namespace {
/// @brief expects parser to hold one error, at path with message.
void expect_one_error(
    const Parser &parser,
    const std::string &path,
    const std::string &message
) {
    EXPECT_FALSE(parser.ok());
    ASSERT_EQ(parser.errors->size(), 1);
    EXPECT_EQ(parser.errors->at(0)["path"], path);
    EXPECT_EQ(parser.errors->at(0)["message"], message);
}
}

/// @brief it should parse valid JSON fields successfully.
TEST(testConfig, testParserHappyPath) {
    struct MyConfig {
        std::string name;
        float dog{};
    };
    MyConfig v;

    const json j = {{"name", "test"}, {"dog", 1.0}};
    Parser parser(j);
    v.name = parser.field<std::string>("name");
    v.dog = parser.field<float>("dog", 12.0f);
    EXPECT_TRUE(parser.ok());
    ASSERT_EQ(v.name, "test");
    ASSERT_EQ(v.dog, 1.0);
}

/// @brief it should report whether an error is bound to a field.
TEST(testConfig, testParserFieldHasErr) {
    Parser parser(json{{"name", 5}, {"tag", 5}, {"child", {{"key", "x"}}}});
    parser.field<std::string>("name");
    const auto tag = parser.field<std::optional<std::string>>("tag");
    EXPECT_TRUE(tag.has_value());
    EXPECT_TRUE(parser.field_has_err("tag"));
    auto child = parser.child("child");
    child.field<int>("key");
    EXPECT_TRUE(parser.field_has_err("name"));
    EXPECT_FALSE(parser.field_has_err("other"));
    EXPECT_TRUE(child.field_has_err("key"));
    EXPECT_FALSE(child.field_has_err("name"));
}

/// @brief it should report error when required field does not exist.
TEST(testConfig, testParserFieldDoesnNotExist) {
    struct MyConfig {
        std::string name;
        float dog{};
    };
    MyConfig v;
    const json j = {};
    Parser parser(j);
    v.name = parser.field<std::string>("name");
    v.dog = parser.field<float>("dog", 12.0f);
    expect_one_error(parser, "name", "This field is required");
}

/// @brief it should accept a required field that holds a nonzero value.
TEST(testConfig, testParserRequiredFieldNonzero) {
    Parser parser(json{{"name", "dev"}, {"serial", 7}});
    EXPECT_EQ(parser.required_field<std::string>("name"), "dev");
    EXPECT_EQ(parser.required_field<std::uint32_t>("serial"), 7);
    EXPECT_TRUE(parser.ok());
}

/// @brief it should report error when a required field holds its zero value.
TEST(testConfig, testParserRequiredFieldZero) {
    Parser parser(json{{"name", ""}, {"serial", 0}});
    parser.required_field<std::string>("name");
    parser.required_field<std::uint32_t>("serial");
    ASSERT_EQ(parser.errors->size(), 2);
    EXPECT_EQ(parser.errors->at(0)["path"], "name");
    EXPECT_EQ(parser.errors->at(0)["message"], "This field is required");
    EXPECT_EQ(parser.errors->at(1)["path"], "serial");
}

/// @brief it should report error when a required vector is empty.
TEST(testConfig, testParserRequiredFieldEmptyVector) {
    Parser parser(json{{"hosts", json::array()}, {"ports", {9092}}});
    parser.required_field<std::vector<std::string>>("hosts");
    EXPECT_EQ(parser.required_field<std::vector<int>>("ports"), std::vector{9092});
    expect_one_error(parser, "hosts", "This field is required");
}

/// @brief it should report one error when a required field is missing or mistyped.
TEST(testConfig, testParserRequiredFieldMissingOrMistyped) {
    Parser parser(json{{"serial", "abc"}});
    parser.required_field<std::string>("name");
    parser.required_field<std::uint32_t>("serial");
    ASSERT_EQ(parser.errors->size(), 2);
    EXPECT_EQ(parser.errors->at(0)["path"], "name");
    EXPECT_EQ(parser.errors->at(1)["path"], "serial");
}

/// @brief it should report error when field has invalid type.
TEST(testConfig, testParserFieldHasInvalidType) {
    struct MyConfig {
        std::string name;
        float dog{};
    };
    MyConfig v;
    const json j = {{"name", "test"}, {"dog", "cat"}};
    Parser parser(j);
    v.name = parser.field<std::string>("name");
    v.dog = parser.field<float>("dog", 12.0f);
    expect_one_error(parser, "dog", "expected a number, got 'cat'");
}

/// @brief it should parse nested child objects successfully.
TEST(testConfig, testParserFieldChildHappyPath) {
    struct MyChildConfig {
        std::string name;
        float dog{};
    };

    struct MyConfig {
        MyChildConfig child;
    };

    json j = {{"child", {{"name", "test"}, {"dog", 1.0}}}};
    MyConfig v;
    Parser parser(j);
    auto child_parser = parser.child("child");
    v.child.name = child_parser.field<std::string>("name");
    v.child.dog = child_parser.field<float>("dog", 12.0f);
    EXPECT_TRUE(parser.ok());
    ASSERT_EQ(v.child.name, "test");
    ASSERT_EQ(v.child.dog, 1.0);
}

/// @brief it should report error when child object does not exist.
TEST(testConfig, testParserFieldChildDoesNotExist) {
    struct MyChildConfig {
        std::string name;
        float dog{};
    };

    struct MyConfig {
        MyChildConfig child;
    };

    json j = {};
    MyConfig v;
    Parser parser(j);
    auto child_parser = parser.child("child");
    v.child.name = child_parser.field<std::string>("name");
    v.child.dog = child_parser.field<float>("dog", 12.0f);
    expect_one_error(parser, "child", "this field is required");
}

/// @brief it should report error when child field has invalid type.
TEST(testConfig, testParserChildFieldInvalidType) {
    struct MyChildConfig {
        std::string name;
        float dog{};
    };

    struct MyConfig {
        MyChildConfig child;
    };

    json j = {{"child", {{"name", "test"}, {"dog", "cat"}}}};
    MyConfig v;
    Parser parser(j);
    auto child_parser = parser.child("child");
    v.child.name = child_parser.field<std::string>("name");
    v.child.dog = child_parser.field<float>("dog", 12.0f);
    expect_one_error(parser, "child.dog", "expected a number, got 'cat'");
}

namespace {
/// @brief a config that the iter specs parse from each element of an array.
struct ChildConfig {
    std::string name;
    float dog{};
};

/// @returns a config of each element of the array field children of parser.
std::vector<ChildConfig> parse_children(const Parser &parser) {
    std::vector<ChildConfig> children;
    parser.iter("children", [&](Parser &child) {
        children.push_back({
            .name = child.field<std::string>("name"),
            .dog = child.field<float>("dog", 12.0f),
        });
    });
    return children;
}
}

/// @brief parses the number in the field v of an item.
int parse_v(Parser p) {
    return p.field<int>("v");
}

/// @brief it should parse each value of a map with the given function, and find it by
/// the key text of the JSON when the key has another canonical form.
TEST(testConfig, testMapField) {
    Parser p(json::parse(R"({
        "names": {"a.b": {"v": 1}},
        "numbers": {"07": {"v": 2}, "8": {"v": 3}},
        "ids": {"3F2504E0-4F89-11D3-9A0C-0305E82C3301": {"v": 4}},
        "same": {"07": {"v": 5}, "7": {"v": 6}}
    })"));
    const auto names = p.map_field<std::unordered_map<std::string, int>>(
        "names",
        parse_v
    );
    EXPECT_EQ(names, (std::unordered_map<std::string, int>{{"a.b", 1}}));
    using Numbers = std::unordered_map<std::uint8_t, int>;
    EXPECT_EQ(p.map_field<Numbers>("numbers", parse_v), (Numbers{{7, 2}, {8, 3}}));
    EXPECT_EQ(p.map_field<Numbers>("same", parse_v), (Numbers{{7, 6}}));
    const auto ids = p.map_field<std::optional<std::unordered_map<uuid::UUID, int>>>(
        "ids",
        parse_v
    );
    const auto id = ASSERT_NIL_P(
        uuid::UUID::parse("3f2504e0-4f89-11d3-9a0c-0305e82c3301")
    );
    EXPECT_EQ(ids, (std::unordered_map<uuid::UUID, int>{{id, 4}}));
    EXPECT_NIL(p.error());
}

/// @brief it should return nullopt for an optional map that is missing or null.
TEST(testConfig, testMapFieldOptional) {
    using Numbers = std::optional<std::unordered_map<std::uint8_t, int>>;
    Parser p(json::parse(R"({"null": null})"));
    EXPECT_FALSE(p.map_field<Numbers>("null", parse_v).has_value());
    EXPECT_FALSE(p.map_field<Numbers>("missing", parse_v).has_value());
    EXPECT_NIL(p.error());
}

/// @brief it should return the fallback only for a map that is missing or null.
TEST(testConfig, testMapFieldDefault) {
    using Numbers = std::unordered_map<std::uint8_t, int>;
    const Numbers fallback{{1, 2}};
    Parser p(json::parse(R"({"null": null, "empty": {}})"));
    EXPECT_EQ(p.map_field<Numbers>("null", parse_v, fallback), fallback);
    EXPECT_EQ(p.map_field<Numbers>("missing", parse_v, fallback), fallback);
    EXPECT_TRUE(p.map_field<Numbers>("empty", parse_v, fallback).empty());
    EXPECT_NIL(p.error());
}

/// @brief it should bind an error to the map, the key, or the value that is not valid.
TEST(testConfig, testMapFieldErrors) {
    using Numbers = std::unordered_map<std::uint8_t, int>;
    const auto path_of = [](const char *text, const std::string &path) {
        Parser p(json::parse(text));
        EXPECT_TRUE((p.map_field<Numbers>(path, parse_v)).empty() || p.error());
        EXPECT_EQ(p.errors->size(), 1);
        return p.errors->at(0)["path"].get<std::string>();
    };
    EXPECT_EQ(path_of("{}", "m"), "m");
    EXPECT_EQ(path_of(R"({"m": [1]})", "m"), "m");
    EXPECT_EQ(path_of(R"({"m": {"x": {"v": 1}}})", "m"), "m.x");
    EXPECT_EQ(path_of(R"({"m": {"300": {"v": 1}}})", "m"), "m.300");
    EXPECT_EQ(path_of(R"({"m": {"1": 5}})", "m"), "m.1");
    EXPECT_EQ(path_of(R"({"m": {"1": {"v": "x"}}})", "m"), "m.1.v");
}

/// @brief it should iterate over array fields successfully.
TEST(testConfig, testIterHappyPath) {
    const json j = {
        {"children",
         {{{"name", "test1"}, {"dog", 1.0}}, {{"name", "test2"}, {"dog", 2.0}}}}
    };

    const Parser parser(j);
    const auto children = parse_children(parser);
    EXPECT_TRUE(parser.ok());
    ASSERT_EQ(children.size(), 2);
    ASSERT_EQ(children[0].name, "test1");
    ASSERT_EQ(children[0].dog, 1.0);
}

/// @brief it should report error when iterable field does not exist.
TEST(testConfig, testIterFieldDoesNotExist) {
    const json j = {};
    const Parser parser(j);
    parse_children(parser);
    expect_one_error(parser, "children", "this field is required");
}

/// @brief it should report error when iterable field is not an array.
TEST(testConfig, testIterFieldIsNotArray) {
    const json j = {{"children", {{"name", "test1"}, {"dog", 1.0}}}};
    const Parser parser(j);
    parse_children(parser);
    expect_one_error(parser, "children", "expected an array");
}

/// @brief it should report error when array element has invalid field type.
TEST(testConfig, testIterFieldChildFieldInvalidType) {
    const json j = {
        {"children",
         {{{"name", "test1"}, {"dog", "1.0"}}, {{"name", "test2"}, {"dog", "red"}}}}
    };

    const Parser parser(j);
    parse_children(parser);
    expect_one_error(parser, "children.1.dog", "expected a number, got 'red'");
}

/// @brief it should interpret string values as numbers when possible.
TEST(testConfig, testInterpretStringAsNumber) {
    struct MyConfig {
        float dog;
    };
    const json j = {{"dog", "1.232"}};
    MyConfig v{};
    Parser parser(j);
    v.dog = parser.field<float>("dog");
    EXPECT_TRUE(parser.ok());
    // assert that the value is close to the expected value.
    ASSERT_NEAR(v.dog, 1.232, 0.0001);
}

/// @brief it should reject a number above the range of an unsigned field.
TEST(testConfig, testRejectsANumberAboveAnUnsignedRange) {
    Parser parser(json{{"index", 65536}});
    EXPECT_EQ(parser.field<uint16_t>("index"), 0);
    expect_one_error(parser, "index", "must be between 0 and 65535");
}

/// @brief it should reject a negative number for an unsigned field.
TEST(testConfig, testRejectsANegativeNumberForAnUnsignedField) {
    Parser parser(json{{"index", -1}});
    EXPECT_EQ(parser.field<uint16_t>("index"), 0);
    ASSERT_EQ(parser.errors->size(), 1);
    EXPECT_EQ(parser.errors->at(0)["message"], "must be between 0 and 65535");
}

/// @brief it should reject an unsigned number above the maximum of a signed field.
TEST(testConfig, testRejectsAnUnsignedNumberAboveASignedMaximum) {
    Parser parser(json{{"offset", 9223372036854775808ULL}});
    EXPECT_EQ(parser.field<int64_t>("offset"), 0);
    ASSERT_EQ(parser.errors->size(), 1);
    EXPECT_EQ(
        parser.errors->at(0)["message"],
        "must be between -9223372036854775808 and 9223372036854775807"
    );
}

/// @brief it should reject a float outside the range of an integer field.
TEST(testConfig, testRejectsAFloatOutsideAnIntegerRange) {
    Parser parser(json{{"index", 70000.5}});
    EXPECT_EQ(parser.field<uint16_t>("index"), 0);
    ASSERT_EQ(parser.errors->size(), 1);
    EXPECT_EQ(parser.errors->at(0)["message"], "must be between 0 and 65535");
}

/// @brief it should accept the limits of an integer field and a whole float.
TEST(testConfig, testAcceptsIntegerLimitsAndWholeFloats) {
    Parser parser(json{{"max", 65535}, {"min", -32768}, {"whole", 1.0}});
    EXPECT_EQ(parser.field<uint16_t>("max"), 65535);
    EXPECT_EQ(parser.field<int16_t>("min"), -32768);
    EXPECT_EQ(parser.field<uint16_t>("whole"), 1);
    EXPECT_TRUE(parser.ok());
}

/// @brief it should reject a string number above the range of an integer field.
TEST(testConfig, testRejectsAStringNumberAboveAnIntegerRange) {
    Parser parser(json{{"index", "65536"}});
    EXPECT_EQ(parser.field<uint16_t>("index"), 0);
    ASSERT_EQ(parser.errors->size(), 1);
    EXPECT_EQ(parser.errors->at(0)["message"], "must be between 0 and 65535");
}

/// @brief it should reject a negative string number for an unsigned field.
TEST(testConfig, testRejectsANegativeStringNumberForAnUnsignedField) {
    Parser parser(json{{"index", "-1"}});
    EXPECT_EQ(parser.field<uint16_t>("index"), 0);
    ASSERT_EQ(parser.errors->size(), 1);
    EXPECT_EQ(parser.errors->at(0)["message"], "must be between 0 and 65535");
}

/// @brief it should read a string number into a byte field as a number.
TEST(testConfig, testReadsAStringNumberIntoAByteField) {
    Parser parser(json{{"count", "65"}});
    EXPECT_EQ(parser.field<uint8_t>("count"), 65);
    EXPECT_TRUE(parser.ok());
}

/// @brief it should read a string number above the signed 64-bit maximum into an
/// unsigned 64-bit field.
TEST(testConfig, testReadsAStringNumberAboveTheSigned64BitMaximum) {
    Parser parser(json{{"count", "18446744073709551615"}});
    EXPECT_EQ(parser.field<uint64_t>("count"), 18446744073709551615ULL);
    EXPECT_TRUE(parser.ok());
}

/// @brief it should parse array fields successfully.
TEST(testConfig, testArray) {
    const json j = {{"array", {1, 2, 3, 4, 5}}};
    Parser parser(j);
    const auto values = parser.field<std::vector<int>>("array");
    EXPECT_TRUE(parser.ok());
    ASSERT_EQ(values, (std::vector<int>{1, 2, 3, 4, 5}));
}

/// @brief it should report error when required array field does not exist.
TEST(testConfig, testArrayDoesNotExist) {
    const json j = {};
    Parser parser(j);
    auto values = parser.field<std::vector<int>>("array");
    expect_one_error(parser, "array", "This field is required");
}

/// @brief it should report error when array field is not an array.
TEST(testConfig, testArrayIsNotArray) {
    const json j = {{"array", 1}};
    Parser parser(j);
    auto values = parser.field<std::vector<int>>("array");
    expect_one_error(parser, "array", "expected an array");
}

/// @brief it should parse optional array with provided value over default.
TEST(testConfig, testOptionalArray) {
    const json j = {{"array", {1, 2, 3, 4, 5}}};
    Parser parser(j);
    const auto values = parser.field<std::vector<int>>("array", {6, 7, 8});
    EXPECT_TRUE(parser.ok());
    ASSERT_EQ(values, (std::vector<int>{1, 2, 3, 4, 5}));
}

/// @brief it should report no error for valid parser with no field access.
TEST(testConfig, testNoError) {
    const json j = {};
    const Parser parser(j);
    const auto err = parser.error();
    ASSERT_NIL(err);
}

/// @brief it should parse config from a valid JSON file.
TEST(testConfig, testParseFromFileSuccess) {
    struct MyConfig {
        std::string name;
        float value{};
    };

    std::string test_file = "test_config.json";
    std::ofstream file(test_file);
    file << R"({
        "name": "test",
        "value": 42.5
    })";
    file.close();

    MyConfig v;
    auto parser = Parser::from_file_path(test_file);
    v.name = parser.field<std::string>("name");
    v.value = parser.field<float>("value");

    EXPECT_TRUE(parser.ok());
    ASSERT_EQ(v.name, "test");
    ASSERT_EQ(v.value, 42.5);

    std::remove(test_file.c_str());
}

/// @brief it should report error when parsing from nonexistent file.
TEST(testConfig, testParseFromFileFailure) {
    auto parser = Parser::from_file_path("nonexistent_file.json");
    expect_one_error(parser, "", "failed to open file: nonexistent_file.json");
}

/// @brief it should give the position and the reason of a syntax error, and not the
/// text that the parser read.
TEST(testConfig, testSyntaxErrorHidesText) {
    const std::string at = "[json.exception.parse_error.101] parse error at line ";
    // A missing closing quote.
    expect_one_error(
        Parser(std::string("{\n\"password\": \"hunter2\n}")),
        "",
        at + "3, column 0: syntax error while parsing value - invalid string: control "
             "character U+000A (LF) must be escaped to \\u000A or \\n"
    );
    // A missing colon.
    expect_one_error(
        Parser(std::string("{\n\"password\" hunter2\n}")),
        "",
        at + "2, column 12: syntax error while parsing object separator - invalid "
             "literal; expected ':'"
    );
    // A missing opening quote.
    expect_one_error(
        Parser(std::string("{\n\"password\": hunter2\"\n}")),
        "",
        at + "2, column 13: syntax error while parsing value - invalid literal"
    );
    // Text that looks like the end of the parser's own message.
    expect_one_error(
        Parser(std::string("{\n\"password\": \"'; expected hunter2")),
        "",
        at + "2, column 33: syntax error while parsing value - invalid string: missing "
             "closing quote"
    );
}

/// @brief it should report a number that is out of range without its text.
TEST(testConfig, testNumberOverflowHidesText) {
    expect_one_error(
        Parser(std::string(R"({"password": 72e999})")),
        "",
        "[json.exception.out_of_range.406] number overflow"
    );
}

/// @brief it should not show a password from a config file with a broken quote.
TEST(testConfig, testParseFromFileHidesPassword) {
    const std::string test_file = "broken_quote_config.json";
    std::ofstream(test_file) << "{\n  \"connection\": {\n"
                             << "    \"password\": \"hunter2,\n    \"port\": 9090\n"
                             << "  }\n}";
    const auto parser = Parser::from_file_path(test_file);
    std::remove(test_file.c_str());
    ASSERT_FALSE(parser.ok());
    const auto message = parser.error().message();
    EXPECT_TRUE(message.contains("line 4, column 0")) << message;
    EXPECT_FALSE(message.contains("hunter2")) << message;
}

/// @brief it should report error when parsing file with invalid JSON.
TEST(testConfig, testParseFromFileInvalidJSON) {
    std::string test_file = "invalid_config.json";
    std::ofstream file(test_file);
    file << R"({
        "name": "test",
        invalid json here
    })";
    file.close();

    auto parser = Parser::from_file_path(test_file);
    EXPECT_FALSE(parser.ok());
    EXPECT_EQ(parser.errors->size(), 1);
    auto err = parser.errors->at(0);
    EXPECT_EQ(err["path"], "");
    EXPECT_TRUE(err["message"].get<std::string>().contains("parse error"));

    std::remove(test_file.c_str());
}

/// @brief it should add custom error as a field error.
TEST(testConfig, testFieldErrWithXError) {
    const json j = {};
    Parser parser(j);

    errors::Error custom_error(errors::VALIDATION, "Custom validation error");
    parser.field_err("test_field", custom_error);

    EXPECT_FALSE(parser.ok());
    EXPECT_EQ(parser.errors->size(), 1);
    auto err = parser.errors->at(0);
    EXPECT_EQ(err["path"], "test_field");
    EXPECT_TRUE(err["message"].get<std::string>().contains("Custom validation error"));
}

struct BasicConstructibleConfig {
    std::string name;
    int value;

    explicit BasicConstructibleConfig(Parser p):
        name(p.field<std::string>("name")), value(p.field<int>("value")) {}

    BasicConstructibleConfig(): value(0) {}
};

struct NestedInnerConfig {
    std::string type;
    float threshold;

    explicit NestedInnerConfig(Parser p):
        type(p.field<std::string>("type")), threshold(p.field<float>("threshold")) {}

    NestedInnerConfig(): threshold(0.0f) {}
};

struct NestedOuterConfig {
    std::string name;
    NestedInnerConfig inner;

    explicit NestedOuterConfig(Parser p):
        name(p.field<std::string>("name")),
        inner(p.field<NestedInnerConfig>("inner")) {}

    NestedOuterConfig() = default;
};

struct MissingFieldConfig {
    std::string name;
    int value;

    explicit MissingFieldConfig(Parser p):
        name(p.field<std::string>("name")), value(p.field<int>("value")) {}

    MissingFieldConfig(): value(0) {}
};

struct InvalidTypeConfig {
    std::string name;
    int value;

    explicit InvalidTypeConfig(Parser p):
        name(p.field<std::string>("name")), value(p.field<int>("value")) {}

    InvalidTypeConfig(): value(0) {}
};

struct NestedErrorInnerConfig {
    int required_value;

    explicit NestedErrorInnerConfig(Parser p):
        required_value(p.field<int>("required_value")) {}

    NestedErrorInnerConfig(): required_value(0) {}
};

struct NestedErrorOuterConfig {
    std::string name;
    NestedErrorInnerConfig inner;

    explicit NestedErrorOuterConfig(Parser p):
        name(p.field<std::string>("name")),
        inner(p.field<NestedErrorInnerConfig>("inner")) {}

    NestedErrorOuterConfig() = default;
};

struct ArrayItem {
    std::string name;
    int id;

    explicit ArrayItem(Parser p):
        name(p.field<std::string>("name")), id(p.field<int>("id")) {}

    ArrayItem(): id(0) {}
};

/// @brief expects items to hold item1, item2, and item3, with ids 1 to 3.
void expect_three_items(const std::vector<ArrayItem> &items) {
    ASSERT_EQ(items.size(), 3);
    for (int i = 0; i < 3; i++) {
        EXPECT_EQ(items[i].name, "item" + std::to_string(i + 1));
        EXPECT_EQ(items[i].id, i + 1);
    }
}

/// @brief parses each element of the items field of parser as an ArrayItem.
std::vector<ArrayItem> map_items(Parser &parser) {
    return parser.map<ArrayItem>("items", [](Parser &p) -> std::pair<ArrayItem, bool> {
        return {ArrayItem(p), true};
    });
}

struct MixedInnerConfig {
    float value;

    explicit MixedInnerConfig(Parser p): value(p.field<float>("value")) {}

    MixedInnerConfig(): value(0.0f) {}
};

struct MixedOuterConfig {
    std::string name;
    int count;
    MixedInnerConfig nested;
    bool enabled;

    explicit MixedOuterConfig(Parser p):
        name(p.field<std::string>("name")),
        count(p.field<int>("count")),
        nested(p.field<MixedInnerConfig>("nested")),
        enabled(p.field<bool>("enabled", true)) {}

    MixedOuterConfig(): count(0), enabled(false) {}
};

struct ParentMissingConfig {
    std::string name;

    explicit ParentMissingConfig(Parser p): name(p.field<std::string>("name")) {}

    ParentMissingConfig() = default;
};

struct ParentInvalidTypeConfig {
    std::string name;

    explicit ParentInvalidTypeConfig(Parser p): name(p.field<std::string>("name")) {}

    ParentInvalidTypeConfig() = default;
};

struct OptionalConfig {
    std::string name;
    int value;

    explicit OptionalConfig(Parser p):
        name(p.field<std::string>("name")), value(p.field<int>("value")) {}

    OptionalConfig(): value(99) {}
};

// Verify that the trait can see our test structs
static_assert(
    is_parser_constructible_v<BasicConstructibleConfig>,
    "BasicConstructibleConfig should be detected as parser-constructible"
);
static_assert(
    is_parser_constructible_v<NestedInnerConfig>,
    "NestedInnerConfig should be detected as parser-constructible"
);

/// @brief it should parse basic parser-constructible types.
TEST(testConfig, testBasicConstructibleType) {
    const json j = {{"config", {{"name", "test"}, {"value", 42}}}};
    Parser parser(j);
    auto config = parser.field<BasicConstructibleConfig>("config");

    EXPECT_TRUE(parser.ok());
    ASSERT_EQ(config.name, "test");
    ASSERT_EQ(config.value, 42);
}

/// @brief it should parse nested parser-constructible types.
TEST(testConfig, testNestedConstructibleTypes) {
    const json j = {
        {"config",
         {{"name", "outer"}, {"inner", {{"type", "sensor"}, {"threshold", 3.14f}}}}}
    };

    Parser parser(j);
    auto config = parser.field<NestedOuterConfig>("config");

    EXPECT_TRUE(parser.ok());
    ASSERT_EQ(config.name, "outer");
    ASSERT_EQ(config.inner.type, "sensor");
    ASSERT_NEAR(config.inner.threshold, 3.14f, 0.0001f);
}

/// @brief it should report error when constructible type has missing required field.
TEST(testConfig, testConstructibleTypeWithMissingRequiredField) {
    const json j = {{"config", {{"name", "test"}}}};
    Parser parser(j);
    auto config = parser.field<MissingFieldConfig>("config");

    expect_one_error(parser, "config.value", "This field is required");
}

/// @brief it should report error when constructible type has invalid field type.
TEST(testConfig, testConstructibleTypeWithInvalidType) {
    const json j = {{"config", {{"name", "test"}, {"value", "not_a_number"}}}};
    Parser parser(j);
    auto config = parser.field<InvalidTypeConfig>("config");

    EXPECT_FALSE(parser.ok());
    EXPECT_EQ(parser.errors->size(), 1);
    auto err = parser.errors->at(0);
    EXPECT_EQ(err["path"], "config.value");
    EXPECT_TRUE(err["message"].get<std::string>().contains("expected a number"));
}

/// @brief it should report nested error path for constructible type errors.
TEST(testConfig, testConstructibleTypeWithNestedError) {
    json empty_obj = json::object();
    const json j = {{"config", {{"name", "outer"}, {"inner", empty_obj}}}};

    Parser parser(j);
    auto config = parser.field<NestedErrorOuterConfig>("config");

    expect_one_error(parser, "config.inner.required_value", "This field is required");
}

/// @brief it should parse arrays of parser-constructible types.
TEST(testConfig, testArrayOfConstructibleTypes) {
    const json j = {
        {"items",
         {{{"name", "item1"}, {"id", 1}},
          {{"name", "item2"}, {"id", 2}},
          {{"name", "item3"}, {"id", 3}}}}
    };

    Parser parser(j);
    auto items = parser.field<std::vector<ArrayItem>>("items");

    EXPECT_TRUE(parser.ok());
    expect_three_items(items);
}

/// @brief it should report error with correct path for array of constructible types.
TEST(testConfig, testArrayOfConstructibleTypesWithError) {
    const json j = {
        {"items",
         {{{"name", "item1"}, {"id", 1}},
          {{"name", "item2"}}, // Missing id
          {{"name", "item3"}, {"id", 3}}}}
    };

    Parser parser(j);
    auto items = parser.field<std::vector<ArrayItem>>("items");

    expect_one_error(parser, "items.1.id", "This field is required");
}

/// @brief it should parse mixed constructible and primitive types together.
TEST(testConfig, testMixedConstructibleAndPrimitiveTypes) {
    const json j = {
        {"config",
         {{"name", "mixed"},
          {"count", 5},
          {"nested", {{"value", 2.5f}}},
          {"enabled", false}}}
    };

    Parser parser(j);
    auto config = parser.field<MixedOuterConfig>("config");

    EXPECT_TRUE(parser.ok());
    ASSERT_EQ(config.name, "mixed");
    ASSERT_EQ(config.count, 5);
    ASSERT_NEAR(config.nested.value, 2.5f, 0.0001f);
    ASSERT_FALSE(config.enabled);
}

/// @brief it should report error when parent field for constructible type is missing.
TEST(testConfig, testConstructibleTypeParentMissing) {
    const json j = {};
    Parser parser(j);
    auto config = parser.field<ParentMissingConfig>("config");

    expect_one_error(parser, "config", "This field is required");
}

/// @brief it should report error when parent field has invalid type for constructible.
TEST(testConfig, testConstructibleTypeParentInvalidType) {
    const json j = {{"config", "not_an_object"}};
    Parser parser(j);
    auto config = parser.field<ParentInvalidTypeConfig>("config");

    expect_one_error(parser, "config", "expected an object or array");
}

/// @brief it should use default value for optional missing constructible type.
TEST(testConfig, testOptionalConstructibleType) {
    const json j = {};
    Parser parser(j);
    OptionalConfig default_config;
    default_config.name = "default";
    default_config.value = 100;

    auto config = parser.field<OptionalConfig>("config", default_config);

    EXPECT_TRUE(parser.ok());
    ASSERT_EQ(config.name, "default");
    ASSERT_EQ(config.value, 100);
}

/// @brief it should parse root object when empty path is provided.
TEST(testConfig, testEmptyPathBehaviorParsesRoot) {
    // Test 1: Empty path now parses the root object as a parser-constructible type
    const json j1 = {{"name", "test"}, {"id", 42}};
    Parser parser1(j1);
    auto item1 = parser1.field<ArrayItem>(""); // Empty string means parse root
    EXPECT_TRUE(parser1.ok());
    EXPECT_EQ(item1.name, "test");
    EXPECT_EQ(item1.id, 42);

    // Test 2: Empty path parses root scalar
    const json j2 = "hello";
    Parser parser2(j2);
    auto val2 = parser2.field<std::string>("");
    EXPECT_TRUE(parser2.ok());
    EXPECT_EQ(val2, "hello");

    // Test 3: Empty path parses root array
    const json j3 = json::array({1, 2, 3});
    Parser parser3(j3);
    auto val3 = parser3.field<std::vector<int>>("");
    EXPECT_TRUE(parser3.ok());
    ASSERT_EQ(val3.size(), 3);
    EXPECT_EQ(val3[0], 1);

    // Test 4: No-args and empty string are equivalent
    const json j4 = 123;
    Parser parser4a(j4);
    Parser parser4b(j4);
    auto val4a = parser4a.field<int>();
    auto val4b = parser4b.field<int>("");
    EXPECT_TRUE(parser4a.ok());
    EXPECT_TRUE(parser4b.ok());
    EXPECT_EQ(val4a, val4b);
    EXPECT_EQ(val4a, 123);
}

/// @brief it should parse root array when no path argument is provided.
TEST(testConfig, testFieldNoArgsWithRootArray) {
    const json j = json::array({1, 2, 3, 4, 5});
    Parser parser(j);
    const auto values = parser.field<std::vector<int>>();
    EXPECT_TRUE(parser.ok());
    ASSERT_EQ(values, (std::vector<int>{1, 2, 3, 4, 5}));
}

/// @brief it should parse root string array when no path argument is provided.
TEST(testConfig, testFieldNoArgsWithRootArrayStrings) {
    const json j = json::array({"a", "b", "c"});
    Parser parser(j);
    const auto values = parser.field<std::vector<std::string>>();
    EXPECT_TRUE(parser.ok());
    ASSERT_EQ(values, (std::vector<std::string>{"a", "b", "c"}));
}

/// @brief it should parse root array of constructible types with no path argument.
TEST(testConfig, testFieldNoArgsWithConstructibleTypes) {
    const json j = json::array(
        {{{"name", "item1"}, {"id", 1}},
         {{"name", "item2"}, {"id", 2}},
         {{"name", "item3"}, {"id", 3}}}
    );
    Parser parser(j);
    const auto items = parser.field<std::vector<ArrayItem>>();
    EXPECT_TRUE(parser.ok());
    expect_three_items(items);
}

/// @brief it should report error when root is not array for array field type.
TEST(testConfig, testFieldNoArgsRootNotArray) {
    const json j = {{"name", "test"}, {"value", 42}};
    Parser parser(j);
    const auto values = parser.field<std::vector<int>>();
    expect_one_error(parser, "", "expected an array");
}

/// @brief it should report error with correct path for root array parsing errors.
TEST(testConfig, testFieldNoArgsWithError) {
    const json j = json::array(
        {{{"name", "item1"}, {"id", 1}},
         {{"name", "item2"}}, // Missing id
         {{"name", "item3"}, {"id", 3}}}
    );
    Parser parser(j);
    const auto items = parser.field<std::vector<ArrayItem>>();
    expect_one_error(parser, "1.id", "This field is required");
}

/// @brief it should parse empty root array successfully.
TEST(testConfig, testFieldNoArgsEmpty) {
    const json j = json::array({});
    Parser parser(j);
    const auto values = parser.field<std::vector<int>>();
    EXPECT_TRUE(parser.ok());
    ASSERT_EQ(values.size(), 0);
}

/// @brief it should parse root scalar value with no path argument.
TEST(testConfig, testFieldNoArgsWithRootScalar) {
    const json j = 42;
    Parser parser(j);
    const auto value = parser.field<int>();
    EXPECT_TRUE(parser.ok());
    ASSERT_EQ(value, 42);
}

/// @brief it should parse root object as constructible type with no path argument.
TEST(testConfig, testFieldNoArgsWithRootObject) {
    const json j = {{"name", "test"}, {"id", 123}};
    Parser parser(j);
    const auto item = parser.field<ArrayItem>();
    EXPECT_TRUE(parser.ok());
    ASSERT_EQ(item.name, "test");
    ASSERT_EQ(item.id, 123);
}

/// @brief it should treat empty string path equivalent to no path argument.
TEST(testConfig, testFieldEmptyStringEquivalentToNoArgs) {
    const json j = json::array({1, 2, 3});
    Parser parser(j);
    const auto values = parser.field<std::vector<int>>("");
    EXPECT_TRUE(parser.ok());
    ASSERT_EQ(values, (std::vector<int>{1, 2, 3}));
}

/// @brief it should parse map fields with string keys successfully.
TEST(testConfig, testMapHappyPath) {
    const json j = {{"servers", {{"host1", 8080}, {"host2", 8081}, {"host3", 8082}}}};
    Parser parser(j);
    const auto servers = parser.field<std::map<std::string, int>>("servers");

    EXPECT_TRUE(parser.ok());
    ASSERT_EQ(servers.size(), 3);
    ASSERT_EQ(servers.at("host1"), 8080);
    ASSERT_EQ(servers.at("host2"), 8081);
    ASSERT_EQ(servers.at("host3"), 8082);
}

/// @brief it should parse unordered map fields successfully.
TEST(testConfig, testUnorderedMapHappyPath) {
    const json j = {{"config", {{"key1", "value1"}, {"key2", "value2"}}}};
    Parser parser(j);
    const auto config = parser.field<std::unordered_map<std::string, std::string>>(
        "config"
    );

    EXPECT_TRUE(parser.ok());
    ASSERT_EQ(config.size(), 2);
    ASSERT_EQ(config.at("key1"), "value1");
    ASSERT_EQ(config.at("key2"), "value2");
}

/// @brief it should report error when required map field does not exist.
TEST(testConfig, testMapDoesNotExist) {
    const json j = {};
    Parser parser(j);
    const auto servers = parser.field<std::map<std::string, int>>("servers");

    expect_one_error(parser, "servers", "This field is required");
}

/// @brief it should report error when map field is not an object.
TEST(testConfig, testMapIsNotObject) {
    const json j = {{"servers", "not an object"}};
    Parser parser(j);
    const auto servers = parser.field<std::map<std::string, int>>("servers");

    expect_one_error(parser, "servers", "expected an object");
}

/// @brief it should use default value for optional missing map field.
TEST(testConfig, testOptionalMapWithDefault) {
    const json j = {};
    Parser parser(j);
    std::map<std::string, int> default_servers = {{"default", 9000}};
    const auto servers = parser.field<std::map<std::string, int>>(
        "servers",
        default_servers
    );

    EXPECT_TRUE(parser.ok());
    ASSERT_EQ(servers.size(), 1);
    ASSERT_EQ(servers.at("default"), 9000);
}

/// @brief it should report error when map value has invalid type.
TEST(testConfig, testMapWithInvalidValueType) {
    const json j = {{"servers", {{"host1", "not_a_number"}, {"host2", 8081}}}};
    Parser parser(j);
    const auto servers = parser.field<std::map<std::string, int>>("servers");

    EXPECT_FALSE(parser.ok());
    EXPECT_EQ(parser.errors->size(), 1);
    auto err = parser.errors->at(0);
    EXPECT_EQ(err["path"], "servers.host1");
    EXPECT_TRUE(err["message"].get<std::string>().contains("expected a number"));
}

/// @brief it should parse nested maps successfully.
TEST(testConfig, testNestedMaps) {
    const json j = {
        {"regions",
         {{"us-east", {{"server1", 8080}, {"server2", 8081}}},
          {"us-west", {{"server3", 9090}, {"server4", 9091}}}}}
    };
    Parser parser(j);
    const auto regions = parser
                             .field<std::map<std::string, std::map<std::string, int>>>(
                                 "regions"
                             );

    EXPECT_TRUE(parser.ok());
    ASSERT_EQ(regions.size(), 2);
    ASSERT_EQ(regions.at("us-east").size(), 2);
    ASSERT_EQ(regions.at("us-east").at("server1"), 8080);
    ASSERT_EQ(regions.at("us-east").at("server2"), 8081);
    ASSERT_EQ(regions.at("us-west").size(), 2);
    ASSERT_EQ(regions.at("us-west").at("server3"), 9090);
    ASSERT_EQ(regions.at("us-west").at("server4"), 9091);
}

/// @brief it should parse maps with vector values successfully.
TEST(testConfig, testMapWithVectorValues) {
    const json j = {
        {"groups", {{"admin", {1, 2, 3}}, {"user", {4, 5, 6}}, {"guest", {7, 8}}}}
    };
    Parser parser(j);
    const auto groups = parser.field<std::map<std::string, std::vector<int>>>("groups");

    EXPECT_TRUE(parser.ok());
    ASSERT_EQ(groups.size(), 3);
    ASSERT_EQ(groups.at("admin").size(), 3);
    ASSERT_EQ(groups.at("admin")[0], 1);
    ASSERT_EQ(groups.at("admin")[1], 2);
    ASSERT_EQ(groups.at("admin")[2], 3);
    ASSERT_EQ(groups.at("user").size(), 3);
    ASSERT_EQ(groups.at("guest").size(), 2);
}

/// @brief it should parse maps with constructible type values.
TEST(testConfig, testMapWithConstructibleTypeValues) {
    const json j = {
        {"devices",
         {{"device1", {{"name", "sensor1"}, {"id", 100}}},
          {"device2", {{"name", "sensor2"}, {"id", 200}}}}}
    };
    Parser parser(j);
    const auto devices = parser.field<std::map<std::string, ArrayItem>>("devices");

    EXPECT_TRUE(parser.ok());
    ASSERT_EQ(devices.size(), 2);
    ASSERT_EQ(devices.at("device1").name, "sensor1");
    ASSERT_EQ(devices.at("device1").id, 100);
    ASSERT_EQ(devices.at("device2").name, "sensor2");
    ASSERT_EQ(devices.at("device2").id, 200);
}

/// @brief it should report error for map with constructible type value errors.
TEST(testConfig, testMapWithConstructibleTypeValuesError) {
    const json j = {
        {"devices",
         {{"device1", {{"name", "sensor1"}, {"id", 100}}},
          {"device2", {{"name", "sensor2"}}}}} // Missing id
    };
    Parser parser(j);
    const auto devices = parser.field<std::map<std::string, ArrayItem>>("devices");

    expect_one_error(parser, "devices.device2.id", "This field is required");
}

/// @brief it should parse root object as map with no path argument.
TEST(testConfig, testMapRootParsing) {
    const json j = {{"key1", 10}, {"key2", 20}, {"key3", 30}};
    Parser parser(j);
    const auto map_values = parser.field<std::map<std::string, int>>();

    EXPECT_TRUE(parser.ok());
    ASSERT_EQ(map_values.size(), 3);
    ASSERT_EQ(map_values.at("key1"), 10);
    ASSERT_EQ(map_values.at("key2"), 20);
    ASSERT_EQ(map_values.at("key3"), 30);
}

/// @brief it should parse empty object as empty map.
TEST(testConfig, testMapEmptyObject) {
    const json j = {{"config", json::object()}};
    Parser parser(j);
    const auto config = parser.field<std::map<std::string, int>>("config");

    EXPECT_TRUE(parser.ok());
    ASSERT_EQ(config.size(), 0);
}

/// @brief it should parse map field using alternative paths.
TEST(testConfig, testMapWithAlternativePaths) {
    const json j = {{"servers_v2", {{"host1", 8080}, {"host2", 8081}}}};
    Parser parser(j);
    const auto servers = parser.field<std::map<std::string, int>>(
        std::vector<std::string>{"servers", "servers_v2"}
    );

    EXPECT_TRUE(parser.ok());
    ASSERT_EQ(servers.size(), 2);
    ASSERT_EQ(servers.at("host1"), 8080);
    ASSERT_EQ(servers.at("host2"), 8081);
}

/// @brief it should write string keys as they are.
TEST(testMapKey, testString) {
    ASSERT_EQ(map_key(std::string("host")), "host");
}

/// @brief it should write integer keys as their decimal form.
TEST(testMapKey, testInteger) {
    ASSERT_EQ(map_key(8080), "8080");
    ASSERT_EQ(map_key(std::uint64_t{18446744073709551615U}), "18446744073709551615");
}

/// @brief it should parse maps with numeric string keys as integer keys.
TEST(testConfig, testMapWithIntKeys) {
    const json j = {{"ports", {{"8080", "http"}, {"8443", "https"}, {"3000", "dev"}}}};
    Parser parser(j);
    const auto ports = parser.field<std::map<int, std::string>>("ports");

    EXPECT_TRUE(parser.ok());
    ASSERT_EQ(ports.size(), 3);
    ASSERT_EQ(ports.at(8080), "http");
    ASSERT_EQ(ports.at(8443), "https");
    ASSERT_EQ(ports.at(3000), "dev");
}

/// @brief it should parse maps with size_t keys.
TEST(testConfig, testMapWithSizeTKeys) {
    const json j = {{"indices", {{"0", "first"}, {"1", "second"}, {"42", "answer"}}}};
    Parser parser(j);
    const auto indices = parser.field<std::map<size_t, std::string>>("indices");

    EXPECT_TRUE(parser.ok());
    ASSERT_EQ(indices.size(), 3);
    ASSERT_EQ(indices.at(0), "first");
    ASSERT_EQ(indices.at(1), "second");
    ASSERT_EQ(indices.at(42), "answer");
}

/// @brief it should parse maps with float keys.
TEST(testConfig, testMapWithFloatKeys) {
    const json j = {
        {"thresholds", {{"1.5", "low"}, {"3.14", "medium"}, {"9.99", "high"}}}
    };
    Parser parser(j);
    const auto thresholds = parser.field<std::map<float, std::string>>("thresholds");

    EXPECT_TRUE(parser.ok());
    ASSERT_EQ(thresholds.size(), 3);
    ASSERT_EQ(thresholds.at(1.5f), "low");
    ASSERT_NEAR(thresholds.count(3.14f), 1, 0.0001f);
    ASSERT_EQ(thresholds.at(9.99f), "high");
}

/// @brief it should report error for invalid numeric key in map.
TEST(testConfig, testMapWithInvalidNumericKey) {
    const json j = {{"ports", {{"8080", "http"}, {"not_a_number", "invalid"}}}};
    Parser parser(j);
    const auto ports = parser.field<std::map<int, std::string>>("ports");

    expect_one_error(
        parser,
        "ports.not_a_number",
        "Invalid numeric key: 'not_a_number'"
    );
}

/// @brief it should reject a map key above the range of its integer type.
TEST(testConfig, testMapRejectsAKeyAboveItsIntegerRange) {
    Parser parser(json{{"slaves", {{"65536", "drive"}}}});
    const auto slaves = parser.field<std::map<uint16_t, std::string>>("slaves");
    EXPECT_TRUE(slaves.empty());
    expect_one_error(parser, "slaves.65536", "must be between 0 and 65535");
}

/// @brief it should reject a negative map key for an unsigned key type.
TEST(testConfig, testMapRejectsANegativeKeyForAnUnsignedType) {
    Parser parser(json{{"slaves", {{"-1", "drive"}}}});
    const auto slaves = parser.field<std::map<uint16_t, std::string>>("slaves");
    EXPECT_TRUE(slaves.empty());
    ASSERT_EQ(parser.errors->size(), 1);
    EXPECT_EQ(parser.errors->at(0)["message"], "must be between 0 and 65535");
}

/// @brief it should accept a map key at the limit of its integer type.
TEST(testConfig, testMapAcceptsAKeyAtItsIntegerLimit) {
    Parser parser(json{{"slaves", {{"65535", "drive"}}}});
    const auto slaves = parser.field<std::map<uint16_t, std::string>>("slaves");
    EXPECT_TRUE(parser.ok());
    ASSERT_EQ(slaves.size(), 1);
    EXPECT_EQ(slaves.at(65535), "drive");
}

/// @brief it should parse maps with numeric keys and complex values.
TEST(testConfig, testMapWithNumericKeysAndComplexValues) {
    const json j = {
        {"items",
         {{"0", {{"name", "first"}, {"id", 100}}},
          {"1", {{"name", "second"}, {"id", 200}}},
          {"5", {{"name", "fifth"}, {"id", 500}}}}}
    };
    Parser parser(j);
    const auto items = parser.field<std::map<int, ArrayItem>>("items");

    EXPECT_TRUE(parser.ok());
    ASSERT_EQ(items.size(), 3);
    ASSERT_EQ(items.at(0).name, "first");
    ASSERT_EQ(items.at(0).id, 100);
    ASSERT_EQ(items.at(1).name, "second");
    ASSERT_EQ(items.at(1).id, 200);
    ASSERT_EQ(items.at(5).name, "fifth");
    ASSERT_EQ(items.at(5).id, 500);
}

/// @brief it should use default for optional map with numeric keys.
TEST(testConfig, testMapWithNumericKeysOptional) {
    const json j = {};
    Parser parser(j);
    std::map<int, std::string> default_ports = {{80, "default_http"}};
    const auto ports = parser.field<std::map<int, std::string>>("ports", default_ports);

    EXPECT_TRUE(parser.ok());
    ASSERT_EQ(ports.size(), 1);
    ASSERT_EQ(ports.at(80), "default_http");
}

/// @brief it should parse nested maps with numeric keys.
TEST(testConfig, testMapWithNumericKeysNested) {
    const json j = {
        {"regions",
         {{"0", {{"10", "server1"}, {"20", "server2"}}},
          {"1", {{"30", "server3"}, {"40", "server4"}}}}}
    };
    Parser parser(j);
    const auto regions = parser.field<std::map<int, std::map<int, std::string>>>(
        "regions"
    );

    EXPECT_TRUE(parser.ok());
    ASSERT_EQ(regions.size(), 2);
    ASSERT_EQ(regions.at(0).size(), 2);
    ASSERT_EQ(regions.at(0).at(10), "server1");
    ASSERT_EQ(regions.at(0).at(20), "server2");
    ASSERT_EQ(regions.at(1).size(), 2);
    ASSERT_EQ(regions.at(1).at(30), "server3");
    ASSERT_EQ(regions.at(1).at(40), "server4");
}

/// @brief it should parse root object as map with numeric keys.
TEST(testConfig, testMapWithNumericKeysRootParsing) {
    const json j = {{"0", 100}, {"1", 200}, {"10", 300}};
    Parser parser(j);
    const auto values = parser.field<std::map<int, int>>();

    EXPECT_TRUE(parser.ok());
    ASSERT_EQ(values.size(), 3);
    ASSERT_EQ(values.at(0), 100);
    ASSERT_EQ(values.at(1), 200);
    ASSERT_EQ(values.at(10), 300);
}

/// @brief it should parse unordered maps with numeric keys.
TEST(testConfig, testUnorderedMapWithNumericKeys) {
    const json j = {{"channels", {{"0", "red"}, {"1", "green"}, {"2", "blue"}}}};
    Parser parser(j);
    const auto channels = parser.field<std::unordered_map<int, std::string>>(
        "channels"
    );

    EXPECT_TRUE(parser.ok());
    ASSERT_EQ(channels.size(), 3);
    ASSERT_EQ(channels.at(0), "red");
    ASSERT_EQ(channels.at(1), "green");
    ASSERT_EQ(channels.at(2), "blue");
}

/// @brief it should handle different key types in separate map fields.
TEST(testConfig, testMapMixedStringAndNumericKeys) {
    // Test that we can handle string keys in one map and numeric keys in another
    const json j = {
        {"string_map", {{"host1", 8080}, {"host2", 8081}}},
        {"numeric_map", {{"0", 100}, {"1", 200}}}
    };
    Parser parser(j);
    const auto string_map = parser.field<std::map<std::string, int>>("string_map");
    const auto numeric_map = parser.field<std::map<int, int>>("numeric_map");

    EXPECT_TRUE(parser.ok());
    ASSERT_EQ(string_map.size(), 2);
    ASSERT_EQ(string_map.at("host1"), 8080);
    ASSERT_EQ(numeric_map.size(), 2);
    ASSERT_EQ(numeric_map.at(0), 100);
    ASSERT_EQ(numeric_map.at(1), 200);
}

/// @brief it should find field using multiple alternative paths.
TEST(testConfig, testAlternativePathsMultiple) {
    const json j = {{"version_v3", "latest"}};
    Parser parser(j);
    const auto version = parser.field<std::string>(
        std::vector<std::string>{"version", "version_v1", "version_v2", "version_v3"}
    );
    EXPECT_TRUE(parser.ok());
    ASSERT_EQ(version, "latest");
}

/// @brief it should use first matching alternative path.
TEST(testConfig, testAlternativePathsFirst) {
    const json j = {{"version", "v1"}};
    Parser parser(j);
    const auto version = parser.field<std::string>(
        std::vector<std::string>{"version", "version_v1", "version_v2", "version_v3"}
    );
    EXPECT_TRUE(parser.ok());
    ASSERT_EQ(version, "v1");
}

/// @brief it should use second matching alternative path when first is missing.
TEST(testConfig, testAlternativePathsSecond) {
    const json j = {{"version_v1", "v1"}};
    Parser parser(j);
    const auto version = parser.field<std::string>(
        std::vector<std::string>{"version", "version_v1", "version_v2", "version_v3"}
    );
    EXPECT_TRUE(parser.ok());
    ASSERT_EQ(version, "v1");
}

/// @brief it should report error when no alternative paths are found.
TEST(testConfig, testAlternativePathsNoneFound) {
    const json j = {};
    Parser parser(j);
    const auto version = parser.field<std::string>(
        std::vector<std::string>{"version", "version_v1", "version_v2", "version_v3"}
    );
    EXPECT_TRUE(version.empty());
    expect_one_error(parser, "version", "this field is required");
}

/// @brief it should use default value when no alternative paths are found.
TEST(testConfig, testAlternativePathsWithDefault) {
    const json j = {};
    Parser parser(j);
    const auto version = parser.field<std::string>(
        std::vector<std::string>{"version", "version_v1", "version_v2"},
        "default_version"
    );
    EXPECT_TRUE(parser.ok());
    ASSERT_EQ(version, "default_version");
}

/// @brief it should use found value over default in alternative paths.
TEST(testConfig, testAlternativePathsWithDefaultFoundInAlternative) {
    const json j = {{"version_v2", "v2"}};
    Parser parser(j);
    const auto version = parser.field<std::string>(
        std::vector<std::string>{"version", "version_v1", "version_v2"},
        "default_version"
    );
    EXPECT_TRUE(parser.ok());
    ASSERT_EQ(version, "v2");
}

/// @brief it should report error when empty paths vector is provided.
TEST(testConfig, testAlternativePathsEmptyVector) {
    const json j = {{"name", "test"}};
    Parser parser(j);
    std::vector<std::string> empty_paths;
    const auto version = parser.field<std::string>(empty_paths);
    EXPECT_TRUE(version.empty());
    expect_one_error(parser, "", "No paths provided");
}

/// @brief it should use default when empty paths vector is provided.
TEST(testConfig, testAlternativePathsEmptyVectorWithDefault) {
    const json j = {{"name", "test"}};
    Parser parser(j);
    std::vector<std::string> empty_paths;
    const auto version = parser.field<std::string>(empty_paths, "default");
    EXPECT_TRUE(parser.ok());
    ASSERT_EQ(version, "default");
}

/// @brief it should parse nested vectors successfully.
TEST(testConfig, testNestedVectors) {
    const json j = {{"matrix", {{1, 2, 3}, {4, 5, 6}, {7, 8, 9}}}};
    Parser parser(j);
    const auto matrix = parser.field<std::vector<std::vector<int>>>("matrix");
    EXPECT_TRUE(parser.ok());
    ASSERT_EQ(matrix.size(), 3);
    ASSERT_EQ(matrix[0].size(), 3);
    ASSERT_EQ(matrix[0][0], 1);
    ASSERT_EQ(matrix[0][1], 2);
    ASSERT_EQ(matrix[0][2], 3);
    ASSERT_EQ(matrix[1][0], 4);
    ASSERT_EQ(matrix[1][1], 5);
    ASSERT_EQ(matrix[1][2], 6);
    ASSERT_EQ(matrix[2][0], 7);
    ASSERT_EQ(matrix[2][1], 8);
    ASSERT_EQ(matrix[2][2], 9);
}

/// @brief it should parse empty nested vectors successfully.
TEST(testConfig, testNestedVectorsEmpty) {
    const json j = {{"matrix", json::array()}};
    Parser parser(j);
    const auto matrix = parser.field<std::vector<std::vector<int>>>("matrix");
    EXPECT_TRUE(parser.ok());
    ASSERT_EQ(matrix.size(), 0);
}

/// @brief it should report error for invalid element in nested vectors.
TEST(testConfig, testNestedVectorsWithError) {
    const json j = {{"matrix", {{1, 2}, {"invalid", 5}, {7, 8}}}};
    Parser parser(j);
    const auto matrix = parser.field<std::vector<std::vector<int>>>("matrix");
    EXPECT_FALSE(parser.ok());
    EXPECT_EQ(parser.errors->size(), 1);
    auto err = parser.errors->at(0);
    EXPECT_EQ(err["path"], "matrix.1.0");
}

/// @brief it should map array elements using callback function.
TEST(testConfig, testMapMethod) {
    const json j = {
        {"items",
         {{{"name", "item1"}, {"id", 1}},
          {{"name", "item2"}, {"id", 2}},
          {{"name", "item3"}, {"id", 3}}}}
    };
    Parser parser(j);
    const auto items = map_items(parser);
    EXPECT_TRUE(parser.ok());
    expect_three_items(items);
}

/// @brief it should filter array elements using map callback.
TEST(testConfig, testMapMethodWithFilter) {
    const json j = {
        {"items",
         {{{"name", "item1"}, {"id", 1}},
          {{"name", "skip"}, {"id", 2}},
          {{"name", "item3"}, {"id", 3}}}}
    };
    Parser parser(j);
    const auto items = parser.map<ArrayItem>(
        "items",
        [](Parser &p) -> std::pair<ArrayItem, bool> {
            ArrayItem item(p);
            // Skip items with name "skip"
            if (item.name == "skip") return {item, false};
            return {item, true};
        }
    );
    EXPECT_TRUE(parser.ok());
    ASSERT_EQ(items.size(), 2);
    ASSERT_EQ(items[0].name, "item1");
    ASSERT_EQ(items[1].name, "item3");
}

/// @brief it should report error when map field does not exist.
TEST(testConfig, testMapMethodFieldDoesNotExist) {
    const json j = {};
    Parser parser(j);
    const auto items = map_items(parser);
    expect_one_error(parser, "items", "this field is required");
}

/// @brief it should report error when map field is not an array.
TEST(testConfig, testMapMethodFieldNotArray) {
    const json j = {{"items", "not an array"}};
    Parser parser(j);
    const auto items = map_items(parser);
    expect_one_error(parser, "items", "expected an array");
}

/// @brief it should report errors from map callback with correct path.
TEST(testConfig, testMapMethodWithErrors) {
    const json j = {
        {"items",
         {{{"name", "item1"}, {"id", 1}},
          {{"name", "item2"}}, // Missing id
          {{"name", "item3"}, {"id", 3}}}}
    };
    Parser parser(j);
    const auto items = map_items(parser);
    expect_one_error(parser, "items.1.id", "This field is required");
}

/// @brief it should return valid parser for existing optional child.
TEST(testConfig, testOptionalChildExists) {
    const json j = {{"child", {{"name", "test"}, {"value", 42}}}};
    Parser parser(j);
    auto child = parser.optional_child("child");
    const auto name = child.field<std::string>("name");
    const auto value = child.field<int>("value");
    EXPECT_TRUE(parser.ok());
    ASSERT_EQ(name, "test");
    ASSERT_EQ(value, 42);
}

/// @brief it should return noop parser for missing optional child.
TEST(testConfig, testOptionalChildMissing) {
    const json j = {};
    Parser parser(j);
    auto child = parser.optional_child("child");
    // Should not accumulate error when child is missing
    EXPECT_TRUE(parser.ok());
    // Trying to use the child parser should be a noop
    const auto name = child.field<std::string>("name");
    EXPECT_TRUE(name.empty());
    EXPECT_TRUE(parser.ok()); // Still ok because child is noop
}

/// @brief it should report error for optional child with invalid type.
TEST(testConfig, testOptionalChildInvalidType) {
    const json j = {{"child", "not an object"}};
    Parser parser(j);
    auto child = parser.optional_child("child");
    expect_one_error(parser, "child", "expected an object or array");
}

/// @brief it should handle arrays in optional child parser.
TEST(testConfig, testOptionalChildArray) {
    const json j = {{"items", {{{"name", "a"}}, {{"name", "b"}}}}};
    Parser parser(j);
    auto items_parser = parser.optional_child("items");
    EXPECT_TRUE(parser.ok());
    // Arrays are valid for optional_child - verify we can use it
    EXPECT_TRUE(items_parser.ok());
}

/// @brief it should convert string array elements to float.
TEST(testConfig, testVectorStringToNumber) {
    const json j = {{"values", {"1.5", "2.5", "3.5"}}};
    Parser parser(j);
    const auto values = parser.field<std::vector<float>>("values");
    EXPECT_TRUE(parser.ok());
    ASSERT_EQ(values.size(), 3);
    ASSERT_NEAR(values[0], 1.5f, 0.0001f);
    ASSERT_NEAR(values[1], 2.5f, 0.0001f);
    ASSERT_NEAR(values[2], 3.5f, 0.0001f);
}

/// @brief it should convert string array elements to int.
TEST(testConfig, testVectorStringToInt) {
    const json j = {{"ports", {"8080", "8443", "3000"}}};
    Parser parser(j);
    const auto ports = parser.field<std::vector<int>>("ports");
    EXPECT_TRUE(parser.ok());
    ASSERT_EQ(ports, (std::vector<int>{8080, 8443, 3000}));
}

/// @brief it should report error for invalid string to number conversion.
TEST(testConfig, testVectorStringToNumberInvalid) {
    const json j = {{"values", {"1.5", "invalid", "3.5"}}};
    Parser parser(j);
    const auto values = parser.field<std::vector<float>>("values");
    expect_one_error(parser, "values.1", "expected a number, got 'invalid'");
}

/// @brief it should return true for existing fields via has method.
TEST(testConfig, testHasFieldExists) {
    const json j = {{"name", "test"}, {"value", 42}};
    Parser parser(j);
    EXPECT_TRUE(parser.has("name"));
    EXPECT_TRUE(parser.has("value"));
    EXPECT_TRUE(parser.ok());
}

/// @brief it should return false for non-existing fields via has method.
TEST(testConfig, testHasFieldDoesNotExist) {
    const json j = {{"name", "test"}};
    Parser parser(j);
    EXPECT_FALSE(parser.has("missing"));
    EXPECT_FALSE(parser.has("value"));
    EXPECT_TRUE(parser.ok()); // has() should not accumulate errors
}

/// @brief it should return false for any field on noop parser.
TEST(testConfig, testHasNoopParser) {
    Parser parser; // Default constructor creates noop parser
    EXPECT_FALSE(parser.has("anything"));
    EXPECT_FALSE(parser.ok()); // noop parser is never ok
}

/// @brief it should check field existence on child parser.
TEST(testConfig, testHasOnChildParser) {
    const json j = {{"parent", {{"child_field", "value"}, {"another", 123}}}};
    Parser parser(j);
    auto child = parser.child("parent");
    EXPECT_TRUE(child.has("child_field"));
    EXPECT_TRUE(child.has("another"));
    EXPECT_FALSE(child.has("missing"));
    EXPECT_TRUE(parser.ok());
}

/// @brief it should return true for field with null value via has method.
TEST(testConfig, testHasWithNullValue) {
    const json j = {{"null_field", nullptr}, {"string_field", "test"}};
    Parser parser(j);
    EXPECT_TRUE(parser.has("null_field")); // Field exists even if value is null
    EXPECT_TRUE(parser.has("string_field"));
    EXPECT_TRUE(parser.ok());
}

/// @brief it should return false for any field on empty object.
TEST(testConfig, testHasEmptyObject) {
    const json j = json::object();
    Parser parser(j);
    EXPECT_FALSE(parser.has("anything"));
    EXPECT_TRUE(parser.ok());
}

/// @brief it should support conditional parsing based on field existence.
TEST(testConfig, testHasConditionalParsing) {
    // Test a common use case: conditionally parse based on field existence
    const json j = {{"type", "sensor"}, {"threshold", 3.14}};
    Parser parser(j);

    float threshold = 0.0f;
    int count = 0;
    const auto type = parser.field<std::string>("type");
    if (parser.has("threshold")) { threshold = parser.field<float>("threshold"); }
    if (parser.has("count")) { count = parser.field<int>("count"); }

    EXPECT_TRUE(parser.ok());
    EXPECT_EQ(type, "sensor");
    EXPECT_NEAR(threshold, 3.14f, 0.0001f);
    EXPECT_EQ(count, 0); // Not parsed since field doesn't exist
}

TEST(testConfig, testOptionalFieldPresent) {
    const json j = {{"name", "test"}, {"value", 42}};
    Parser parser(j);
    const auto result = parser.field<std::optional<int>>("value");
    EXPECT_TRUE(parser.ok());
    ASSERT_TRUE(result.has_value());
    EXPECT_EQ(result.value(), 42);
}

TEST(testConfig, testOptionalFieldMissing) {
    const json j = {{"name", "test"}};
    Parser parser(j);
    const auto result = parser.field<std::optional<int>>("value");
    EXPECT_TRUE(parser.ok());
    EXPECT_FALSE(result.has_value());
}

TEST(testConfig, testOptionalFieldNull) {
    const json j = {{"name", "test"}, {"value", nullptr}};
    Parser parser(j);
    const auto result = parser.field<std::optional<int>>("value");
    EXPECT_TRUE(parser.ok());
    EXPECT_FALSE(result.has_value());
}

TEST(testConfig, testIndirectFieldPresent) {
    const json j = {{"name", "test"}, {"value", 99}};
    Parser parser(j);
    const auto result = parser.field<x::mem::indirect<int>>("value");
    EXPECT_TRUE(parser.ok());
    ASSERT_TRUE(result != nullptr);
    EXPECT_EQ(*result, 99);
}

TEST(testConfig, testIndirectFieldMissing) {
    const json j = {{"name", "test"}};
    Parser parser(j);
    const auto result = parser.field<x::mem::indirect<int>>("value");
    EXPECT_TRUE(parser.ok());
    EXPECT_TRUE(result == nullptr);
}

TEST(testConfig, testToArrayWithToJson) {
    struct Item {
        std::string name;
        [[nodiscard]] json to_json() const { return {{"name", this->name}}; }
    };
    const std::vector<Item> items = {{"alpha"}, {"beta"}, {"gamma"}};
    const auto arr = to_array(items);
    ASSERT_EQ(arr.size(), 3);
    EXPECT_EQ(arr[0]["name"], "alpha");
    EXPECT_EQ(arr[1]["name"], "beta");
    EXPECT_EQ(arr[2]["name"], "gamma");
}

TEST(testConfig, testToArrayWithPrimitives) {
    const std::vector<int> items = {1, 2, 3};
    const auto arr = to_array(items);
    ASSERT_EQ(arr.size(), 3);
    EXPECT_EQ(arr[0], 1);
    EXPECT_EQ(arr[1], 2);
    EXPECT_EQ(arr[2], 3);
}

/// @brief it should convert std::monostate items to null.
TEST(testConfig, testToArrayWithMonostate) {
    const std::vector<std::monostate> items(2);
    EXPECT_EQ(to_array(items), json::parse("[null, null]"));
}

/// @brief it should call to_json() on a value that has one.
TEST(testConfig, testToJSONWithToJSON) {
    struct Item {
        std::string name;
        [[nodiscard]] json to_json() const { return {{"name", this->name}}; }
    };
    EXPECT_EQ(x::json::to_json(Item{"alpha"}), json({{"name", "alpha"}}));
}

/// @brief it should assign a value that has no to_json() directly.
TEST(testConfig, testToJSONWithPrimitive) {
    EXPECT_EQ(x::json::to_json(std::string("alpha")), json("alpha"));
    EXPECT_EQ(x::json::to_json(42), json(42));
}

/// @brief it should convert std::monostate to null.
TEST(testConfig, testToJSONWithMonostate) {
    EXPECT_TRUE(x::json::to_json(std::monostate{}).is_null());
}

/// @brief it should keep a JSON object as is.
TEST(testConfig, testToJSONWithObject) {
    const json::object_t obj = {{"a", 1}};
    EXPECT_EQ(x::json::to_json(obj), json({{"a", 1}}));
}

/// @brief it should return the default value when a field is null.
TEST(testConfig, testFieldWithDefaultReturnsDefaultOnNull) {
    const json j = {{"name", "test"}, {"args", nullptr}};
    Parser parser(j);
    const auto name = parser.field<std::string>("name");
    const auto args = parser.field<json::object_t>("args", json::object_t{});
    EXPECT_TRUE(parser.ok());
    EXPECT_EQ(name, "test");
    EXPECT_TRUE(args.empty());
}

TEST(testConfig, testMonostate) {
    const json j = {{"data", "ignored"}};
    Parser parser(j);
    const auto result = parser.field<std::monostate>("data");
    EXPECT_TRUE(parser.ok());
    (void) result;
}

namespace {
struct DefaultedFields {
    std::string name;
    int count = 0;

    static DefaultedFields parse(Parser parser) {
        return DefaultedFields{
            .name = parser.field<std::string>("name", ""),
            .count = parser.field<int>("count", 0),
        };
    }
};

struct ScalarWrapper {
    std::int64_t value = 0;

    static ScalarWrapper parse(Parser parser) {
        return ScalarWrapper{.value = parser.field<std::int64_t>()};
    }
};

struct ArrayWrapper {
    std::vector<int> values;

    static ArrayWrapper parse(Parser parser) {
        return ArrayWrapper{.values = parser.field<std::vector<int>>()};
    }
};
}

/// @brief it should bind one error when a keyed parse receives a scalar.
TEST(testConfig, testStaticParseRejectsScalar) {
    for (const json &bad: {json(false), json("bad"), json(1)}) {
        Parser parser(json{{"child", bad}});
        parser.field<DefaultedFields>("child");
        ASSERT_EQ(parser.errors->size(), 1);
        EXPECT_EQ(parser.errors->at(0)["message"], "expected an object");
    }
}

/// @brief it should bind a child's own error to the child's path, with no separator.
TEST(testConfig, testStaticParseErrorPath) {
    Parser parser(json{{"outer", {{"scalar", "bad"}, {"object", 1}}}});
    auto outer = parser.child("outer");
    outer.field<ScalarWrapper>("scalar");
    outer.field<DefaultedFields>("object");
    ASSERT_EQ(parser.errors->size(), 2);
    EXPECT_EQ(parser.errors->at(0)["path"], "outer.scalar");
    EXPECT_EQ(parser.errors->at(1)["path"], "outer.object");
}

/// @brief it should bind one error when a keyed parse receives an array.
TEST(testConfig, testStaticParseRejectsArray) {
    Parser parser(json{{"child", json::array()}});
    parser.field<DefaultedFields>("child");
    ASSERT_EQ(parser.errors->size(), 1);
    EXPECT_EQ(parser.errors->at(0)["message"], "expected an object");
}

/// @brief it should fall back to defaults when a keyed parse receives an empty object.
TEST(testConfig, testStaticParseAcceptsEmptyObject) {
    Parser parser(json{{"child", json::object()}});
    const auto child = parser.field<DefaultedFields>("child");
    EXPECT_TRUE(parser.ok());
    EXPECT_EQ(child.count, 0);
}

/// @brief it should keep parsing a root scalar through a static parse.
TEST(testConfig, testStaticParseAcceptsRootScalar) {
    Parser parser(json{{"child", 12}});
    EXPECT_EQ(parser.field<ScalarWrapper>("child").value, 12);
    EXPECT_TRUE(parser.ok());
}

/// @brief it should keep parsing a root array through a static parse.
TEST(testConfig, testStaticParseAcceptsRootArray) {
    Parser parser(json{{"child", json::array({1, 2})}});
    EXPECT_EQ(parser.field<ArrayWrapper>("child").values.size(), 2);
    EXPECT_TRUE(parser.ok());
}

/// @brief it should treat a null value as missing in a keyed parse.
TEST(testConfig, testNullParserReadsFieldsAsMissing) {
    Parser parser(json(nullptr));
    EXPECT_EQ(parser.field<int>("count", 3), 3);
    EXPECT_TRUE(parser.ok());
}

namespace {
const std::vector<std::uint8_t> BYTES = {0xFB, 0xFF, 0x00, 0x61, 0x73, 0x6D, 0xFF};
}

/// @brief it should parse bytes from standard, padded base64.
TEST(testBytes, testParse) {
    Parser parser(json{{"data", "+/8AYXNt/w=="}});
    EXPECT_EQ(parser.field<std::vector<std::uint8_t>>("data"), BYTES);
    EXPECT_TRUE(parser.ok());
}

/// @brief it should write bytes as standard, padded base64.
TEST(testBytes, testToJSON) {
    EXPECT_EQ(to_json(BYTES), "+/8AYXNt/w==");
}

/// @brief it should reject bytes that are not canonical, padded base64 text in the
/// standard alphabet.
TEST(testBytes, testRejectInvalid) {
    const auto reject = [](const json &data, const std::string &message) {
        Parser parser(json{{"data", data}});
        parser.field<std::vector<std::uint8_t>>("data");
        ASSERT_EQ(parser.errors->size(), 1);
        EXPECT_EQ(parser.errors->at(0)["message"], message);
    };
    reject("+/8AYXNt/w", "expected padded, canonical base64");
    reject("+/8AYXNt/x==", "expected padded, canonical base64");
    reject("-_8AYXNt_w==", "expected padded, canonical base64");
    reject(json::array({251, 255}), "expected a base64 string");
}

/// @brief it should count each UTF-8 code point once.
TEST(CodePoints, CountEachCodePointOnce) {
    EXPECT_EQ(code_points(""), 0u);
    EXPECT_EQ(code_points("abc"), 3u);
    EXPECT_EQ(code_points("h\xc3\xa9llo"), 5u);
    EXPECT_EQ(code_points("\xe6\x97\xa5\xe6\x9c\xac"), 2u);
    EXPECT_EQ(code_points("\xf0\x9f\x98\x80"), 1u);
}
/// @brief it should bind an error to each item whose key an earlier item holds.
TEST(CheckUnique, BindEachRepeatedKey) {
    const Parser parser(json::object());
    const std::vector<std::pair<int, int>> items{{1, 0}, {2, 0}, {1, 0}, {1, 0}};
    check_unique(parser, "reads", "channel", items, [](const auto &item) {
        return item.first;
    });
    ASSERT_EQ(parser.errors->size(), 2);
    EXPECT_EQ((*parser.errors)[0]["path"], "reads.2.channel");
    EXPECT_EQ((*parser.errors)[1]["path"], "reads.3.channel");
    EXPECT_EQ((*parser.errors)[0]["message"], "must be unique");
}

/// @brief it should bind an error to each item that does not increase.
TEST(CheckIncreasing, BindEachItemThatDoesNotIncrease) {
    const Parser parser(json::object());
    const std::vector<int> items{1, 3, 3, 2, 5};
    check_increasing(parser, "points", "", items, [](const int item) { return item; });
    ASSERT_EQ(parser.errors->size(), 2);
    EXPECT_EQ((*parser.errors)[0]["path"], "points.2");
    EXPECT_EQ((*parser.errors)[1]["path"], "points.3");
    EXPECT_EQ(
        (*parser.errors)[0]["message"],
        "must be greater than the item before it"
    );
}
/// @brief it should bind an error to the compared field of each item that does not
/// increase.
TEST(CheckIncreasing, BindTheComparedField) {
    const Parser parser(json::object());
    const std::vector<std::pair<int, int>> items{{1, 0}, {1, 0}, {2, 0}};
    check_increasing(parser, "steps", "at", items, [](const auto &item) {
        return item.first;
    });
    ASSERT_EQ(parser.errors->size(), 1);
    EXPECT_EQ((*parser.errors)[0]["path"], "steps.1.at");
}

/// @brief returns true for an item that is not disabled.
const auto enabled = [](const bool disabled) { return !disabled; };

/// @brief checks the samples per read of the items that are not disabled, against a
/// limit of 100, with the message "bad" bound to sample_rate.
void check_enabled(
    const Parser &parser,
    const double sample_rate,
    const double stream_rate,
    const std::vector<bool> &disabled
) {
    check_samples_per_read(
        parser,
        "sample_rate",
        sample_rate,
        stream_rate,
        disabled,
        enabled,
        100,
        "bad"
    );
}

/// @brief it should accept a read that holds the limit.
TEST(CheckSamplesPerRead, AcceptReadAtLimit) {
    const Parser parser(json::object());
    const std::vector<bool> disabled{false, true, false};
    check_enabled(parser, 100, 2, disabled);
    EXPECT_TRUE(parser.ok());
}

/// @brief it should bind an error to the path of a read over the limit.
TEST(CheckSamplesPerRead, BindReadOverLimit) {
    const Parser parser(json::object());
    const std::vector<bool> disabled{false, true, false};
    check_enabled(parser, 102, 2, disabled);
    ASSERT_EQ(parser.errors->size(), 1);
    EXPECT_EQ((*parser.errors)[0]["path"], "sample_rate");
    EXPECT_EQ((*parser.errors)[0]["message"], "bad");
}

/// @brief it should floor the samples of each item and count one item when none does.
TEST(CheckSamplesPerRead, FloorSamplesAndCountOneItem) {
    const Parser parser(json::object());
    const std::vector<bool> disabled{false, true, false};
    check_enabled(parser, 101.9, 2, disabled);
    const std::vector<bool> none{true, true};
    check_enabled(parser, 200, 2, none);
    EXPECT_TRUE(parser.ok());
    check_enabled(parser, 202, 2, none);
    EXPECT_FALSE(parser.ok());
}

/// @brief it should bind nothing while the stream rate is not positive.
TEST(CheckSamplesPerRead, SkipStreamRateNotPositive) {
    const Parser parser(json::object());
    const std::vector<bool> disabled{false};
    check_enabled(parser, 1e12, 0, disabled);
    EXPECT_TRUE(parser.ok());
}

/// @brief returns "bad" for an item below one.
const auto below_one = [](const int item) -> const char * {
    return item < 1 ? "bad" : nullptr;
};

/// @brief it should bind an error to each invalid item of a list.
TEST(CheckItems, BindEachInvalidItem) {
    const Parser parser(json::object());
    const std::vector<int> items{1, 0, 2, 0};
    check_items(parser, "ports", items, below_one);
    ASSERT_EQ(parser.errors->size(), 2);
    EXPECT_EQ((*parser.errors)[0]["path"], "ports.1");
    EXPECT_EQ((*parser.errors)[1]["path"], "ports.3");
    EXPECT_EQ((*parser.errors)[0]["message"], "bad");
}

/// @brief it should skip an item that already holds an error.
TEST(CheckItems, SkipItemWithError) {
    const Parser parser(json::object());
    parser.field_err("ports.0", "expected a number");
    const std::array<int, 2> items{0, 0};
    check_items(parser, "ports", items, below_one);
    ASSERT_EQ(parser.errors->size(), 2);
    EXPECT_EQ((*parser.errors)[0]["message"], "expected a number");
    EXPECT_EQ((*parser.errors)[1]["path"], "ports.1");
}

/// @brief it should bind an error to each invalid value of a map at its key.
TEST(CheckItems, BindEachInvalidMapValue) {
    const Parser parser(json::object());
    const std::unordered_map<std::string, int> named{{"a", 0}};
    check_items(parser, "named", named, below_one);
    const std::unordered_map<int, int> numbered{{7, 0}};
    check_items(parser, "numbered", numbered, below_one);
    ASSERT_EQ(parser.errors->size(), 2);
    EXPECT_EQ((*parser.errors)[0]["path"], "named.a");
    EXPECT_EQ((*parser.errors)[1]["path"], "numbered.7");
}

/// @brief it should skip a map when one of its values failed to parse.
TEST(CheckItems, SkipMapWithParseError) {
    const Parser parser(json::object());
    parser.field_err("numbered.07", "expected a number");
    const std::unordered_map<int, int> numbered{{7, 0}, {8, 0}};
    check_items(parser, "numbered", numbered, below_one);
    ASSERT_EQ(parser.errors->size(), 1);
}

/// @brief it should bind each map value the error of the rule it breaks.
TEST(CheckItems, BindEachMapValueItsError) {
    const Parser parser(json::object());
    const std::unordered_map<std::string, int> named{{"a", 0}, {"b", 200}};
    check_items(parser, "named", named, [](const int item) -> const char * {
        if (item < 1) return "low";
        if (item > 100) return "high";
        return nullptr;
    });
    ASSERT_EQ(parser.errors->size(), 2);
    for (const auto &err: *parser.errors)
        EXPECT_EQ(err["message"], err["path"] == "named.a" ? "low" : "high");
}

/// @brief it should write JSON as text with every string exact.
TEST(Encode, WritesText) {
    const auto text = ASSERT_NIL_P(encode(json{{"name", "caf\xC3\xA9"}}));
    ASSERT_EQ(text, "{\"name\":\"caf\xC3\xA9\"}");
}

/// @brief it should return VALIDATION for a string that is not valid UTF-8.
TEST(Encode, RefusesInvalidUTF8) {
    ASSERT_OCCURRED_AS_P(encode(json("\xFF")), errors::VALIDATION);
}

/// @returns JSON text of depth arrays inside one another.
std::string nested_arrays(const std::size_t depth) {
    return std::string(depth, '[') + std::string(depth, ']');
}

/// @brief it should parse a value nested as deep as the limit.
TEST(ParseShallow, AcceptsMaxNesting) {
    const auto text = nested_arrays(MAX_NESTING);
    EXPECT_EQ(ASSERT_NIL_P(parse_shallow(text)).dump(), text);
}

/// @brief it should count the nesting depth, not the containers.
TEST(ParseShallow, AcceptsManySiblings) {
    json expected = json::array();
    for (std::size_t i = 0; i < 2 * MAX_NESTING; i++)
        expected.push_back({{"a", json::array({i})}});
    EXPECT_EQ(ASSERT_NIL_P(parse_shallow(expected.dump())), expected);
}

/// @brief it should not count brackets inside a string, also after an escaped quote.
TEST(ParseShallow, IgnoresBracketsInStrings) {
    const json expected = {"\"" + std::string(MAX_NESTING + 1, '['), "\\"};
    EXPECT_EQ(ASSERT_NIL_P(parse_shallow(expected.dump())), expected);
}

/// @brief it should reject arrays and objects nested deeper than the limit.
TEST(ParseShallow, RejectsPastMaxNesting) {
    std::string objects = "1";
    for (std::size_t i = 0; i <= MAX_NESTING; i++)
        objects = R"({"a":)" + objects + "}";
    for (const auto &text: {nested_arrays(MAX_NESTING + 1), objects}) {
        const auto [value, err] = parse_shallow(text);
        ASSERT_OCCURRED_AS(err, errors::VALIDATION);
        EXPECT_EQ(err.data(), "nests deeper than 256 levels");
        EXPECT_TRUE(value.is_null());
    }
}

/// @brief it should reject text that is not JSON without quoting it.
TEST(ParseShallow, RejectsInvalidJSON) {
    const auto err = parse_shallow(R"({"token": "hunter2)").second;
    ASSERT_OCCURRED_AS(err, errors::VALIDATION);
    EXPECT_FALSE(err.data().contains("hunter2"));
}
}
