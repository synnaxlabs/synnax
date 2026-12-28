// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, control } from "@synnaxlabs/client";
import { color, control as xcontrol, type destructor } from "@synnaxlabs/x";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { flux } from "@/flux/aether";
import { status } from "@/status/aether";
import { synnax } from "@/synnax/aether";
import { Colors } from "@/telem/control/aether/colors";
import { Controller } from "@/telem/control/aether/controller";
import { listDefinition, type ListQuery } from "@/telem/control/aether/queries";

const heldStateZ = control.stateZ.extend({
  /** The color of the subject. */
  subjectColor: color.colorZ,
  /** Whether the subject is the controller around the component. */
  mine: z.boolean(),
  /** The authority that the controller around the component commands the channel at. */
  ownAuthority: xcontrol.authorityZ,
});

/** The control state of a channel, with what a reader needs to show its holder. */
export interface HeldState extends control.State {
  subjectColor: color.Color;
  mine: boolean;
  ownAuthority: control.Authority;
}

export const statesZ = z.object({
  needsControlOf: channel.keyZ.array(),
  states: heldStateZ.array().default([]),
  colors: z.record(z.string(), color.colorZ).default({}),
});

interface InternalState {
  colors: Colors;
  controller: Controller;
  retrieve: flux.Retrieve<ListQuery, control.KeyedState[]>;
  disconnectColors?: destructor.Destructor;
  disconnectHolds?: destructor.Destructor;
}

/** States gives the UI thread the control state and the holder of each channel. */
export class States extends aether.Leaf<typeof statesZ, InternalState> {
  static readonly TYPE = "ControlStates";
  override schema = statesZ;

  override afterUpdate(ctx: aether.Context): void {
    const { internal: i } = this;
    i.colors = Colors.use(ctx);
    i.colors.setOverrides(this.state.colors);
    i.controller = Controller.use(ctx);
    const runAsync = status.useErrorHandler(ctx);
    i.retrieve ??= new flux.Retrieve({
      definition: listDefinition,
      onChange: () => this.publish(),
      onError: (error) => runAsync(error, "Failed to retrieve control state"),
    });
    i.disconnectColors ??= i.colors.onChange(() => this.publish());
    i.disconnectHolds ??= i.controller.onHoldsChange(() => this.publish());
    i.retrieve.update(synnax.use(ctx), { keys: this.state.needsControlOf });
    this.publish();
  }

  override afterDelete(): void {
    const { internal: i } = this;
    i.disconnectColors?.();
    i.disconnectHolds?.();
    i.retrieve.close();
  }

  private publish(): void {
    const { colors, controller, retrieve } = this.internal;
    const states: HeldState[] = (retrieve.value ?? []).map((s) => ({
      ...s,
      subjectColor: colors.get(s.subject),
      mine: controller.holds(s.subject),
      ownAuthority: controller.authorityOf(s.resource),
    }));
    this.setState((p) => ({ ...p, states }));
  }
}
