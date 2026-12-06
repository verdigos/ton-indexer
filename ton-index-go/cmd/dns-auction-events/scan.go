package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"
	"github.com/toncenter/ton-indexer/ton-index-go/index/models"
)

const itemTxQuery = `SELECT t.account::text, t.mc_block_seqno, t.hash::text, t.lt, t.now,
       coalesce(t.aborted, true), coalesce(t.compute_success, false),
       m.direction::text, m.source::text, m.destination::text,
       m.value, m.opcode, coalesce(m.bounced, false), m.body_hash::text
FROM transactions t
JOIN messages m
  ON m.tx_hash = t.hash AND m.tx_lt = t.lt AND m.mc_seqno = t.mc_block_seqno
WHERE t.account = ANY($1::tonaddr[])
ORDER BY t.account, t.lt, t.hash, m.direction, m.created_lt NULLS FIRST, m.msg_hash`

const pgBodiesQuery = `SELECT hash::text, body::text FROM message_contents WHERE hash = ANY($1::tonhash[])`

// Write the immutable event payload and its lex indexes only when the payload key is absent,
// so records written live by the worker always win.
var writeIfAbsentScript = redis.NewScript(`
if redis.call('SET', KEYS[1], ARGV[1], 'NX') then
  redis.call('ZADD', KEYS[2], 0, ARGV[2])
  if KEYS[3] and KEYS[3] ~= '' then
    redis.call('ZADD', KEYS[3], 0, ARGV[3])
  end
  return 1
end
return 0
`)

type tonItem struct {
	Address    string
	Collection string
	Params     networkParams
}

type itemTxRow struct {
	Account        string
	McSeqno        int32
	TxHash         string
	Lt             int64
	Now            *int32
	Aborted        bool
	ComputeSuccess bool
	Direction      string
	Source         *string
	Destination    *string
	Value          *int64
	Opcode         *int32
	Bounced        bool
	BodyHash       *string
}

func u64Key(v uint64) string {
	s := strconv.FormatUint(v, 10)
	if len(s) >= 20 {
		return s
	}
	return strings.Repeat("0", 20-len(s)) + s
}

func eventPayloadKey(txHash string) string {
	return keyPrefix + ":dns_auction_events:" + txHash + ":payload"
}

func itemIndexKey(item string) string {
	return keyPrefix + ":idx:dns_auction_events:nft_item:" + item + ":by_lt"
}

func bidderIndexKey(bidder string) string {
	return keyPrefix + ":idx:dns_auction_events:bidder:" + bidder + ":by_lt"
}

func loadTonItems(ctx context.Context, kv redis.UniversalClient, pause time.Duration) ([]tonItem, error) {
	seen := make(map[string]struct{})
	var items []tonItem
	for _, col := range tonCollections {
		key := keyPrefix + ":idx:nft_items:collection:" + col.root + ":by_index"
		log.Printf("loading .ton items of collection %s", col.root)
		loaded := 0
		for start := int64(0); ; start += 1000 {
			if start > 0 && pause > 0 {
				time.Sleep(pause)
			}
			members, err := kv.ZRange(ctx, key, start, start+999).Result()
			if err != nil {
				return nil, fmt.Errorf("zrange %s: %w", key, err)
			}
			for _, member := range members {
				_, item, ok := strings.Cut(member, ":")
				if !ok || item == "" {
					return nil, fmt.Errorf("invalid member in %s: %q", key, member)
				}
				item = strings.ToUpper(item)
				if _, dup := seen[item]; dup {
					continue
				}
				seen[item] = struct{}{}
				items = append(items, tonItem{
					Address:    item,
					Collection: col.root,
					Params:     col.params,
				})
			}
			loaded += len(members)
			if len(members) < 1000 {
				break
			}
			if loaded%100000 == 0 {
				log.Printf("collection %s: %d items loaded", col.root, loaded)
			}
		}
		log.Printf("collection %s: %d items", col.root, loaded)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Address < items[j].Address })
	return items, nil
}

