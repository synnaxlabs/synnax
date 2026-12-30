// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type color, log, type text } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Input } from "@synnaxlabs/lyra/input";
import { Theming } from "@synnaxlabs/lyra/theming";
import { Access, Log, Telem, Text } from "@synnaxlabs/pluto";
import type { bounds, TimeZone } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { CSS } from "@/platform/css";

const TIMESTAMP_PRECISION_BOUNDS: bounds.Bounds = { lower: 0, upper: 9 };
const DEFAULT_TIMESTAMP_PRECISION = log.logZ.shape.timestampPrecision.parse(undefined);

export const Properties = (): ReactElement => {
  const key = Log.useKey();
  const dispatch = Log.useSingleDispatch();
  const channelNamesHidden = Log.useIsHidingChannelNames();
  const timestampsHidden = Log.useIsHidingTimestamps();
  const timestampPrecision = Log.useTimestampPrecision();
  const timeZone = Log.useTimeZone();
  const project = Log.useProject();
  const textStyle = Log.useTextStyle();
  const textColor = Log.useTextColor();
  const themeTextColor = Theming.use().colors.gray.l11;
  const hasEditPermission = Access.useUpdateGranted(log.resourceID(key));

  const handleTextStyleChange = (textStyle: text.Ref, color?: color.Ref) =>
    dispatch([
      log.setTextStyle({ textStyle }),
      ...(color == null ? [] : [log.setTextColor({ textColor: color })]),
    ]);

  const handleTextColorChange = (textColor?: color.Ref) =>
    dispatch(log.setTextColor({ textColor }));

  const handlePrecisionChange = (timestampPrecision: number) =>
    dispatch(log.setTimestampPrecision({ timestampPrecision }));

  const handleTimeZoneChange = (timeZone: TimeZone) =>
    dispatch(log.setTimeZone({ timeZone }));

  const handleShowChannelNamesChange = (visible: boolean) =>
    dispatch(log.setChannelNamesHidden({ channelNamesHidden: !visible }));

  const handleShowTimestampsChange = (visible: boolean) =>
    dispatch(log.setTimestampsHidden({ timestampsHidden: !visible }));

  return (
    <Flex.Box x className={CSS.BE("log", "toolbar", "properties")}>
      <Input.Item label="Show timestamps">
        <Input.Switch
          value={!timestampsHidden}
          onChange={handleShowTimestampsChange}
          disabled={!hasEditPermission}
        />
      </Input.Item>
      <Input.Item label="Timestamp precision">
        <Flex.Box y className={CSS.BE("log", "timestamp-precision")}>
          <Input.Numeric
            value={timestampPrecision}
            onChange={handlePrecisionChange}
            resetValue={DEFAULT_TIMESTAMP_PRECISION}
            bounds={TIMESTAMP_PRECISION_BOUNDS}
            integer
            disabled={!hasEditPermission || timestampsHidden}
          />
        </Flex.Box>
      </Input.Item>
      <Input.Item label="Time zone">
        <Telem.SelectTimeZone
          value={timeZone}
          onChange={handleTimeZoneChange}
          disabled={!hasEditPermission || timestampsHidden}
        />
      </Input.Item>
      <Input.Item label="Show channel names">
        <Input.Switch
          value={!channelNamesHidden}
          onChange={handleShowChannelNamesChange}
          disabled={!hasEditPermission}
        />
      </Input.Item>
      <Text.LookFields
        name="Text"
        project={project}
        value={textStyle}
        color={textColor}
        fallback={themeTextColor}
        onChange={handleTextStyleChange}
        onColorChange={handleTextColorChange}
        disabled={!hasEditPermission}
      />
    </Flex.Box>
  );
};
