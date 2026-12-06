package crud

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/redis/go-redis/v9"
	"github.com/toncenter/ton-indexer/ton-index-go/index/models"
)

type testKvrocksServer struct {
	ln    net.Listener
	mu    sync.Mutex
	kv    map[string]string
	zsets map[string]map[string]struct{}
	mgets int
}

func startTestKvrocksServer(t *testing.T) (*testKvrocksServer, *KvrocksStore) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	s := &testKvrocksServer{
		ln:    ln,
		kv:    map[string]string{},
		zsets: map[string]map[string]struct{}{},
	}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go s.serve(conn)
		}
	}()
	t.Cleanup(func() { ln.Close() })

	client := redis.NewClient(&redis.Options{
		Addr:     ln.Addr().String(),
		Protocol: 2,
	})
	t.Cleanup(func() { client.Close() })
	return s, &KvrocksStore{client: client}
}

func (s *testKvrocksServer) setPayload(table, id string, v any) {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	s.mu.Lock()
	s.kv[kvrocksKeyPrefix+":"+table+":"+id+":payload"] = string(raw)
	s.mu.Unlock()
}

func (s *testKvrocksServer) addIndex(table, name, member string) {
	key := kvrocksKeyPrefix + ":idx:" + table + ":" + name
	s.mu.Lock()
	if s.zsets[key] == nil {
		s.zsets[key] = map[string]struct{}{}
	}
	s.zsets[key][member] = struct{}{}
	s.mu.Unlock()
}

func (s *testKvrocksServer) mgetCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mgets
}

func (s *testKvrocksServer) resetMgetCount() {
	s.mu.Lock()
	s.mgets = 0
	s.mu.Unlock()
}

func (s *testKvrocksServer) serve(conn net.Conn) {
	defer conn.Close()
	r := bufio.NewReader(conn)
	w := bufio.NewWriter(conn)
	for {
		args, err := readTestRespArray(r)
		if err != nil {
			return
		}
		if len(args) == 0 {
			continue
		}
		cmd := strings.ToUpper(args[0])
		switch cmd {
		case "HELLO":
			w.WriteString("-ERR unknown command 'HELLO'\r\n")
		case "CLIENT", "PING":
			w.WriteString("+OK\r\n")
		case "SCRIPT":
			if len(args) >= 3 && strings.ToUpper(args[1]) == "LOAD" {
				sum := sha1.Sum([]byte(args[2]))
				sha := hex.EncodeToString(sum[:])
				fmt.Fprintf(w, "$%d\r\n%s\r\n", len(sha), sha)
			} else {
				w.WriteString("+OK\r\n")
			}
		case "GET":
			s.mu.Lock()
			v, ok := s.kv[args[1]]
			s.mu.Unlock()
			if !ok {
				w.WriteString("$-1\r\n")
			} else {
				fmt.Fprintf(w, "$%d\r\n%s\r\n", len(v), v)
			}
		case "MGET":
			s.mu.Lock()
			s.mgets++
			vals := make([]*string, len(args)-1)
			for i, k := range args[1:] {
				if v, ok := s.kv[k]; ok {
					vv := v
					vals[i] = &vv
				}
			}
			s.mu.Unlock()
			fmt.Fprintf(w, "*%d\r\n", len(vals))
			for _, v := range vals {
				if v == nil {
					w.WriteString("$-1\r\n")
				} else {
					fmt.Fprintf(w, "$%d\r\n%s\r\n", len(*v), *v)
				}
			}
		case "ZRANGE":
			key := args[1]
			start, _ := strconv.Atoi(args[2])
			stop, _ := strconv.Atoi(args[3])
			s.mu.Lock()
			members := sortedKeys(s.zsets[key])
			s.mu.Unlock()
			members = sliceRange(members, start, stop)
			writeRespStringSlice(w, members)
		case "ZRANGEBYLEX":
			key, minB, maxB := args[1], args[2], args[3]
			offset, count := parseLimitArgs(args[4:])
			s.mu.Lock()
			members := sortedKeys(s.zsets[key])
			s.mu.Unlock()
			filtered := filterLex(members, minB, maxB)
			filtered = applyOffsetCount(filtered, offset, count)
			writeRespStringSlice(w, filtered)
		case "ZREVRANGEBYLEX":
			key, maxB, minB := args[1], args[2], args[3]
			offset, count := parseLimitArgs(args[4:])
			s.mu.Lock()
			members := sortedKeys(s.zsets[key])
			s.mu.Unlock()
			filtered := filterLex(members, minB, maxB)
			for i, j := 0, len(filtered)-1; i < j; i, j = i+1, j-1 {
				filtered[i], filtered[j] = filtered[j], filtered[i]
			}
			filtered = applyOffsetCount(filtered, offset, count)
			writeRespStringSlice(w, filtered)
		default:
			fmt.Fprintf(w, "-ERR unsupported command %s\r\n", cmd)
		}
		w.Flush()
	}
}