func fetchBatchTransactions(ctx context.Context, conn *pgx.Conn, batch []tonItem) (map[string][]replayTx, error) {
	addrs := make([]string, len(batch))
	for i, it := range batch {
		addrs[i] = it.Address
	}
	rows, err := conn.Query(ctx, itemTxQuery, addrs)
	if err != nil {
		return nil, fmt.Errorf("query transactions: %w", err)
	}
	rawRows, err := pgx.CollectRows(rows, pgx.RowToStructByPos[itemTxRow])
	if err != nil {
		return nil, fmt.Errorf("scan transactions: %w", err)
	}

	byItem := make(map[string][]replayTx, len(batch))
	type txKey struct {
		account string
		lt      int64
		hash    string
	}
	var lastKey txKey
	var curTx *replayTx

	for _, r := range rawRows {
		acc := strings.ToUpper(r.Account)
		k := txKey{account: acc, lt: r.Lt, hash: r.TxHash}
		if curTx == nil || k != lastKey {
			var now int64
			if r.Now != nil {
				now = int64(*r.Now)
			}
			byItem[acc] = append(byItem[acc], replayTx{
				McSeqno:        r.McSeqno,
				Hash:           r.TxHash,
				Lt:             uint64(r.Lt),
				Now:            now,
				Aborted:        r.Aborted,
				ComputeSuccess: r.ComputeSuccess,
			})
			txs := byItem[acc]
			curTx = &txs[len(txs)-1]
			lastKey = k
		}

		var valStr string
		if r.Value != nil {
			valStr = strconv.FormatInt(*r.Value, 10)
		} else {
			valStr = "0"
		}
		var op uint32
		if r.Opcode != nil {
			op = uint32(*r.Opcode)
		}

		if r.Direction == "in" {
			in := &replayInMsg{
				Value:   valStr,
				Opcode:  op,
				Bounced: r.Bounced,
			}
			if r.Source != nil {
				in.Source = strings.ToUpper(*r.Source)
			}
			if r.BodyHash != nil {
				in.BodyHash = *r.BodyHash
			}
			curTx.InMsg = in
		} else if r.Direction == "out" {
			out := replayOutMsg{
				Opcode: op,
				Value:  valStr,
			}
			if r.Destination != nil {
				out.Destination = strings.ToUpper(*r.Destination)
			}
			curTx.OutMsgs = append(curTx.OutMsgs, out)
		}
	}
	return byItem, nil
}

func itemNeedsTransferBodies(txs []replayTx) bool {
	for _, tx := range txs {
		if !isEffectiveTx(tx) || tx.InMsg.Opcode != opDNSBalanceRelease {
			continue
		}
		hasPayout := false
		for _, o := range tx.OutMsgs {
			if o.Opcode == opDNSBalanceRelease && o.Destination != "" {
				hasPayout = true
				break
			}
		}
		if !hasPayout {
			return true
		}
	}
	return false
}

func collectNeededBodyHashes(batch []tonItem, byItem map[string][]replayTx) []string {
	seen := make(map[string]struct{})
	var hashes []string
	for _, it := range batch {
		txs := byItem[it.Address]
		needTransfers := itemNeedsTransferBodies(txs)
		seenDeploy := false
		for _, tx := range txs {
			if !isEffectiveTx(tx) || tx.InMsg.BodyHash == "" {
				continue
			}
			need := false
			if !seenDeploy && strings.EqualFold(tx.InMsg.Source, it.Collection) {
				seenDeploy = true
				need = true
			} else if needTransfers && tx.InMsg.Opcode == opTransfer {
				hasOwnershipAssigned := false
				for _, o := range tx.OutMsgs {
					if o.Opcode == opOwnershipAssigned && o.Destination != "" {
						hasOwnershipAssigned = true
						break
					}
				}
				if !hasOwnershipAssigned {
					need = true
				}
			}
			if need {
				if _, ok := seen[tx.InMsg.BodyHash]; !ok {
					seen[tx.InMsg.BodyHash] = struct{}{}
					hashes = append(hashes, tx.InMsg.BodyHash)
				}
			}
		}
	}
	return hashes
}

