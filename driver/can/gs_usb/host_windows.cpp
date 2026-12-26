// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <array>
#include <atomic>
#include <chrono>
#include <cstddef>
#include <cstdint>
#include <cwchar>
#include <filesystem>
#include <functional>
#include <iterator>
#include <memory>
#include <mutex>
#include <optional>
#include <shared_mutex>
#include <span>
#include <string>
#include <system_error>
#include <tuple>
#include <utility>
#include <vector>

// clang-format off
// The other headers must be included after windows.h, and initguid.h makes devpkey.h
// define its keys.
#include <windows.h>
#include <initguid.h>
#include <cfgmgr32.h>
#include <combaseapi.h>
#include <devpkey.h>
#include <winusb.h>
// clang-format on

#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"

#include "driver/can/gs_usb/host.h"
#include "driver/can/gs_usb/instance.h"
#include "driver/can/gs_usb/usb.h"
#include "driver/transport/errors.h"

namespace driver::can::gs_usb {
namespace {
/// @brief READS is the number of reads that wait on an adapter at once. Each takes one
/// frame, so the Driver can pause for about 28 ms on a full bus at 1 Mbit/s.
constexpr std::size_t READS = 256;
/// @brief WRITES is the number of writes that an adapter can have in progress.
constexpr std::size_t WRITES = 32;
/// @brief CONTROL_TIMEOUT is the longest that a control request takes, in ms.
constexpr ULONG CONTROL_TIMEOUT = 1'000;

/// @returns s as UTF-8.
std::string utf8(const std::wstring &s) {
    const auto u8 = std::filesystem::path(s).u8string();
    return {u8.begin(), u8.end()};
}

/// @returns the error of type with the text of Windows for code.
x::errors::Error
failed(const DWORD code, const x::errors::Error &type = transport::UNREACHABLE_ERROR) {
    return x::errors::Error(
        type,
        std::system_category().message(static_cast<int>(code))
    );
}

/// @returns the error of each call on a device that Windows removes.
x::errors::Error removed() {
    return x::errors::Error(
        transport::UNREACHABLE_ERROR,
        "Windows is removing the adapter."
    );
}

/// @returns the strings of a list that ends with an empty one.
std::vector<std::wstring> split(const std::vector<wchar_t> &list) {
    std::vector<std::wstring> out;
    for (auto it = list.begin(); it != list.end() && *it != L'\0';) {
        const auto end = std::find(it, list.end(), L'\0');
        out.emplace_back(it, end);
        if (end == list.end()) break;
        it = end + 1;
    }
    return out;
}

/// @brief reads a list whose size get_size gives and whose strings get gives. It asks
/// again when the list grows between the two.
std::pair<std::vector<std::wstring>, CONFIGRET>
read_list(const auto &get_size, const auto &get) {
    while (true) {
        ULONG size = 0;
        if (const auto code = get_size(&size); code != CR_SUCCESS) return {{}, code};
        std::vector<wchar_t> list(size);
        const auto code = get(list.data(), size);
        if (code == CR_BUFFER_SMALL) continue;
        if (code != CR_SUCCESS) return {{}, code};
        return {split(list), CR_SUCCESS};
    }
}

/// @returns the string property key of node, or nothing when it has none.
std::optional<std::wstring> property(const DEVINST node, const DEVPROPKEY &key) {
    std::array<wchar_t, 256> buf{};
    ULONG size = sizeof(buf) - sizeof(wchar_t);
    DEVPROPTYPE type = 0;
    if (CM_Get_DevNode_PropertyW(
            node,
            &key,
            &type,
            reinterpret_cast<BYTE *>(buf.data()),
            &size,
            0
        ) != CR_SUCCESS ||
        type != DEVPROP_TYPE_STRING || buf[0] == L'\0')
        return std::nullopt;
    return std::wstring(buf.data());
}

/// @returns the GUIDs of the device interfaces that the WinUSB driver gives node.
std::vector<std::wstring> interface_guids(const DEVINST node) {
    HKEY key = nullptr;
    if (CM_Open_DevNode_Key(
            node,
            KEY_READ,
            0,
            RegDisposition_OpenExisting,
            &key,
            CM_REGISTRY_HARDWARE
        ) != CR_SUCCESS)
        return {};
    std::vector<std::wstring> guids;
    for (const auto *name: {L"DeviceInterfaceGUIDs", L"DeviceInterfaceGUID"}) {
        // The last characters stay zero, which ends a list that has no end.
        std::vector<wchar_t> list(1024);
        auto size = static_cast<DWORD>((list.size() - 2) * sizeof(wchar_t));
        DWORD type = 0;
        if (RegQueryValueExW(
                key,
                name,
                nullptr,
                &type,
                reinterpret_cast<BYTE *>(list.data()),
                &size
            ) == ERROR_SUCCESS &&
            (type == REG_MULTI_SZ || type == REG_SZ))
            std::ranges::move(split(list), std::back_inserter(guids));
    }
    RegCloseKey(key);
    return guids;
}

/// @returns the path that opens the device node with the instance ID id, or an empty
/// one when the WinUSB driver does not have it.
std::string device_path(const DEVINST node, std::wstring id) {
    const auto service = property(node, DEVPKEY_Device_Service);
    if (!service.has_value() || _wcsicmp(service->c_str(), L"WinUSB") != 0) return "";
    for (const auto &text: interface_guids(node)) {
        GUID guid{};
        if (FAILED(CLSIDFromString(text.c_str(), &guid))) continue;
        const auto [paths, code] = read_list(
            [&](ULONG *size) {
                return CM_Get_Device_Interface_List_SizeW(
                    size,
                    &guid,
                    id.data(),
                    CM_GET_DEVICE_INTERFACE_LIST_PRESENT
                );
            },
            [&](wchar_t *list, const ULONG size) {
                return CM_Get_Device_Interface_ListW(
                    &guid,
                    id.data(),
                    list,
                    size,
                    CM_GET_DEVICE_INTERFACE_LIST_PRESENT
                );
            }
        );
        if (code == CR_SUCCESS && !paths.empty()) return utf8(paths.front());
    }
    return "";
}

/// @returns the instance ID of node, or an empty one when it left the host.
std::wstring instance_id(const DEVINST node) {
    std::array<wchar_t, MAX_DEVICE_ID_LEN + 1> buf{};
    if (CM_Get_Device_IDW(node, buf.data(), MAX_DEVICE_ID_LEN, 0) != CR_SUCCESS)
        return {};
    return buf.data();
}

/// @brief HandleCloser closes a handle of Windows.
struct HandleCloser {
    using pointer = HANDLE;
    void operator()(HANDLE handle) const { CloseHandle(handle); }
};
using Handle = std::unique_ptr<HANDLE, HandleCloser>;

/// @brief Operation is a read or a write that Windows does in the background.
struct Operation {
    Handle event{CreateEventW(nullptr, TRUE, FALSE, nullptr)};
    OVERLAPPED overlapped{};
    std::array<std::uint8_t, MAX_TRANSFER> buffer{};
    bool pending = false;
};

/// @brief Ring is the operations on one pipe of a device, in the order that they end.
template<std::size_t N>
class Ring {
    std::array<Operation, N> operations;
    std::size_t next = 0;

public:
    /// @returns the oldest operation, or one that never started.
    Operation &front() { return this->operations.at(this->next); }

