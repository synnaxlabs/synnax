// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <string>
#include <utility>

#include "google/protobuf/struct.pb.h"
#include "google/protobuf/util/json_util.h"
#include "nlohmann/json.hpp"

#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"

namespace x::json {
/// @brief Converts a protobuf message, such as a Value or a Struct, to json.
/// @param pb The protobuf message to convert.
/// @returns A pair containing the JSON and an error if one occurred.
inline std::pair<json, errors::Error>
from_message(const google::protobuf::Message &pb) {
    std::string json_str;
    const auto status = google::protobuf::util::MessageToJsonString(pb, &json_str);
    if (!status.ok())
        return {{}, errors::Error(errors::VALIDATION, std::string(status.message()))};
    try {
        return {nlohmann::json::parse(json_str), errors::NIL};
    } catch (const nlohmann::json::exception &e) {
        return {{}, errors::Error(errors::VALIDATION, describe_parse_error(e))};
    }
}

/// @brief Converts a google::protobuf::Value to json.
/// @param pb The protobuf Value to convert.
/// @returns A pair containing the JSON and an error if one occurred.
inline std::pair<json, errors::Error> from_value(const google::protobuf::Value &pb) {
    return from_message(pb);
}

/// @brief Converts json to a google::protobuf::Value, setting it on
/// the provided pointer. Returns an error if conversion fails. Bytes that are not valid
/// UTF-8 become U+FFFD.
/// @param j The JSON to convert.
/// @param pb Pointer to the Value to populate.
/// @returns An error if the conversion failed.
inline errors::Error to_value(const nlohmann::json &j, google::protobuf::Value *pb) {
    const auto status = google::protobuf::util::JsonStringToMessage(
        encode_display(j),
        pb
    );
    if (!status.ok())
        return errors::Error(errors::VALIDATION, std::string(status.message()));
    return errors::NIL;
}

/// @brief Converts json to a google::protobuf::Value. Bytes that are not valid UTF-8
/// become U+FFFD.
/// @param j The JSON to convert.
/// @returns A pair containing the Value and an error if one occurred.
inline std::pair<google::protobuf::Value, errors::Error>
to_value(const nlohmann::json &j) {
    google::protobuf::Value pb;
    if (const auto err = to_value(j, &pb)) return {{}, err};
    return {pb, errors::NIL};
}
}
