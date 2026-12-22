// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <optional>
#include <string>
#include <vector>

#include "gtest/gtest.h"

#include "client/cpp/icd/types.gen.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/errors/errors.h"
#include "driver/http/types/types.h"

using namespace driver::http;

namespace {
/// @returns a parameter named name in location, with def as its default.
synnax::icd::HTTPParameter parameter(
    const std::string &name,
    const std::string &location,
    const std::optional<std::string> &def = std::nullopt
) {
    synnax::icd::HTTPParameter p;
    p.key = x::uuid::create();
    p.name = name;
    p.location = location;
    p.default_ = def;
    return p;
}

/// @returns a message named Status that sends method to path with parameters, and
/// payload as its body.
synnax::icd::Message message(
    const std::string &method,
    const std::string &path,
    std::vector<synnax::icd::HTTPParameter> parameters = {},
    synnax::icd::Payload payload = synnax::icd::JSONPayload{}
) {
    synnax::icd::Message m;
    m.key = x::uuid::create();
    m.name = "Status";
    m.payload = std::move(payload);
    m.http = synnax::icd::HTTPRequest{
        .method = method,
        .path = path,
        .parameters = std::move(parameters),
    };
    return m;
}

/// @returns a binding that gives field the string value.
synnax::icd::WriteBinding
text(const synnax::icd::FieldKey &field, const std::string &value) {
    synnax::icd::ValueWriteBinding b;
    b.field = field;
    b.value = synnax::icd::StringWriteValue{.value = value};
    return b;
}

/// @returns the error of the request of msg with bindings.
x::errors::Error refusal(
    const synnax::icd::Message &msg,
    const std::vector<synnax::icd::WriteBinding> &b = {}
) {
    const auto err = request_config(msg, b).second;
    EXPECT_TRUE(err.matches(driver::errors::CONFIGURATION_ERROR)) << err;
    return err;
}
}

/// @brief it should parse each method that the Driver sends.
TEST(ParseMethodTest, ParsesEachMethod) {
    for (const auto m: {
             Method::GET,
             Method::HEAD,
             Method::POST,
             Method::PUT,
             Method::DEL,
             Method::PATCH,
             Method::OPTIONS,
             Method::QUERY_METHOD,
         })
        EXPECT_EQ(ASSERT_NIL_P(parse_method(to_string(m))), m);
}

/// @brief it should refuse TRACE, CONNECT, and unknown methods as validation errors.
TEST(ParseMethodTest, RejectsUnknownMethods) {
    for (const auto *m: {"TRACE", "CONNECT", "INVALID", ""})
        ASSERT_OCCURRED_AS_P(parse_method(m), x::errors::VALIDATION);
}

TEST(ToStringTest, GET) {
    EXPECT_STREQ(to_string(Method::GET), "GET");
}

TEST(ToStringTest, HEAD) {
    EXPECT_STREQ(to_string(Method::HEAD), "HEAD");
}

TEST(ToStringTest, POST) {
    EXPECT_STREQ(to_string(Method::POST), "POST");
}

TEST(ToStringTest, PUT) {
    EXPECT_STREQ(to_string(Method::PUT), "PUT");
}

TEST(ToStringTest, DEL) {
    EXPECT_STREQ(to_string(Method::DEL), "DELETE");
}

TEST(ToStringTest, PATCH) {
    EXPECT_STREQ(to_string(Method::PATCH), "PATCH");
}

TEST(ToStringTest, OPTIONS) {
    EXPECT_STREQ(to_string(Method::OPTIONS), "OPTIONS");
}

/// @brief it should return QUERY for QUERY_METHOD.
TEST(ToStringTest, QUERY) {
    EXPECT_STREQ(to_string(Method::QUERY_METHOD), "QUERY");
}

TEST(ToStringTest, InvalidMethodThrows) {
    EXPECT_THROW(to_string(static_cast<Method>(999)), std::invalid_argument);
}

TEST(HasRequestBodyTest, POST) {
    EXPECT_TRUE(has_request_body(Method::POST));
}

