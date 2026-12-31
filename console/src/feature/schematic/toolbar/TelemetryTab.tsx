// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { query } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import { Channel, Schematic } from "@synnaxlabs/pluto";
import { unique, unit } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Category } from "@/feature/schematic/category";
import {
  declaresTab,
  type TabProps,
  useChange,
  useSelection,
  useSpecOf,
} from "@/feature/schematic/toolbar/tab";
import { MultiEdit } from "@/platform/multiedit";

/** @returns whether the Telemetry tab has a field for any of the configs. */
export const hasTelemetry = (configs: Map<string, Schematic.ElementConfig>): boolean =>
  declaresTab(configs, "telemetry");

/** The readouts, staleness, and number format of several elements. */
export const TelemetryTab = ({ configs, total }: TabProps): ReactElement => {
  const selection = useSelection(configs);
  const change = useChange();
  const channels = unique.unique(
    [...configs.values()].map(Category.flowChannelOf).filter((key) => key != null),
  );
  const { data } = Channel.useResultMultiple(
    channels.length === 0 ? null : query.keysRequest(channels),
  );
  const byKey = new Map(data?.map((ch) => [ch.key, ch]));
  const rates = Array.from(configs).flatMap(([key, base]) => {
    const rate = Category.rateOf(base, (channel) => byKey.get(channel)?.dataType);
    if (rate == null) return [];
    const recorded = byKey.get(rate.channel ?? 0)?.unit ?? "";
    return [{ key, base, rate, units: unit.show(recorded, rate.units ?? "").unit }];
  });
  const specOf = useSpecOf([...configs.values()]);
  const readouts = Array.from(configs).flatMap(([key, base]) =>
    Category.takesReadout(base, specOf) ? [{ key, base }] : [],
  );
  return (
    <Form.Sections x>
      {Array.from(
        // One number means two rates in two units, so each unit gets its own field.
        Map.groupBy(rates, ({ rate, units }) => `${rate.key} ${units}`),
        ([key, items]) => (
          <Form.Section
            key={key}
            title={items[0].rate.name}
            actions={<MultiEdit.Reach count={items.length} total={total} />}
          >
            <Schematic.Node.Form.NominalField
              value={MultiEdit.common(items.map(({ rate }) => rate.bounds.upper))}
              units={items[0].units}
              onChange={(bounds) =>
                change(
                  items.map(({ key, base, rate }) => ({
                    key,
                    base,
                    next: { ...base, states: rate.withBounds(bounds) },
                  })),
                )
              }
            />
          </Form.Section>
        ),
      )}
      {readouts.length > 0 && (
        <Form.Section
          title="Readout"
          actions={<MultiEdit.Reach count={readouts.length} total={total} />}
        >
          <Input.Item label="Show readout" align="start" padHelpText={false}>
            <Input.Switch
              value={Schematic.Node.showsReadout(readouts[0].base, specOf)}
              onChange={(shown) =>
                change(
                  readouts.map(({ key, base }) => ({
                    key,
                    base,
                    next: Schematic.Node.withReadoutShown(base, specOf, shown),
                  })),
                )
              }
            />
          </Input.Item>
        </Form.Section>
      )}
      <MultiEdit.TelemetrySections selection={selection} total={total} />
    </Form.Sections>
  );
};
