// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdlib>
#include <optional>
#include <string>
#include <utility>

#include "client/cpp/can/bus/bus.h"
#include "client/cpp/can/bus/types.gen.h"
#include "client/cpp/status/types.gen.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"

#include "driver/can/adapter.h"
#include "driver/can/port.h"
#include "driver/can/status.h"
#include "driver/transport/errors.h"

namespace driver::can {
namespace {
/// @returns the sentences that follow the description of a bus on an adapter of backend
/// that is missing: what backend could not list, and the interfaces of found.
std::string found_text(const Listing &found, const std::string &backend) {
    std::string text;
    for (const auto &f: found.failures) {
        if (f.backend != backend) continue;
        text += " The Driver cannot list all the CAN interfaces of its host: " +
                f.error.data();
        if (!text.ends_with('.')) text += '.';
    }
    if (found.interfaces.empty())
        return text.empty() ? " The Driver found no CAN interfaces." : text;
    std::string names;
    for (const auto &iface: found.interfaces) {
        if (!names.empty()) names += ", ";
        names += describe(iface.adapter);
        if (iface.product.has_value()) names += " (" + *iface.product + ")";
    }
    return text + " The Driver found these CAN interfaces: " + names + ".";
}

/// @returns a status of bus that says it is closed.
synnax::can::bus::Status status_of(const synnax::can::bus::Bus &bus) {
    return {
        .name = bus.name,
        .details = {.rack = bus.rack, .bus = bus.key},
        .owner = synnax::can::bus::resource_id(bus.key),
    };
}

/// @returns the description of a bus with no errors.
std::string
connected(const synnax::can::bus::Bus &bus, const std::optional<TimeSource> source) {
    std::string text = "The Driver reaches the bus through interface " +
                       describe(bus.adapter) + ".";
    if (source == TimeSource::ADAPTER)
        text += " Frame times come from the clock of the adapter.";
    else if (source == TimeSource::HOST)
        text += " Frame times come from the clock of the host.";
    return text;
}

bool same_text(const synnax::can::bus::Status &a, const synnax::can::bus::Status &b) {
    return a.details.state == b.details.state && a.variant == b.variant &&
           a.message == b.message && a.description == b.description;
}

bool same_counts(const synnax::can::bus::Status &a, const synnax::can::bus::Status &b) {
    const auto &x = a.details;
    const auto &y = b.details;
    return x.tx_errors == y.tx_errors && x.rx_errors == y.rx_errors &&
           x.error_frames == y.error_frames && x.dropped == y.dropped &&
           x.overruns == y.overruns;
}

/// @returns true when the bus load of b is close to the one of a, so a status that
/// changes nothing else is not worth a report.
bool same_load(const synnax::can::bus::Status &a, const synnax::can::bus::Status &b) {
    const auto &x = a.details.bus_load;
    const auto &y = b.details.bus_load;
    if (!x.has_value() || !y.has_value()) return x == y;
    return std::abs(*x - *y) < LOAD_STEP;
}
}

x::errors::Error
bus_off(const synnax::can::bus::Bus &bus, const x::errors::Error &restart) {
    return x::errors::Error(
        transport::UNREACHABLE_ERROR,
        "Interface " + describe(bus.adapter) +
            " is bus-off after too many errors on the bus. Check the wiring, the "
            "termination, and the bitrate, and that another node acknowledges frames. " +
            (restart ? restart.data()
                     : "The Driver restarts it until it stays on the bus.")
    );
}

synnax::can::bus::Status open_status(
    const synnax::can::bus::Bus &bus,
    const ErrorState state,
    const std::optional<TimeSource> source,
    const x::errors::Error &restart
) {
    auto status = status_of(bus);
    status.details.connected = state != ErrorState::BUS_OFF;
    switch (state) {
        case ErrorState::ACTIVE:
            status.details.state = synnax::can::bus::STATE_ERROR_ACTIVE;
            status.variant = synnax::status::VARIANT_SUCCESS;
            status.message = "Connected";
            status.description = connected(bus, source);
            break;
        case ErrorState::WARNING:
            status.details.state = synnax::can::bus::STATE_ERROR_WARNING;
            status.variant = synnax::status::VARIANT_WARNING;
            status.message = "Bus errors";
            status.description = "The controller counts many errors on the bus. Check "
                                 "the wiring, the termination, and the bitrate.";
            break;
        case ErrorState::PASSIVE:
            status.details.state = synnax::can::bus::STATE_ERROR_PASSIVE;
            status.variant = synnax::status::VARIANT_WARNING;
            status.message = "Error passive";
            status.description = "The controller counted too many errors to signal new "
                                 "ones to the other nodes. Check that another node "
                                 "acknowledges frames, and check the wiring, the "
                                 "termination, and the bitrate.";
            break;
        case ErrorState::BUS_OFF:
            status.details.state = synnax::can::bus::STATE_BUS_OFF;
            status.variant = synnax::status::VARIANT_ERROR;
            status.message = "Bus off";
            status.description = bus_off(bus, restart).data();
            break;
    }
    return status;
}

synnax::can::bus::Status failed_status(
    const synnax::can::bus::Bus &bus,
    const x::errors::Error &err,
    const Listing &found
) {
    auto status = status_of(bus);
    status.variant = synnax::status::VARIANT_WARNING;
    status.message = "Adapter not ready";
    status.description = err.data();
    if (err.matches(MISSING_ERROR)) {
        status.details.state = synnax::can::bus::STATE_ADAPTER_MISSING;
        status.message = "Adapter not found";
        status.description += found_text(found, backend_of(bus.adapter));
    }
    return status;
}

synnax::can::bus::Status closed_status(const synnax::can::bus::Bus &bus) {
    auto status = status_of(bus);
    status.variant = synnax::status::VARIANT_DISABLED;
    status.message = "Bus not connected";
    status.description = "The Driver opens the bus while a task on it runs.";
    return status;
}

Reporter::Reporter(Report report, transport::Clock now):
    report(std::move(report)), now(std::move(now)) {}

void Reporter::update(const synnax::can::bus::Status &status) {
    const auto at = this->now();
    if (this->last.has_value() && same_text(*this->last, status) &&
        ((same_counts(*this->last, status) && same_load(*this->last, status)) ||
         at - this->reported < COUNTS_PERIOD.chrono()))
        return;
    this->last = status;
    this->last->time = x::telem::Timestamp::now();
    this->reported = at;
    this->report(*this->last);
}
}