TEST(HasRequestBodyTest, PUT) {
    EXPECT_TRUE(has_request_body(Method::PUT));
}

TEST(HasRequestBodyTest, PATCH) {
    EXPECT_TRUE(has_request_body(Method::PATCH));
}

TEST(HasRequestBodyTest, OPTIONS) {
    EXPECT_TRUE(has_request_body(Method::OPTIONS));
}

TEST(HasRequestBodyTest, GET) {
    EXPECT_FALSE(has_request_body(Method::GET));
}

TEST(HasRequestBodyTest, HEAD) {
    EXPECT_FALSE(has_request_body(Method::HEAD));
}

TEST(HasRequestBodyTest, DEL) {
    EXPECT_FALSE(has_request_body(Method::DEL));
}

/// @brief it should send a body with QUERY.
TEST(HasRequestBodyTest, QUERY) {
    EXPECT_TRUE(has_request_body(Method::QUERY_METHOD));
}

/// @brief it should name an endpoint by its method and path.
TEST(EndpointNameTest, Path) {
    EXPECT_EQ(endpoint_name("GET", "/a"), "endpoint GET /a");
}

/// @brief it should name an endpoint with an empty path as a new endpoint.
TEST(EndpointNameTest, EmptyPath) {
    EXPECT_EQ(endpoint_name("GET", ""), "new GET endpoint");
}

TEST(HasResponseBodyTest, GET) {
    EXPECT_TRUE(has_response_body(Method::GET));
}

TEST(HasResponseBodyTest, POST) {
    EXPECT_TRUE(has_response_body(Method::POST));
}

TEST(HasResponseBodyTest, PUT) {
    EXPECT_TRUE(has_response_body(Method::PUT));
}

TEST(HasResponseBodyTest, DEL) {
    EXPECT_TRUE(has_response_body(Method::DEL));
}

TEST(HasResponseBodyTest, PATCH) {
    EXPECT_TRUE(has_response_body(Method::PATCH));
}

TEST(HasResponseBodyTest, OPTIONS) {
    EXPECT_TRUE(has_response_body(Method::OPTIONS));
}

/// @brief it should read a response body for QUERY.
TEST(HasResponseBodyTest, QUERY) {
    EXPECT_TRUE(has_response_body(Method::QUERY_METHOD));
}

TEST(HasResponseBodyTest, HEAD) {
    EXPECT_FALSE(has_response_body(Method::HEAD));
}

/// @brief it should escape line breaks in a short body and keep the rest.
TEST(BodyExcerptTest, EscapesLineBreaks) {
    const Response resp{.status_code = 500, .body = "a\nb\r\nc"};
    EXPECT_EQ(resp.body_excerpt(), "a\\nb\\r\\nc");
}

/// @brief it should cut a long body at the size limit and end it in "...".
TEST(BodyExcerptTest, CutsLongBody) {
    const Response resp{.status_code = 500, .body = std::string(600, 'a')};
    EXPECT_EQ(resp.body_excerpt(), std::string(MAX_BODY_EXCERPT_SIZE, 'a') + "...");
}

/// @brief it should cut before a multi-byte character that crosses the size limit.
TEST(BodyExcerptTest, CutsAtCharacterBoundary) {
    const Response resp{
        .status_code = 500,
        .body = std::string(MAX_BODY_EXCERPT_SIZE - 1, 'a') + "\xC3\xA9" + "tail",
    };
    EXPECT_EQ(resp.body_excerpt(), std::string(MAX_BODY_EXCERPT_SIZE - 1, 'a') + "...");
}

/// @brief it should take the method, the path, and the idempotent flag of the request
/// of the message.
TEST(RequestConfigTest, TakesMethodPathAndIdempotent) {
    auto msg = message("PUT", "/api/control");
    msg.http.value().idempotent = true;
    const auto req = ASSERT_NIL_P(request_config(msg, {}));
    EXPECT_EQ(req.config.method, Method::PUT);
    EXPECT_EQ(req.config.path, "/api/control");
    EXPECT_TRUE(req.config.idempotent);
    EXPECT_TRUE(req.config.headers.empty());
    EXPECT_TRUE(req.config.query_params.empty());
}

