// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "absl/log/log.h"

#include "x/cpp/os/os.h"

#ifndef SYNNAX_NILINUXRT
#include "driver/labjack/labjack.h"
#include "driver/modbus/modbus.h"
#endif
#include "driver/arc/arc.h"
#include "driver/ethercat/ethercat.h"
#include "driver/file/file.h"
#include "driver/http/http.h"
#include "driver/labjack/names.h"
#include "driver/logix/logix.h"
#include "driver/modbus/names.h"
#include "driver/rack/factories.h"
#include "driver/rack/rack.h"
#include "driver/rack/status/status.h"
#include "driver/secret/secret.h"
#include "driver/serial/serial.h"
#include "driver/tcp/tcp.h"
#include "driver/udp/udp.h"
#include "driver/version/version.h"
#include "driver/websocket/websocket.h"

namespace driver::rack {
bool Config::integration_enabled(const std::string &i) const {
    return std::ranges::find(integrations, i) != integrations.end();
}

void configure_opcua(
    const Config &config,
    FactoryList &factories,
    const std::shared_ptr<secret::Reader> &reader
) {
    configure_integration(
        config,
        factories,
        opcua::INTEGRATION_NAME,
        [&config, &reader]() {
            auto [host, _] = x::os::get_hostname();
            return std::make_unique<opcua::Factory>(
                std::make_shared<opcua::certificate::Store>(
                    opcua::certificate::StoreConfig{
                        .dir = config.state_dir / OPCUA_STATE_DIR / "pki",
                        .host = host,
                    }
                ),
                reader
            );
        }
    );
}

constexpr auto MISMATCH_DESCRIPTION = "Install the Driver release that matches the "
                                      "Core, then restart the Driver.";

std::string mismatch_message(const std::string &core_version) {
    return "Driver " + std::string(driver::version::get()) + " cannot work with Core " +
           core_version;
}

/// @brief adds the rack status, which reports an error when the Core runs another
/// minor or the outbox failed to open.
void configure_state(const Config &config, FactoryList &factories) {
    if (!config.incompatible_core_version && config.outbox_err) {
        factories.push_back(
            std::make_unique<status::Factory>(
                status::Health{
                    .variant = synnax::status::VARIANT_ERROR,
                    .message = OUTBOX_FAILURE_MSG,
                    .description = config.outbox_err.data() +
                                   " Until then, Arc tasks that set statuses or use "
                                   "ranges fail to start.",
                },
                std::vector<std::shared_ptr<status::Alert>>{},
                std::vector{config.spool_alert},
                config.hold
            )
        );
        return;
    }
    if (!config.incompatible_core_version) {
        factories.push_back(
            std::make_unique<status::Factory>(
                status::Health{},
                std::vector{
                    config.outbox_alert,
                    config.outbox_write_alert,
                    config.keys_alert,
                    config.api_key_alert
                },
                std::vector{config.spool_alert, config.outbox_lost_alert},
                config.hold
            )
        );
        return;
    }
    const auto message = mismatch_message(*config.incompatible_core_version);
    std::string description = MISMATCH_DESCRIPTION;
    if (const auto &failure = config.update_failure; failure.has_value())
        description = failure->message + ": " + failure->description + " " +
                      description;
    LOG(ERROR) << message << ". " << description;
    factories.push_back(
        std::make_unique<status::Factory>(
            status::Health{
                .variant = synnax::status::VARIANT_ERROR,
                .message = message,
                .description = description,
            },
            std::vector<std::shared_ptr<status::Alert>>{},
            std::vector{config.outbox_lost_alert},
            config.hold
        )
    );
}

void configure_mismatch(
    const std::string &core_version,
    const std::string &integration_name,
    FactoryList &factories
) {
    // A task can still hold the running status that an earlier Driver wrote.
    factories.push_back(
        std::make_unique<UnavailableFactory>(
            integration_name,
            mismatch_message(core_version) + ". " + MISMATCH_DESCRIPTION,
            "",
            true
        )
    );
}

#ifdef SYNNAX_NILINUXRT
void configure_modbus(const Config &, FactoryList &factories) {
    factories.push_back(
        std::make_unique<UnavailableFactory>(
            modbus::INTEGRATION_NAME,
            "Modbus tasks do not run on NI Linux Real-Time. Connect the device from a "
            "Driver on Windows, macOS, or Linux."
        )
    );
}

void configure_labjack(const Config &, FactoryList &factories) {
    factories.push_back(
        std::make_unique<UnavailableFactory>(
            labjack::INTEGRATION_NAME,
            "LabJack tasks do not run on NI Linux Real-Time. Connect the device from a "
            "Driver on Windows, macOS, or Linux.",
            labjack::SCAN_TASK_TYPE
        )
    );
}
#else
void configure_modbus(const Config &config, FactoryList &factories) {
    configure_integration(config, factories, modbus::INTEGRATION_NAME, []() {
        return std::make_unique<modbus::Factory>();
    });
}

void configure_labjack(const Config &config, FactoryList &factories) {
    configure_integration(config, factories, labjack::INTEGRATION_NAME, [&config]() {
        return labjack::Factory::create(config.timing);
    });
}
#endif

void configure_arc(
    const Config &config,
    FactoryList &factories,
    const std::shared_ptr<x::thread::rt::Manager> &rt_manager
) {
    configure_integration(
        config,
        factories,
        arc::INTEGRATION_NAME,
        [&config, &rt_manager]() {
            return std::make_unique<arc::Factory>(
                rt_manager,
                config.status_keys_store,
                config.arc
            );
        }
    );
}

void configure_ethercat(
    const Config &config,
    FactoryList &factories,
    const std::shared_ptr<synnax::Synnax> &client,
    const std::shared_ptr<x::thread::rt::Manager> &rt_manager
) {
    configure_integration(
        config,
        factories,
        ethercat::INTEGRATION_NAME,
        [&config, &client, &rt_manager]() {
            return std::make_unique<ethercat::Factory>(
                client,
                config.rack.key,
                rt_manager,
                config.manager.op_timeout
            );
        }
    );
}

void configure_file(const Config &config, FactoryList &factories) {
    configure_integration(config, factories, file::INTEGRATION_NAME, [&config]() {
        return std::make_unique<file::Factory>(file::Config{
            .roots = file::roots(),
            .home = file::home(),
            .secrets_dir = config.secrets_dir,
        });
    });
}

void configure_http(
    const Config &config,
    FactoryList &factories,
    const std::shared_ptr<secret::Reader> &reader
) {
    configure_integration(config, factories, http::INTEGRATION_NAME, [&reader]() {
        return std::make_unique<http::Factory>(reader);
    });
}

void configure_logix(const Config &config, FactoryList &factories) {
    configure_integration(config, factories, logix::INTEGRATION_NAME, []() {
        return std::make_unique<logix::Factory>();
    });
}

void configure_serial(const Config &config, FactoryList &factories) {
    configure_integration(config, factories, serial::INTEGRATION_NAME, []() {
        return serial::create_factory();
    });
}

void configure_tcp(const Config &config, FactoryList &factories) {
    configure_integration(config, factories, tcp::INTEGRATION_NAME, []() {
        return tcp::create_factory();
    });
}

void configure_udp(const Config &config, FactoryList &factories) {
    configure_integration(config, factories, udp::INTEGRATION_NAME, []() {
        return udp::create_factory();
    });
}

void configure_websocket(
    const Config &config,
    FactoryList &factories,
    const std::shared_ptr<secret::Reader> &reader
) {
    configure_integration(config, factories, websocket::INTEGRATION_NAME, [&reader]() {
        return websocket::create_factory(reader);
    });
}

std::unique_ptr<task::Factory> Config::new_factory(
    const std::shared_ptr<synnax::Synnax> &client,
    const std::shared_ptr<x::thread::rt::Manager> &rt_manager
) const {
    FactoryList factories;
    const auto reader = std::make_shared<secret::Reader>(
        client,
        secret::Config{.secrets_dir = this->secrets_dir, .rack = this->rack.key}
    );
    configure_state(*this, factories);
    configure_opcua(*this, factories, reader);
    configure_ni(*this, factories, rt_manager);
    configure_labjack(*this, factories);
    configure_arc(*this, factories, rt_manager);
    configure_ethercat(*this, factories, client, rt_manager);
    configure_http(*this, factories, reader);
    configure_file(*this, factories);
    configure_modbus(*this, factories);
    configure_logix(*this, factories);
    configure_serial(*this, factories);
    configure_tcp(*this, factories);
    configure_udp(*this, factories);
    configure_websocket(*this, factories, reader);
    configure_can(*this, factories);
    return std::make_unique<task::MultiFactory>(std::move(factories));
}
}
