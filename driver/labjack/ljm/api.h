// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <memory>
#include <string>
#include <utility>

#include "x/cpp/errors/errors.h"
#include "x/cpp/lib/lib.h"
#include "x/cpp/os/os.h"

#include "driver/errors/errors.h"
#include "driver/labjack/ljm/LabJackM.h"

namespace driver::labjack::ljm {
#if defined(__APPLE__)
inline const std::string LJM_LIBRARY_NAME = "/usr/local/lib/libLabJackM.dylib";
#elif defined(_WIN32)
inline const std::string LJM_LIBRARY_NAME = "LabjackM.dll";
#else
inline const std::string LJM_LIBRARY_NAME = "libLabJackM.so";
#endif

inline const LibraryInfo LIBRARY_INFO = {
    .name = "LabJack LJM shared",
    .url = "https://support.labjack.com/docs/"
           "ljm-software-installer-downloads-t4-t7-t8-digit",
    .lazy = true,
};

inline const auto LOAD_ERROR = errors::missing_lib(LIBRARY_INFO);

/// @brief API wrapped on top of LJM functions that the Synnax driver requires.
class API {
    /// @brief Function pointers to the LJM functions.
    struct FunctionPointers {
        decltype(&LJM_eStreamRead) eStreamRead;
        decltype(&LJM_eStreamStop) eStreamStop;
        decltype(&LJM_eWriteAddress) eWriteAddress;
        decltype(&LJM_eWriteAddresses) eWriteAddresses;
        decltype(&LJM_eWriteName) eWriteName;
        decltype(&LJM_NamesToAddresses) NamesToAddresses;
        decltype(&LJM_ErrorToString) ErrorToString;
        decltype(&LJM_eWriteNames) eWriteNames;
        decltype(&LJM_ListAll) ListAll;
        decltype(&LJM_Open) Open;
        decltype(&LJM_Close) Close;
        decltype(&LJM_eReadNames) eReadNames;
        decltype(&LJM_eReadName) eReadName;
        decltype(&LJM_eStreamStart) eStreamStart;
        decltype(&LJM_TCVoltsToTemp) TCVoltsToTemp;
        decltype(&LJM_ReadLibraryConfigS) ReadLibraryConfigS;
        decltype(&LJM_WriteLibraryConfigS) WriteLibraryConfigS;
    };

    /// @brief Shared library handle.
    std::unique_ptr<x::lib::Shared> lib;
    FunctionPointers func_ptrs{};

    API(std::unique_ptr<x::lib::Shared> lib, const FunctionPointers &func_ptrs):
        lib(std::move(lib)), func_ptrs(func_ptrs) {}

public:
    /// @brief loads the LJM library.
    /// @returns x::lib::LOAD_ERROR when the library does not load, or when it lacks a
    /// function that the Driver calls.
    static std::pair<std::shared_ptr<API>, x::errors::Error>
    load(const std::string &library = LJM_LIBRARY_NAME) {
        auto lib = std::make_unique<x::lib::Shared>(library);
        if (!lib->load()) return {nullptr, LOAD_ERROR};
        FunctionPointers f{};
        std::string missing;
        const auto require = [&](auto &fn, const char *name) {
            if (!x::lib::resolve(*lib, fn, name) && missing.empty()) missing = name;
        };
        require(f.eStreamRead, "LJM_eStreamRead");
        require(f.eStreamStop, "LJM_eStreamStop");
        require(f.eWriteAddress, "LJM_eWriteAddress");
        require(f.eWriteAddresses, "LJM_eWriteAddresses");
        require(f.eWriteName, "LJM_eWriteName");
        require(f.NamesToAddresses, "LJM_NamesToAddresses");
        require(f.ErrorToString, "LJM_ErrorToString");
        require(f.eWriteNames, "LJM_eWriteNames");
        require(f.ListAll, "LJM_ListAll");
        require(f.Open, "LJM_Open");
        require(f.Close, "LJM_Close");
        require(f.eReadNames, "LJM_eReadNames");
        require(f.eReadName, "LJM_eReadName");
        require(f.eStreamStart, "LJM_eStreamStart");
        require(f.TCVoltsToTemp, "LJM_TCVoltsToTemp");
        require(f.ReadLibraryConfigS, "LJM_ReadLibraryConfigS");
        require(f.WriteLibraryConfigS, "LJM_WriteLibraryConfigS");
        if (!missing.empty()) return {nullptr, errors::old_lib(LIBRARY_INFO, missing)};
        return {std::shared_ptr<API>(new API(std::move(lib), f)), x::errors::NIL};
    }

