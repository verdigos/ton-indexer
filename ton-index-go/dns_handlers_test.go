package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/toncenter/ton-indexer/ton-index-go/index/crud"
	"github.com/toncenter/ton-indexer/ton-index-go/index/models"
)

func newTestDNSApp() *fiber.App {
	fiber.SetParserDecoder(fiber.ParserConfig{
		IgnoreUnknownKeys: true,
		ParserType: []fiber.ParserType{
			{Customtype: models.HashType(""), Converter: models.HashConverter},
			{Customtype: models.AccountAddress(""), Converter: models.AccountAddressConverter},
			{Customtype: models.AccountAddressNullable(""), Converter: models.AccountAddressNullableConverter},
			{Customtype: models.ShardId(0), Converter: models.ShardIdConverter},
			{Customtype: models.OpcodeType(0), Converter: models.OpcodeTypeConverter},
			{Customtype: models.UtimeType(0), Converter: models.UtimeTypeConverter},
		},
		ZeroEmpty: true,
	})
	app := fiber.New(fiber.Config{
		ErrorHandler:   ErrorHandlerFunc,
		ReadBufferSize: 1048576,
	})
	app.Get("/api/v3/dns/records", GetDNSRecords)
	app.Get("/api/v3/dns/activeAuctions", GetDNSAuctions)
	app.Get("/api/v3/dns/auctions", GetDNSAuctionParticipation)
	return app
}

func TestDNSHandlerValidation(t *testing.T) {
	oldPool := pool
	oldSettings := settings
	t.Cleanup(func() {
		pool = oldPool
		settings = oldSettings
	})

	pool = &crud.DbClient{} // no kvrocks, no PG
	settings.Request = models.RequestSettings{DefaultLimit: 100, MaxLimit: 1000}

	app := newTestDNSApp()
	validAddr := "0:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

	// Build a query with 1001 nft_item_address values.
	var sb strings.Builder
	sb.WriteString("/api/v3/dns/records?")
	for i := 0; i < 1001; i++ {
		if i > 0 {
			sb.WriteByte('&')
		}
		sb.WriteString("nft_item_address=")
		sb.WriteString(validAddr)
	}
	tooManyItemsURL := sb.String()

	tests := []struct {
		name     string
		url      string
		wantCode int
	}{
		{"records_no_filter", "/api/v3/dns/records", http.StatusUnprocessableEntity},
		{"records_two_filters_wallet_owner", "/api/v3/dns/records?wallet=" + validAddr + "&owner=" + validAddr, http.StatusUnprocessableEntity},
		{"records_two_filters_domain_item", "/api/v3/dns/records?domain=example.ton&nft_item_address=" + validAddr, http.StatusUnprocessableEntity},
		{"records_invalid_owner", "/api/v3/dns/records?owner=not-an-address", http.StatusUnprocessableEntity},
		{"records_after_without_owner", "/api/v3/dns/records?domain=example.ton&after=abc", http.StatusUnprocessableEntity},
		{"records_after_with_offset", "/api/v3/dns/records?owner=" + validAddr + "&after=abc&offset=10", http.StatusUnprocessableEntity},
		{"records_too_many_items", tooManyItemsURL, http.StatusUnprocessableEntity},
		{"active_auctions_invalid_bidder", "/api/v3/dns/activeAuctions?bidder=addr_none", http.StatusUnprocessableEntity},
		{"active_auctions_invalid_state", "/api/v3/dns/activeAuctions?state=invalid", http.StatusUnprocessableEntity},
		{"active_auctions_after_and_offset", "/api/v3/dns/activeAuctions?after=abc&offset=5", http.StatusUnprocessableEntity},
		{"active_auctions_bad_cursor_no_bidder", "/api/v3/dns/activeAuctions?state=bidding&after=not-valid-base64!!!", http.StatusUnprocessableEntity},
		{"auctions_missing_participant", "/api/v3/dns/auctions", http.StatusUnprocessableEntity},
		{"auctions_invalid_participant", "/api/v3/dns/auctions?participant=addr_none", http.StatusUnprocessableEntity},
		{"auctions_bad_cursor", "/api/v3/dns/auctions?participant=" + validAddr + "&after=bad!!!", http.StatusUnprocessableEntity},
		{"auctions_without_kvrocks", "/api/v3/dns/auctions?participant=" + validAddr, http.StatusNotImplemented},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.url, nil)
			resp, err := app.Test(req, -1)
			if err != nil {
				t.Fatalf("app.Test(%s): %v", tc.url, err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != tc.wantCode {
				t.Fatalf("GET %s status = %d, want %d", tc.url, resp.StatusCode, tc.wantCode)
			}
		})
	}
}

