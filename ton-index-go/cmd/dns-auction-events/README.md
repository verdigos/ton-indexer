# dns-auction-events

Backfills immutable `.ton` DNS auction event records (`dns_auction_events`) and their item/bidder lex indexes into Kvrocks by replaying item transaction histories from PostgreSQL.

## How it works

1. Loads all `.ton` DNS item addresses from Kvrocks (`ton-index:v1:idx:nft_items:collection:<root>:by_index` for both mainnet and testnet `.ton` collections).
2. Reads each item's transactions and messages in logical-time order from PostgreSQL (read-only connection) and fetches deploy/transfer bodies from Kvrocks `message_contents` (falling back to PostgreSQL `message_contents`).
3. Replays the `.ton` DNS item contract rules with per-network auction duration constants selected by collection address.
4. Writes each event payload and its item/bidder index members to Kvrocks only when the payload key is absent (`SET NX`), so live records written by the index worker always win.

## Usage

Build from `ton-index-go/`:

```bash
go build -o dns-auction-events ./cmd/dns-auction-events
```

Dry run (no Kvrocks writes, optional JSONL dump):

```bash
./dns-auction-events \
  -pg 'postgresql://user:pass@pg-host:5432/ton_index' \
  -kvrocks 'kvrocks-master:6666' \
  -kvrocks-password "$KVROCKS_PASSWORD" \
  -dry-run \
  -out /tmp/dns-auction-events.jsonl
```

Run backfill:

```bash
./dns-auction-events \
  -pg 'postgresql://user:pass@pg-host:5432/ton_index' \
  -kvrocks 'kvrocks-master:6666' \
  -kvrocks-password "$KVROCKS_PASSWORD" \
  -batch-size 100 \
  -pause 200ms
```

Point `-pg` at whichever PostgreSQL instance holds the full transaction history for the deployment.

## Flags

- `-pg`: PostgreSQL connection string with full transaction history (default `postgresql://localhost:5432`).
- `-kvrocks`: Kvrocks master address (required).
- `-kvrocks-password`: Kvrocks password.
- `-dry-run`: Replay history without writing to Kvrocks.
- `-out`: Optional path to write replayed event records as JSON lines.
- `-batch-size`: Items per Postgres query and records per Kvrocks write batch (default `100`).
- `-pause`: Pause between batches (default `200ms`).
