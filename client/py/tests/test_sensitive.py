#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""The errors and the repr of each model that holds a secret. A new model that holds one
goes in MODELS."""

from typing import Any
from uuid import uuid4

import pytest
from pydantic import BaseModel, ValidationError

from synnax import auth as auth_types, certificate, kafka, secret
from synnax.auth import client as auth, types_gen as auth_gen
from synnax.auth.apikey import client as apikey
from synnax.auth.oidc import client as oidc
from synnax.auth.oidc.invite import client as invite
from synnax.auth.password import client as password
from synnax.certificate import client as certificate_client
from synnax.config import Cluster
from synnax.license import client as license_
from synnax.options import Options
from synnax.secret import actions_gen, client as secret_client

SECRET = "made-up-password"

LOGIN = {"method": "password", "username": "ada", "password": SECRET}
OIDC = {"provider": "p", "code": SECRET, "verifier": SECRET, "redirect_uri": "u"}
STORED = {"source": "stored", "name": "n", "value": SECRET}
PEM = {"source": "stored", "name": "n", "pem": "p", "private_key_pem": SECRET}
REPLACE = {"type": "replace_value", "replace_value": {"value": SECRET}}
SESSION = {
    "key": str(uuid4()),
    "subject": {"type": "user", "key": str(uuid4())},
    "credential": str(uuid4()),
    "last_active": 1,
}
API_KEY = {
    "name": "n",
    "subject": SESSION["subject"],
    "created": 1,
    "rotated": 1,
    "expires": 1,
}
INVITE = {"user": str(uuid4()), "expiry": 1}
SASL = {"mechanism": "plain", "username": "ada", "password": SECRET}
OPTIONS = {"host": "h", "port": 1, "password": SECRET, "api_key": SECRET}

MODELS: list[tuple[type[BaseModel], dict[str, Any]]] = [
    (auth._SessionCreateRequest, {"proof": LOGIN, "client": "bench"}),
    (
        auth._SessionCreateRequest,
        {"proof": {"method": "api_key", "key": SECRET}, "client": "bench"},
    ),
    (
        auth._SessionCreateRequest,
        {"proof": {"method": "oidc", **OIDC}, "client": "bench"},
    ),
    (auth._SessionCreateResponse, {"token": SECRET, "session": SESSION}),
    (auth._APIKeyRotateRequest, {"token": SECRET}),
    (auth._APIKeyRotateResponse, {"token": SECRET, "key": API_KEY}),
    (apikey._CreateResponse, {"token": SECRET, "key": API_KEY}),
    (invite._CreateResponse, {"token": SECRET, "invite": INVITE}),
    (password._CreateRequest, {"username": "ada", "password": SECRET}),
    (password._SetRequest, {"password": SECRET, "current_password": SECRET}),
    (password._SetResponse, {"token": SECRET, "session": SESSION}),
    (oidc._LinkRequest, {"credentials": OIDC}),
    (secret.NewStored, STORED),
    (secret_client._CreateRequest, {"secrets": [STORED]}),
    (secret_client._DispatchRequest, {"key": str(uuid4()), "actions": [REPLACE]}),
    (certificate.NewStored, PEM),
    (certificate_client._CreateRequest, {"certificates": [PEM]}),
    (license_._ActivateRequest, {"key": SECRET}),
    (Options, OPTIONS),
    (Cluster, {"options": OPTIONS}),
    (auth_types.Credentials, {"username": "ada", "password": SECRET}),
    (auth_types.APIKeyCredentials, {"key": SECRET}),
    (auth_types.OIDCCredentials, OIDC),
    (auth_gen.PasswordProof, LOGIN),
    (auth_gen.APIKeyProof, {"method": "api_key", "key": SECRET}),
    (auth_gen.OIDCProof, {"method": "oidc", **OIDC}),
    (actions_gen.ReplaceValuePayload, {"value": SECRET}),
    (actions_gen.ReplaceValueAction, REPLACE),
]

# Models with no required field, so no field of them can be missing.
OPTIONAL_MODELS: list[tuple[type[BaseModel], dict[str, Any]]] = [
    (kafka.Credentials, {"username": "ada", "password": SECRET}),
    (kafka.PlainSASL, SASL),
    (kafka.ScramSha256SASL, {**SASL, "mechanism": "scram_sha_256"}),
    (kafka.ScramSha512SASL, {**SASL, "mechanism": "scram_sha_512"}),
    (kafka.Properties, {"brokers": ["b:9092"], "sasl": SASL}),
]


def spoil(value: Any) -> Any:
    """Puts each secret in a list, which no secret field accepts."""
    if value == SECRET:
        return [SECRET]
    if isinstance(value, dict):
        return {k: spoil(v) for k, v in value.items()}
    if isinstance(value, list):
        return [spoil(v) for v in value]
    return value


def expect_hidden(model: type[BaseModel], data: dict[str, Any]) -> None:
    with pytest.raises(ValidationError) as exc:
        model.model_validate(data)
    err = exc.value
    assert SECRET not in str(err)
    assert SECRET not in str(err.errors())
    assert SECRET not in err.json()


class TestSensitiveModels:
    """A secret in a model must not reach a log."""

    @pytest.mark.parametrize(("model", "data"), MODELS + OPTIONAL_MODELS)
    def test_should_hide_the_secret_in_its_repr(
        self, model: type[BaseModel], data: dict[str, Any]
    ) -> None:
        assert SECRET not in repr(model.model_validate(data))

    @pytest.mark.parametrize(("model", "data"), MODELS)
    def test_should_hide_a_secret_beside_a_missing_field(
        self, model: type[BaseModel], data: dict[str, Any]
    ) -> None:
        expect_hidden(model, {"unknown": data})

    @pytest.mark.parametrize(("model", "data"), MODELS + OPTIONAL_MODELS)
    def test_should_hide_a_secret_of_the_wrong_type(
        self, model: type[BaseModel], data: dict[str, Any]
    ) -> None:
        expect_hidden(model, spoil(data))

    @pytest.mark.parametrize("mechanism", [{}, {"mechanism": "unknown"}])
    def test_should_hide_a_secret_beside_a_bad_mechanism(
        self, mechanism: dict[str, str]
    ) -> None:
        """The model that contains the union raises this error, not a SASL model."""
        expect_hidden(kafka.Properties, {"sasl": {"password": SECRET, **mechanism}})
