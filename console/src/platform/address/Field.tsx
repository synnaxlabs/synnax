// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import type { deep, net } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { PortInput } from "@/platform/address/Port";

export interface PortFieldProps extends Pick<Form.FieldProps, "showHelpText"> {
  /** The path to the port in the form values. */
  path: deep.Target<number | undefined>;
  /** The port that an empty field takes. */
  defaultPort: number;
}

/** A port field. An empty field removes the port, so its owner takes the default. */
export const PortField = ({
  path,
  defaultPort,
  showHelpText,
}: PortFieldProps): ReactElement => {
  const { remove } = Form.useContext();
  return (
    <Form.Field<number | undefined>
      path={path}
      label="Port"
      padHelpText={false}
      showHelpText={showHelpText}
    >
      {({ value, onChange }) => (
        <PortInput
          value={value}
          onChange={onChange}
          onClear={() => remove(path)}
          placeholder={String(defaultPort)}
        />
      )}
    </Form.Field>
  );
};

export interface FieldProps extends Pick<Form.FieldProps, "showHelpText"> {
  /** The path to the address in the form values. */
  path: deep.Path<net.Address>;
  /** The port that an empty port field takes. */
  defaultPort: number;
  /** Whether the host input takes focus when it mounts. */
  autoFocus?: boolean;
}

/** A host field and a port field. An empty port takes the default port. */
export const Field = ({
  path,
  defaultPort,
  autoFocus = false,
  showHelpText,
}: FieldProps): ReactElement => (
  <Flex.Box x>
    <Form.TextField
      path={path.host}
      label="Host"
      padHelpText={false}
      showHelpText={showHelpText}
      grow
      inputProps={{ autoFocus }}
    />
    <PortField path={path.port} defaultPort={defaultPort} showHelpText={showHelpText} />
  </Flex.Box>
);
