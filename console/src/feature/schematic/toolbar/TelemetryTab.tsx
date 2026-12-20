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
import { Channel, Schematic, Staleness } from "@synnaxlabs/pluto";
import { unique } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Category } from "@/feature/schematic/category";
import {
  declaresTab,
  Reach,
  type TabProps,
  useChange,
  useSelection,
} from "@/feature/schematic/toolbar/tab";
import { MultiEdit } from "@/platform/multiedit";

/** @returns whether the Telemetry tab has a field for any of the configs. */
export const hasTelemetry = (configs: Map<string, Schematic.ElementConfig>): boolean =>
  declaresTab(configs, "telemetry");

/** The staleness and number format of several elements. */
export const TelemetryTab = ({ configs, total }: TabProps): ReactElement => {
  const selection = useSelection(configs);
  const change = useChange();
  const rated = Array.from(configs).flatMap(([key, base]) => {
    const rate = Category.rateOf(base);
    return rate == null ? [] : [{ key, base, rate }];
  });
  const channels = unique.unique(
    rated.map(({ rate }) => rate.channel).filter((key) => key != null),
  );
  const { data = [] } = Channel.useResultMultiple(
    channels.length === 0 ? null : query.keysRequest(channels),
  );
  const onOff = new Set(
    data
      .filter(({ dataType }) => Schematic.Edge.Segmented.showsState(dataType))
      .map(({ key }) => key),
  );
  // A line that shows its channel as on or off has no nominal rate to edit.
  const rates = rated.filter(
    ({ rate: { channel } }) => channel == null || !onOff.has(channel),
  );
  const timeouts = selection
    .values("stalenessTimeout")
    .map((t) => t ?? Staleness.DEFAULT_TIMEOUT);
  const notations = selection.values("notation").map((n) => n ?? "standard");
  const precisions = selection.values("precision").map((p) => p ?? 2);
  return (
    <Form.Sections x>
      {Array.from(
        Map.groupBy(rates, (r) => r.rate.key),
        ([key, items]) => (
          <Form.Section
            key={key}
            title={items[0].rate.name}
            actions={<Reach count={items.length} total={total} />}
          >
            <Schematic.Node.Form.NominalField
              value={MultiEdit.common(items.map(({ rate }) => rate.bounds.upper))}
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
      {timeouts.length > 0 && (
        <MultiEdit.StalenessSection
          actions={<Reach count={timeouts.length} total={total} />}
          timeout={selection.first("stalenessTimeout")}
          mixed={MultiEdit.common(timeouts) == null}
          onTimeoutChange={(v) => selection.set("stalenessTimeout", v)}
        />
      )}
      {precisions.length > 0 && (
        <MultiEdit.NumberFormatSection
          actions={<Reach count={precisions.length} total={total} />}
          mixed={{
            notation: MultiEdit.common(notations) == null,
            precision: MultiEdit.common(precisions) == null,
          }}
          notation={selection.first("notation")}
          precision={selection.first("precision")}
          onNotationChange={(v) => selection.set("notation", v)}
          onPrecisionChange={(v) => selection.set("precision", v)}
        />
      )}
    </Form.Sections>
  );
};
