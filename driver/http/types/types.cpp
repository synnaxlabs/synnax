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
    std::set<synnax::icd::FieldKey> parameters;
    std::map<std::string, std::string> segments;
    for (const auto &p: http.parameters) {
        parameters.insert(p.key);
        const auto value = value_of(p, values);
        if (!value.has_value()) continue;
        if (p.location == synnax::icd::HTTP_PARAMETER_LOCATION_PATH)
            segments[p.name] = *value;
        else if (p.location == synnax::icd::HTTP_PARAMETER_LOCATION_QUERY)
            cfg.query_params.emplace_back(p.name, *value);
        else if (p.location == synnax::icd::HTTP_PARAMETER_LOCATION_HEADER)
            cfg.headers.emplace(p.name, *value);
    }
    cfg.path = fill_path(http.path, segments);
    const auto name = endpoint_name(http.method, cfg.path);
    const auto [method, method_err] = parse_method(http.method);
    if (method_err) return refuse(name, method_err.data());
    // The Core refuses every other problem of the parameters at save. A path parameter
    // with no value is refused here too, as it would send the request to another path,
    // and so is a location that the Driver does not know, which it would leave out.
    for (const auto &p: http.parameters) {
        if (p.location == synnax::icd::HTTP_PARAMETER_LOCATION_HEADER ||
            p.location == synnax::icd::HTTP_PARAMETER_LOCATION_QUERY)
            continue;
        if (p.location != synnax::icd::HTTP_PARAMETER_LOCATION_PATH)
            return refuse(
                name,
                "parameter " + p.name + " has an unknown location " + p.location
            );
        const auto value = segments.find(p.name);
        if (value == segments.end())
            return refuse(name, "parameter " + p.name + " needs a value");
        if (value->second.empty())
            return refuse(name, "path parameter " + p.name + " has no value");
    }
    for (const auto &b: bindings)
        if (!parameters.contains(synnax::icd::base(b).field)) out.payload.push_back(b);
    cfg.method = method;
    cfg.idempotent = http.idempotent;
    if (has_request_body(method)) cfg.request_content_type = content_type(msg.payload);
    return {std::move(out), x::errors::NIL};
}
}
