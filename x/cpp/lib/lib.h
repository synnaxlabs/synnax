// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <string>
#include <utility>

#include "x/cpp/errors/errors.h"

#ifdef _WIN32
#include <windows.h>
typedef HMODULE LibraryHandle;
#else
#include <dlfcn.h>
using LibraryHandle = void *;
#endif

namespace x::lib {
inline const errors::Error BASE_ERROR = errors::SY.sub("shared");
inline const errors::Error LOAD_ERROR = BASE_ERROR.sub("load");

#ifdef _WIN32
/// Shared is a shared library loader and lifecycle manager implemented for
/// Windows.
class Shared {
    const std::string name;
    LibraryHandle handle = nullptr;

public:
    explicit Shared(const std::string &name): name(name) {}

    Shared(const Shared &) = delete;
    Shared &operator=(const Shared &) = delete;

    ~Shared() { this->unload(); }

    bool load() {
        if (this->handle != nullptr || name.empty()) return false;
        this->handle = ::LoadLibraryA(name.c_str());
        return this->handle != nullptr;
    }

    void unload() {
        if (this->handle == nullptr) return;
        ::FreeLibrary(this->handle);
    }

    const void *get_func_ptr(const std::string &name) const {
        if (this->handle == nullptr) return nullptr;
        return ::GetProcAddress(this->handle, name.c_str());
    }
};
#else

/// Lib is a shared library loader and lifecycle manager implemented for POSIX
/// compliant systems.
class Shared {
    const std::string name;
    LibraryHandle handle = nullptr;

public:
    explicit Shared(std::string name): name(std::move(name)) {}

    Shared(const Shared &) = delete;
    Shared &operator=(const Shared &) = delete;

    ~Shared() { this->unload(); }

    bool load() {
        if (this->handle != nullptr || name.empty()) return false;
        this->handle = ::dlopen(name.c_str(), RTLD_NOW | RTLD_GLOBAL);
        // Don't log error if specific hardware driver libraries are
        // not installed. Downstream code handles this gracefully.
        return this->handle != nullptr;
    }

    void unload() {
        if (this->handle == nullptr) return;
        ::dlclose(this->handle);
        this->handle = nullptr;
    }

    [[nodiscard]] const void *get_func_ptr(const std::string &lib_name) const {
        if (this->handle == nullptr) return nullptr;
        return ::dlsym(this->handle, lib_name.c_str());
    }
};
#endif

/// @brief points fn at the function of the library with the given name, or at nullptr
/// when the library has no such function.
/// @returns false when the library has no such function.
template<typename Function>
bool resolve(const Shared &lib, Function *&fn, const std::string &name) {
    fn = reinterpret_cast<Function *>(const_cast<void *>(lib.get_func_ptr(name)));
    return fn != nullptr;
}
}
