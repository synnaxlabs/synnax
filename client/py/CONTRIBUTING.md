# Contributing to the Synnax Python client

If you haven't already, read the [Synnax Contribution Guide](../../CONTRIBUTING.md)
before continuing.

## Development environment setup

To get started contributing to the Synnax Python client, read the development
environment setup guide for [macOS](../../docs/tech/setup-macos.md) or
[windows](../../docs/tech/setup-windows.md).

As an additional step, read the
**[Python Build System Guide](../../docs/tech/python/python.md)** for instructions on
how we work with Python in the Synnax monorepo.

## Essential commands

These are also covered in the
[Python Build System Guide](../../docs/tech/python/python.md).

### Installing dependencies

To install the dependencies, run the following command from the `client/py` directory:

```bash
uv sync
```

### Running the tests

To run the entire test suite, you need to have a development Synnax cluster running and
listening on `localhost:9090`, or on the port in `SYNNAX_TEST_PORT`. To start one, read
the [Core contribution guide](../../core/CONTRIBUTING.md). Then, run the following
command from the `client/py` directory:

```bash
uv run pytest
```

## BEFORE YOU SUBMIT A PULL REQUEST

Make sure you read the
**[BEFORE YOU SUBMIT A PULL REQUEST](../../docs/tech/python/python.md#5-before-you-submit-a-pull-request)**
section of the Python Build System Guide.
