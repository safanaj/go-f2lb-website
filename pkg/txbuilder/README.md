# Payer: first live test on mainnet

The payer (`pkg/txbuilder`) was rewritten from scratch for 0.5.5, on top of
`pkg/cardanotx`, without `cardano-go`. It has only been validated against the
Cardano ledger decoder (`cardano-cli conway transaction sign` round trip in the
tests) and with stubbed chain access: **no transaction built by the new code has
ever been submitted**, and no member wallet has ever signed one.

The first real delegation on mainnet is the live test. Do not delete this file
until the checklist below has been gone through at least once.

## Before

- [ ] the service runs with `--secrets-path` / `--secrets-passphrase`, and
      `GET /api/v0/dump.payer` returns the payer UTxOs
      (keys `metadata2utxo`, `utxos`, `processing`, `pending`)
- [ ] the bucket keys in `metadata2utxo` are the expected members (`shared`
      for the UTxOs of the old transactions without a member)

## During the first delegation

- [ ] `BuildDelegationTx` (api v1/v2) returns a non empty hex
- [ ] the member wallet (Typhon / Eternl / Lace) loads the transaction: the
      outputs are in the Babbage map form and the metadata is `{674: {"msg": ["F2LB: <member>"]}}`,
      both valid in Conway but different bytes from the transactions built by
      `cardano-go` (array outputs)
- [ ] the fee shown by the wallet is the one computed by the builder
- [ ] the wallet only asks for the member signature: the payer witness is
      already there
- [ ] the transaction is accepted by the node (fee, TTL = tip + 600 slots,
      min lovelace on the change output)

## After the confirmation

- [ ] the change UTxO is back at the payer address
- [ ] Koios `/tx_metadata` for the transaction returns
      `{"674": {"msg": ["F2LB: <member>"]}}`
- [ ] about 30 minutes later (or after a `Refresh()`) `dump.payer` shows the
      change UTxO in the member's bucket, not in `shared`
- [ ] a second delegation for the same member is paid by that change UTxO

If something fails, the transaction hex and the `dump.payer` output before and
after are the data to keep.