/// @brief it should put each parameter where its location says, with the value of its
/// binding.
TEST(RequestConfigTest, FillsEachLocation) {
    const auto key = parameter("X-Key", synnax::icd::HTTP_PARAMETER_LOCATION_HEADER);
    const auto limit = parameter("limit", synnax::icd::HTTP_PARAMETER_LOCATION_QUERY);
    const auto id = parameter("id", synnax::icd::HTTP_PARAMETER_LOCATION_PATH);
    const auto req = ASSERT_NIL_P(request_config(
        message("GET", "/devices/{id}/status", {key, limit, id}),
        {text(key.key, "k"), text(limit.key, "10"), text(id.key, "pump")}
    ));
    EXPECT_EQ(req.config.path, "/devices/pump/status");
    EXPECT_EQ(req.config.headers, (std::map<std::string, std::string>{{"X-Key", "k"}}));
    EXPECT_EQ(
        req.config.query_params,
        (std::map<std::string, std::string>{{"limit", "10"}})
    );
    EXPECT_TRUE(req.payload.empty());
}

/// @brief it should send the default of a parameter with no binding, and the value of
/// a binding over the default.
TEST(RequestConfigTest, BindingWinsOverDefault) {
    const auto unit = parameter(
        "unit",
        synnax::icd::HTTP_PARAMETER_LOCATION_QUERY,
        "c"
    );
    const auto page = parameter(
        "page",
        synnax::icd::HTTP_PARAMETER_LOCATION_QUERY,
        "1"
    );
    const auto req = ASSERT_NIL_P(
        request_config(message("GET", "/a", {unit, page}), {text(page.key, "2")})
    );
    EXPECT_EQ(
        req.config.query_params,
        (std::map<std::string, std::string>{{"page", "2"}, {"unit", "c"}})
    );
}

/// @brief it should replace each {name} of a path parameter with its value as one
/// segment, so a '/' or a '%' in the value does not change the path.
TEST(RequestConfigTest, EncodesPathValueAsOneSegment) {
    const auto id = parameter("id", synnax::icd::HTTP_PARAMETER_LOCATION_PATH);
    const auto msg = message("GET", "/a/{id}/b/{id}", {id});
    const auto req = ASSERT_NIL_P(request_config(msg, {text(id.key, "x/y 100%")}));
    EXPECT_EQ(req.config.path, "/a/x%2Fy%20100%25/b/x%2Fy%20100%25");
}

/// @brief it should keep a {name} that names no path parameter as it is, for the URL
/// builder to encode.
TEST(RequestConfigTest, KeepsBracesOfNoParameter) {
    const auto q = parameter("other", synnax::icd::HTTP_PARAMETER_LOCATION_QUERY, "1");
    const auto req = ASSERT_NIL_P(
        request_config(message("GET", "/a/{other}/{", {q}), {})
    );
    EXPECT_EQ(req.config.path, "/a/{other}/{");
}

/// @brief it should keep a query that the path holds, for the URL builder to send.
TEST(RequestConfigTest, KeepsQueryOfPath) {
    const auto id = parameter("id", synnax::icd::HTTP_PARAMETER_LOCATION_PATH, "7");
    const auto req = ASSERT_NIL_P(
        request_config(message("GET", "/a/{id}?verbose=true#top", {id}), {})
    );
    EXPECT_EQ(req.config.path, "/a/7?verbose=true#top");
}

/// @brief it should keep headers whose names differ only in letter case apart.
TEST(RequestConfigTest, KeepsHeadersOfOtherCase) {
    const auto upper = parameter(
        "X-A",
        synnax::icd::HTTP_PARAMETER_LOCATION_HEADER,
        "1"
    );
    const auto lower = parameter(
        "x-a",
        synnax::icd::HTTP_PARAMETER_LOCATION_HEADER,
        "2"
    );
    const auto req = ASSERT_NIL_P(
        request_config(message("GET", "/", {upper, lower}), {})
    );
    EXPECT_EQ(
        req.config.headers,
        (std::map<std::string, std::string>{{"X-A", "1"}, {"x-a", "2"}})
    );
}