    [[nodiscard]] LJM_ERROR_RETURN e_stream_read(
        const int dev_handle,
        double *data,
        int *dev_scan_backlog,
        int *ljm_scan_backlog
    ) const {
        return this->func_ptrs
            .eStreamRead(dev_handle, data, dev_scan_backlog, ljm_scan_backlog);
    }

    [[nodiscard]] LJM_ERROR_RETURN e_stream_stop(const int dev_handle) const {
        return this->func_ptrs.eStreamStop(dev_handle);
    }

    [[nodiscard]] LJM_ERROR_RETURN e_write_addr(
        const int dev_handle,
        const int addr,
        const int type,
        const double value
    ) const {
        return this->func_ptrs.eWriteAddress(dev_handle, addr, type, value);
    }

    [[nodiscard]] LJM_ERROR_RETURN e_write_addrs(
        const int dev_handle,
        const int num_frames,
        const int *addrs,
        const int *types,
        const double *values,
        int *error_addr
    ) const {
        return this->func_ptrs
            .eWriteAddresses(dev_handle, num_frames, addrs, types, values, error_addr);
    }

    [[nodiscard]] LJM_ERROR_RETURN
    e_write_name(const int dev_handle, const char *name, const double value) const {
        return this->func_ptrs.eWriteName(dev_handle, name, value);
    }

    [[nodiscard]] LJM_ERROR_RETURN names_to_addrs(
        const int num_frames,
        const char **names,
        int *addrs,
        int *types
    ) const {
        return this->func_ptrs.NamesToAddresses(num_frames, names, addrs, types);
    }

    LJM_VOID_RETURN err_to_string(const int err_code, char *err_string) const {
        this->func_ptrs.ErrorToString(err_code, err_string);
    }

    [[nodiscard]] LJM_ERROR_RETURN e_write_names(
        const int dev_handle,
        const int num_frames,
        const char **names,
        const double *values,
        int *err_addr
    ) const {
        return this->func_ptrs
            .eWriteNames(dev_handle, num_frames, names, values, err_addr);
    }

    [[nodiscard]] LJM_ERROR_RETURN list_all(
        const int dev_type,
        const int conn_type,
        int *num_found,
        int *dev_types,
        int *conn_types,
        int *serial_numbers,
        int *a_ip_addrs
    ) const {
        return this->func_ptrs.ListAll(
            dev_type,
            conn_type,
            num_found,
            dev_types,
            conn_types,
            serial_numbers,
            a_ip_addrs
        );
    }

    [[nodiscard]] LJM_ERROR_RETURN open(
        const int dev_type,
        const int conn_type,
        const char *id,
        int *dev_handle
    ) const {
        return func_ptrs.Open(dev_type, conn_type, id, dev_handle);
    }

    [[nodiscard]] LJM_ERROR_RETURN close(const int dev_handle) const {
        return func_ptrs.Close(dev_handle);
    }

    [[nodiscard]] LJM_ERROR_RETURN e_read_names(
        const int dev_handle,
        const int num_frames,
        const char **a_names,
        double *a_values,
        int *err_addr
    ) const {
        return this->func_ptrs
            .eReadNames(dev_handle, num_frames, a_names, a_values, err_addr);
    }

    [[nodiscard]] LJM_ERROR_RETURN
    e_read_name(const int dev_handle, const char *name, double *value) const {
        return this->func_ptrs.eReadName(dev_handle, name, value);
    }

    [[nodiscard]] LJM_ERROR_RETURN e_stream_start(
        const int dev_handle,
        const int scans_per_read,
        const int num_addrs,
        const int *scan_list,
        double *scan_rate
    ) const {
        return this->func_ptrs
            .eStreamStart(dev_handle, scans_per_read, num_addrs, scan_list, scan_rate);
    }

    [[nodiscard]] LJM_ERROR_RETURN tc_volts_to_temp(
        const int tc_type,
        const double tc_volts,
        const double cj_temp_k,
        double *tc_temp_k
    ) const {
        return this->func_ptrs.TCVoltsToTemp(tc_type, tc_volts, cj_temp_k, tc_temp_k);
    }

    [[nodiscard]] LJM_ERROR_RETURN
    read_library_config(const char *parameter, double *value) const {
        return this->func_ptrs.ReadLibraryConfigS(parameter, value);
    }

    [[nodiscard]] LJM_ERROR_RETURN
    write_library_config(const char *parameter, const double value) const {
        return this->func_ptrs.WriteLibraryConfigS(parameter, value);
    }
};
}
