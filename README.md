# monobank

A [Family Hub](https://github.com/devXpro/family-hub) module: the balance of one monobank card per family, said in
złoty. Connector URL: `https://<hub>/mcp/monobank`.

## What it does

One read-only MCP tool, `card_balance`: the card's balance in its own currency and in złoty (`balance_pln`),
converted roughly by monobank's public rate (`/bank/currency`, `rateCross` or the middle of buy and sell). A card
with a credit limit also gets `own_funds` / `own_funds_pln` (the balance without the limit). Times are in
Europe/Warsaw.

## Setup (per family, on the module's page in the hub)

| Key | Type | What |
|---|---|---|
| `token` | secret | a personal token from https://api.monobank.ua/ (scan the QR in the monobank app) |
| `card` | text | the card's last 4 digits (a full number is accepted; only the last 4 are kept) |

Saving the form asks the bank once and finds the account whose masked card number ends in those digits. The form
shows a code when that fails: `invalid_token`, `invalid_card`, `card_not_found`, `ambiguous_card`, `rate_limited`
or `bank_unavailable` (the last two are retried by the next balance request).

## Limits of the bank

monobank answers `client-info` once a minute per token. The answer is cached for a minute per family; when the bank
cannot be asked yet or fails, the last answer is served with a `note` and its `as_of` time. The public rates are
cached for 15 minutes for the whole process.

## Data

One Mongo document per family. The token and the cached answer are sealed with AES-256-GCM under a per-family data
key, wrapped by the hub's KEK (`internal/vault`); deleting the family drops the document. Logs hold no token,
balance or card digits. The hub's Resources page asks `GET /hub/v1/usage` for each family's bytes: the size of its
document (`$bsonSize`), scanned at most every 5 minutes; sizes only, never content.

## Develop

```sh
make test          # unit tests, a fake monobank, the hub's conformance suite in-process
make integration   # the Mongo store in a throwaway mongo:8.0 container
make lint
make check FAMILY_HUB=../family-hub   # hubctl: docker build, sandboxed run, conformance
make vendor        # after a dependency change (GOPRIVATE=github.com/devXpro)
```

## Release

Bump `version` in `hub-module.yaml` and `cmd/monobank/main.go`, push `main`, then
`git tag -a vX.Y.Z -m "…" && git push origin vX.Y.Z`; the hub offers the update.