/// @brief it should send an empty query value.
TEST(RequestConfigTest, SendsEmptyQueryValue) {
    const auto flag = parameter("flag", synnax::icd::HTTP_PARAMETER_LOCATION_QUERY, "");
    const auto req = ASSERT_NIL_P(request_config(message("GET", "/", {flag}), {}));
    EXPECT_EQ(
        req.config.query_params,
        (std::map<std::string, std::string>{{"flag", ""}})
    );
}

/// @brief it should give the payload each binding that fills no parameter, in order.
TEST(RequestConfigTest, KeepsBindingsOfPayload) {
    const auto id = parameter("id", synnax::icd::HTTP_PARAMETER_LOCATION_PATH);
    const auto first = x::uuid::create();
    const auto second = x::uuid::create();
    synnax::icd::ChannelWriteBinding ch;
    ch.field = second;
    ch.channel = 5;
    const auto req = ASSERT_NIL_P(request_config(
        message("POST", "/{id}", {id}),
        {text(first, "a"), text(id.key, "b"), ch}
    ));
    ASSERT_EQ(req.payload.size(), 2);
    EXPECT_EQ(synnax::icd::base(req.payload[0]).field, first);
    EXPECT_EQ(std::get<synnax::icd::ChannelWriteBinding>(req.payload[1]).channel, 5);
}

/// @brief it should give a method that sends a body the content type of the format of
/// the message, and a method that sends none no content type.
TEST(RequestConfigTest, SetsContentTypeOfFormat) {
    const auto type = [](const std::string &method, synnax::icd::Payload payload) {
        return ASSERT_NIL_P(
                   request_config(message(method, "/", {}, std::move(payload)), {})
        )
            .config.request_content_type;
    };
    EXPECT_EQ(type("POST", synnax::icd::JSONPayload{}), "application/json");
    EXPECT_EQ(type("PUT", synnax::icd::TextPayload{}), "text/plain");
    EXPECT_EQ(type("PATCH", synnax::icd::BinaryPayload{}), "application/octet-stream");
    for (const auto *method: {"GET", "HEAD", "DELETE"})
        EXPECT_EQ(type(method, synnax::icd::JSONPayload{}), "") << method;
}

/// @brief it should name each endpoint that sends one request by the path that the
/// value of its path parameter fills, encoded as it is sent.
TEST(RequestConfigTest, NamesEndpointByFilledPath) {
    const auto unit = parameter("unit", synnax::icd::HTTP_PARAMETER_LOCATION_PATH);
    const auto msg = message("GET", "/units/{unit}/readings", {unit});
    for (const auto &[value, name]:
         {std::pair{"3", "endpoint GET /units/3/readings"},
          std::pair{"7", "endpoint GET /units/7/readings"},
          std::pair{"a/b", "endpoint GET /units/a%2Fb/readings"}}) {
        const auto req = ASSERT_NIL_P(request_config(msg, {text(unit.key, value)}));
        EXPECT_EQ(req.config.name(), name);
    }
    const auto post = ASSERT_NIL_P(request_config(message("POST", ""), {}));
    EXPECT_EQ(post.config.name(), "new POST endpoint");
}

/// @brief it should name the endpoint of a refusal by the path that its path parameter
/// fills, so that two endpoints of one request get two names.
TEST(RequestConfigTest, RefusalNamesFilledPath) {
    const auto unit = parameter("unit", synnax::icd::HTTP_PARAMETER_LOCATION_PATH);
    const auto token = parameter(
        "X-Token",
        synnax::icd::HTTP_PARAMETER_LOCATION_HEADER
    );
    const auto msg = message("GET", "/units/{unit}/readings", {unit, token});
    for (const std::string value: {"3", "7"})
        EXPECT_EQ(
            refusal(msg, {text(unit.key, value), text(token.key, "")}).data(),
            "endpoint GET /units/" + value +
                "/readings: header parameter X-Token has no value"
        );
}

