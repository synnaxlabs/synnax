// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Form } from "@synnaxlabs/lyra/form";
import { type Schematic, Staleness } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import {
  declares,
  Reach,
  type TabProps,
  useSelection,
} from "@/feature/schematic/toolbar/tab";
import { MultiEdit } from "@/platform/multiedit";

/** @returns whether the Telemetry tab has a field for any of the configs. */
export const hasTelemetry = (configs: Map<string, Schematic.ElementConfig>): boolean =>
  declares(configs, "stalenessTimeout") || declares(configs, "precision");

/** The staleness and number format of several elements. */
export const TelemetryTab = ({ configs, total }: TabProps): ReactElement => {
  const selection = useSelection(configs);
  const timeouts = selection
    .values("stalenessTimeout")
    .map((t) => t ?? Staleness.DEFAULT_TIMEOUT);
  const notations = selection.values("notation").map((n) => n ?? "standard");
  const precisions = selection.values("precision").map((p) => p ?? 2);
  return (
    <Form.Sections x>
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
