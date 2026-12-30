// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import { type control as xControl, deep } from "@synnaxlabs/x";
import { act, fireEvent } from "@testing-library/react";
import type { PropsWithChildren, ReactElement } from "react";
import type { z } from "zod";

import { aether } from "@/aether/aether";
import { telem } from "@/telem/aether";
import { Control } from "@/telem/control";
import { control } from "@/telem/control/aether";
import { Provider, type ProviderProps } from "@/telem/control/parts/Provider";

/** SELF is the subject key that a test gives to the view itself. */
export const SELF = "self";

export interface Held extends Partial<
  Pick<xControl.Subject, "name" | "source" | "owner">
> {
  channel: channel.Key;
  /** key is the subject. Use {@link SELF} for the view itself. */
  key: string;
  authority?: number;
}

export interface TestControl {
  registry: aether.ComponentRegistry;
  /** takes holds each take that the view asked for, in order. */
  takes: control.Take[];
  /** returns holds the channels of each return, in order. */
  returns: channel.Key[][];
  /** hold sets who has control of each channel. A channel not listed is free. */
  hold: (...held: Held[]) => Promise<void>;
  /** need sets the channels that the view sends commands to. */
  need: (...channels: channel.Key[]) => Promise<void>;
  /** setStatus sets the status of the writer of the view. */
  setStatus: (status: control.Status) => Promise<void>;
}

const NOOP = new telem.NoopFactory();

/** Creates sinks for the commands of a view, which send nothing. */
const COMMANDS: telem.Factory = {
  type: "commands",
  create: ({ type }) =>
    type === control.SetChannelValue.TYPE
      ? NOOP.create(telem.noopNumericSinkSpec)
      : null,
};

/**
 * createControl returns stand-ins for the controller and the control states of a view.
 * They record what the view asks for and open no writer.
 */
export const createControl = (): TestControl => {
  const takes: control.Take[] = [];
  const returns: channel.Key[][] = [];
  let held: Held[] = [];
  let publish = (): void => {};
  let controller: Partial<z.infer<typeof control.controllerStateZ>> = {};
  let publishController = (): void => {};

  class Controller
    extends aether.Composite<
      typeof control.controllerStateZ,
      { telemCtx: telem.Context },
      aether.Component,
      typeof control.controllerMethodsZ
    >
    implements aether.HandlersFromSchema<typeof control.controllerMethodsZ>
  {
    override schema = control.controllerStateZ;
    override methods = control.controllerMethodsZ;

    override afterUpdate(ctx: aether.Context): void {
      if (ctx.getOptional(telem.CONTEXT_KEY) != null)
        this.internal.telemCtx = telem.useChildContext(
          ctx,
          COMMANDS,
          this.internal.telemCtx,
        );
      publishController = () => this.setState((prev) => ({ ...prev, ...controller }));
      if (!deep.partialEqual(this.state, controller)) publishController();
    }

    acquire(): void {}
    release(): void {}
    takeChannels(take: control.Take): void {
      takes.push(take);
    }
    returnChannels(channels: channel.Key[]): void {
      returns.push(channels);
    }
  }

  class States extends aether.Leaf<typeof control.statesZ> {
    override schema = control.statesZ;

    override afterUpdate(): void {
      publish = () => this.publish();
      if (held.length > 0 && this.state.states.length === 0) this.publish();
    }

    private publish(): void {
      const states = held.map(
        ({ channel: resource, key, authority = 100, name = key, source, owner }) => ({
          resource,
          authority,
          subject: { key, name, source, owner, group: 0 },
          subjectColor: "#E9A23B",
          mine: key === SELF,
          ownAuthority: returns.flat().includes(resource) ? 0 : 1,
        }),
      );
      this.setState((prev) => ({
        ...prev,
        states: control.statesZ.shape.states.parse(states),
      }));
    }
  }

  return {
    registry: { [control.Controller.TYPE]: Controller, [control.States.TYPE]: States },
    takes,
    returns,
    hold: async (...next) => {
      held = next;
      await act(async () => publish());
    },
    need: async (...needsControlOf) => {
      controller = { ...controller, needsControlOf };
      await act(async () => publishController());
    },
    setStatus: async (status) => {
      controller = { ...controller, status };
      await act(async () => publishController());
    },
  };
};

/** Clicks an element, and waits until what it asked for arrives. */
export const click = async (
  el: HTMLElement | null,
  init?: MouseEventInit,
): Promise<void> => {
  if (el == null) throw new Error("nothing to click");
  await act(async () => {
    fireEvent.click(el, init);
  });
};

export interface TestProviderProps
  extends PropsWithChildren, Pick<ProviderProps, "colors"> {
  /** disabled bars a person from taking control. */
  disabled?: boolean;
}

/** TestProvider is the controller and the control store of a view. */
export const TestProvider = ({
  colors,
  disabled,
  children,
}: TestProviderProps): ReactElement => (
  <Control.Controller name="View" authority={1} disabled={disabled}>
    <Provider colors={colors}>{children}</Provider>
  </Control.Controller>
);
