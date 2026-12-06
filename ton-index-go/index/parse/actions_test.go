package parse

import (
	"slices"
	"testing"

	"github.com/toncenter/ton-indexer/ton-index-go/index/models"
)

func strPtr(s string) *string { return &s }

func addrPtr(s string) *models.AccountAddress {
	a := models.AccountAddress(s)
	return &a
}

func TestParseDnsReleaseDetails(t *testing.T) {
	source := addrPtr("0:0C293593D25DBB037AE4A160D69977ADFBA3ED96BA043661EDD617ACB79E1684")
	item := addrPtr("0:88BDC2CC32C2D6D09B71E48CCD77E307825DF39D071F1DEA2AE60C4FD23554DD")
	coll := addrPtr("0:B774D95EB20543F186C06B371AB88AD704F7E256130CAF96189368A7D0CB6CCF")
	prevOwner := addrPtr("0:6540EEDC059E667A3F8475C718251D2FF5514348A622838E0AFB2610B85C43F2")

	raw := &models.RawAction{
		Type:                     "dns_release",
		Source:                   source,
		Destination:              item,
		Asset:                    coll,
		Value:                    strPtr("1000000000"),
		NFTTransferQueryId:       strPtr("1796043084878"),
		NFTTransferNFTItemIndex:  strPtr("93220694541546800699158408071779509866570613104301669052550873483367308853248"),
		NFTTransferRealPrevOwner: prevOwner,
		NFTTransferPayoutAmount:  strPtr("1787570"),
	}

	act, err := ParseRawAction(raw)
	if err != nil {
		t.Fatalf("ParseRawAction returned error: %v", err)
	}
	details, ok := act.Details.(*models.ActionDetailsDnsRelease)
	if !ok {
		t.Fatalf("expected *models.ActionDetailsDnsRelease, got %T", act.Details)
	}
	if details.PrevOwner == nil || *details.PrevOwner != *prevOwner {
		t.Fatalf("unexpected PrevOwner: %v", details.PrevOwner)
	}
	if details.PayoutAmount == nil || *details.PayoutAmount != "1787570" {
		t.Fatalf("unexpected PayoutAmount: %v", details.PayoutAmount)
	}

	addrs := map[models.AccountAddress]bool{}
	CollectAddressesFromAction(&addrs, raw)
	if !addrs[*prevOwner] {
		t.Fatalf("expected CollectAddressesFromAction to include prev_owner %s", *prevOwner)
	}
}

func TestParseDnsEditContentDetails(t *testing.T) {
	owner := addrPtr("0:29CE40BEF1877D2BD85C190CEE8AF85BB70358C8BB92B23BFCF105CFC0F6B28D")
	item := addrPtr("0:F4B27E8C14E6F907673C43E87997E67A0B9BFB45000D2EDBE2232E1F6DEAA681")
	coll := addrPtr("0:B774D95EB20543F186C06B371AB88AD704F7E256130CAF96189368A7D0CB6CCF")

	raw := &models.RawAction{
		Type:        "dns_edit_content",
		Source:      owner,
		Destination: item,
		Asset:       coll,
	}

	act, err := ParseRawAction(raw)
	if err != nil {
		t.Fatalf("ParseRawAction returned error: %v", err)
	}
	details, ok := act.Details.(*models.ActionDetailsDnsEditContent)
	if !ok {
		t.Fatalf("expected *models.ActionDetailsDnsEditContent, got %T", act.Details)
	}
	if details.Source == nil || *details.Source != *owner {
		t.Fatalf("unexpected Source: %v", details.Source)
	}
	if details.NftItem == nil || *details.NftItem != *item {
		t.Fatalf("unexpected NftItem: %v", details.NftItem)
	}
	if details.NftCollection == nil || *details.NftCollection != *coll {
		t.Fatalf("unexpected NftCollection: %v", details.NftCollection)
	}
}

func TestDnsEditContentActionVersioning(t *testing.T) {
	for _, shortcut := range []string{"latest", "v7", "dns", "dns.v2"} {
		expanded := models.ExpandActionTypeShortcuts([]string{shortcut})
		if !slices.Contains(expanded, "dns_edit_content") {
			t.Fatalf("expected shortcut %q to include dns_edit_content", shortcut)
		}
	}
	for _, shortcut := range []string{"v1", "v6"} {
		expanded := models.ExpandActionTypeShortcuts([]string{shortcut})
		if slices.Contains(expanded, "dns_edit_content") {
			t.Fatalf("expected shortcut %q not to include dns_edit_content", shortcut)
		}
	}
}
