// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { certificate, type rack } from "@synnaxlabs/client";
import { Badge } from "@synnaxlabs/lyra/badge";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { useNow } from "@synnaxlabs/lyra/hooks";
import { Icon } from "@synnaxlabs/lyra/icon";
import type { Input } from "@synnaxlabs/lyra/input";
import { Access, Certificate } from "@synnaxlabs/pluto";
import { primitive, TimeSpan, type TimeStamp } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Details } from "@/platform/certificate/Details";
import { useCreateModal } from "@/platform/certificate/useCreateModal";
import { Picker } from "@/platform/picker";
import { Secret } from "@/platform/secret";

const nextMinute = (now: TimeStamp): TimeStamp => now.add(TimeSpan.MINUTE);

interface SelectProps extends Input.Control<certificate.Key> {
  /** The name a created certificate starts with. */
  defaultName: string;
  /** The rack of the device. The select lists only the file items of this rack. */
  rack: rack.Key;
  preview?: boolean;
  /** Whether the user may clear the selection. */
  allowNone: boolean;
  /** Whether the certificate must have a private key, as a client certificate does. */
  privateKeyRequired: boolean;
}

/**
 * Selects a certificate, or creates one that starts with the default name and selects
 * it, and shows its details. With allowNone, a cleared selection is the zero key.
 */
const Select = ({
  value,
  onChange,
  defaultName,
  rack,
  allowNone,
  privateKeyRequired,
  preview,
}: SelectProps): ReactElement => {
  const onRack = Secret.whereOnRack(rack);
  const list = Certificate.useList({
    query: { where: privateKeyRequired ? { ...onRack, keyed: true } : onRack },
  });
  const result = Certificate.useResult(primitive.isZero(value) ? null : { key: value });
  const canCreate = Access.useCreateGranted(certificate.TYPE_RESOURCE_ID);
  const openCreate = useCreateModal();
  const now = useNow(nextMinute);
  const describe = (c: certificate.Certificate): Picker.Description =>
    Secret.Validity.describeCertificate(c, now);
  const renderValidity = (c: certificate.Certificate): ReactElement | null => {
    const validity = Secret.Validity.summarizeCertificate(c, now);
    if (validity == null) return null;
    return <Badge.Badge status={validity.status}>{validity.text}</Badge.Badge>;
  };
  // A cleared field holds the zero key, as one never set does.
  const selection = allowNone
    ? {
        value,
        onChange: (key: certificate.Key | null) => onChange(key ?? ""),
        allowNone: true as const,
      }
    : { value, onChange, allowNone: false as const };
  const onOtherRack =
    result.variant === "success" &&
    result.data.source === "file" &&
    result.data.rack !== rack;
  return (
    <Flex.Box y gap="small" grow>
      <Picker.Select<certificate.Certificate>
        resourceName="certificate"
        icon={Icon.Certificate}
        describe={describe}
        renderEndContent={renderValidity}
        list={list}
        result={result}
        onCreate={
          canCreate
            ? (name) =>
                openCreate({
                  name: name === "" ? defaultName.trim() : name,
                  rack,
                  privateKeyRequired,
                })
            : undefined
        }
        preview={preview}
        status={onOtherRack ? Secret.OTHER_RACK_DESCRIPTION.status : undefined}
        {...selection}
      />
      {result.variant === "success" && (
        <Details certificate={result.data} now={now} rack={rack} />
      )}
    </Flex.Box>
  );
};

export interface FieldProps extends Omit<
  Form.FieldProps<certificate.Key | undefined>,
  "children"
> {
  /** The name a created certificate starts with, such as "Plant CA certificate". */
  defaultName: string;
  /** The rack of the device. The field lists only the file items of this rack. */
  rack: rack.Key;
  /** Whether the user may clear the field, which removes its value from the form. */
  allowNone?: boolean;
  /** Whether the certificate must have a private key, as a client certificate does. */
  privateKeyRequired?: boolean;
}

/**
 * A form field that holds the key of a certificate and shows its details. It selects a
 * certificate, or creates one that starts with the default name and selects it.
 */
export const Field = ({
  path,
  defaultName,
  rack,
  allowNone = false,
  privateKeyRequired = false,
  ...rest
}: FieldProps): ReactElement => {
  const { remove } = Form.useContext();
  return (
    <Form.Field<certificate.Key | undefined> path={path} {...rest}>
      {({ value, onChange, preview }) => (
        <Select
          value={value ?? ""}
          onChange={(key) => (primitive.isZero(key) ? remove(path) : onChange(key))}
          defaultName={defaultName}
          rack={rack}
          preview={preview}
          allowNone={allowNone}
          privateKeyRequired={privateKeyRequired}
        />
      )}
    </Form.Field>
  );
};
