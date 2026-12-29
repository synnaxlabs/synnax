// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { certificate, secret, UnexpectedError } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { Form } from "@synnaxlabs/lyra/form";
import { useNow } from "@synnaxlabs/lyra/hooks";
import { Input } from "@synnaxlabs/lyra/input";
import { List } from "@synnaxlabs/lyra/list";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { Access, Certificate, Secret } from "@synnaxlabs/pluto";
import { TimeSpan, type TimeStamp } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";

import { CertificatesMenu, SecretsMenu } from "@/feature/secret/ContextMenu";
import { Collection } from "@/platform/collection";
import { CSS } from "@/platform/css";
import { Secret as PlatformSecret } from "@/platform/secret";
import { UsedBy } from "@/platform/used-by";

/** Shows a certificate that uses a secret. */
export interface SelectCertificate {
  (key: certificate.Key): void;
}

const NO_USES: UsedBy.Use[] = [];

/** Every secret's uses, read in one request that a deleted secret cannot fail. */
const ALL_USES: Secret.RetrieveMultipleQuery = { includeUses: true };

/**
 * Returns the uses of the secret that the caller can read, or undefined while they load
 * or after their read fails.
 */
const useUses = (key: secret.Key): UsedBy.Use[] | undefined => {
  const { data } = Secret.useResultMultiple(ALL_USES);
  if (data == null) return undefined;
  return data.find((s) => s.key === key)?.uses?.map((id) => ({ id })) ?? NO_USES;
};

const SECRET_COLUMNS: List.Column[] = [
  { name: "Name", width: "minmax(24rem, 1fr)" },
  { name: "Value", width: "minmax(24rem, 1.5fr)" },
  { name: "Used by", width: "14rem" },
];

const path = Secret.createFormPath;

const CreateSecret = (): ReactElement => {
  const { created } = Collection.useCreate();
  const { form, save, variant } = Secret.useCreateForm({
    query: null,
    afterSave: ({ value }) => {
      const { key } = value();
      if (key == null) throw new UnexpectedError("Secret key is null");
      created(key);
    },
  });
  const handleSave = (): void => {
    if (variant !== "loading") save();
  };
  const onKeyDown = Collection.useCreateKeyDown(handleSave);
  return (
    <Collection.CreateFrame>
      <Form.Form<typeof Secret.createFormSchema> {...form}>
        <List.Cell>
          <Form.Field path={path.name} showLabel={false} showHelpText={false}>
            {(p) => (
              <Input.Text
                placeholder="Secret name"
                aria-label="Secret name"
                autoFocus
                onKeyDown={onKeyDown}
                {...p}
              />
            )}
          </Form.Field>
        </List.Cell>
        <List.Cell>
          <Form.Field path={path.value} showLabel={false} showHelpText={false}>
            {(p) => (
              <Input.Text
                type="password"
                autoComplete="off"
                placeholder="Value"
                aria-label="Value"
                onKeyDown={onKeyDown}
                {...p}
              />
            )}
          </Form.Field>
        </List.Cell>
        <List.Cell>
          <Collection.CreateActions onSave={handleSave} status={variant} />
        </List.Cell>
      </Form.Form>
    </Collection.CreateFrame>
  );
};

interface SecretItemProps extends List.ItemProps<secret.Key> {
  onSelectCertificate: SelectCertificate;
}

const SecretItem = ({ onSelectCertificate, ...rest }: SecretItemProps) => {
  const { itemKey } = rest;
  const s = List.useItem<secret.Key, secret.Secret>(itemKey);
  const canUpdate = Access.useUpdateGranted(secret.resourceID(itemKey));
  const { update: rename } = Secret.useRename();
  const [element, setElement] = useState<HTMLElement | null>(null);
  const itemClass = Collection.useItemClass(itemKey);
  const uses = useUses(itemKey);
  if (s == null) return null;
  return (
    <Select.Item<secret.Key>
      {...rest}
      ref={setElement}
      checkable
      align="center"
      aria-label={s.name}
      className={CSS.cls(CSS.BE("secret-settings", "item"), itemClass)}
    >
      <List.Cells>
        <List.Cell>
          <Text.MaybeEditable
            id={List.itemNameID(itemKey)}
            value={s.name}
            onChange={canUpdate && ((name) => rename({ key: itemKey, name }))}
            allowDoubleClick={false}
            overflow="fade"
          />
        </List.Cell>
        <List.Cell>
          <Text.Text color={9} overflow="fade">
            {PlatformSecret.Validity.describeSecret(s)}
          </Text.Text>
        </List.Cell>
        <List.Cell>
          <UsedBy.Popover
            itemKey={itemKey}
            kind="secret"
            uses={uses}
            anchor={element}
            selects={{ certificate: onSelectCertificate }}
          />
        </List.Cell>
      </List.Cells>
    </Select.Item>
  );
};

