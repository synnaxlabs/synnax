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

#include "client/cpp/connection/versions.h"

namespace synnax::connection {
Versions::Versions(std::string client): client(std::move(client)) {}

void Versions::set_core(std::string version) {
    std::lock_guard lk(this->mu);
    this->core = std::move(version);
}

x::errors::Error Versions::decode_error(const x::errors::Error &err) const {
    if (err.ok()) return err;
    std::string core;
    {
        std::lock_guard lk(this->mu);
        core = this->core;
    }
    std::string versions = core.empty() ? "the version of the Core is not known"
                                        : "the Core is at " + core;
    versions += " and this client is at " + this->client;
    if (err.data().empty()) return {err, versions};
    return {err, err.data() + " (" + versions + ")"};
}
}
