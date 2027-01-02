// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
// Disable GCC 13 false positive warning in <regex> header
#if defined(__GNUC__) && !defined(__clang__)
#pragma GCC diagnostic push
#pragma GCC diagnostic ignored "-Wmaybe-uninitialized"
#endif
#include <regex>
#if defined(__GNUC__) && !defined(__clang__)
#pragma GCC diagnostic pop
#endif
#include <sstream>
#include <string>

#include "absl/log/log.h"

#include "x/cpp/defer/defer.h"
#include "x/cpp/strings/strings.h"

#include "driver/common/scan_task.h"
#include "driver/errors/errors.h"
#include "driver/ni/alias.h"
#include "driver/ni/daqmx/api.h"
#include "driver/ni/probe.h"
#include "driver/ni/scan_task.h"
#include "errors/errors.h"

namespace driver::ni {
Scanner::Scanner(
    std::shared_ptr<x::lib::Lazy<syscfg::SugaredAPI>> lib,
    std::shared_ptr<x::lib::Lazy<daqmx::SugaredAPI>> dmx,
    ScanTaskConfig cfg,
    synnax::task::Task task,
    std::unique_ptr<Resources> resources
):
    cfg(cfg),
    task(std::move(task)),
    lib(std::move(lib)),
    dmx(std::move(dmx)),
    resources(std::move(resources)) {}

const auto SKIP_DEVICE_ERR = x::errors::Error("ni.skip_device", "");
const std::size_t NO_DEVICES_LOG_MULTIPLIER = 12;
const std::string MODEL_PREFIX = MAKE + " ";
const std::regex IGNORED_MODEL("(cRIO|Unknown).*");
/// @brief the NI System Configuration expert that lists NI-DAQmx devices. Tasks address
/// a device by its NI-DAQmx name, so a task can use only the devices that this expert
/// lists. On NI Linux Real-Time, the searches of other experts delay hardware-timed
/// writes.
const std::string DAQMX_EXPERT = "daqmx";
/// @brief the System Configuration expert of PXI Platform Services. A host that has it
/// also searches it, so that the scan keeps the PXI hardware that NI-DAQmx does not
/// list. NI Linux Real-Time controllers do not have it.
const std::string PXI_EXPERT = "ni-pxi";

std::pair<Device, x::errors::Error>
Scanner::parse_device(NISysCfgResourceHandle resource) {
    char property_value_buf[1024];
    Device dev;
    dev.rack = this->task.rack.value();
    NISysCfgBool is_simulated = NISysCfgBoolFalse;
    if (const auto err = this->syscfg->GetResourceProperty(
            resource,
            NISysCfgResourcePropertyIsSimulated,
            &is_simulated
        )) {
        LOG(WARNING) << SCAN_LOG_PREFIX
                     << "device missing simulated property, skipping: "
                     << err.message();
        return {Device(), SKIP_DEVICE_ERR};
    }
    dev.is_simulated = is_simulated;
    VLOG(1) << SCAN_LOG_PREFIX << "processing device resource: " << resource;
    VLOG(1) << SCAN_LOG_PREFIX << "device rack: " << dev.rack;

    if (!is_simulated) {
        VLOG(1) << SCAN_LOG_PREFIX << "physical device detected";
        if (const auto err = this->syscfg->GetResourceProperty(
                resource,
                NISysCfgResourcePropertySerialNumber,
                property_value_buf
            )) {
            LOG(WARNING) << SCAN_LOG_PREFIX
                         << "physical device missing serial number, skipping: "
                         << err.message();
            return {Device(), SKIP_DEVICE_ERR};
        }
        dev.key = property_value_buf;
        VLOG(1) << SCAN_LOG_PREFIX << "physical device serial number: " << dev.key;
    } else
        VLOG(1) << SCAN_LOG_PREFIX << "simulated device detected";

    if (const auto err = this->syscfg->GetResourceProperty(
            resource,
            NISysCfgResourcePropertyProductName,
            property_value_buf
        )) {
        LOG(WARNING) << SCAN_LOG_PREFIX
                     << "device missing product name, skipping: " << err.message();
        return {Device(), SKIP_DEVICE_ERR};
    }
    dev.model = property_value_buf;
    if (dev.model.starts_with(MODEL_PREFIX))
        dev.model = dev.model.substr(MODEL_PREFIX.size());
    dev.name = MAKE + " " + dev.model;
    dev.name = std::string(x::strings::trim_unicode(dev.name));

    if (const auto err = this->syscfg->GetResourceIndexedProperty(
            resource,
            NISysCfgIndexedPropertyExpertUserAlias,
            0,
            property_value_buf
        )) {
        LOG(WARNING) << SCAN_LOG_PREFIX
                     << "device missing user alias, skipping: " << err.message();
        return {Device(), SKIP_DEVICE_ERR};
    }
    dev.alias = property_value_buf;

    if (const auto err = this->syscfg->GetResourceIndexedProperty(
            resource,
            NISysCfgIndexedPropertyExpertResourceName,
            0,
            property_value_buf
        )) {
        LOG(WARNING) << SCAN_LOG_PREFIX
                     << "device missing resource name, skipping: " << err.message();
        return {Device(), SKIP_DEVICE_ERR};
    }
    VLOG(1) << SCAN_LOG_PREFIX << "resource name: " << property_value_buf;
    dev.resource_name = trim_resource_name(property_value_buf);
    if (is_simulated) dev.key = dev.resource_name;

    if (std::regex_match(dev.model, IGNORED_MODEL)) {
        if (this->ignored_keys.insert(dev.key).second)
            VLOG(1) << SCAN_LOG_PREFIX << "skipping " << dev.model << " (" << dev.key
                    << "): model matches an ignored pattern";
        return {dev, SKIP_DEVICE_ERR};
    }

    // Chassis and link properties are optional: a missing one is false or empty. A
    // module needs only the link it connects to, and a chassis only the link it
    // provides, so each reads one.
    NISysCfgBool is_chassis_val = NISysCfgBoolFalse;
    if (!this->syscfg->GetResourceProperty(
            resource,
            NISysCfgResourcePropertyIsChassis,
            &is_chassis_val
        ))
        dev.is_chassis = is_chassis_val;
    // Tasks address a device by its stored alias, which an empty one would replace. No
    // task addresses a chassis, so its alias can be empty.
    if (!dev.is_chassis && dev.alias.empty()) {
        const auto msg = SCAN_LOG_PREFIX +
                         "device has an empty user alias, skipping: " + dev.model +
                         " (" + dev.key + ")";
        if (this->unaliased_keys.insert(dev.key).second)
            LOG(WARNING) << msg;
        else
            VLOG(1) << msg;
        return {Device(), SKIP_DEVICE_ERR};
    }
    this->unaliased_keys.erase(dev.key);
    if (!this->syscfg->GetResourceProperty(
            resource,
            dev.is_chassis ? NISysCfgResourcePropertyProvidesLinkName
                           : NISysCfgResourcePropertyConnectsToLinkName,
            property_value_buf
        )) {
        if (dev.is_chassis)
            dev.provides_link_name = property_value_buf;
        else
            dev.connects_to_link_name = property_value_buf;
    }

    VLOG(1) << SCAN_LOG_PREFIX << "device validated successfully: " << dev.key
            << " (model: " << dev.model << ", is_chassis=" << dev.is_chassis
            << ", connects_to=" << dev.connects_to_link_name
            << ", provides=" << dev.provides_link_name << ")";
    return {dev, x::errors::NIL};
}

std::pair<std::vector<Device>, x::errors::Error>
Scanner::find(const common::ScannerContext &ctx) {
    if (this->filter == nullptr) {
        if (const auto err = this->open()) {
            this->close();
            return {{}, err};
        }
    }
    NISysCfgEnumResourceHandle handles = nullptr;
    if (const auto err = this->syscfg->FindHardware(
            this->session,
            NISysCfgFilterModeAll,
            this->filter,
            this->experts.c_str(),
            &handles
        )) {
        // No hardware is a valid result: the stored hardware is then disconnected.
        if (!err.matches(errors::END_OF_ENUM)) return {{}, err};
        if (ctx.count % NO_DEVICES_LOG_MULTIPLIER == 0)
            LOG(INFO) << SCAN_LOG_PREFIX << "no devices found.";
        return {{}, x::errors::NIL};
    }
    std::vector<Device> found;
    NISysCfgResourceHandle handle = nullptr;
    while (true) {
        if (const auto err = this->syscfg
                                 ->NextResource(this->session, handles, &handle)) {
            if (err.matches(errors::END_OF_ENUM)) break;
            this->syscfg->CloseHandle(handles);
            return {{}, err};
        }
        auto [dev, parse_err] = this->parse_device(handle);
        this->syscfg->CloseHandle(handle);
        if (parse_err) continue;
        found.push_back(std::move(dev));
    }
    return {std::move(found), this->syscfg->CloseHandle(handles)};
}

x::errors::Error Scanner::scan(const common::ScannerContext &ctx) {
    auto [found, err] = this->find(ctx);
    if (err) return err;
    // Loads the library with no devices too, so that the user learns of an old one
    // before a task needs it.
    const auto [dmx, load_err] = this->dmx->get();
    if (!load_err)
        for (auto &dev: found)
            if (!dev.is_chassis) this->read_hardware(*dmx, dev);
    if (const auto sync_err = this->resources->sync(found)) return sync_err;
    if (load_err) return {common::PARTIAL_SCAN_ERROR, load_err.data()};
    return x::errors::NIL;
}

void Scanner::read_hardware(daqmx::SugaredAPI &dmx, Device &dev) {
    if (const auto stored = this->resources->stored_hardware(dev);
        stored.has_value() && is_complete(*stored))
        return;
    auto [hardware, err] = probe(dmx, dev.alias);
    if (!err) {
        const bool complete = is_complete(hardware);
        dev.hardware = std::move(hardware);
        if (complete) {
            this->unread_keys.erase(dev.key);
            return;
        }
    }
    std::ostringstream msg;
    msg << SCAN_LOG_PREFIX << "failed to read the ";
    if (err)
        msg << "hardware of " << dev.alias << ": " << err;
    else
        msg << "default terminal configuration of some ports of " << dev.alias
            << ". The next scan reads it again";
    if (this->unread_keys.insert(dev.key).second)
        LOG(WARNING) << msg.str();
    else
        VLOG(1) << msg.str();
}

x::errors::Error Scanner::stop() {
    return this->close();
}

x::errors::Error Scanner::open() {
    auto [syscfg, load_err] = this->lib->get();
    if (load_err) return load_err;
    this->syscfg = std::move(syscfg);
    NISysCfgEnumExpertHandle expert_handles = nullptr;
    // A forced refresh reads each property from the hardware on every read. On NI Linux
    // Real-Time, those reads delay hardware-timed writes.
    if (const auto err = this->syscfg->InitializeSession(
            nullptr,
            nullptr,
            nullptr,
            NISysCfgLocaleDefault,
            NISysCfgBoolFalse,
            static_cast<unsigned int>(
                std::max(this->cfg.rate.period() - x::telem::SECOND, x::telem::SECOND)
                    .milliseconds()
            ),
            &expert_handles,
            &this->session
        ))
        return err;
    x::defer::defer close_experts([&] { this->syscfg->CloseHandle(expert_handles); });
    char name[NISYSCFG_SIMPLE_STRING_LENGTH];
    char display_name[NISYSCFG_SIMPLE_STRING_LENGTH];
    char version[NISYSCFG_SIMPLE_STRING_LENGTH];
    bool has_daqmx = false;
    bool has_pxi = false;
    while (true) {
        if (const auto err = this->syscfg->NextExpertInfo(
                expert_handles,
                name,
                display_name,
                version
            )) {
            if (!err.matches(errors::END_OF_ENUM)) return err;
            break;
        }
        if (name == DAQMX_EXPERT) has_daqmx = true;
        if (name == PXI_EXPERT) has_pxi = true;
    }
    // NI-DAQmx installs its expert.
    if (!has_daqmx) return driver::errors::missing_lib(daqmx::LIBRARY_INFO);
    this->experts = has_pxi ? DAQMX_EXPERT + "," + PXI_EXPERT : DAQMX_EXPERT;

    if (const auto err = this->syscfg->CreateFilter(this->session, &this->filter))
        return err;
    if (const auto err = this->syscfg->SetFilterProperty(
            this->filter,
            NISysCfgFilterPropertyIsDevice,
            NISysCfgBoolTrue
        ))
        return err;
    if (const auto err = this->syscfg->SetFilterProperty(
            this->filter,
            NISysCfgFilterPropertyIsPresent,
            NISysCfgIsPresentTypePresent
        ))
        return err;
    if (const auto err = this->syscfg->SetFilterProperty(
            this->filter,
            NISysCfgFilterPropertyIsNIProduct,
            NISysCfgBoolTrue
        ))
        return err;
    return x::errors::NIL;
}

x::errors::Error Scanner::close() {
    if (this->filter != nullptr) {
        this->syscfg->CloseHandle(this->filter);
        this->filter = nullptr;
    }
    if (this->session == nullptr) return x::errors::NIL;
    const auto err = this->syscfg->CloseHandle(this->session);
    this->session = nullptr;
    return err;
}
}