/// @brief it should name an endpoint by the default of its path parameter when no
/// binding gives it a value.
TEST(RequestConfigTest, RefusalNamesPathOfDefault) {
    const auto unit = parameter("unit", synnax::icd::HTTP_PARAMETER_LOCATION_PATH, "5");
    const auto token = parameter(
        "X-Token",
        synnax::icd::HTTP_PARAMETER_LOCATION_HEADER
    );
    EXPECT_EQ(
        refusal(
            message("GET", "/units/{unit}/readings", {unit, token}),
            {text(token.key, "")}
        )
            .data(),
        "endpoint GET /units/5/readings: header parameter X-Token has no value"
    );
}

/// @brief it should refuse a message with no HTTP request, and name the message.
TEST(RequestConfigTest, RefusesMessageWithNoRequest) {
    auto msg = message("GET", "/a");
    msg.http.reset();
    EXPECT_EQ(refusal(msg).data(), "message Status: it has no HTTP request");
}

/// @brief it should refuse a method that the Driver does not send.
TEST(RequestConfigTest, RefusesUnknownMethod) {
    EXPECT_EQ(
        refusal(message("TRACE", "/a")).data(),
        "endpoint TRACE /a: unknown HTTP method 'TRACE'"
    );
}

/// @brief it should refuse a parameter with no name.
TEST(RequestConfigTest, RefusesParameterWithNoName) {
    const auto p = parameter("", synnax::icd::HTTP_PARAMETER_LOCATION_QUERY, "1");
    EXPECT_EQ(
        refusal(message("GET", "/a", {p})).data(),
        "endpoint GET /a: a query parameter has no name"
    );
}

/// @brief it should refuse two parameters of one location with the same name.
TEST(RequestConfigTest, RefusesDuplicateNameInLocation) {
    for (const auto *location:
         {synnax::icd::HTTP_PARAMETER_LOCATION_HEADER,
          synnax::icd::HTTP_PARAMETER_LOCATION_QUERY,
          synnax::icd::HTTP_PARAMETER_LOCATION_PATH}) {
        const auto a = parameter("p", location, "1");
        const auto b = parameter("p", location, "2");
        // Where two path parameters share a name, the last fills the path, as the
        // Core and the Console fill it.
        const std::string path = std::string(location) ==
                                         synnax::icd::HTTP_PARAMETER_LOCATION_PATH
                                   ? "/2"
                                   : "/{p}";
        EXPECT_EQ(
            refusal(message("GET", "/{p}", {a, b})).data(),
            "endpoint GET " + path + ": two " + std::string(location) +
                " parameters are named p"
        );
    }
}

/// @brief it should take the same name in two locations.
TEST(RequestConfigTest, AllowsSameNameInTwoLocations) {
    const auto header = parameter(
        "p",
        synnax::icd::HTTP_PARAMETER_LOCATION_HEADER,
        "1"
    );
    const auto query = parameter("p", synnax::icd::HTTP_PARAMETER_LOCATION_QUERY, "2");
    const auto path = parameter("p", synnax::icd::HTTP_PARAMETER_LOCATION_PATH, "3");
    const auto req = ASSERT_NIL_P(
        request_config(message("GET", "/{p}", {header, query, path}), {})
    );
    EXPECT_EQ(req.config.path, "/3");
    EXPECT_EQ(req.config.headers.at("p"), "1");
    EXPECT_EQ(req.config.query_params.at("p"), "2");
}

/// @brief it should refuse an empty header or path value.
TEST(RequestConfigTest, RefusesEmptyHeaderOrPathValue) {
    const auto header = parameter("X-A", synnax::icd::HTTP_PARAMETER_LOCATION_HEADER);
    EXPECT_EQ(
        refusal(message("GET", "/a", {header}), {text(header.key, "")}).data(),
        "endpoint GET /a: header parameter X-A has no value"
    );
    const auto path = parameter("id", synnax::icd::HTTP_PARAMETER_LOCATION_PATH, "");
    EXPECT_EQ(
        refusal(message("GET", "/{id}", {path})).data(),
        "endpoint GET /: path parameter id has no value"
    );
}

