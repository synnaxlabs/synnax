// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/channel/Details.css";

import { type channel, type resource, status } from "@synnaxlabs/client";
import { Text } from "@synnaxlabs/lyra/text";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import { Resource } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { Address } from "@/feature/channel/Address";
import { useDeviceFault } from "@/feature/channel/DeviceFaults";
import { summarize } from "@/feature/channel/sources";
import { Channel } from "@/platform/channel";
import { CSS } from "@/platform/css";

const B = "channel-details";

export interface DetailsProps {
  points: readonly channel.Point[];
  /** Leaves out the device. */
  hideDevice?: boolean;
  /** Leaves out the port. */
  hidePort?: boolean;
}

/**
 * The device and the port of a channel, for the end of its line in a toolbar. They are
 * as gray as its value, so the names stand out. The device gives up its room first, and
 * tooltips give what the line leaves out.
 */
export const Details = ({
  points,
  hideDevice = false,
  hidePort = false,
}: DetailsProps): ReactElement | null => {
  const summary = summarize<resource.ID, channel.Point>(points);
  const ids = (summary?.places ?? []).flatMap(({ device }) => device ?? []);
  const { data: devices } = Resource.useResultMultiple(
    ids.length === 0 ? null : { ids },
  );
  const fault = useDeviceFault(summary?.device);
  if (summary == null) return null;
  const nameOf = (id?: resource.ID): string =>
    devices?.find(({ id: { type, key } }) => type === id?.type && key === id.key)
      ?.name ?? "";
  const { address, disabled, spread, places } = summary;
  // The count of several devices takes the place of a name.
  const device = spread ? address : nameOf(summary.device);
  const port = spread ? "" : address;
  const all = places
    .map((place) => [nameOf(place.device), place.address].filter(Boolean).join(" "))
    .join(", ");
  const noted = disabled ? `${all}, disabled in its task` : all;
  const full = fault == null ? noted : `${noted}: ${fault.message}`;
  return (
    <>
      {!hideDevice && device !== "" && (
        <Tooltip.Dialog location="right">
          <Text.Text level="small">{full}</Text.Text>
          <span
            className={CSS.cls(
              CSS.BE(B, "device"),
              disabled && CSS.BEM(B, "device", "disabled"),
            )}
          >
            <Text.Text
              el="span"
              level="small"
              color={9}
              status={status.keepVariants(fault?.variant, ["warning", "error"])}
              overflow="fade"
            >
              {device}
            </Text.Text>
          </span>
        </Tooltip.Dialog>
      )}
      {!hidePort && port !== "" && (
        <Tooltip.Dialog location="right">
          <Text.Text level="small">{full}</Text.Text>
          <span
            className={CSS.cls(
              CSS.BE(B, "port"),
              Channel.isLongAddress(port) && CSS.BEM(B, "port", "long"),
              disabled && CSS.BEM(B, "port", "disabled"),
            )}
          >
            <Address address={port} color={9} />
          </span>
        </Tooltip.Dialog>
      )}
    </>
  );
};