func fetchBodies(ctx context.Context, kv redis.UniversalClient, conn *pgx.Conn, hashes []string, batchSize int, pause time.Duration) (map[string]string, error) {
	bodies := make(map[string]string, len(hashes))
	if len(hashes) == 0 {
		return bodies, nil
	}

	if kv != nil {
		for start := 0; start < len(hashes); start += batchSize {
			if start > 0 && pause > 0 {
				time.Sleep(pause)
			}
			chunk := hashes[start:min(start+batchSize, len(hashes))]
			keys := make([]string, len(chunk))
			for i, h := range chunk {
				keys[i] = keyPrefix + ":message_contents:" + h + ":payload"
			}
			vals, err := kv.MGet(ctx, keys...).Result()
			if err != nil {
				return nil, fmt.Errorf("mget message_contents: %w", err)
			}
			for i, v := range vals {
				s, ok := v.(string)
				if !ok || s == "" {
					continue
				}
				var mc struct {
					Body string `json:"body"`
				}
				if err := json.Unmarshal([]byte(s), &mc); err != nil {
					return nil, fmt.Errorf("decode message_contents %s: %w", chunk[i], err)
				}
				if mc.Body != "" {
					bodies[chunk[i]] = mc.Body
				}
			}
		}
	}

	var missing []string
	for _, h := range hashes {
		if _, ok := bodies[h]; !ok {
			missing = append(missing, h)
		}
	}
	if len(missing) > 0 && conn != nil {
		rows, err := conn.Query(ctx, pgBodiesQuery, missing)
		if err != nil {
			return nil, fmt.Errorf("query message_contents: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var hash string
			var body *string
			if err := rows.Scan(&hash, &body); err != nil {
				return nil, fmt.Errorf("scan message_contents: %w", err)
			}
			if body != nil && *body != "" {
				bodies[hash] = *body
			}
		}
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("iterate message_contents: %w", err)
		}
	}

	return bodies, nil
}

func attachBodies(batch []tonItem, byItem map[string][]replayTx, bodies map[string]string) {
	for _, it := range batch {
		txs := byItem[it.Address]
		for i := range txs {
			if txs[i].InMsg != nil && txs[i].InMsg.BodyHash != "" {
				if body, ok := bodies[txs[i].InMsg.BodyHash]; ok {
					txs[i].InMsg.BodyB64 = body
				}
			}
		}
	}
}

func writeEventBatch(ctx context.Context, dst redis.UniversalClient, outWriter io.Writer, events []models.DNSAuctionEvent, batchSize int, pause time.Duration) (applied int, skipped int, err error) {
	if outWriter != nil {
		enc := json.NewEncoder(outWriter)
		for _, ev := range events {
			if err := enc.Encode(ev); err != nil {
				return applied, skipped, fmt.Errorf("encode jsonl: %w", err)
			}
		}
	}
	if dst == nil || len(events) == 0 {
		return applied, skipped, nil
	}

	for start := 0; start < len(events); start += batchSize {
		chunk := events[start:min(start+batchSize, len(events))]
		pipe := dst.Pipeline()
		cmds := make([]*redis.Cmd, 0, len(chunk))
		for _, ev := range chunk {
			data, err := json.Marshal(ev)
			if err != nil {
				return applied, skipped, fmt.Errorf("marshal event %s: %w", ev.TxHash, err)
			}
			ltStr := u64Key(ev.TxLt)
			keys := []string{
				eventPayloadKey(string(ev.TxHash)),
				itemIndexKey(string(ev.NftItemAddress)),
			}
			args := []interface{}{
				string(data),
				ltStr + ":" + string(ev.TxHash),
			}
			if ev.Bid != nil {
				keys = append(keys, bidderIndexKey(string(ev.Bid.Bidder)))
				args = append(args, ltStr+":"+string(ev.NftItemAddress)+":"+string(ev.TxHash))
			}
			cmds = append(cmds, writeIfAbsentScript.EvalSha(ctx, pipe, keys, args...))
		}
		if _, err := pipe.Exec(ctx); err != nil {
			return applied, skipped, fmt.Errorf("exec kvrocks write batch: %w", err)
		}
		for _, cmd := range cmds {
			n, err := cmd.Int()
			if err != nil {
				return applied, skipped, fmt.Errorf("read kvrocks write result: %w", err)
			}
			if n == 1 {
				applied++
			} else {
				skipped++
			}
		}
		if pause > 0 {
			time.Sleep(pause)
		}
	}
	return applied, skipped, nil
}

