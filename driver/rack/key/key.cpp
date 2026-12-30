// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <string>
#include <utility>

#include "client/cpp/auth/apikey/apikey.h"
#include "client/cpp/status/status.h"
#include "x/cpp/errors/errors.h"

#include "driver/rack/key/key.h"

namespace driver::rack::key {
namespace {
const std::string LOGIN_HINT = "Run synnax-driver login to give the Driver a new key.";

std::string expiry_text(const synnax::auth::apikey::APIKey &key) {
    return "The key expires at " + key.expires.iso8601() + ".";
}
}

synnax::auth::renewer::Observe raise_on(std::shared_ptr<status::Alert> alert) {
    using synnax::auth::renewer::Event;
    return [alert = std::move(alert)](
               const Event event,
               const synnax::auth::apikey::APIKey &key,
               const x::errors::Error &err
           ) {
        switch (event) {
            case Event::RENEWED:
                alert->clear();
                return;
            case Event::EXPIRES_SOON:
                alert->raise(
                    status::Health{
                        .variant = synnax::status::VARIANT_WARNING,
                        .message = "API key expires soon",
                        .description =
                            expiry_text(key) +
                            " The Driver renews only a key that it saved "
                            "itself, not one from its configuration file, "
                            "SYNNAX_DRIVER_API_KEY, or --api-key. Replace the key, "
                            "or run synnax-driver login to give the Driver a "
                            "key that it renews.",
                    }
                );
                return;
            case Event::ROTATE_FAILED:
                alert->raise(
                    status::Health{
                        .variant = synnax::status::VARIANT_WARNING,
                        .message = "Failed to rotate API key",
                        .description = err.data() + ". The Driver tries again. " +
                                       expiry_text(key),
                    }
                );
                return;
            case Event::SAVE_FAILED:
                alert->raise(
                    status::Health{
                        .variant = synnax::status::VARIANT_WARNING,
                        .message = "Failed to save API key",
                        .description =
                            err.data() +
                            ". The Driver rotated its API key and tries again "
                            "to save it. The old key works until then.",
                    }
                );
                return;
            case Event::REFUSED:
                alert->raise(
                    status::Health{
                        .variant = synnax::status::VARIANT_ERROR,
                        .message = "API key not accepted",
                        .description =
                            "The Core no longer accepts the Driver's API key. The "
                            "key expired, was deleted, or was rotated by another "
                            "client. " +
                            LOGIN_HINT,
                    }
                );
                return;
        }
    };
}
}
