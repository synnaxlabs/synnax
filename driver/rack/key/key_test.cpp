// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <memory>
#include <string>

#include "gtest/gtest.h"

#include "client/cpp/auth/apikey/apikey.h"
#include "client/cpp/auth/renewer/renewer.h"
#include "client/cpp/status/status.h"
#include "x/cpp/errors/errors.h"

#include "driver/rack/key/key.h"
#include "driver/rack/status/status.h"

namespace driver::rack::key {
using synnax::auth::renewer::Event;

/// @brief it should raise each problem with the key with its own message and variant,
/// and clear it when the key is renewed.
TEST(KeyAlertTest, RaisesProblemsAndClearsThem) {
    const auto alert = std::make_shared<status::Alert>();
    const auto observe = raise_on(alert);
    const synnax::auth::apikey::APIKey key{
        .expires = x::telem::Timestamp(1700000000 * x::telem::SECOND)
    };
    const x::errors::Error err(x::errors::VALIDATION, "disk full");
    const auto check = [&](const Event event,
                           const std::string &variant,
                           const std::string &message,
                           const std::string &description) {
        observe(event, key, err);
        const auto health = alert->get().value_or(status::Health{});
        EXPECT_EQ(health.variant, variant);
        EXPECT_EQ(health.message, message);
        EXPECT_NE(health.description.find(description), std::string::npos)
            << health.description;
        observe(Event::RENEWED, key, x::errors::NIL);
        EXPECT_FALSE(alert->get().has_value());
    };
    const auto expiry = "The key expires at " + key.expires.iso8601();
    check(
        Event::EXPIRES_SOON,
        synnax::status::VARIANT_WARNING,
        "API key expires soon",
        expiry
    );
    check(
        Event::ROTATE_FAILED,
        synnax::status::VARIANT_WARNING,
        "Failed to rotate API key",
        "disk full. The Driver tries again. " + expiry
    );
    check(
        Event::SAVE_FAILED,
        synnax::status::VARIANT_WARNING,
        "Failed to save API key",
        "disk full. The Driver rotated its API key"
    );
    check(
        Event::REFUSED,
        synnax::status::VARIANT_ERROR,
        "API key not accepted",
        "Run synnax-driver login"
    );
}
}