func sortedKeys(m map[string]struct{}) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sliceRange(s []string, start, stop int) []string {
	n := len(s)
	if n == 0 {
		return nil
	}
	if start < 0 {
		start = n + start
	}
	if stop < 0 {
		stop = n + stop
	}
	if start < 0 {
		start = 0
	}
	if stop >= n {
		stop = n - 1
	}
	if start > stop || start >= n {
		return nil
	}
	return s[start : stop+1]
}

func matchLexMin(v, bound string) bool {
	if bound == "-" {
		return true
	}
	if bound == "+" {
		return false
	}
	if strings.HasPrefix(bound, "[") {
		return v >= bound[1:]
	}
	if strings.HasPrefix(bound, "(") {
		return v > bound[1:]
	}
	return true
}

func matchLexMax(v, bound string) bool {
	if bound == "+" {
		return true
	}
	if bound == "-" {
		return false
	}
	if strings.HasPrefix(bound, "[") {
		return v <= bound[1:]
	}
	if strings.HasPrefix(bound, "(") {
		return v < bound[1:]
	}
	return true
}

func filterLex(members []string, minB, maxB string) []string {
	out := make([]string, 0, len(members))
	for _, m := range members {
		if matchLexMin(m, minB) && matchLexMax(m, maxB) {
			out = append(out, m)
		}
	}
	return out
}

func parseLimitArgs(args []string) (int, int) {
	if len(args) >= 3 && strings.EqualFold(args[0], "LIMIT") {
		off, _ := strconv.Atoi(args[1])
		cnt, _ := strconv.Atoi(args[2])
		return off, cnt
	}
	return 0, -1
}

func applyOffsetCount(s []string, offset, count int) []string {
	if offset >= len(s) {
		return nil
	}
	s = s[offset:]
	if count >= 0 && count < len(s) {
		s = s[:count]
	}
	return s
}

func writeRespStringSlice(w *bufio.Writer, items []string) {
	fmt.Fprintf(w, "*%d\r\n", len(items))
	for _, it := range items {
		fmt.Fprintf(w, "$%d\r\n%s\r\n", len(it), it)
	}
}

func readTestRespArray(r *bufio.Reader) ([]string, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return nil, err
	}
	line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
	if len(line) == 0 || line[0] != '*' {
		return nil, fmt.Errorf("expected array, got %q", line)
	}
	n, err := strconv.Atoi(line[1:])
	if err != nil {
		return nil, err
	}
	out := make([]string, n)
	for i := 0; i < n; i++ {
		hdr, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		hdr = strings.TrimSuffix(strings.TrimSuffix(hdr, "\n"), "\r")
		if len(hdr) == 0 || hdr[0] != '$' {
			return nil, fmt.Errorf("expected bulk string, got %q", hdr)
		}
		sz, err := strconv.Atoi(hdr[1:])
		if err != nil {
			return nil, err
		}
		buf := make([]byte, sz+2)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, err
		}
		out[i] = string(buf[:sz])
	}
	return out, nil
}

