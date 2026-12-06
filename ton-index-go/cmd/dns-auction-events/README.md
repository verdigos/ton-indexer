# dns-auction-events

Backfills immutable `.ton` DNS auction event records (`dns_auction_events`) and their item/bidder lex indexes into Kvrocks by replaying item transaction histories from PostgreSQL.

## How it works

1. Loads all `.ton` DNS item addresses from Kvrocks (`ton-index:v1:idx:nft_items:collection:<root>:by_index` for both mainnet and testnet `.ton` collections).
2. Reads each item's transactions and messages in logical-time order from PostgreSQL (read-only connection) in batches of 100 with 200 ms pauses, and fetches deploy/transfer bodies from Kvrocks `message_contents` (falling back to PostgreSQL `message_contents`).
3. Replays the `.ton` DNS item contract rules with per-network auction duration constants selected by collection address.
4. Writes each event row hash (`source_mc_seqno`, index snapshot), payload, and lex index members to Kvrocks only when `source_mc_seqno` is absent on the row hash, mirroring the worker's `set_indexed_once` layout so live records always win.

## Usage

Build from `ton-index-go/`:

```bash
go build -o dns-auction-events ./cmd/dns-auction-events
```

Dry run (no Kvrocks writes):

```bash
./dns-auction-events \
  -pg 'postgresql://user:pass@pg-host:5432/ton_index' \
  -kvrocks 'kvrocks-master:6666' \
  -kvrocks-password "$KVROCKS_PASSWORD" \
  -dry-run
```

Run backfill:

```bash
./dns-auction-events \
  -pg 'postgresql://user:pass@pg-host:5432/ton_index' \
  -kvrocks 'kvrocks-master:6666' \
  -kvrocks-password "$KVROCKS_PASSWORD"
```

Point `-pg` at whichever PostgreSQL instance holds the full transaction history for the deployment.

## Flags

- `-pg`: PostgreSQL connection string with full transaction history (default `postgresql://localhost:5432`).
- `-kvrocks`: Kvrocks master address (required).
- `-kvrocks-password`: Kvrocks password.
- `-dry-run`: Replay history without writing to Kvrocks.
