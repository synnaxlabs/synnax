// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <map>
#include <optional>
#include <set>
#include <string>
#include <type_traits>
#include <utility>
#include <variant>
#include <vector>

#include "driver/errors/errors.h"
#include "driver/http/types/types.h"

namespace driver::http {
namespace {
/// @returns the Content-Type of a body in the format of payload.
std::string content_type(const synnax::icd::Payload &payload) {
    return std::visit(
        []<typename P>(const P &) -> std::string {
            if constexpr (std::is_same_v<P, synnax::icd::JSONPayload>)
                return "application/json";
            else if constexpr (std::is_same_v<P, synnax::icd::TextPayload>)
                return "text/plain";
            else
                return "application/octet-stream";
        },
        payload
    );
}

/// @returns path with each {name} of a key in values replaced by its value as one
/// encoded segment. A {name} that values does not hold stays as it is.
std::string
fill_path(const std::string &path, const std::map<std::string, std::string> &values) {
    std::string out;
    out.reserve(path.size());
    std::size_t at = 0;
    while (at < path.size()) {
        const auto open = path.find('{', at);
        if (open == std::string::npos) break;
        const auto close = path.find('}', open + 1);
        if (close == std::string::npos) break;
        out.append(path, at, open - at);
        const auto value = values.find(path.substr(open + 1, close - open - 1));
        if (value == values.end())
            out.append(path, open, close - open + 1);
        else
            out += curl::encode_segment(value->second);
        at = close + 1;
    }
    out.append(path, at);
    return out;
}

/// @returns the string of each value binding of bindings by its field. Where two
/// bindings give one field a string, the last wins, as the Core and the Console read
/// them.
std::map<synnax::icd::FieldKey, std::string>
string_values(const std::vector<synnax::icd::WriteBinding> &bindings) {
    std::map<synnax::icd::FieldKey, std::string> values;
    for (const auto &b: bindings) {
        const auto *vb = std::get_if<synnax::icd::ValueWriteBinding>(&b);
        if (vb == nullptr) continue;
        if (const auto *sv = std::get_if<synnax::icd::StringWriteValue>(&vb->value))
            values[vb->field] = sv->value;
    }
    return values;
}

/// @returns the value of p: its string in values, or else its default.
std::optional<std::string> value_of(
    const synnax::icd::HTTPParameter &p,
    const std::map<synnax::icd::FieldKey, std::string> &values
) {
    const auto bound = values.find(p.key);
    return bound != values.end() ? std::optional(bound->second) : p.default_;
}
}

std::pair<MessageRequest, x::errors::Error> request_config(
    const synnax::icd::Message &msg,
    const std::vector<synnax::icd::WriteBinding> &bindings
) {
    const auto refuse = [](const std::string &name, const std::string &message) {
        return std::pair{
            MessageRequest{},
            x::errors::Error(
                driver::errors::CONFIGURATION_ERROR,
                name + ": " + message
            ),
        };
    };
    if (!msg.http.has_value())
        return refuse("message " + msg.name, "it has no HTTP request");
    const auto &http = *msg.http;
    const auto values = string_values(bindings);
    MessageRequest out;
    auto &cfg = out.config;
    // The path is filled before any check, so that each refusal names the endpoint by
    // its address, as the Core and the Console name it.
    std::map<std::string, std::string> segments;
    for (const auto &p: http.parameters)
        if (p.location == synnax::icd::HTTP_PARAMETER_LOCATION_PATH)
            if (const auto value = value_of(p, values)) segments[p.name] = *value;
    cfg.path = fill_path(http.path, segments);
    const auto name = endpoint_name(http.method, cfg.path);
    const auto [method, method_err] = parse_method(http.method);
    if (method_err) return refuse(name, method_err.data());

    std::map<synnax::icd::FieldKey, const synnax::icd::HTTPParameter *> parameters;
    for (const auto &p: http.parameters)
        parameters.emplace(p.key, &p);
    std::set<synnax::icd::FieldKey> bound;
    for (const auto &b: bindings) {
        const auto parameter = parameters.find(synnax::icd::base(b).field);
        if (parameter == parameters.end()) {
            out.payload.push_back(b);
            continue;
        }
        const auto &p = *parameter->second;
        const auto *vb = std::get_if<synnax::icd::ValueWriteBinding>(&b);
        if (vb == nullptr)
            return refuse(
                name,
                "parameter " + p.name + " takes a value, not a channel"
            );
        if (!std::holds_alternative<synnax::icd::StringWriteValue>(vb->value))
            return refuse(name, "parameter " + p.name + " takes a string value");
        if (!bound.insert(p.key).second)
            return refuse(name, "parameter " + p.name + " has two values");
    }

    std::set<std::pair<std::string, std::string>> named;
    for (const auto &p: http.parameters) {
        const auto &location = p.location;
        if (p.name.empty())
            return refuse(name, "a " + location + " parameter has no name");
        // into stays null for a path parameter, whose value is in the path already.
        std::map<std::string, std::string> *into = nullptr;
        if (location == synnax::icd::HTTP_PARAMETER_LOCATION_HEADER)
            into = &cfg.headers;
        else if (location == synnax::icd::HTTP_PARAMETER_LOCATION_QUERY)
            into = &cfg.query_params;
        else if (location != synnax::icd::HTTP_PARAMETER_LOCATION_PATH)
            return refuse(
                name,
                "parameter " + p.name + " has an unknown location " + location
            );
        if (!named.emplace(location, p.name).second)
            return refuse(name, "two " + location + " parameters are named " + p.name);
        const auto value = value_of(p, values);
        if (!value.has_value()) {
            // OpenAPI 3.1 makes only a path parameter required, so a header or a query
            // parameter with no value and no default is not sent.
            if (into != nullptr) continue;
            return refuse(name, "parameter " + p.name + " needs a value");
        }
        if (value->empty() && into != &cfg.query_params)
            return refuse(name, location + " parameter " + p.name + " has no value");
        if (into != nullptr) into->emplace(p.name, *value);
    }
    cfg.method = method;
    cfg.idempotent = http.idempotent;
    if (has_request_body(method)) cfg.request_content_type = content_type(msg.payload);
    return {std::move(out), x::errors::NIL};
}
}