func strPtr(s string) *string                  { return &s }
func i64Ptr(v int64) *int64                    { return &v }
func i32Ptr(v int32) *int32                    { return &v }
func addrPtr(s string) *models.AccountAddress  { a := models.AccountAddress(s); return &a }
func testSettings() models.RequestSettings     { return models.RequestSettings{DefaultLimit: 100, MaxLimit: 1000} }

const (
	testItemA = "0:000000000000000000000000000000000000000000000000000000000000000A"
	testItemB = "0:000000000000000000000000000000000000000000000000000000000000000B"
	testItemC = "0:000000000000000000000000000000000000000000000000000000000000000C"
	testAlice = "0:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	testBob   = "0:BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB"
	testSale  = "0:CCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCC"
)

func TestQueryDNSAuctionsGlobalAndBidder(t *testing.T) {
	srv, store := startTestKvrocksServer(t)
	now := int64(1750000000)

	// Item A: won (end <= now), bidder Alice
	srv.setPayload("dns_entries", testItemA, map[string]any{
		"nft_item_address": testItemA, "domain": "alpha.ton",
		"max_bid_address": testAlice, "max_bid_amount": "1000",
		"auction_end_time": "1749999000", "last_fill_up_time": "1749995000", "destroyed": false,
	})
	// Item B: bidding (end > now), bidder Bob
	srv.setPayload("dns_entries", testItemB, map[string]any{
		"nft_item_address": testItemB, "domain": "beta.ton",
		"max_bid_address": testBob, "max_bid_amount": "2000",
		"auction_end_time": "1750001000", "last_fill_up_time": "1749999500", "destroyed": false,
	})
	// Item C: bidding (end > now), bidder Alice
	srv.setPayload("dns_entries", testItemC, map[string]any{
		"nft_item_address": testItemC, "domain": "gamma.ton",
		"max_bid_address": testAlice, "max_bid_amount": "3000",
		"auction_end_time": "1750002000", "last_fill_up_time": "1749999900", "destroyed": false,
	})

	for _, row := range []struct {
		item, bidder, end string
	}{
		{testItemA, testAlice, "1749999000"},
		{testItemB, testBob, "1750001000"},
		{testItemC, testAlice, "1750002000"},
	} {
		member := padDecimalString(row.end, 20) + ":" + row.item
		srv.addIndex("dns_entries", "auctions:by_auction_end_time", member)
		srv.addIndex("dns_entries", "bidder:"+row.bidder+":by_auction_end_time", member)
	}

	ctx := context.Background()
	st := testSettings()

	// Global state=bidding without bidder, paginated limit=1.
	page1, cursor1, err := store.queryDNSAuctionsAt(ctx, models.DNSAuctionsRequest{
		State: "bidding", LimitParams: models.LimitParams{Limit: i32Ptr(1)},
	}, st, now)
	if err != nil {
		t.Fatalf("page1 err: %v", err)
	}
	if len(page1) != 1 || page1[0].Domain != "beta.ton" || page1[0].Finished || cursor1 == nil {
		t.Fatalf("unexpected page1: %+v cursor=%v", page1, cursor1)
	}

	page2, cursor2, err := store.queryDNSAuctionsAt(ctx, models.DNSAuctionsRequest{
		State: "bidding", After: cursor1, LimitParams: models.LimitParams{Limit: i32Ptr(1)},
	}, st, now)
	if err != nil {
		t.Fatalf("page2 err: %v", err)
	}
	if len(page2) != 1 || page2[0].Domain != "gamma.ton" || page2[0].Finished || cursor2 == nil {
		t.Fatalf("unexpected page2: %+v cursor=%v", page2, cursor2)
	}

	page3, cursor3, err := store.queryDNSAuctionsAt(ctx, models.DNSAuctionsRequest{
		State: "bidding", After: cursor2, LimitParams: models.LimitParams{Limit: i32Ptr(1)},
	}, st, now)
	if err != nil {
		t.Fatalf("page3 err: %v", err)
	}
	if len(page3) != 0 || cursor3 != nil {
		t.Fatalf("expected empty page3, got %+v cursor=%v", page3, cursor3)
	}

	// Global state=won without bidder.
	won, _, err := store.queryDNSAuctionsAt(ctx, models.DNSAuctionsRequest{State: "won"}, st, now)
	if err != nil || len(won) != 1 || won[0].Domain != "alpha.ton" || !won[0].Finished {
		t.Fatalf("unexpected won: %+v err=%v", won, err)
	}

	// Bidder-filtered still reads bidder:<addr>:by_auction_end_time.
	aliceAll, _, err := store.queryDNSAuctionsAt(ctx, models.DNSAuctionsRequest{
		Bidder: addrPtr(testAlice), State: "all",
	}, st, now)
	if err != nil || len(aliceAll) != 2 || aliceAll[0].Domain != "alpha.ton" || aliceAll[1].Domain != "gamma.ton" {
		t.Fatalf("unexpected aliceAll: %+v err=%v", aliceAll, err)
	}
}

