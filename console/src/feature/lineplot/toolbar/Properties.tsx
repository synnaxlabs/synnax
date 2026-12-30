// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { lineplot } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Input } from "@synnaxlabs/lyra/input";
import { LinePlot } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { CSS } from "@/platform/css";

export const Properties = (): ReactElement => {
  const key = LinePlot.useKey();
  const title = LinePlot.useTitle();
  const legend = LinePlot.useLegend();
  const name = LinePlot.useName();
  const dispatch = LinePlot.useSingleDispatch();
  const { update: rename } = LinePlot.useRename({});

  const handleTitleRename = (name: string): void => rename({ key, name: name.trim() });

  const handleTitleVisibilityChange = (visible: boolean): void =>
    dispatch(lineplot.setTitleVisible({ visible }));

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
      <Input.Item label="Show title">
        <Input.Switch value={title.visible} onChange={handleTitleVisibilityChange} />
      </Input.Item>
      <Input.Item label="Show legend">
        <Input.Switch value={!legend.hidden} onChange={handleLegendVisibilityChange} />
      </Input.Item>
    </Flex.Box>
  );
};
