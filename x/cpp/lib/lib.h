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

/// @brief loads a shared library, and unloads it on destruction.
class Shared {
    const std::string name;
    LibraryHandle handle = nullptr;

public:
    explicit Shared(std::string name): name(std::move(name)) {}

    Shared(const Shared &) = delete;
    Shared &operator=(const Shared &) = delete;

    ~Shared() {
        if (this->handle == nullptr) return;
#ifdef _WIN32
        ::FreeLibrary(this->handle);
#else
        ::dlclose(this->handle);
#endif
    }

    bool load() {
        if (this->handle != nullptr || this->name.empty()) return false;
#ifdef _WIN32
        this->handle = ::LoadLibraryA(this->name.c_str());
#else
        this->handle = ::dlopen(this->name.c_str(), RTLD_NOW | RTLD_GLOBAL);
#endif
        return this->handle != nullptr;
    }

    [[nodiscard]] const void *get_func_ptr(const std::string &func_name) const {
        if (this->handle == nullptr) return nullptr;
#ifdef _WIN32
        return ::GetProcAddress(this->handle, func_name.c_str());
#else
        return ::dlsym(this->handle, func_name.c_str());
#endif
    }
};

/// @brief points fn at the function of the library with the given name, or at nullptr
/// when the library has no such function.
/// @returns false when the library has no such function.
template<typename Function>
bool resolve(const Shared &lib, Function *&fn, const std::string &name) {
    fn = reinterpret_cast<Function *>(const_cast<void *>(lib.get_func_ptr(name)));
    return fn != nullptr;
}
}
