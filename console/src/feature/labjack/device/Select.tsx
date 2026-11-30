// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { HARDWARE, TYPED_HARDWARE } from "@/feature/labjack/device/hardware";
import {
  TYPED_SOURCE,
  useTypedNoneSelectedSource,
} from "@/feature/labjack/device/SelectTyped";
import { MAKE } from "@/feature/labjack/device/types";
import { FLAGS } from "@/flags";
import { Device } from "@/platform/device";

const EMPTY_CONTENT = "No LabJack devices connected";

const SOURCE = FLAGS.typedLabJackDevices ? TYPED_SOURCE : undefined;
/** The hardware whose configure form opens for a device in a task form. */
export const CONFIGURE_HARDWARE = FLAGS.typedLabJackDevices ? TYPED_HARDWARE : HARDWARE;

const useGenericNoneSelectedSource = (): undefined => undefined;

const useNoneSelectedSource = FLAGS.typedLabJackDevices
  ? useTypedNoneSelectedSource
  : useGenericNoneSelectedSource;

const useConnect = (): Device.SelectConnect => {
  const find = Device.useFindModal();
  return { title: HARDWARE.title, open: () => find({ hardware: CONFIGURE_HARDWARE }) };
};

export const useNoneSelected = (): Device.NoneSelectedParams => ({
  make: MAKE,
  emptyContent: EMPTY_CONTENT,
  connect: useConnect(),
  source: useNoneSelectedSource(),
});

export const Select = () => {
  const configure = Device.useConfigureModal();
  const connect = useConnect();
  return (
    <Device.Select
      source={SOURCE}
      onConfigure={(deviceKey) =>
        configure({ deviceKey, hardware: CONFIGURE_HARDWARE })
      }
      emptyContent={EMPTY_CONTENT}
      make={MAKE}
      icon={HARDWARE.icon}
      locationFormat={HARDWARE.location}
      connect={connect}
    />
  );
};