    /// @returns true when the newest operation ended, and so did each one before it.
    [[nodiscard]] bool used_up() const {
        const auto &newest = this->operations.at((this->next + N - 1) % N);
        return HasOverlappedIoCompleted(&newest.overlapped);
    }

    void advance() { this->next = (this->next + 1) % N; }

    /// @brief starts the front operation with call, WinUsb_ReadPipe or
    /// WinUsb_WritePipe, on size bytes of its buffer.
    x::errors::Error start(
        const auto &call,
        WINUSB_INTERFACE_HANDLE usb,
        const UCHAR pipe,
        const std::size_t size
    ) {
        auto &op = this->front();
        op.overlapped = {.hEvent = op.event.get()};
        const auto started = call(
            usb,
            pipe,
            op.buffer.data(),
            static_cast<ULONG>(size),
            nullptr,
            &op.overlapped
        );
        if (const auto code = GetLastError();
            started == FALSE && code != ERROR_IO_PENDING)
            return failed(code);
        op.pending = true;
        this->advance();
        return x::errors::NIL;
    }

    /// @brief waits up to timeout for the front operation to end.
    /// @returns the number of bytes it moved, or nothing when it did not end.
    std::pair<std::optional<std::size_t>, x::errors::Error>
    finish(WINUSB_INTERFACE_HANDLE usb, const x::telem::TimeSpan timeout) {
        auto &op = this->front();
        const auto wait = std::chrono::ceil<std::chrono::milliseconds>(
            timeout.chrono()
        );
        const auto status = WaitForSingleObject(
            op.event.get(),
            static_cast<DWORD>(wait.count())
        );
        if (status == WAIT_TIMEOUT) return {std::nullopt, x::errors::NIL};
        if (status != WAIT_OBJECT_0) return {std::nullopt, failed(GetLastError())};
        op.pending = false;
        DWORD size = 0;
        if (WinUsb_GetOverlappedResult(usb, &op.overlapped, &size, FALSE) == FALSE)
            return {std::nullopt, failed(GetLastError())};
        return {size, x::errors::NIL};
    }

