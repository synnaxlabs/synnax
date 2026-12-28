// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <fstream>
#include <map>
#include <optional>
#include <string>
#include <vector>

#include "gtest/gtest.h"
#include "nlohmann/json.hpp"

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

/// @brief it should fill each request of the vectors that the Core, the Console, and
/// the Python client also fill.
TEST(RequestConfigTest, FillsSharedVectors) {
    std::ifstream file("core/testdata/httprequest/vectors.json");
    ASSERT_TRUE(file.good());
    const auto vectors = nlohmann::json::parse(file);
    ASSERT_FALSE(vectors["cases"].empty());
    for (const auto &c: vectors["cases"]) {
        const auto name = c["name"].get<std::string>();
        std::vector<synnax::icd::HTTPParameter> parameters;
        std::vector<synnax::icd::WriteBinding> bindings;
        for (const auto &p: c["parameters"]) {
            std::optional<std::string> def;
            if (p.contains("default")) def = p["default"].get<std::string>();
            parameters.push_back(parameter(
                p["name"].get<std::string>(),
                p["location"].get<std::string>(),
                def
            ));
            if (p.contains("value"))
                bindings.push_back(
                    text(parameters.back().key, p["value"].get<std::string>())
                );
        }
        const auto req = ASSERT_NIL_P(request_config(
            message("GET", c["path"].get<std::string>(), parameters),
            bindings
        ));
        std::map<std::string, std::string> query;
        for (const auto &q: c["expected"]["query"])
            query.emplace(
                q["parameter"].get<std::string>(),
                q["value"].get<std::string>()
            );
        EXPECT_EQ(req.config.path, c["expected"]["path"].get<std::string>()) << name;
        EXPECT_EQ(req.config.query_params, query) << name;
    }
}

/// @brief it should not read a binding of a parameter that is not a string value, and
/// keep it out of the payload.
TEST(RequestConfigTest, SkipsParameterBindingThatIsNotString) {
    const auto limit = parameter(
        "limit",
        synnax::icd::HTTP_PARAMETER_LOCATION_QUERY,
        "10"
    );
    synnax::icd::ChannelWriteBinding ch;
    ch.field = limit.key;
    ch.channel = 5;
    const auto req = ASSERT_NIL_P(request_config(message("GET", "/a", {limit}), {ch}));
    EXPECT_EQ(
        req.config.query_params,
        (std::map<std::string, std::string>{{"limit", "10"}})
    );
    EXPECT_TRUE(req.payload.empty());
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
    const auto msg = message("TRACE", "/units/{unit}/readings", {unit});
    for (const std::string value: {"3", "7"})
        EXPECT_EQ(
            refusal(msg, {text(unit.key, value)}).data(),
            "endpoint TRACE /units/" + value + "/readings: unknown HTTP method 'TRACE'"
        );
}

/// @brief it should name an endpoint by the default of its path parameter when no
/// binding gives it a value.
TEST(RequestConfigTest, RefusalNamesPathOfDefault) {
    const auto unit = parameter("unit", synnax::icd::HTTP_PARAMETER_LOCATION_PATH, "5");
    EXPECT_EQ(
        refusal(message("TRACE", "/units/{unit}/readings", {unit})).data(),
        "endpoint TRACE /units/5/readings: unknown HTTP method 'TRACE'"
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

/// @brief it should refuse a parameter of a location that the Driver does not know,
/// instead of leaving it out of the request.
TEST(RequestConfigTest, RefusesUnknownLocation) {
    const auto p = parameter("c", "cookie", "1");
    EXPECT_EQ(
        refusal(message("GET", "/a", {p})).data(),
        "endpoint GET /a: parameter c has an unknown location cookie"
    );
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

/// @brief it should refuse an empty path value, which would send the request to
/// another path.
TEST(RequestConfigTest, RefusesEmptyPathValue) {
    const auto path = parameter("id", synnax::icd::HTTP_PARAMETER_LOCATION_PATH, "");
    EXPECT_EQ(
        refusal(message("GET", "/{id}/a", {path})).data(),
        "endpoint GET //a: path parameter id has no value"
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
