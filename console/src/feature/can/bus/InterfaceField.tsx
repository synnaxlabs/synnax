// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { can, rack, Synnax as Client } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import type { Input } from "@synnaxlabs/lyra/input";
import { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import {
  BACKEND_NAMES,
  describeInterface,
  nameAdapter,
} from "@/feature/can/bus/adapter";
import { EMPTY_ADAPTERS, formPath } from "@/feature/can/bus/queries";
import { Rack } from "@/platform/rack";
import { Suggestions } from "@/platform/suggestions";

export const INTERFACE_PATH = deep.variant(
  formPath.adapter,
  "backend",
  "socketcan",
).interface;

/** The field of each adapter that tells whether it has an interface. */
const REQUIRED_PATHS = {
  socketcan: INTERFACE_PATH,
  kvaser: deep.variant(formPath.adapter, "backend", "kvaser").ean,
  gs_usb: deep.variant(formPath.adapter, "backend", "gs_usb").serial,
} as const satisfies Record<can.bus.Backend, unknown>;

/**
 * The failures to show with a listing. A failure matters to the person only when they
 * want its backend, or when the Driver found no interface at all.
 */
const notesOf = (
  { interfaces, failures }: can.Listing,
  backend: can.bus.Backend,
): Suggestions.Note[] =>
  failures
    .filter((f) => interfaces.length === 0 || f.backend === backend)
    .map((f) => ({
      variant: "warning",
      message: `Failed to list all ${BACKEND_NAMES[f.backend]} interfaces`,
      description: f.message,
    }));

/** Names the adapter of the form as the list of interfaces does, once it is known. */
const labelOf = (adapter: can.bus.Adapter, known: can.Interface[]): string => {
  if (deep.equal(adapter, EMPTY_ADAPTERS[adapter.backend])) return "";
  const match = known.find((i) => deep.equal(i.adapter, adapter));
  return match == null ? nameAdapter(adapter) : describeInterface(match, known).label;
};

interface InterfaceInputProps extends Input.Control<string> {
  adapter: can.bus.Adapter;
  blocked: Rack.BlockedReason | null;
}

const NO_INTERFACES: can.Interface[] = [];

const FIND_PARAMS = {
  name: "CAN interfaces",
  list: async (client: Client, key: rack.Key) => await client.can.listInterfaces(key),
  isEmpty: ({ interfaces, failures }: can.Listing) =>
    interfaces.length + failures.length === 0,
  describeEmpty: (name: string) =>
    `Check that the CAN adapter is plugged in to ${name} and its driver is installed.`,
};

const InterfaceInput = ({
  value,
  onChange,
  adapter,
  blocked: rackBlocked,
}: InterfaceInputProps): ReactElement => {
  const { set } = Form.useContext();
  const rack = Form.useFieldValue(formPath.rack);
  // A person cannot type the identity of a vendor's adapter, only pick it.
  const picks = adapter.backend !== "socketcan";
  const { find, blocked, loading, found, note, last } = Rack.useHostListing({
    rack,
    blocked: rackBlocked,
    ...FIND_PARAMS,
  });
  const interfaces = found?.interfaces ?? NO_INTERFACES;
  const notes = found == null ? [] : notesOf(found, adapter.backend);
  return (
    <Suggestions.FindInput
      value={picks ? labelOf(adapter, last?.interfaces ?? NO_INTERFACES) : value}
      onChange={onChange}
      placeholder={picks ? "Select interface" : "can0"}
      findLabel="Find interfaces"
      listLabel="CAN interfaces"
      blocked={blocked}
      loading={loading}
      found={interfaces.map((i) => ({
        ...describeInterface(i, interfaces),
        onChoose: () => set(formPath.adapter, i.adapter),
      }))}
      notes={note == null ? notes : [note]}
      onFind={find}
      pickOnly={picks}
    />
  );
};

export interface InterfaceFieldProps {
  /** Why no Driver can list interfaces now, or null when the rack of the form can. */
  blocked: Rack.BlockedReason | null;
}

/**
 * The interface of the adapter. The person types the name of a SocketCAN interface, or
 * picks one of the interfaces that the Driver of the form's rack finds. An interface of
 * a vendor's adapter can only be picked.
 */
export const InterfaceField = ({ blocked }: InterfaceFieldProps): ReactElement => {
  const adapter = Form.useFieldValue(formPath.adapter);
  return (
    <Form.Field<string>
      path={REQUIRED_PATHS[adapter.backend]}
      label="Interface"
      padHelpText={false}
      emptiable
      required
    >
      {(p) => <InterfaceInput {...p} adapter={adapter} blocked={blocked} />}
    </Form.Field>
  );
};
