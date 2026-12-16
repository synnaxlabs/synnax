// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <exception>
#include <memory>
#include <optional>
#include <string>

#include "client/clib/internal.h"
#include "client/clib/synnax.h"

using namespace synnax::clib;

struct SynnaxOptions {
    synnax::Config config;
    std::optional<std::string> username;
    std::optional<std::string> password;
};

namespace {
/// @brief runs set on options, and turns a NULL options or a thrown exception into an
/// error on err.
template<typename F>
int32_t set_option(SynnaxOptions *options, SynnaxError *err, const F &set) {
    clear_err(err);
    if (options == nullptr) {
        set_err(err, CODE_INTERNAL, "sy.validation", "null options");
        return CODE_INTERNAL;
    }
    try {
        return set(*options);
    } catch (const std::exception &e) {
        set_err(err, CODE_INTERNAL, "sy.internal", e.what());
        return CODE_INTERNAL;
    } catch (...) {
        set_err(err, CODE_INTERNAL, "sy.internal", "unknown exception");
        return CODE_INTERNAL;
    }
}

int32_t validation_err(SynnaxError *err, const std::string &message) {
    set_err(err, CODE_INTERNAL, "sy.validation", message);
    return CODE_INTERNAL;
}

std::optional<std::string> optional_str(const char *s) {
    if (s == nullptr) return std::nullopt;
    return std::string(s);
}
}

uint32_t synnax_interface_version(void) {
    return SYNNAX_INTERFACE_VERSION;
}

SynnaxOptions *synnax_options_new(void) {
    try {
        return new SynnaxOptions();
    } catch (...) { return nullptr; }
}

void synnax_options_free(SynnaxOptions *options) {
    delete options;
}

int32_t
synnax_options_set_host(SynnaxOptions *options, const char *host, SynnaxError *err) {
    return set_option(options, err, [&](SynnaxOptions &o) {
        if (host != nullptr && host[0] == '\0')
            return validation_err(err, "host must not be empty");
        o.config.host = str_or(host, "localhost");
        return CODE_OK;
    });
}

int32_t
synnax_options_set_port(SynnaxOptions *options, const int32_t port, SynnaxError *err) {
    return set_option(options, err, [&](SynnaxOptions &o) {
        if (port < 1 || port > 65535)
            return validation_err(
                err,
                "port must be between 1 and 65535, got " + std::to_string(port)
            );
        o.config.port = static_cast<uint16_t>(port);
        return CODE_OK;
    });
}

int32_t synnax_options_set_username(
    SynnaxOptions *options,
    const char *username,
    SynnaxError *err
) {
    return set_option(options, err, [&](SynnaxOptions &o) {
        o.username = optional_str(username);
        return CODE_OK;
    });
}

int32_t synnax_options_set_password(
    SynnaxOptions *options,
    const char *password,
    SynnaxError *err
) {
    return set_option(options, err, [&](SynnaxOptions &o) {
        o.password = optional_str(password);
        return CODE_OK;
    });
}

int32_t synnax_options_set_api_key(
    SynnaxOptions *options,
    const char *api_key,
    SynnaxError *err
) {
    return set_option(options, err, [&](SynnaxOptions &o) {
        o.config.api_key = str_or(api_key, "");
        return CODE_OK;
    });
}

int32_t synnax_options_set_secure(
    SynnaxOptions *options,
    const int32_t secure,
    SynnaxError *err
) {
    return set_option(options, err, [&](SynnaxOptions &o) {
        o.config.secure = secure != 0;
        return CODE_OK;
    });
}

int32_t synnax_options_set_ca_cert(
    SynnaxOptions *options,
    const char *ca_cert,
    SynnaxError *err
) {
    return set_option(options, err, [&](SynnaxOptions &o) {
        o.config.ca_cert = str_or(ca_cert, "");
        return CODE_OK;
    });
}

int32_t synnax_options_set_max_retries(
    SynnaxOptions *options,
    const uint32_t max_retries,
    SynnaxError *err
) {
    return set_option(options, err, [&](SynnaxOptions &o) {
        o.config.max_retries = max_retries;
        return CODE_OK;
    });
}

int32_t synnax_options_set_clock_skew_threshold(
    SynnaxOptions *options,
    const int64_t clock_skew_threshold,
    SynnaxError *err
) {
    return set_option(options, err, [&](SynnaxOptions &o) {
        if (clock_skew_threshold <= 0)
            return validation_err(
                err,
                "clock skew threshold must be positive, got " +
                    std::to_string(clock_skew_threshold)
            );
        o.config.clock_skew_threshold = x::telem::TimeSpan(clock_skew_threshold);
        return CODE_OK;
    });
}

int32_t synnax_client_open(
    const SynnaxOptions *options,
    SynnaxClient **out_client,
    SynnaxError *err
) {
    clear_err(err);
    if (options == nullptr || out_client == nullptr)
        return validation_err(err, "null options or out_client");
    try {
        synnax::Config c = options->config;
        if (!c.secure.has_value()) c.secure = !c.ca_cert.empty();
        if (c.api_key.empty()) {
            if (options->username) c.username = *options->username;
            if (options->password) c.password = *options->password;
        } else if (
            !options->username.value_or("").empty() ||
            !options->password.value_or("").empty()
        )
            return validation_err(
                err,
                "give either an API key or a username and password, not both"
            );
        if (const auto tls_err = c.tls().second) {
            set_err(err, CODE_INTERNAL, tls_err.type(), tls_err.data());
            return CODE_INTERNAL;
        }

        auto wrapper = std::make_unique<SynnaxClient>(c);
        const auto state = wrapper->client.connectivity->check();
        if (state.status != synnax::connection::Status::CONNECTED) {
            const bool has_err = !state.error.ok();
            set_err(
                err,
                CODE_ERROR,
                has_err ? state.error.type() : std::string("sy.connection"),
                has_err ? state.error.data() : state.message
            );
            return CODE_ERROR;
        }
        if (const auto auth_err = wrapper->client.auth->authenticate()) {
            set_err(err, CODE_ERROR, auth_err.type(), auth_err.data());
            return CODE_ERROR;
        }
        *out_client = wrapper.release();
        return CODE_OK;
    } catch (const std::exception &e) {
        set_err(err, CODE_INTERNAL, "sy.internal", e.what());
        return CODE_INTERNAL;
    } catch (...) {
        set_err(err, CODE_INTERNAL, "sy.internal", "unknown exception");
        return CODE_INTERNAL;
    }
}

void synnax_client_close(SynnaxClient *client) {
    delete client;
}

const char *synnax_client_version(void) {
    return synnax::version::get();
}