const secretsMenu = Component.renderProp(SecretsMenu);

export interface SecretsProps {
  /** Called when the user picks a certificate from the users of a secret. */
  onSelectCertificate: SelectCertificate;
}

/**
 * Every secret the user can read, with where its value comes from and what uses it.
 * The menu of the selected secrets renames, replaces, or deletes them.
 */
export const Secrets = ({ onSelectCertificate }: SecretsProps): ReactElement => {
  const list = Secret.useList({ pageSize: 100 });
  const canCreate = Access.useCreateGranted(secret.TYPE_RESOURCE_ID);
  return (
    <Collection.Table<secret.Key, secret.Secret>
      list={list}
      columns={SECRET_COLUMNS}
      noun="secrets"
      menu={secretsMenu}
      createLabel={canCreate ? "Create secret" : undefined}
      create={<CreateSecret />}
    >
      {({ key, ...p }) => (
        <SecretItem key={key} {...p} onSelectCertificate={onSelectCertificate} />
      )}
    </Collection.Table>
  );
};

const CERTIFICATE_COLUMNS: List.Column[] = [
  { name: "Name", width: "minmax(24rem, 1fr)" },
  { name: "Validity", width: "34rem" },
];

interface CertificateItemProps extends List.ItemProps<certificate.Key> {
  now: TimeStamp;
}

const CertificateItem = ({ now, ...rest }: CertificateItemProps) => {
  const { itemKey } = rest;
  const c = List.useItem<certificate.Key, certificate.Certificate>(itemKey);
  const canUpdate = Access.useUpdateGranted(certificate.resourceID(itemKey));
  const { update: rename } = Certificate.useRename();
  if (c == null) return null;
  const { text, status } = PlatformSecret.Validity.describeCertificate(c, now);
  return (
    <Select.Item<certificate.Key>
      {...rest}
      checkable
      align="center"
      aria-label={c.name}
      className={CSS.BE("secret-settings", "item")}
    >
      <List.Cells>
        <List.Cell>
          <Text.MaybeEditable
            id={List.itemNameID(itemKey)}
            value={c.name}
            onChange={canUpdate && ((name) => rename({ key: itemKey, name }))}
            allowDoubleClick={false}
            overflow="fade"
          />
        </List.Cell>
        <List.Cell>
          <Text.Text color={9} status={status} overflow="fade">
            {text}
          </Text.Text>
        </List.Cell>
      </List.Cells>
    </Select.Item>
  );
};

const nextMinute = (now: TimeStamp): TimeStamp => now.add(TimeSpan.MINUTE);

const certificatesMenu = Component.renderProp(CertificatesMenu);

export interface CertificatesProps {
  /** A certificate to select and scroll to. */
  selected?: certificate.Key;
  /** Called once the page shows the certificate in `selected`. */
  onShowSelected?: () => void;
}

/**
 * Every certificate the user can read, with when it is valid. The menu of the selected
 * certificates renames or deletes them.
 */
export const Certificates = ({
  selected,
  onShowSelected,
}: CertificatesProps): ReactElement => {
  const list = Certificate.useList({ pageSize: 100 });
  const now = useNow(nextMinute);
  return (
    <Collection.Table<certificate.Key, certificate.Certificate>
      list={list}
      columns={CERTIFICATE_COLUMNS}
      noun="certificates"
      menu={certificatesMenu}
      selected={selected}
      onShowSelected={onShowSelected}
    >
      {({ key, ...p }) => <CertificateItem key={key} {...p} now={now} />}
    </Collection.Table>
  );
};
