// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <iterator>
#include <map>
#include <memory>
#include <string>
#include <utility>

#include "client/cpp/can/bus/types.gen.h"
#include "x/cpp/errors/errors.h"

#include "driver/can/adapter.h"
#include "driver/can/backends.h"
#include "driver/can/port.h"

namespace driver::can {
Backends::Backends(
    std::map<std::string, std::shared_ptr<Backend>> backends,
    std::string opens
):
    backends(std::move(backends)), opens(std::move(opens)) {}

Listing Backends::list() {
    Listing all;
    for (const auto &[_, backend]: this->backends) {
        auto [interfaces, failures] = backend->list();
        std::ranges::move(interfaces, std::back_inserter(all.interfaces));
        std::ranges::move(failures, std::back_inserter(all.failures));
    }
    return all;
}

std::pair<std::shared_ptr<Backend>, x::errors::Error>
Backends::find(const synnax::can::bus::Bus &bus) const {
    const auto backend = this->backends.find(backend_of(bus.adapter));
    if (backend == this->backends.end())
        return {nullptr, wrong_backend(bus, this->opens)};
    return {backend->second, x::errors::NIL};
}

x::errors::Error Backends::verify(const synnax::can::bus::Bus &bus) {
    const auto [backend, err] = this->find(bus);
    return err ? err : backend->verify(bus);
}

std::pair<std::unique_ptr<Port>, x::errors::Error>
Backends::open(const synnax::can::bus::Bus &bus, const std::vector<Filter> &filters) {
    const auto [backend, err] = this->find(bus);
    if (err) return {nullptr, err};
    return backend->open(bus, filters);
}
}
