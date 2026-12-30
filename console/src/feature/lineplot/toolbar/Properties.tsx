// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type color, lineplot, type text } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Input } from "@synnaxlabs/lyra/input";
import { Theming } from "@synnaxlabs/lyra/theming";
import { LinePlot, Text } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { CSS } from "@/platform/css";

export const Properties = (): ReactElement => {
  const key = LinePlot.useKey();
  const title = LinePlot.useTitle();
  const legend = LinePlot.useLegend();
  const name = LinePlot.useName();
  const project = LinePlot.useProject();
  const textColor = Theming.use().colors.text;
  const dispatch = LinePlot.useSingleDispatch();
  const { update: rename } = LinePlot.useRename({});

  const handleTitleRename = (name: string): void => rename({ key, name: name.trim() });

  const handleTitleVisibilityChange = (visible: boolean): void =>
    dispatch(lineplot.setTitleVisible({ visible }));

  const handleTitleStyleChange = (textStyle: text.Ref, color?: color.Ref): void =>
    dispatch([
      lineplot.setTitleStyle({ textStyle }),
      ...(color == null ? [] : [lineplot.setTitleColor({ textColor: color })]),
    ]);

  const handleTitleColorChange = (textColor?: color.Ref): void =>
    dispatch(lineplot.setTitleColor({ textColor }));

  const handleLegendVisibilityChange = (visible: boolean): void =>
    dispatch(lineplot.setLegendHidden({ hidden: !visible }));

  return (
    <Flex.Box x className={CSS.BE("line-plot", "toolbar", "properties")}>
      <Input.Item label="Title" grow>
        <Input.Text
          value={name}
          onChange={handleTitleRename}
          selectOnFocus
          resetOnBlurIfEmpty
          onlyChangeOnBlur
        />
      </Input.Item>
      <Text.LookFields
        name="Title"
        project={project}
        value={title.textStyle}
        color={title.textColor}
        fallback={textColor}
        onChange={handleTitleStyleChange}
        onColorChange={handleTitleColorChange}
      />
      <Input.Item label="Show title">
        <Input.Switch value={title.visible} onChange={handleTitleVisibilityChange} />
      </Input.Item>
      <Input.Item label="Show legend">
        <Input.Switch value={!legend.hidden} onChange={handleLegendVisibilityChange} />
      </Input.Item>
    </Flex.Box>
  );
};
