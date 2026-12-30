// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <array>
#include <memory>
#include <string>
#include <vector>

#ifdef _WIN32
#include <system_error>

#include <windows.h>
#endif

#include "driver/fips/fips.h"
#include "driver/fips/module.h"
#include "openssl/conf.h"
#include "openssl/core_names.h"
#include "openssl/crypto.h"
#include "openssl/err.h"
#include "openssl/evp.h"
#include "openssl/params.h"
#include "openssl/provider.h"

namespace driver::fips {
namespace {
/// @returns the error of an action that OpenSSL refused, with each reason it gives.
x::errors::Error load_error(const std::string &action) {
    std::string reasons;
    while (const auto code = ERR_get_error()) {
        const char *reason = ERR_reason_error_string(code);
        reasons += reasons.empty() ? ": " : ", ";
        reasons += reason == nullptr ? std::to_string(code) : reason;
    }
    return {LOAD_ERROR, "failed to " + action + reasons};
}

/// @brief loads the libraries that lie beside the module. Windows does not look for
/// them there, but uses a library that the process has loaded.
x::errors::Error load_libraries(const Module &module) {
#ifdef _WIN32
    for (const auto &file: module_files()) {
        const auto path = module.dir / file.name;
        if (path != module.file && LoadLibraryW(path.c_str()) == nullptr)
            return {
                LOAD_ERROR,
                "failed to load " + path.string() + ": " +
                    std::system_category().message(static_cast<int>(GetLastError()))
            };
    }
#endif
    return x::errors::NIL;
}

/// @brief loads the module with the settings that its setup wrote.
OSSL_PROVIDER *load_provider(const Module &module) {
    const std::unique_ptr<CONF, decltype(&NCONF_free)> conf(
        NCONF_new(nullptr),
        &NCONF_free
    );
    if (NCONF_load(conf.get(), module.config.string().c_str(), nullptr) != 1)
        return nullptr;
    const auto *settings = NCONF_get_section(conf.get(), "fips_sect");
    std::vector<OSSL_PARAM> params;
    for (int i = 0; i < sk_CONF_VALUE_num(settings); i++) {
        const auto *setting = sk_CONF_VALUE_value(settings, i);
        params.push_back(
            OSSL_PARAM_construct_utf8_string(setting->name, setting->value, 0)
        );
    }
    params.push_back(OSSL_PARAM_construct_end());
    if (OSSL_PROVIDER_set_default_search_path(nullptr, module.dir.string().c_str()) !=
        1)
        return nullptr;
    return OSSL_PROVIDER_load_ex(nullptr, "fips", params.data());
}
}

std::pair<std::string, x::errors::Error> load(const Module &module) {
    if (const auto err = load_libraries(module)) return {"", err};
    // The settings of the computer can load other providers.
    if (OPENSSL_init_crypto(OPENSSL_INIT_NO_LOAD_CONFIG, nullptr) != 1)
        return {"", load_error("start OpenSSL")};
    const auto *provider = load_provider(module);
    if (provider == nullptr) return {"", load_error("load the FIPS module")};
    // Reads and writes the formats of keys and certificates, with no cryptography.
    if (OSSL_PROVIDER_load(nullptr, "base") == nullptr)
        return {"", load_error("load the formats of keys")};
    if (EVP_default_properties_enable_fips(nullptr, 1) != 1)
        return {"", load_error("require the FIPS module")};
    if (OSSL_PROVIDER_available(nullptr, "default") == 1)
        return {
            "",
            {LOAD_ERROR, "the Driver used OpenSSL before it loaded the FIPS module"}
        };
    const char *name = nullptr;
    const char *version = nullptr;
    std::array params = {
        OSSL_PARAM_construct_utf8_ptr(
            OSSL_PROV_PARAM_NAME,
            const_cast<char **>(&name),
            0
        ),
        OSSL_PARAM_construct_utf8_ptr(
            OSSL_PROV_PARAM_VERSION,
            const_cast<char **>(&version),
            0
        ),
        OSSL_PARAM_construct_end(),
    };
    if (OSSL_PROVIDER_get_params(provider, params.data()) != 1 || name == nullptr ||
        version == nullptr)
        return {"", load_error("read the version of the FIPS module")};
    return {std::string(name) + " " + version, x::errors::NIL};
}
}