func TestQueryDNSRecordsPart2(t *testing.T) {
	srv, store := startTestKvrocksServer(t)

	// Item A: real_owner=Alice, nft_item_owner=Sale (on_sale=true via nft_items), last_fill_up_time=nil (sorts as 0), no auction.
	srv.setPayload("dns_entries", testItemA, map[string]any{
		"nft_item_address": testItemA, "nft_item_owner": testSale, "real_owner": testAlice,
		"domain": "oldest.ton", "dns_wallet": testAlice, "destroyed": false,
	})
	srv.setPayload("nft_items", testItemA, map[string]any{
		"address": testItemA, "owner_address": testSale, "real_owner": testAlice, "destroyed": false,
	})
	srv.addIndex("dns_entries", "real_owner:"+testAlice+":by_last_fill_up_time", padDecimalString("0", 20)+":"+testItemA)
	srv.addIndex("dns_entries", "wallet:"+testAlice+":by_domain", "00000000000000000010:oldest.ton:"+testItemA)

	// Item B: real_owner=Alice, nft_item_owner=Alice (on_sale=false), last_fill_up_time=1700000100, has active auction.
	srv.setPayload("dns_entries", testItemB, map[string]any{
		"nft_item_address": testItemB, "nft_item_owner": testAlice, "real_owner": testAlice,
		"domain": "mid.ton", "last_fill_up_time": "1700000100",
		"max_bid_address": testBob, "max_bid_amount": "5000", "auction_end_time": "1700003700",
		"destroyed": false,
	})
	srv.setPayload("nft_items", testItemB, map[string]any{
		"address": testItemB, "owner_address": testAlice, "real_owner": testAlice, "destroyed": false,
	})
	srv.addIndex("dns_entries", "real_owner:"+testAlice+":by_last_fill_up_time", padDecimalString("1700000100", 20)+":"+testItemB)

	// Item C: real_owner=Alice, nft_item_owner=Sale (no nft_items row -> fallback on_sale=true from dns_entries), last_fill_up_time=1700000200.
	srv.setPayload("dns_entries", testItemC, map[string]any{
		"nft_item_address": testItemC, "nft_item_owner": testSale, "real_owner": testAlice,
		"domain": "newest.ton", "last_fill_up_time": "1700000200", "destroyed": false,
	})
	srv.addIndex("dns_entries", "real_owner:"+testAlice+":by_last_fill_up_time", padDecimalString("1700000200", 20)+":"+testItemC)

	ctx := context.Background()
	st := testSettings()

	// Owner filter sorted by last_fill_up_time ascending with cursor pagination (limit=2).
	recs1, cur1, err := store.QueryDNSRecords(ctx, models.DNSRecordsRequest{
		Owner: addrPtr(testAlice), LimitParams: models.LimitParams{Limit: i32Ptr(2)},
	}, st)
	if err != nil {
		t.Fatalf("owner page1 err: %v", err)
	}
	if len(recs1) != 2 || cur1 == nil {
		t.Fatalf("owner page1 len=%d cursor=%v", len(recs1), cur1)
	}
	if recs1[0].Domain != "oldest.ton" || !recs1[0].OnSale || recs1[0].LastFillUpTime != nil || recs1[0].Auction != nil {
		t.Fatalf("unexpected recs1[0]: %+v", recs1[0])
	}
	if recs1[1].Domain != "mid.ton" || recs1[1].OnSale || recs1[1].LastFillUpTime == nil || *recs1[1].LastFillUpTime != 1700000100 ||
		recs1[1].Auction == nil || *recs1[1].Auction.MaxBidAddress != testBob || *recs1[1].Auction.MaxBidAmount != "5000" || *recs1[1].Auction.AuctionEndTime != 1700003700 {
		t.Fatalf("unexpected recs1[1]: %+v", recs1[1])
	}

	recs2, cur2, err := store.QueryDNSRecords(ctx, models.DNSRecordsRequest{
		Owner: addrPtr(testAlice), After: cur1, LimitParams: models.LimitParams{Limit: i32Ptr(2)},
	}, st)
	if err != nil {
		t.Fatalf("owner page2 err: %v", err)
	}
	if len(recs2) != 1 || cur2 != nil || recs2[0].Domain != "newest.ton" || !recs2[0].OnSale || *recs2[0].LastFillUpTime != 1700000200 {
		t.Fatalf("unexpected recs2: %+v cursor=%v", recs2, cur2)
	}

	// Batch nft_item_address uses ONE MGET and preserves deduplicated order.
	srv.resetMgetCount()
	batch, batchCur, err := store.QueryDNSRecords(ctx, models.DNSRecordsRequest{
		NftItemAddress: []models.AccountAddress{testItemC, testItemA, testItemC, testItemB},
	}, st)
	if err != nil {
		t.Fatalf("batch err: %v", err)
	}
	if batchCur != nil || len(batch) != 3 || batch[0].Domain != "newest.ton" || batch[1].Domain != "oldest.ton" || batch[2].Domain != "mid.ton" {
		t.Fatalf("unexpected batch: %+v cursor=%v", batch, batchCur)
	}
	if got := srv.mgetCount(); got != 1 {
		t.Fatalf("batch MGET count = %d, want 1", got)
	}

	// Over 1000 nft_item_address values rejected with 422.
	tooMany := make([]models.AccountAddress, 1001)
	for i := range tooMany {
		tooMany[i] = testItemA
	}
	if _, _, err := store.QueryDNSRecords(ctx, models.DNSRecordsRequest{NftItemAddress: tooMany}, st); err == nil {
		t.Fatal("expected 422 error for >1000 nft_item_address values")
	}
}

