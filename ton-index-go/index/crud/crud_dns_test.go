package crud

import (
	"testing"

	"github.com/toncenter/ton-indexer/ton-index-go/index/models"
)

func strPtr(s string) *string                 { return &s }
func i64Ptr(v int64) *int64                   { return &v }
func addrPtr(s string) *models.AccountAddress { a := models.AccountAddress(s); return &a }

const (
	testItemA = "0:000000000000000000000000000000000000000000000000000000000000000A"
	testAlice = "0:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	testBob   = "0:BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB"
	testCarol = "0:CCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCC"
)

func TestGroupAndParticipateDNSAuctions(t *testing.T) {
	// Multi-auction item history:
	//   Auction 0: forfeited (Alice bids twice, Bob once -> Alice wins, never claims; Bob releases at lt=200)
	//   Auction 1: claimed by Bob (Bob opens via release, Alice bids, Bob outbids Alice, Bob claims)
	//   Auction 2: active/unclaimed (Alice opens via release, Bob outbids Alice; dns_entries holds end=1750001000)
	multiEvents := []models.DNSAuctionEvent{
		{
			SchemaVersion: 1, SourceMcSeqno: 1, TxHash: "txA1_open", TxLt: 100, Utime: 1700000100, NftItemAddress: testItemA,
			Bid: &models.DNSAuctionEventBid{Bidder: testAlice, Amount: "1000", Opens: "deploy", AuctionEndTime: i64Ptr(1700003700)},
		},
		{
			SchemaVersion: 1, SourceMcSeqno: 2, TxHash: "txA1_b2", TxLt: 110, Utime: 1700000200, NftItemAddress: testItemA,
			Bid: &models.DNSAuctionEventBid{
				Bidder: testBob, Amount: "1100", AuctionEndTime: i64Ptr(1700003800),
				Outbid: &models.DNSAuctionEventOutbid{Address: testAlice, Amount: "1000"},
			},
		},
		{
			SchemaVersion: 1, SourceMcSeqno: 3, TxHash: "txA1_b3", TxLt: 120, Utime: 1700000300, NftItemAddress: testItemA,
			Bid: &models.DNSAuctionEventBid{
				Bidder: testAlice, Amount: "1200", AuctionEndTime: i64Ptr(1700003900),
				Outbid: &models.DNSAuctionEventOutbid{Address: testBob, Amount: "1100"},
			},
		},
		{
			SchemaVersion: 1, SourceMcSeqno: 4, TxHash: "txA2_open", TxLt: 200, Utime: 1732000000, NftItemAddress: testItemA,
			Claim:   &models.DNSAuctionEventClaim{Winner: testAlice, Amount: "1200", FillUp: strPtr("200")},
			Release: &models.DNSAuctionEventRelease{PrevOwner: addrPtr(testAlice)},
			Bid:     &models.DNSAuctionEventBid{Bidder: testBob, Amount: "1000", Opens: "release", AuctionEndTime: i64Ptr(1732604800)},
		},
		{
			SchemaVersion: 1, SourceMcSeqno: 5, TxHash: "txA2_b2", TxLt: 210, Utime: 1732604000, NftItemAddress: testItemA,
			Bid: &models.DNSAuctionEventBid{
				Bidder: testAlice, Amount: "1500", AuctionEndTime: i64Ptr(1732607600),
				Outbid: &models.DNSAuctionEventOutbid{Address: testBob, Amount: "1000"},
			},
		},
		{
			SchemaVersion: 1, SourceMcSeqno: 6, TxHash: "txA2_b3", TxLt: 220, Utime: 1732604100, NftItemAddress: testItemA,
			Bid: &models.DNSAuctionEventBid{
				Bidder: testBob, Amount: "1600", AuctionEndTime: i64Ptr(1732607700),
				Outbid: &models.DNSAuctionEventOutbid{Address: testAlice, Amount: "1500"},
			},
		},
		{
			SchemaVersion: 1, SourceMcSeqno: 7, TxHash: "txA2_claim", TxLt: 230, Utime: 1732700000, NftItemAddress: testItemA,
			Claim: &models.DNSAuctionEventClaim{Winner: testBob, Amount: "1600", FillUp: strPtr("600")},
		},
		{
			SchemaVersion: 1, SourceMcSeqno: 8, TxHash: "txA3_open", TxLt: 400, Utime: 1750000400, NftItemAddress: testItemA,
			Release: &models.DNSAuctionEventRelease{PrevOwner: addrPtr(testBob), Payout: strPtr("50")},
			Bid:     &models.DNSAuctionEventBid{Bidder: testAlice, Amount: "2000", Opens: "release", AuctionEndTime: i64Ptr(1750000900)},
		},
		{
			SchemaVersion: 1, SourceMcSeqno: 9, TxHash: "txA3_b2", TxLt: 410, Utime: 1750000410, NftItemAddress: testItemA,
			Bid: &models.DNSAuctionEventBid{
				Bidder: testBob, Amount: "2100",
				Outbid: &models.DNSAuctionEventOutbid{Address: testAlice, Amount: "2000"},
			},
		},
	}

	entry := &dnsEntrySummary{
		domain:         "alpha.ton",
		lastFillUpTime: i64Ptr(1750000410),
		auctionEndTime: i64Ptr(1750001000),
	}
	grouped := groupDNSItemAuctions(multiEvents, entry)
	if len(grouped) != 3 {
		t.Fatalf("grouped count = %d, want 3", len(grouped))
	}
	// Closed auctions keep their own auction_end_time; current unclaimed auction uses dns_entries.
	if *grouped[0].auctionEndTime != 1700003900 || *grouped[1].auctionEndTime != 1732607700 || *grouped[2].auctionEndTime != 1750001000 {
		t.Fatalf("unexpected end times: %v %v %v", *grouped[0].auctionEndTime, *grouped[1].auctionEndTime, *grouped[2].auctionEndTime)
	}

	tests := []struct {
		name           string
		auctionIdx     int
		participant    models.AccountAddress
		now            int64
		wantFound      bool
		wantStatus     string
		wantBidsCount  int
		wantLastTx     models.HashType
		wantOutbidTime *int64
		wantRefund     *string
		wantClaimedTx  *models.HashType
	}{
		{
			name: "forfeited_winner_has_null_claimed_fields", auctionIdx: 0, participant: testAlice, now: 1750000500,
			wantFound: true, wantStatus: "forfeited", wantBidsCount: 2, wantLastTx: "txA1_b3",
		},
		{
			name: "forfeited_loser_gets_lost_and_refund", auctionIdx: 0, participant: testBob, now: 1750000500,
			wantFound: true, wantStatus: "lost", wantBidsCount: 1, wantLastTx: "txA1_b2",
			wantOutbidTime: i64Ptr(1700000300), wantRefund: strPtr("1100"),
		},
		{
			name: "claimed_winner", auctionIdx: 1, participant: testBob, now: 1750000500,
			wantFound: true, wantStatus: "claimed", wantBidsCount: 2, wantLastTx: "txA2_b3",
			wantClaimedTx: func() *models.HashType { h := models.HashType("txA2_claim"); return &h }(),
		},
		{
			name: "claimed_loser_gets_lost_and_refund", auctionIdx: 1, participant: testAlice, now: 1750000500,
			wantFound: true, wantStatus: "lost", wantBidsCount: 1, wantLastTx: "txA2_b2",
			wantOutbidTime: i64Ptr(1732604100), wantRefund: strPtr("1500"),
			wantClaimedTx: func() *models.HashType { h := models.HashType("txA2_claim"); return &h }(),
		},
		{
			name: "active_before_end_leading", auctionIdx: 2, participant: testBob, now: 1750000999,
			wantFound: true, wantStatus: "leading", wantBidsCount: 1, wantLastTx: "txA3_b2",
		},
		{
			name: "active_before_end_outbid", auctionIdx: 2, participant: testAlice, now: 1750000999,
			wantFound: true, wantStatus: "outbid", wantBidsCount: 1, wantLastTx: "txA3_open",
			wantOutbidTime: i64Ptr(1750000410), wantRefund: strPtr("2000"),
		},
		{
			// Contract rule: auction_complete = now() > auction_end_time (equality is still open).
			name: "boundary_now_equals_end_leading", auctionIdx: 2, participant: testBob, now: 1750001000,
			wantFound: true, wantStatus: "leading", wantBidsCount: 1, wantLastTx: "txA3_b2",
		},
		{
			name: "boundary_now_equals_end_outbid", auctionIdx: 2, participant: testAlice, now: 1750001000,
			wantFound: true, wantStatus: "outbid", wantBidsCount: 1, wantLastTx: "txA3_open",
			wantOutbidTime: i64Ptr(1750000410), wantRefund: strPtr("2000"),
		},
		{
			name: "boundary_now_after_end_won", auctionIdx: 2, participant: testBob, now: 1750001001,
			wantFound: true, wantStatus: "won", wantBidsCount: 1, wantLastTx: "txA3_b2",
		},
		{
			name: "boundary_now_after_end_lost", auctionIdx: 2, participant: testAlice, now: 1750001001,
			wantFound: true, wantStatus: "lost", wantBidsCount: 1, wantLastTx: "txA3_open",
			wantOutbidTime: i64Ptr(1750000410), wantRefund: strPtr("2000"),
		},
		{
			name: "non_participant_not_found", auctionIdx: 2, participant: testCarol, now: 1750000500,
			wantFound: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			part, lastTx, ok := buildDNSAuctionParticipation(testItemA, grouped[tc.auctionIdx], entry, tc.participant, tc.now)
			if ok != tc.wantFound {
				t.Fatalf("found = %v, want %v", ok, tc.wantFound)
			}
			if !tc.wantFound {
				return
			}
			if part.Participant.Status != tc.wantStatus {
				t.Errorf("status = %q, want %q", part.Participant.Status, tc.wantStatus)
			}
			if part.Participant.BidsCount != tc.wantBidsCount {
				t.Errorf("participant.bids_count = %d, want %d", part.Participant.BidsCount, tc.wantBidsCount)
			}
			if lastTx != tc.wantLastTx || part.Participant.LastBidTxHash != tc.wantLastTx {
				t.Errorf("lastTx = %q/%q, want %q", lastTx, part.Participant.LastBidTxHash, tc.wantLastTx)
			}
			if (part.Participant.OutbidUtime == nil) != (tc.wantOutbidTime == nil) ||
				(tc.wantOutbidTime != nil && *part.Participant.OutbidUtime != *tc.wantOutbidTime) {
				t.Errorf("outbid_utime = %v, want %v", part.Participant.OutbidUtime, tc.wantOutbidTime)
			}
			if (part.Participant.RefundAmount == nil) != (tc.wantRefund == nil) ||
				(tc.wantRefund != nil && *part.Participant.RefundAmount != *tc.wantRefund) {
				t.Errorf("refund_amount = %v, want %v", part.Participant.RefundAmount, tc.wantRefund)
			}
			if (part.ClaimedTxHash == nil) != (tc.wantClaimedTx == nil) ||
				(tc.wantClaimedTx != nil && *part.ClaimedTxHash != *tc.wantClaimedTx) {
				t.Errorf("claimed_tx_hash = %v, want %v", part.ClaimedTxHash, tc.wantClaimedTx)
			}
		})
	}
}

