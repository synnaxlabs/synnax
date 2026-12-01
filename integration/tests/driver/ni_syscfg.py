#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""NI MAX configuration changes through the NI System Configuration C API."""

import ctypes
import platform
from types import TracebackType
from typing import Self

# Values from nisyscfg.h.
_IMPORT_MERGE_ITEMS = 0
_FILTER_MODE_MATCH_VALUES_ALL = 1
_FILTER_IS_SIMULATED = 16814080
_EXPERT_USER_ALIAS = 16904192
_DELETE_ITEM_AND_ANY_DEPENDENCIES = 1
_END_OF_ENUM = 1
_STRING_LENGTH = 1024


class Session:
    """A session with NI System Configuration on the local system.

    :raises RuntimeError: If NI System Configuration returns an error status.
    """

    def __init__(self) -> None:
        windows = platform.system() == "Windows"
        self._lib = ctypes.CDLL("nisyscfg.dll" if windows else "libnisyscfg.so")
        self._handle = ctypes.c_void_p()
        self._check(
            "InitializeSession",
            self._lib.NISysCfgInitializeSession(
                None, None, None, 0, 1, 300_000, None, ctypes.byref(self._handle)
            ),
        )

    def __enter__(self) -> Self:
        return self

    def __exit__(
        self,
        exc_type: type[BaseException] | None,
        exc: BaseException | None,
        tb: TracebackType | None,
    ) -> None:
        self._lib.NISysCfgCloseHandle(self._handle)

    def _check(self, call: str, status: int) -> None:
        if status >= 0:
            return
        description = ctypes.c_char_p()
        self._lib.NISysCfgGetStatusDescription(
            self._handle, status, ctypes.byref(description)
        )
        text = (description.value or b"").decode(errors="replace")
        if description.value is not None:
            self._lib.NISysCfgFreeDetailedString(description)
        raise RuntimeError(f"NISysCfg{call} failed with status {status}: {text}")

    def export_config(self, path: str) -> None:
        """Exports the full NI MAX configuration to path, overwriting it."""
        self._check(
            "ExportConfiguration",
            self._lib.NISysCfgExportConfiguration(self._handle, path.encode(), b"", 1),
        )

    def import_config(self, path: str) -> None:
        """Merges the NI MAX configuration in path into the system.

        :raises RuntimeError: If the import returns any status but success.
        """
        details = ctypes.c_char_p()
        status = self._lib.NISysCfgImportConfiguration(
            self._handle,
            path.encode(),
            b"",
            _IMPORT_MERGE_ITEMS,
            ctypes.byref(details),
        )
        if details.value is not None:
            self._lib.NISysCfgFreeDetailedString(details)
        if status != 0:
            raise RuntimeError(
                f"NISysCfgImportConfiguration failed with status {status}"
            )

    def delete_simulated(self, alias: str) -> None:
        """Deletes the simulated device with the NI MAX alias, and its dependents.

        :raises RuntimeError: If no simulated device has the alias.
        """
        filt = ctypes.c_void_p()
        self._check(
            "CreateFilter",
            self._lib.NISysCfgCreateFilter(self._handle, ctypes.byref(filt)),
        )
        resources = ctypes.c_void_p()
        try:
            self._check(
                "SetFilterProperty",
                self._lib.NISysCfgSetFilterProperty(
                    filt, _FILTER_IS_SIMULATED, ctypes.c_int(1)
                ),
            )
            self._check(
                "FindHardware",
                self._lib.NISysCfgFindHardware(
                    self._handle,
                    _FILTER_MODE_MATCH_VALUES_ALL,
                    filt,
                    None,
                    ctypes.byref(resources),
                ),
            )
            while True:
                resource = ctypes.c_void_p()
                status = self._lib.NISysCfgNextResource(
                    self._handle, resources, ctypes.byref(resource)
                )
                if status == _END_OF_ENUM:
                    break
                self._check("NextResource", status)
                try:
                    if self._alias(resource) == alias:
                        self._delete(resource)
                        return
                finally:
                    self._lib.NISysCfgCloseHandle(resource)
        finally:
            self._lib.NISysCfgCloseHandle(resources)
            self._lib.NISysCfgCloseHandle(filt)
        raise RuntimeError(f"Simulated device '{alias}' not found in NI MAX")

    def _alias(self, resource: ctypes.c_void_p) -> str:
        value = ctypes.create_string_buffer(_STRING_LENGTH)
        self._check(
            "GetResourceIndexedProperty",
            self._lib.NISysCfgGetResourceIndexedProperty(
                resource, _EXPERT_USER_ALIAS, 0, value
            ),
        )
        return value.value.decode()

    def _delete(self, resource: ctypes.c_void_p) -> None:
        details = ctypes.c_char_p()
        status = self._lib.NISysCfgDeleteResource(
            resource,
            _DELETE_ITEM_AND_ANY_DEPENDENCIES,
            None,
            ctypes.byref(details),
        )
        if details.value is not None:
            self._lib.NISysCfgFreeDetailedString(details)
        self._check("DeleteResource", status)