    /// @brief ends each operation on pipe, since Windows uses its memory until then.
    void cancel(WINUSB_INTERFACE_HANDLE usb, const UCHAR pipe) {
        WinUsb_AbortPipe(usb, pipe);
        for (auto &op: this->operations) {
            DWORD size = 0;
            if (op.pending)
                WinUsb_GetOverlappedResult(usb, &op.overlapped, &size, TRUE);
            op.pending = false;
        }
    }
};

/// @brief WinUSBDevice is a device that the WinUSB driver has. It closes itself when
/// Windows asks to remove it, since an open handle stops the removal.
class WinUSBDevice final : public Device {
    Handle file;
    WINUSB_INTERFACE_HANDLE usb = nullptr;
    UCHAR in = 0;
    UCHAR out = 0;
    Ring<READS> reads;
    /// @brief writes_mu guards writes, since the ports of several channels write.
    std::mutex writes_mu;
    Ring<WRITES> writes;
    HCMNOTIFICATION notification = nullptr;
    /// @brief mu keeps the calls on the device apart from its close. Each call holds it
    /// shared, and the close holds it alone.
    std::shared_mutex mu;
    /// @brief closing is true once the device starts to close, so that each later call
    /// fails at once.
    std::atomic<bool> closing = false;
    /// @brief close_mu keeps a start and the closes apart, since Windows can ask for a
    /// removal at any time.
    std::mutex close_mu;
    /// @brief release_mu guards release, and each call of release holds it.
    std::mutex release_mu;
    std::function<void(const x::errors::Error &)> release;

    /// @brief closes the device when Windows asks to remove it, or removes it. The
    /// device works until Windows removes it, so the owner releases it first.
    static DWORD CALLBACK changed(
        HCMNOTIFICATION,
        PVOID context,
        const CM_NOTIFY_ACTION action,
        PCM_NOTIFY_EVENT_DATA,
        DWORD
    ) {
        auto *device = static_cast<WinUSBDevice *>(context);
        if (action == CM_NOTIFY_ACTION_DEVICEQUERYREMOVE ||
            action == CM_NOTIFY_ACTION_DEVICEREMOVEPENDING)
            device->let_go();
        if (action == CM_NOTIFY_ACTION_DEVICEQUERYREMOVE ||
            action == CM_NOTIFY_ACTION_DEVICEREMOVEPENDING ||
            action == CM_NOTIFY_ACTION_DEVICEREMOVECOMPLETE)
            device->shut();
        return ERROR_SUCCESS;
    }

    /// @brief calls release, unless the device is closing.
    void let_go() {
        std::lock_guard lock(this->release_mu);
        if (this->release != nullptr && !this->closing) this->release(removed());
    }

    /// @brief ends the transfers in progress and closes the device. Each later call
    /// fails.
    void shut() {
        std::lock_guard closes(this->close_mu);
        this->closing = true;
        // Ends the waits of the calls in progress, so that they let go of mu.
        if (this->usb != nullptr)
            for (const auto pipe: {this->in, this->out})
                if (pipe != 0) WinUsb_AbortPipe(this->usb, pipe);
        std::unique_lock lock(this->mu);
        if (this->usb != nullptr) {
            this->reads.cancel(this->usb, this->in);
            this->writes.cancel(this->usb, this->out);
            WinUsb_Free(this->usb);
            this->usb = nullptr;
        }
        this->file.reset();
    }

    /// @brief does the control request of type with data.
    std::pair<std::size_t, x::errors::Error> control(
        const UCHAR type,
        const std::uint8_t request,
        const std::uint16_t value,
        const std::span<std::uint8_t> data
    ) const {
        const WINUSB_SETUP_PACKET setup{
            .RequestType = type,
            .Request = request,
            .Value = value,
            .Index = 0,
            .Length = static_cast<USHORT>(data.size()),
        };
        ULONG size = 0;
        if (WinUsb_ControlTransfer(
                this->usb,
                setup,
                data.data(),
                setup.Length,
                &size,
                nullptr
            ) == FALSE)
            return {0, failed(GetLastError())};
        return {size, x::errors::NIL};
    }

public:
    explicit WinUSBDevice(Handle file): file(std::move(file)) {}