func TestDNSLexCursors(t *testing.T) {
	validMembers := []string{
		padDecimalString("1750001000", 20) + ":" + testItemA,
		dnsMissingFillUpSortKey + ":" + testItemA,
		"99999999999999999999:" + testItemA,
	}
	for _, m := range validMembers {
		cur := encodeDNSAuctionCursorMember(m)
		got, err := decodeDNSAuctionCursor(cur)
		if err != nil || got != m {
			t.Errorf("round-trip %q: got (%q, %v)", m, got, err)
		}
	}

	invalidCursors := []string{
		"not-valid-base64!!!",
		encodeDNSAuctionCursorMember("123:" + testItemA),
		encodeDNSAuctionCursorMember("0000000000000000000a:" + testItemA),
		encodeDNSAuctionCursorMember("00000000000000000000:"),
	}
	for _, cur := range invalidCursors {
		if _, err := decodeDNSAuctionCursor(cur); err == nil {
			t.Errorf("expected error for invalid cursor %q", cur)
		}
	}

	bidderMember := padDecimalString("52834835000001", 20) + ":" + testItemA + ":9J/bnOe/IKVr2lzHVG4TOpAOGu1DAcWpnv5VdYk9IJg="
	cur := encodeDNSAuctionCursorMember(bidderMember)
	decoded, err := decodeDNSBidderCursor(cur)
	if err != nil || decoded != bidderMember {
		t.Fatalf("bidder cursor round-trip: got (%q, %v)", decoded, err)
	}
	lt, item, txHash, err := parseDNSBidderMember(decoded)
	if err != nil || lt != 52834835000001 || item != testItemA || txHash != "9J/bnOe/IKVr2lzHVG4TOpAOGu1DAcWpnv5VdYk9IJg=" {
		t.Fatalf("parseDNSBidderMember = (%d, %q, %q, %v)", lt, item, txHash, err)
	}
}