func TestDNSModelsJSONShape(t *testing.T) {
	// Verify JSON serialization of DNSRecord (null auction/last_fill_up_time, false on_sale)
	// and DNSAuctionParticipation (string timestamps, null optional fields).
	rec := models.DNSRecord{
		NftItemAddress: "0:000000000000000000000000000000000000000000000000000000000000000A",
		Domain:         "example.ton",
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		t.Fatalf("marshal DNSRecord: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal DNSRecord: %v", err)
	}
	for _, key := range []string{"last_fill_up_time", "on_sale", "auction"} {
		if _, ok := m[key]; !ok {
			t.Errorf("DNSRecord JSON missing key %q: %s", key, string(raw))
		}
	}
	if m["on_sale"] != false || m["auction"] != nil || m["last_fill_up_time"] != nil {
		t.Errorf("unexpected DNSRecord defaults: %s", string(raw))
	}

	end := int64(1736670309)
	fillUp := int64(1764419937)
	outbid := int64(1736666709)
	refund := "4653984646"
	part := models.DNSAuctionParticipation{
		AuctionId:      "7Nl6aSBHCYjarBGQ5vtSpm5Ji70QQiGbrmih2m5kl58=",
		NftItemAddress: "0:88BDC2CC32C2D6D09B71E48CCD77E307825DF39D071F1DEA2AE60C4FD23554DD",
		Domain:         "example.ton",
		StartUtime:     1736035217,
		AuctionEndTime: &end,
		BidsCount:      20,
		MaxBidAddress:  "0:6540EEDC059E667A3F8475C718251D2FF5514348A622838E0AFB2610B85C43F2",
		MaxBidAmount:   "4886683878",
		LastFillUpTime: &fillUp,
		Participant: models.DNSAuctionParticipant{
			Status:        "lost",
			BidsCount:     8,
			LastBidAmount: "4653984646",
			LastBidUtime:  1736666494,
			LastBidTxHash: "l3IDxmffwW",
			OutbidUtime:   &outbid,
			RefundAmount:  &refund,
		},
	}
	rawPart, err := json.Marshal(part)
	if err != nil {
		t.Fatalf("marshal DNSAuctionParticipation: %v", err)
	}
	var pm map[string]any
	if err := json.Unmarshal(rawPart, &pm); err != nil {
		t.Fatalf("unmarshal DNSAuctionParticipation: %v", err)
	}
	if pm["start_utime"] != "1736035217" || pm["auction_end_time"] != "1736670309" || pm["last_fill_up_time"] != "1764419937" {
		t.Errorf("timestamps must serialize as strings: %s", string(rawPart))
	}
	if pm["claimed_utime"] != nil || pm["claimed_tx_hash"] != nil {
		t.Errorf("unclaimed fields must serialize as null: %s", string(rawPart))
	}
	pSub := pm["participant"].(map[string]any)
	if pSub["status"] != "lost" || pSub["last_bid_utime"] != "1736666494" || pSub["outbid_utime"] != "1736666709" || pSub["refund_amount"] != "4653984646" {
		t.Errorf("unexpected participant JSON: %s", string(rawPart))
	}
}