func TestQueryDNSAuctionParticipationPart3(t *testing.T) {
	srv, store := startTestKvrocksServer(t)

	// Helper to index an event in both item and bidder indexes.
	putEvent := func(ev models.DNSAuctionEvent) {
		srv.setPayload("dns_auction_events", string(ev.TxHash), ev)
		ltKey := padDecimalString(strconv.FormatUint(ev.TxLt, 10), 20)
		srv.addIndex("dns_auction_events", "nft_item:"+string(ev.NftItemAddress)+":by_lt", ltKey+":"+string(ev.TxHash))
		if ev.Bid != nil {
			srv.addIndex("dns_auction_events", "bidder:"+string(ev.Bid.Bidder)+":by_lt", ltKey+":"+string(ev.NftItemAddress)+":"+string(ev.TxHash))
		}
	}

	// Item A ("alpha.ton"):
	//   Auction 1 (forfeited): Alice deploys (lt=100), Bob bids (lt=110), Alice bids (lt=120) -> Alice wins, never claims.
	//   Forfeit + Auction 2 (claimed): Bob releases (lt=200, claim+release+bid), Alice bids (lt=210), Bob outbids Alice (lt=220), Bob claims (lt=230).
	//   Auction 3 (current unclaimed, active): Alice releases (lt=400), Bob bids (lt=410). dns_entries has authoritative auction_end_time=1750009999.
	srv.setPayload("dns_entries", testItemA, map[string]any{
		"nft_item_address": testItemA, "domain": "alpha.ton",
		"last_fill_up_time": "1750000410", "auction_end_time": "1750009999",
		"max_bid_address": testBob, "max_bid_amount": "2100", "destroyed": false,
	})
	putEvent(models.DNSAuctionEvent{
		SourceMcSeqno: 1, TxHash: "txA1_open", TxLt: 100, Utime: 1700000100, NftItemAddress: testItemA,
		Bid: &models.DNSAuctionEventBid{Bidder: testAlice, Amount: "1000", Opens: "deploy", AuctionEndTime: i64Ptr(1700003700)},
	})
	putEvent(models.DNSAuctionEvent{
		SourceMcSeqno: 2, TxHash: "txA1_b2", TxLt: 110, Utime: 1700000200, NftItemAddress: testItemA,
		Bid: &models.DNSAuctionEventBid{
			Bidder: testBob, Amount: "1100", AuctionEndTime: i64Ptr(1700003800),
			Outbid: &models.DNSAuctionEventOutbid{Address: testAlice, Amount: "1000"},
		},
	})
	putEvent(models.DNSAuctionEvent{
		SourceMcSeqno: 3, TxHash: "txA1_b3", TxLt: 120, Utime: 1700000300, NftItemAddress: testItemA,
		Bid: &models.DNSAuctionEventBid{
			Bidder: testAlice, Amount: "1200", AuctionEndTime: i64Ptr(1700003900),
			Outbid: &models.DNSAuctionEventOutbid{Address: testBob, Amount: "1100"},
		},
	})
	// Forfeit of Auction 1 + open of Auction 2 in same tx:
	putEvent(models.DNSAuctionEvent{
		SourceMcSeqno: 4, TxHash: "txA2_open", TxLt: 200, Utime: 1732000000, NftItemAddress: testItemA,
		Claim:   &models.DNSAuctionEventClaim{Winner: testAlice, Amount: "1200", FillUp: strPtr("200")},
		Release: &models.DNSAuctionEventRelease{PrevOwner: addrPtr(testAlice)},
		Bid:     &models.DNSAuctionEventBid{Bidder: testBob, Amount: "1000", Opens: "release", AuctionEndTime: i64Ptr(1732604800)},
	})
	putEvent(models.DNSAuctionEvent{
		SourceMcSeqno: 5, TxHash: "txA2_b2", TxLt: 210, Utime: 1732604000, NftItemAddress: testItemA,
		Bid: &models.DNSAuctionEventBid{
			Bidder: testAlice, Amount: "1500", AuctionEndTime: i64Ptr(1732607600),
			Outbid: &models.DNSAuctionEventOutbid{Address: testBob, Amount: "1000"},
		},
	})
	putEvent(models.DNSAuctionEvent{
		SourceMcSeqno: 6, TxHash: "txA2_b3", TxLt: 220, Utime: 1732604100, NftItemAddress: testItemA,
		Bid: &models.DNSAuctionEventBid{
			Bidder: testBob, Amount: "1600", AuctionEndTime: i64Ptr(1732607700),
			Outbid: &models.DNSAuctionEventOutbid{Address: testAlice, Amount: "1500"},
		},
	})
	putEvent(models.DNSAuctionEvent{
		SourceMcSeqno: 7, TxHash: "txA2_claim", TxLt: 230, Utime: 1732700000, NftItemAddress: testItemA,
		Claim: &models.DNSAuctionEventClaim{Winner: testBob, Amount: "1600", FillUp: strPtr("600")},
	})
	// Auction 3 (currently active at now=1750001000; Alice is outbid, Bob is leading):
	putEvent(models.DNSAuctionEvent{
		SourceMcSeqno: 8, TxHash: "txA3_open", TxLt: 400, Utime: 1750000400, NftItemAddress: testItemA,
		Release: &models.DNSAuctionEventRelease{PrevOwner: addrPtr(testBob), Payout: strPtr("50")},
		Bid:     &models.DNSAuctionEventBid{Bidder: testAlice, Amount: "2000", Opens: "release", AuctionEndTime: i64Ptr(1750605200)},
	})
	putEvent(models.DNSAuctionEvent{
		SourceMcSeqno: 9, TxHash: "txA3_b2", TxLt: 410, Utime: 1750000410, NftItemAddress: testItemA,
		Bid: &models.DNSAuctionEventBid{
			Bidder: testBob, Amount: "2100", // intentionally omit AuctionEndTime to verify dns_entries override
			Outbid: &models.DNSAuctionEventOutbid{Address: testAlice, Amount: "2000"},
		},
	})

	// Item B ("beta.ton"): Alice wins and hasn't claimed yet (status=won at now=1750001000), last bid lt=300.
	srv.setPayload("dns_entries", testItemB, map[string]any{
		"nft_item_address": testItemB, "domain": "beta.ton",
		"last_fill_up_time": "1749900000", "auction_end_time": "1749903600",
		"max_bid_address": testAlice, "max_bid_amount": "5000", "destroyed": false,
	})
	putEvent(models.DNSAuctionEvent{
		SourceMcSeqno: 10, TxHash: "txB1_open", TxLt: 300, Utime: 1749900000, NftItemAddress: testItemB,
		Bid: &models.DNSAuctionEventBid{Bidder: testAlice, Amount: "5000", Opens: "deploy", AuctionEndTime: i64Ptr(1749903600)},
	})

	// Item C ("gamma.ton"): Alice wins and claims (status=claimed), last bid lt=150.
	srv.setPayload("dns_entries", testItemC, map[string]any{
		"nft_item_address": testItemC, "domain": "gamma.ton",
		"last_fill_up_time": "1710010000", "destroyed": false,
	})
	putEvent(models.DNSAuctionEvent{
		SourceMcSeqno: 11, TxHash: "txC1_open", TxLt: 150, Utime: 1710000000, NftItemAddress: testItemC,
		Bid: &models.DNSAuctionEventBid{Bidder: testAlice, Amount: "3000", Opens: "deploy", AuctionEndTime: i64Ptr(1710003600)},
	})
	putEvent(models.DNSAuctionEvent{
		SourceMcSeqno: 12, TxHash: "txC1_claim", TxLt: 160, Utime: 1710010000, NftItemAddress: testItemC,
		Claim: &models.DNSAuctionEventClaim{Winner: testAlice, Amount: "3000"},
	})

	ctx := context.Background()
	st := testSettings()
	now := int64(1750001000)

	// Expected order for Alice by last bid lt descending:
	// 1) Item A Auction 3 (last bid lt=400) -> status="outbid", auction_end_time=1750009999 (from dns_entries)
	// 2) Item B Auction 1 (last bid lt=300) -> status="won"
	// 3) Item A Auction 2 (last bid lt=210) -> status="lost", outbid_utime=1732604100, refund_amount="1500", claimed_tx_hash="txA2_claim"
	// 4) Item C Auction 1 (last bid lt=150) -> status="claimed", claimed_tx_hash="txC1_claim"
	// 5) Item A Auction 1 (last bid lt=120) -> status="forfeited", bids_count(participant)=2, claimed_utime=nil, claimed_tx_hash=nil
	var all []models.DNSAuctionParticipation
	var cursor *string
	pages := 0
	for {
		pages++
		page, next, err := store.queryDNSAuctionParticipationAt(ctx, models.DNSAuctionParticipationRequest{
			Participant: addrPtr(testAlice),
			After:       cursor,
			Limit:       i32Ptr(2),
		}, st, now)
		if err != nil {
			t.Fatalf("page %d err: %v", pages, err)
		}
		all = append(all, page...)
		cursor = next
		if cursor == nil {
			break
		}
		if pages > 10 {
			t.Fatal("pagination did not terminate")
		}
	}
	if pages != 3 || len(all) != 5 {
		t.Fatalf("got %d auctions across %d pages, want 5 across 3 pages", len(all), pages)
	}

	// 1) outbid on active auction, auction_end_time from dns_entries
	if all[0].AuctionId != "txA3_open" || all[0].Participant.Status != "outbid" ||
		all[0].AuctionEndTime == nil || *all[0].AuctionEndTime != 1750009999 ||
		all[0].Participant.OutbidUtime == nil || *all[0].Participant.OutbidUtime != 1750000410 ||
		all[0].Participant.RefundAmount == nil || *all[0].Participant.RefundAmount != "2000" {
		t.Fatalf("unexpected row 0: %+v", all[0])
	}
	// 2) won (unclaimed)
	if all[1].AuctionId != "txB1_open" || all[1].Domain != "beta.ton" || all[1].Participant.Status != "won" ||
		all[1].ClaimedTxHash != nil || all[1].Participant.OutbidUtime != nil {
		t.Fatalf("unexpected row 1: %+v", all[1])
	}
	// 3) lost (claimed by Bob)
	if all[2].AuctionId != "txA2_open" || all[2].BidsCount != 3 || all[2].Participant.Status != "lost" ||
		all[2].ClaimedTxHash == nil || *all[2].ClaimedTxHash != "txA2_claim" ||
		all[2].Participant.RefundAmount == nil || *all[2].Participant.RefundAmount != "1500" {
		t.Fatalf("unexpected row 2: %+v", all[2])
	}
	// 4) claimed by Alice
	if all[3].AuctionId != "txC1_open" || all[3].Participant.Status != "claimed" ||
		all[3].ClaimedTxHash == nil || *all[3].ClaimedTxHash != "txC1_claim" ||
		all[3].ClaimedUtime == nil || *all[3].ClaimedUtime != 1710010000 {
		t.Fatalf("unexpected row 3: %+v", all[3])
	}
	// 5) forfeited by Alice (2 bids by Alice: lt=100 and lt=120, deduped to lt=120; claimed fields null)
	if all[4].AuctionId != "txA1_open" || all[4].BidsCount != 3 || all[4].Participant.Status != "forfeited" ||
		all[4].Participant.BidsCount != 2 || all[4].Participant.LastBidTxHash != "txA1_b3" ||
		all[4].ClaimedTxHash != nil || all[4].ClaimedUtime != nil || all[4].Participant.OutbidUtime != nil {
		t.Fatalf("unexpected row 4: %+v", all[4])
	}

	// Verify Bob's "leading" status on Auction 3 and "claimed" on Auction 2 and "lost" on Auction 1.
	bobRows, bobCur, err := store.queryDNSAuctionParticipationAt(ctx, models.DNSAuctionParticipationRequest{
		Participant: addrPtr(testBob),
	}, st, now)
	if err != nil {
		t.Fatalf("bob err: %v", err)
	}
	if bobCur != nil || len(bobRows) != 3 {
		t.Fatalf("bob got %d rows cursor=%v, want 3 nil", len(bobRows), bobCur)
	}
	if bobRows[0].AuctionId != "txA3_open" || bobRows[0].Participant.Status != "leading" {
		t.Fatalf("unexpected bob row 0: %+v", bobRows[0])
	}
	if bobRows[1].AuctionId != "txA2_open" || bobRows[1].Participant.Status != "claimed" || bobRows[1].Participant.BidsCount != 2 {
		t.Fatalf("unexpected bob row 1: %+v", bobRows[1])
	}
	if bobRows[2].AuctionId != "txA1_open" || bobRows[2].Participant.Status != "lost" ||
		bobRows[2].Participant.RefundAmount == nil || *bobRows[2].Participant.RefundAmount != "1100" {
		t.Fatalf("unexpected bob row 2: %+v", bobRows[2])
	}
}

func TestQueryDNSAuctionParticipationRequiresKvrocks(t *testing.T) {
	db := &DbClient{Kvrocks: nil}
	_, _, _, err := db.QueryDNSAuctionParticipation(models.DNSAuctionParticipationRequest{
		Participant: addrPtr(testAlice),
	}, testSettings())
	if err == nil {
		t.Fatal("expected error without kvrocks")
	}
	idxErr, ok := err.(models.IndexError)
	if !ok || idxErr.Code != 501 {
		t.Fatalf("got err %#v, want IndexError{Code: 501}", err)
	}
}
