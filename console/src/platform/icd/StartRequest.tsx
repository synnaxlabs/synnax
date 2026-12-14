// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { bus } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { binary, type deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import {
  formatEscaped,
  formatHexBytes,
  FormattedField,
  orError,
  type Parsed,
  parseEscaped,
  parseHexBytes,
} from "@/platform/icd/FormattedField";

const HEX_ERROR = "Start request must be pairs of hex digits, such as 01 03";

const TEXT_ERROR = "Start request must be text, with escapes such as \\n or \\x1F";

const ENCODER = new TextEncoder();

const DECODER = new TextDecoder();

export interface StartRequestFieldProps {
  path: deep.Path<bus.ReadEntry>;
  /** Shows the bytes as hex, for an entry of binary messages, instead of as text. */
  hex: boolean;
}

/**
 * The request that the task sends the device of an entry each time the connection
 * opens, such as a subscribe message. Clearing it leaves the entry with none.
 */
export const StartRequestField = ({
  path,
  hex,
}: StartRequestFieldProps): ReactElement => {
  const { set } = Form.useContext();
  // The task cache holds config as the Core sent it, so the bytes can be base64.
  const format = (request: Uint8Array): string => {
    const bytes = binary.bytesZ.parse(request);
    if (bytes.length === 0) return "";
    return hex ? formatHexBytes(bytes) : formatEscaped(DECODER.decode(bytes));
  };
  const parse = (text: string): Parsed<Uint8Array> => {
    if (hex) return orError(parseHexBytes(text), HEX_ERROR);
    const parsed = parseEscaped(text);
    return orError(parsed == null ? null : ENCODER.encode(parsed), TEXT_ERROR);
  };
  return (
    <FormattedField<Uint8Array>
      path={path.startRequest}
      label="Start request"
      placeholder="None"
      optional
      onClear={() => set(path.startRequest, new Uint8Array())}
      format={format}
      parse={parse}
    />
  );
};
