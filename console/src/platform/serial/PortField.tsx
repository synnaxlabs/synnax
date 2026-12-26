// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { rack, type serial, type Synnax as Client } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import type { Input } from "@synnaxlabs/lyra/input";
import { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Rack } from "@/platform/rack";
import { Suggestions } from "@/platform/suggestions";

const formPath = deep.path<{ rack: rack.Key }>();

const FIND_PARAMS = {
  name: "serial ports",
  list: async (client: Client, key: rack.Key) => await client.serial.listPorts(key),
  isEmpty: (ports: serial.ListedPort[]) => ports.length === 0,
  describeEmpty: (name: string) =>
    `Check that the serial adapter is plugged in to ${name} and its driver is installed.`,
};

interface PortInputProps extends Input.Control<string> {
  autoFocus?: boolean;
}

const PortInput = ({ value, onChange, autoFocus }: PortInputProps): ReactElement => {
  const key = Form.useFieldValue(formPath.rack);
  // The serial integration lists the ports, also for a form of another integration.
  const reason = Rack.useBlockedReason({
    integration: rack.integrationZ.enum.serial,
    name: "Serial",
    rack: key,
  });
  const { find, blocked, loading, found, note } = Rack.useHostListing({
    rack: key,
    blocked: reason,
    ...FIND_PARAMS,
  });
  return (
    <Suggestions.FindInput
      value={value}
      onChange={onChange}
      placeholder="/dev/ttyUSB0"
      autoFocus={autoFocus}
      findLabel="Find ports"
      listLabel="Serial ports"
      blocked={blocked}
      loading={loading}
      found={(found ?? []).map(({ path, description }) => ({
        name: path,
        detail: description,
        onChoose: () => onChange(path),
      }))}
      notes={note == null ? [] : [note]}
      onFind={find}
    />
  );
};

export interface PortFieldProps extends Pick<PortInputProps, "autoFocus"> {
  /** The path to the path of the port in the form values. */
  path: deep.Target<string>;
  label: string;
}

/**
 * The path of a serial port. The person types it, or picks one of the ports that the
 * Driver on the "rack" of the form finds.
 */
export const PortField = ({ path, label, autoFocus }: PortFieldProps): ReactElement => (
  <Form.Field<string> path={path} label={label} padHelpText={false} emptiable>
    {(p) => <PortInput {...p} autoFocus={autoFocus} />}
  </Form.Field>
);
