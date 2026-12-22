# Funding and recovery

Discover current network IDs with `panda ethnode networks`. Use `lb` for the
network's load balanced execution endpoint. Unlocked RPC accounts are not an
assumed funding path.

Save the wallet locally **before** starting a claim. For example:

```bash
panda evm wallet --output-file wallet.json
```

This generates the key locally, writes a new mode-0600 file, and prints only
the address and file path. Existing files are never overwritten.
Read the address from that file and pass it to the faucet command.
Keep the private key private; the faucet only needs the address.

Mining runs in the local panda-server as a server-owned job:

```bash
panda ethnode networks
address=$(jq -r .address wallet.json)
panda evm faucet glamsterdam-devnet-8 "$address" --amount-wei 100000000000000000000
```

The command prints the job ID, then waits for a successful on-chain receipt.
`--wait-timeout` bounds only that wait; the server's claim budget does not
override it.

A returned transaction hash can still be pending. Check
`eth_getTransactionReceipt` and the original address's `eth_getBalance` with
`panda ethnode execution-rpc <network> lb ...` before spending or retrying. After a
timeout or disconnect, do those checks first. Do not create a replacement
wallet to recover a claim: funding targets the original address.

## Long claims

Start the claim with `--no-wait`, save the job ID immediately, and poll it
separately:

```bash
panda evm faucet glamsterdam-devnet-8 "$address" --amount-wei 100000000000000000000 --no-wait > claim.json
job_id=$(jq -r .job_id claim.json)
panda evm faucet-status "$job_id" --wait
```

The server owns a 12-minute job budget, independent of CLI interrupts and HTTP
disconnects. Interrupting the CLI terminates only the caller; it does not
cancel the job. Server shutdown cancels work; job records are in memory and do
not survive a server restart.

States are `mining`, `submitted`, `confirmed`, and `failed`. Submission is an
attempt, not evidence of funds landing; a hash is provided when available.
`confirmed` requires a successful on-chain receipt. `terminal` means background
work has stopped. A terminal `submitted` job has an uncertain outcome; status
polls can recover its delayed hash/receipt. Check the original balance as well.

Repeating the same network, address and amount recovers the existing job for
one hour after background work ends. A stable `--request-id` also recovers
that request. Reusing a request ID with another amount is rejected. Use a
**new** request ID only for an intentional additional claim, after checking
the previous claim's outcome. Records expire after one hour; after expiry or
restart, check balance/receipt before starting again.

The local server bounds work to eight active jobs, 256 retained jobs and 1,024
recovery keys. These resource limits supplement the faucet/proxy abuse limits;
they do not replace address quotas or wallet ceilings.
