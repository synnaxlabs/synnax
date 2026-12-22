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
#include <utility>

#include "absl/log/log.h"

#include "client/cpp/status/status.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"

#include "core/pkg/transport/grpc/status/status.pb.h"
#include "driver/arc/status/status.h"
#include "driver/journal/journal.h"
#include "driver/outbox/outbox.h"

namespace driver::arc::status {
std::pair<std::string, x::errors::Error> queue_set(
    ::driver::outbox::Outbox &outbox,
    const std::shared_ptr<Sets> &sets,
    const std::string &key_or_name,
    const std::string &message,
    const std::string &variant,
    const x::telem::Timestamp time,
    Refusal refusal
) {
    ::grpc::status::SetByKeyOrNameRequest req;
    req.set_key_or_name(key_or_name);
    req.set_message(message);
    req.set_variant(variant);
    req.set_time(time.nanoseconds());
    const auto err = outbox.set_status(
        req,
        [weak = std::weak_ptr(sets), key_or_name](
            const synnax::status::SetByKeyOrNameResult &res,
            const x::errors::Error &err
        ) {
            const auto sets = weak.lock();
            if (err) {
                LOG(ERROR) << "status.set failed: key_or_name=" << key_or_name
                           << " error=" << err.data();
                // Only a set that the Core took has a key.
                if (sets != nullptr)
                    sets->report(
                        res.key.empty() ? SET_FAILURE_MSG : KEY_SAVE_FAILURE_MSG,
                        err.data()
                    );
            }
            // The Core can take a set whose key the outbox fails to save.
            if (sets != nullptr && res.multiple_matches)
                sets->report(
                    MULTI_MATCH_MSG,
                    multi_match_description(key_or_name, res.key)
                );
        }
    );
    if (err.matches(::driver::journal::TOO_LARGE)) refusal = Refusal::Drop;
    if (err && refusal != Refusal::Repeat &&
        sets->refuse(err, refusal == Refusal::Hold))
        outbox.post([weak = std::weak_ptr(sets)] {
            if (const auto sets = weak.lock(); sets != nullptr) sets->report_refused();
        });
    return {sets->key(key_or_name), err};
}
}
