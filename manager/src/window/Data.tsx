// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Button } from "@synnaxlabs/lyra/button";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Text } from "@synnaxlabs/lyra/text";
import type { Size } from "@synnaxlabs/x";
import type { CSSProperties, ReactElement } from "react";

import { Core } from "@/core";
import { CSS } from "@/css";
import { Native } from "@/native";
import { Reveal } from "@/reveal";
import { Card, Copy } from "@/window/Card";

const percentOf = (part: Size, total: Size): number =>
  (100 * part.valueOf()) / total.valueOf();

const fill = (part: Size, total: Size): CSSProperties => ({
  width: `${percentOf(part, total)}%`,
});

/** How much the Core stores, how much room is left, and the folder that holds it. */
export const Data = (): ReactElement | null => {
  const { platform, showData } = Native.useBridge();
  const core = Native.useCore();
  if (core.state == null || core.state.data.length === 0) return null;
  const { data, disk } = core.state;
  const full = Core.isDiskFull(core);
  return (
    <Card>
      <div className={CSS.BE("page", "data")}>
        {disk != null && (
          <>
            <div className={CSS.BE("page", "sizes")}>
              <Text.Text color={11}>
                {disk.telemetry.toString("semantic")} of data
              </Text.Text>
              <Text.Text
                level="small"
                color={full ? undefined : 9}
                status={full ? "error" : undefined}
              >
                {disk.free.toString("semantic")} free
              </Text.Text>
            </div>
            <div
              role="meter"
              aria-label="Disk"
              aria-valuemin={0}
              aria-valuemax={100}
              aria-valuenow={Math.round(
                percentOf(disk.total.sub(disk.free), disk.total),
              )}
              className={CSS.cls(
                CSS.BE("page", "disk"),
                full && CSS.BEM("page", "disk", "full"),
              )}
            >
              <div style={fill(disk.telemetry, disk.total)} />
              <div
                style={fill(disk.total.sub(disk.free).sub(disk.telemetry), disk.total)}
              />
            </div>
          </>
        )}
        <Reveal.Frame className={CSS.BE("page", "folder")}>
          <Button.Button
            variant="text"
            size="small"
            level="small"
            textColor={9}
            onClick={showData}
            tooltipLocation="bottom"
            tooltip={
              platform === "windows" ? "Show in File Explorer" : "Show in Finder"
            }
            className={CSS.BE("page", "path")}
          >
            <Icon.Folder />
            <Text.Text el="span" level="small" color={9} overflow="fade">
              {data}
            </Text.Text>
          </Button.Button>
          <Reveal.Tools>
            <Copy name="path" text={data} />
          </Reveal.Tools>
        </Reveal.Frame>
      </div>
    </Card>
  );
};