func run(ctx context.Context, srcKV redis.UniversalClient, dstKV redis.UniversalClient, pgDsn string, outPath string, batchSize int, pause time.Duration) error {
	items, err := loadTonItems(ctx, srcKV, pause)
	if err != nil {
		return fmt.Errorf("load .ton items: %w", err)
	}
	log.Printf(".ton items total: %d", len(items))

	conn, err := openPG(ctx, pgDsn)
	if err != nil {
		return err
	}
	defer conn.Close(ctx)

	if dstKV != nil {
		if err := writeIfAbsentScript.Load(ctx, dstKV).Err(); err != nil {
			return fmt.Errorf("load write script: %w", err)
		}
	}

	var outFile *os.File
	var outBuf *bufio.Writer
	if outPath != "" {
		outFile, err = os.Create(outPath)
		if err != nil {
			return fmt.Errorf("create -out %s: %w", outPath, err)
		}
		defer outFile.Close()
		outBuf = bufio.NewWriter(outFile)
	}

	var (
		totalEvents  int
		totalApplied int
		totalSkipped int
		failedItems  int
	)

	for start := 0; start < len(items); start += batchSize {
		end := min(start+batchSize, len(items))
		batch := items[start:end]

		byItem, err := fetchBatchTransactions(ctx, conn, batch)
		if err != nil {
			return fmt.Errorf("batch %d-%d: %w", start, end, err)
		}
		neededHashes := collectNeededBodyHashes(batch, byItem)
		bodies, err := fetchBodies(ctx, srcKV, conn, neededHashes, batchSize, pause)
		if err != nil {
			return fmt.Errorf("batch %d-%d bodies: %w", start, end, err)
		}
		attachBodies(batch, byItem, bodies)

		var batchEvents []models.DNSAuctionEvent
		for _, it := range batch {
			evs, err := replayItemTransactions(it.Address, it.Collection, it.Params, byItem[it.Address])
			if err != nil {
				failedItems++
				log.Printf("skip item %s: %v", it.Address, err)
				continue
			}
			batchEvents = append(batchEvents, evs...)
		}

		var outWriter io.Writer
		if outBuf != nil {
			outWriter = outBuf
		}
		applied, skipped, err := writeEventBatch(ctx, dstKV, outWriter, batchEvents, batchSize, pause)
		if err != nil {
			return fmt.Errorf("batch %d-%d write: %w", start, end, err)
		}
		totalEvents += len(batchEvents)
		totalApplied += applied
		totalSkipped += skipped

		if end%1000 == 0 || end == len(items) {
			log.Printf("processed %d/%d items: events=%d applied=%d skipped_existing=%d failed_items=%d",
				end, len(items), totalEvents, totalApplied, totalSkipped, failedItems)
		}
		if pause > 0 && end < len(items) {
			time.Sleep(pause)
		}
	}

	if outBuf != nil {
		if err := outBuf.Flush(); err != nil {
			return fmt.Errorf("flush -out: %w", err)
		}
	}

	log.Printf("done: items=%d events=%d applied=%d skipped_existing=%d failed_items=%d written=%v",
		len(items), totalEvents, totalApplied, totalSkipped, failedItems, dstKV != nil)
	return nil
}
