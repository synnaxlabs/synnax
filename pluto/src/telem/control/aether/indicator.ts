// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { status } from "@synnaxlabs/client";
import { color } from "@synnaxlabs/x";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { telem } from "@/telem/aether";

export const indicatorStatusDetailsZ = z
  .object({ color: color.colorZ.optional() })
  .default({ color: undefined });

export const indicatorStateZ = z.object({
  statusSource: telem.statusSourceSpecZ.default(telem.noopStatusSourceSpec),
  colorSource: telem.colorSourceSpecZ.optional(),
  status: status.statusZ({ details: indicatorStatusDetailsZ }),
  color: color.colorZ.optional(),
});

interface InternalState {
  statusSource: telem.StatusSource<typeof indicatorStatusDetailsZ>;
  colorSource?: telem.ColorSource;
}

export class Indicator extends aether.Leaf<typeof indicatorStateZ, InternalState> {
  static readonly TYPE = "Indicator";
  override schema = indicatorStateZ;
  stopListeningStatus?: () => void;
  stopListeningColor?: () => void;

  override afterUpdate(ctx: aether.Context): void {
    const { internal: i } = this;
    const { statusSource, colorSource } = this.state;
    i.statusSource = telem.useSource(ctx, statusSource, i.statusSource);
    if (colorSource == null) {
      i.colorSource?.cleanup?.();
      i.colorSource = undefined;
    } else i.colorSource = telem.useSource(ctx, colorSource, i.colorSource);
    this.updateState();
    this.stopListeningStatus?.();
    this.stopListeningColor?.();
    this.stopListeningStatus = i.statusSource.onChange(this.updateState.bind(this));
    this.stopListeningColor = i.colorSource?.onChange(this.updateState.bind(this));
  }

  override afterDelete(): void {
    this.internal.statusSource.cleanup?.();
    this.internal.colorSource?.cleanup?.();
  }

  render(): void {}

  updateState(): void {
    const colorVal = this.internal.colorSource?.value().data;
    const status = this.internal.statusSource.value().data;
    if (
      color.equals(colorVal, this.state.color) &&
      status.message === this.state.status.message &&
      color.equals(status.details?.color, this.state.status.details?.color)
    )
      return;
    this.setState((p) => ({ ...p, color: colorVal, status }));
  }
}