    ~WinUSBDevice() override {
        // Waits for the callback that runs.
        if (this->notification != nullptr)
            CM_Unregister_Notification(this->notification);
        this->shut();
    }

    WinUSBDevice(const WinUSBDevice &) = delete;
    WinUSBDevice &operator=(const WinUSBDevice &) = delete;

    /// @brief finds the pipes of the device, and starts to read from it.
    x::errors::Error start() {
        std::lock_guard closes(this->close_mu);
        CM_NOTIFY_FILTER filter{};
        filter.cbSize = sizeof(filter);
        filter.FilterType = CM_NOTIFY_FILTER_TYPE_DEVICEHANDLE;
        filter.u.DeviceHandle.hTarget = this->file.get();
        if (const auto code = CM_Register_Notification(
                &filter,
                this,
                &WinUSBDevice::changed,
                &this->notification
            );
            code != CR_SUCCESS)
            return failed(CM_MapCrToWin32Err(code, ERROR_GEN_FAILURE));
        if (WinUsb_Initialize(this->file.get(), &this->usb) == FALSE)
            return failed(GetLastError());
        USB_INTERFACE_DESCRIPTOR descriptor{};
        if (WinUsb_QueryInterfaceSettings(this->usb, 0, &descriptor) == FALSE)
            return failed(GetLastError());
        for (UCHAR i = 0; i < descriptor.bNumEndpoints; i++) {
            WINUSB_PIPE_INFORMATION pipe{};
            if (WinUsb_QueryPipe(this->usb, 0, i, &pipe) == FALSE)
                return failed(GetLastError());
            if (pipe.PipeType != UsbdPipeTypeBulk) continue;
            (USB_ENDPOINT_DIRECTION_IN(pipe.PipeId) ? this->in
                                                    : this->out) = pipe.PipeId;
        }
        if (this->in == 0 || this->out == 0) return failed(ERROR_BAD_DEVICE);
        UCHAR raw = TRUE;
        UCHAR suspend = FALSE;
        ULONG timeout = CONTROL_TIMEOUT;
        // With raw reads, a read can start while others wait. An adapter that the host
        // suspends takes its controllers off the bus.
        if (WinUsb_SetPipePolicy(this->usb, this->in, RAW_IO, sizeof(raw), &raw) ==
                FALSE ||
            WinUsb_SetPowerPolicy(this->usb, AUTO_SUSPEND, sizeof(suspend), &suspend) ==
                FALSE ||
            WinUsb_SetPipePolicy(
                this->usb,
                0,
                PIPE_TRANSFER_TIMEOUT,
                sizeof(timeout),
                &timeout
            ) == FALSE)
            return failed(GetLastError());
        for (std::size_t i = 0; i < READS; i++)
            if (const auto err = this->reads.start(
                    WinUsb_ReadPipe,
                    this->usb,
                    this->in,
                    MAX_TRANSFER
                ))
                return err;
        return x::errors::NIL;
    }

    x::errors::Error send(
        const std::uint8_t request,
        const std::uint16_t value,
        const std::span<const std::uint8_t> data
    ) override {
        constexpr UCHAR TO_INTERFACE = 0x41;
        std::vector copy(data.begin(), data.end());
        std::shared_lock lock(this->mu);
        if (this->closing) return removed();
        return this->control(TO_INTERFACE, request, value, copy).second;
    }

    std::pair<std::size_t, x::errors::Error> receive(
        const std::uint8_t request,
        const std::uint16_t value,
        const std::span<std::uint8_t> out
    ) override {
        constexpr UCHAR FROM_INTERFACE = 0xC1;
        std::shared_lock lock(this->mu);
        if (this->closing) return {0, removed()};
        return this->control(FROM_INTERFACE, request, value, out);
    }

    std::pair<Read, x::errors::Error>
    read(const std::span<std::uint8_t> out, const x::telem::TimeSpan timeout) override {
        std::shared_lock lock(this->mu);
        if (this->closing) return {{}, removed()};
        const auto &op = this->reads.front();
        const auto [size, err] = this->reads.finish(this->usb, timeout);
        if (this->closing) return {{}, removed()};
        if (err || !size.has_value()) return {{}, err};
        const bool starved = this->reads.used_up();
        std::copy_n(op.buffer.begin(), *size, out.begin());
        const auto start_err = this->reads.start(
            WinUsb_ReadPipe,
            this->usb,
            this->in,
            MAX_TRANSFER
        );
        return {{.size = *size, .starved = starved}, start_err};
    }

