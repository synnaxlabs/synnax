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
import {
  type ClipboardEvent,
  type PropsWithChildren,
  type ReactElement,
  useState,
} from "react";

import { describeLeftOut, parsePasted } from "@/platform/address/parsePasted";
import { PortInput } from "@/platform/address/Port";

interface PortFieldProps {
  /** The path to the port in the form values. */
  path: deep.Target<number | undefined>;
  /** The port that an empty field takes. */
  defaultPort: number;
}

/** A port field. An empty field removes the port, so its owner takes the default. */
const PortField = ({ path, defaultPort }: PortFieldProps): ReactElement => {
  const { remove } = Form.useContext();
  return (
    <Form.Field<number | undefined> path={path} label="Port" padHelpText={false}>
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

export interface FieldProps extends PropsWithChildren {
  /** The path to the address in the form values. */
  path: deep.Path<net.Address>;
  /** The port that an empty port field takes. */
  defaultPort: number;
  /** Whether the host input takes focus when it mounts. */
  autoFocus?: boolean;
  /** The schemes of the URLs that the host input splits, such as "mqtts". */
  schemes?: readonly string[];
  /** The path to the field that takes the path of a pasted URL, if the form has one. */
  urlPath?: deep.Path<string>;
  /** Called with the scheme of a URL that the host input split. */
  onScheme?: (scheme: string) => void;
}

interface LeftOut {
  host: string;
  message: string;
}

const NO_SCHEMES: readonly string[] = [];

/**
 * A host field and a port field. An empty port takes the default port. A URL, or a host
 * with a port, that a person pastes into the host fills each field it names. The
 * children go at the end of the host input, such as a button that removes the address.
 */
export const Field = ({
  path,
  defaultPort,
  autoFocus = false,
  schemes = NO_SCHEMES,
  urlPath,
  onScheme,
  children,
}: FieldProps): ReactElement => {
  const { set, remove } = Form.useContext();
  const host = Form.useFieldValue(path.host);
  const [leftOut, setLeftOut] = useState<LeftOut | null>(null);
  const handlePaste = (e: ClipboardEvent<HTMLInputElement>) => {
    const pasted = parsePasted(e.clipboardData.getData("text/plain"), schemes);
    if (pasted == null) return;
    e.preventDefault();
    set(path.host, pasted.host);
    if (pasted.port == null) remove(path.port);
    else set(path.port, pasted.port);
    const rest = [...pasted.rest];
    if (pasted.scheme != null) {
      if (urlPath != null) set(urlPath, pasted.path);
      else if (pasted.path !== "") rest.push("path");
      onScheme?.(pasted.scheme);
    }
    setLeftOut(
      rest.length === 0 ? null : { host: pasted.host, message: describeLeftOut(rest) },
    );
  };
  return (
    <Flex.Box x>
      <Form.TextField
        path={path.host}
        label="Host"
        padHelpText={false}
        helpText={leftOut?.host === host ? leftOut.message : undefined}
        grow
        inputProps={{ autoFocus, children, onPaste: handlePaste }}
      />
      <PortField path={path.port} defaultPort={defaultPort} />
    </Flex.Box>
  );
};
