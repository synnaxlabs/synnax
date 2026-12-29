// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/disk/Overview.css";

import { Flex } from "@synnaxlabs/lyra/flex";
import { Text } from "@synnaxlabs/lyra/text";
import { Status } from "@synnaxlabs/pluto";
import { Size } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { type Disk, OTHER_COLOR } from "@/feature/disk/data";
import { colored, type LightProps, OTHER } from "@/feature/disk/marks";
import { Stack } from "@/feature/disk/Stack";
import { CSS } from "@/platform/css";
import { Retention } from "@/platform/retention";
import { SavedData } from "@/platform/saved-data";

const B = "disk-overview";

export interface OverviewProps extends LightProps {
  disk: Disk;
  /** Why the sizes did not load again. */
  error?: Error;
  retry: () => void;
  forecast: Retention.TrendResult;
}

/** Shows how full the disk is, when it fills, and what fills it over time. */
export const Overview = ({
  disk: { tops, total, deleted, stored, space },
  error,
  retry,
  forecast,
  lit,
  onLight,
}: OverviewProps): ReactElement => {
  const segments = tops.map(({ key, name, size, color }) => ({
    key,
    name,
    size,
    color,
  }));
  if (space != null)
    segments.push({
      key: OTHER,
      name: "Other files",
      size: space.other + deleted,
      color: OTHER_COLOR,
    });
  return (
    <Flex.Box y gap="large" className={CSS.B(B)}>
      <Flex.Box x align="end" justify="between" wrap>
        <Text.Text level="h3" weight={500}>
          {space == null
            ? `${SavedData.nameSize(total)} of saved data`
            : `${SavedData.nameSize(space.size - space.free)} of ${SavedData.nameSize(space.size)} used`}
        </Text.Text>
        <Forecast {...forecast} room={space?.room} />
      </Flex.Box>
      <div className={CSS.BE(B, "bar")}>
        {segments.map(({ key, name, size, color }) => (
          <div
            key={key}
            title={`${name}: ${SavedData.nameSize(size)}`}
            className={CSS.cls(
              CSS.BE(B, "segment"),
              lit != null && lit !== key && CSS.BEM(B, "segment", "dimmed"),
            )}
            style={colored(color, size / (space?.size ?? total))}
            onPointerEnter={() => onLight(key)}
            onPointerLeave={() => onLight(undefined)}
          />
        ))}
        {space != null && (
          <Text.Text level="small" color={9} className={CSS.BE(B, "free")}>
            {SavedData.nameSize(space.free)} free
          </Text.Text>
        )}
      </div>
      {stored != null && tops.length > 0 ? (
        <Stack
          tops={tops}
          stored={stored}
          error={error}
          retry={retry}
          lit={lit}
          onLight={onLight}
        />
      ) : (
        error != null && (
          <Flex.Box x align="center" gap="large">
            <SavedData.Caption timeline={{ error, retry }} />
          </Flex.Box>
        )
      )}
    </Flex.Box>
  );
};

// The Core sets these statuses while its disk is full, or will be soon.
const DISK_FULL = { key: "storage_fault/disk_full" };
const DISK_LOW = { key: "storage_fault/disk_low" };

interface ForecastProps extends Retention.TrendResult {
  /** The bytes that saved data can still take. Absent with no disk to fill. */
  room?: number;
}

/** Says when the disk is full, or what the Core says of it once it nearly is. */
const Forecast = ({ trend, error, room }: ForecastProps): ReactElement | null => {
  const full = Status.useResult(DISK_FULL).data;
  const low = Status.useResult(DISK_LOW).data;
  const status = full ?? low;
  let title: string | undefined;
  let line: string | undefined;
  if (status != null) [title, line] = [status.message, status.description];
  else if (error != null) [title, line] = ["No forecast", error.message];
  else if (trend != null) {
    if (room != null) title = Retention.nameFill(trend, new Size(room));
    line = Retention.nameGrowth(trend);
  }
  if (line == null && title == null) return null;
  return (
    <Flex.Box y gap="tiny" className={CSS.BE(B, "forecast")}>
      {title != null && (
        <Text.Text weight={500} status={status?.variant}>
          {title}
        </Text.Text>
      )}
      <Text.Text level="small" color={9}>
        {line}
      </Text.Text>
    </Flex.Box>
  );
};