    void
    on_remove_request(std::function<void(const x::errors::Error &)> release) override {
        std::lock_guard lock(this->release_mu);
        this->release = std::move(release);
    }

    x::errors::Error write(
        const std::span<const std::uint8_t> transfer,
        const x::telem::TimeSpan timeout
    ) override {
        std::lock_guard lock(this->writes_mu);
        std::shared_lock device(this->mu);
        if (this->closing) return removed();
        auto &op = this->writes.front();
        if (op.pending) {
            const auto [size, err] = this->writes.finish(this->usb, timeout);
            if (this->closing) return removed();
            if (err) return err;
            if (!size.has_value()) return failed(WAIT_TIMEOUT);
        }
        std::ranges::copy(transfer, op.buffer.begin());
        return this->writes
            .start(WinUsb_WritePipe, this->usb, this->out, transfer.size());
    }
};

/// @brief WinUSBHost finds devices with the configuration manager of Windows.
class WinUSBHost final : public Host {
public:
    std::pair<std::vector<Listed>, x::errors::Error> list() override {
        constexpr ULONG FILTER = CM_GETIDLIST_FILTER_ENUMERATOR |
                                 CM_GETIDLIST_FILTER_PRESENT;
        const auto [ids, code] = read_list(
            [](ULONG *size) {
                return CM_Get_Device_ID_List_SizeW(size, L"USB", FILTER);
            },
            [](wchar_t *list, const ULONG size) {
                return CM_Get_Device_ID_ListW(L"USB", list, size, FILTER);
            }
        );
        if (code != CR_SUCCESS)
            return {
                {},
                failed(
                    CM_MapCrToWin32Err(code, ERROR_GEN_FAILURE),
                    transport::CRITICAL_ERROR
                ),
            };
        std::vector<Listed> found;
        for (auto id: ids) {
            const auto instance = parse_instance(utf8(id));
            if (!instance.has_value() || !instance->speaks_gs_usb()) continue;
            DEVINST node = 0;
            if (CM_Locate_DevNodeW(&node, id.data(), CM_LOCATE_DEVNODE_NORMAL) !=
                CR_SUCCESS)
                continue;
            ULONG status = 0;
            ULONG problem = 0;
            // A disabled adapter cannot open, as one that left the host.
            if (CM_Get_DevNode_Status(&status, &problem, node, 0) == CR_SUCCESS &&
                (status & DN_HAS_PROBLEM) != 0 && problem == CM_PROB_DISABLED)
                continue;
            auto serial = instance->serial;
            auto device = node;
            if (instance->interface_number.has_value()) {
                // The part of a composite device does not have its serial number.
                if (CM_Get_Parent(&device, node, 0) != CR_SUCCESS) continue;
                const auto parent = parse_instance(utf8(instance_id(device)));
                serial = parent.has_value() ? parent->serial : std::nullopt;
            } else if (
                const auto service = property(node, DEVPKEY_Device_Service);
                service.has_value() && _wcsicmp(service->c_str(), L"usbccgp") == 0
            )
                continue; // The list has each part of a composite device too.
            Listed listed{.path = device_path(node, id), .serial = serial};
            if (const auto product = property(
                    device,
                    DEVPKEY_Device_BusReportedDeviceDesc
                ))
                listed.product = utf8(*product);
            found.push_back(std::move(listed));
        }
        return {std::move(found), x::errors::NIL};
    }

    std::pair<std::unique_ptr<Device>, x::errors::Error>
    open(const std::string &path) override {
        Handle file(CreateFileW(
            std::filesystem::path(std::u8string(path.begin(), path.end())).c_str(),
            GENERIC_READ | GENERIC_WRITE,
            FILE_SHARE_READ | FILE_SHARE_WRITE,
            nullptr,
            OPEN_EXISTING,
            FILE_FLAG_OVERLAPPED,
            nullptr
        ));
        if (file.get() == INVALID_HANDLE_VALUE) {
            const auto code = GetLastError();
            std::ignore = file.release();
            const bool busy = code == ERROR_ACCESS_DENIED ||
                              code == ERROR_SHARING_VIOLATION;
            return {
                nullptr,
                failed(code, busy ? BUSY_ERROR : transport::UNREACHABLE_ERROR),
            };
        }
        auto device = std::make_unique<WinUSBDevice>(std::move(file));
        if (const auto err = device->start()) return {nullptr, err};
        return {std::move(device), x::errors::NIL};
    }
};
}

std::shared_ptr<Host> create_host() {
    return std::make_shared<WinUSBHost>();
}
}