/// @brief it should refuse a path parameter with no binding and no default.
TEST(RequestConfigTest, RefusesOpenPathParameter) {
    const auto p = parameter("id", synnax::icd::HTTP_PARAMETER_LOCATION_PATH);
    EXPECT_EQ(
        refusal(message("GET", "/{id}", {p})).data(),
        "endpoint GET /{id}: parameter id needs a value"
    );
}

/// @brief it should leave out a header or a query parameter with no binding and no
/// default, and send the parameters that have one.
TEST(RequestConfigTest, LeavesOutOpenHeaderAndQueryParameter) {
    const auto token = parameter(
        "X-Token",
        synnax::icd::HTTP_PARAMETER_LOCATION_HEADER
    );
    const auto scale = parameter("scale", synnax::icd::HTTP_PARAMETER_LOCATION_QUERY);
    const auto unit = parameter("unit", synnax::icd::HTTP_PARAMETER_LOCATION_QUERY);
    const auto req = ASSERT_NIL_P(request_config(
        message("GET", "/a", {token, scale, unit}),
        {text(unit.key, "c")}
    ));
    EXPECT_TRUE(req.config.headers.empty());
    EXPECT_EQ(
        req.config.query_params,
        (std::map<std::string, std::string>{{"unit", "c"}})
    );
}

/// @brief it should refuse two parameters of one name and location when neither has a
/// value.
TEST(RequestConfigTest, RefusesDuplicateNameOfOpenParameters) {
    const auto a = parameter("X-A", synnax::icd::HTTP_PARAMETER_LOCATION_HEADER);
    const auto b = parameter("X-A", synnax::icd::HTTP_PARAMETER_LOCATION_HEADER);
    EXPECT_EQ(
        refusal(message("GET", "/a", {a, b})).data(),
        "endpoint GET /a: two header parameters are named X-A"
    );
}

/// @brief it should refuse a binding that puts a parameter on a channel.
TEST(RequestConfigTest, RefusesChannelOnParameter) {
    const auto p = parameter("id", synnax::icd::HTTP_PARAMETER_LOCATION_PATH, "1");
    synnax::icd::ChannelWriteBinding b;
    b.field = p.key;
    b.channel = 5;
    EXPECT_EQ(
        refusal(message("GET", "/{id}", {p}), {b}).data(),
        "endpoint GET /1: parameter id takes a value, not a channel"
    );
}

/// @brief it should refuse a value of a parameter that is not a string.
TEST(RequestConfigTest, RefusesValueThatIsNotString) {
    const auto p = parameter("limit", synnax::icd::HTTP_PARAMETER_LOCATION_QUERY);
    synnax::icd::ValueWriteBinding b;
    b.field = p.key;
    b.value = synnax::icd::FloatWriteValue{.value = 10};
    EXPECT_EQ(
        refusal(message("GET", "/a", {p}), {b}).data(),
        "endpoint GET /a: parameter limit takes a string value"
    );
}

/// @brief it should refuse two bindings of one parameter.
TEST(RequestConfigTest, RefusesTwoValuesOfParameter) {
    const auto p = parameter("limit", synnax::icd::HTTP_PARAMETER_LOCATION_QUERY);
    EXPECT_EQ(
        refusal(message("GET", "/a", {p}), {text(p.key, "1"), text(p.key, "2")}).data(),
        "endpoint GET /a: parameter limit has two values"
    );
}

/// @brief it should refuse a parameter of an unknown location.
TEST(RequestConfigTest, RefusesUnknownLocation) {
    const auto p = parameter("c", "cookie", "1");
    EXPECT_EQ(
        refusal(message("GET", "/a", {p})).data(),
        "endpoint GET /a: parameter c has an unknown location cookie"
    );
}
