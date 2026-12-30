// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package installation

import (
	"unsafe"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"golang.org/x/sys/windows"
)

// processStart returns when the process with the given ID started, or false when none
// runs. It reads the list of all processes, because only an administrator can open the
// process of a service.
func processStart(id uint32) (telem.TimeStamp, bool, error) {
	// Each pointer in the list points into buf.
	buf := make([]uint64, 1<<16)
	for {
		size := uint32(len(buf)) * uint32(unsafe.Sizeof(buf[0]))
		err := windows.NtQuerySystemInformation(
			windows.SystemProcessInformation,
			unsafe.Pointer(&buf[0]),
			size,
			&size,
		)
		if err == nil {
			break
		}
		if !errors.Is(err, windows.STATUS_INFO_LENGTH_MISMATCH) {
			return 0, false, err
		}
		buf = make([]uint64, 2*len(buf))
	}
	entry := unsafe.Pointer(&buf[0])
	for {
		info := (*windows.SYSTEM_PROCESS_INFORMATION)(entry)
		if uint32(info.UniqueProcessID) == id {
			created := windows.Filetime{
				LowDateTime:  uint32(info.CreateTime),
				HighDateTime: uint32(info.CreateTime >> 32),
			}
			return telem.TimeStamp(created.Nanoseconds()), true, nil
		}
		if info.NextEntryOffset == 0 {
			return 0, false, nil
		}
		entry = unsafe.Add(entry, info.NextEntryOffset)
	}
}
