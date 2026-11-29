package crud

import (
	"encoding/base64"
	"math/big"
	"testing"

	"github.com/toncenter/ton-indexer/ton-index-go/index/models"
	"github.com/xssnick/tonutils-go/tvm/cell"
)

func i64(v int64) *int64                                  { return &v }
func u64(v uint64) *uint64                                { return &v }
func bptr(v bool) *bool                                   { return &v }
func sptr(v string) *string                               { return &v }
func aptr(v models.AccountAddress) *models.AccountAddress { return &v }
func hptr(v models.HashType) *models.HashType             { return &v }
func opSigned(v uint32) *models.OpcodeType {
	op := models.OpcodeType(int32(v))
	return &op
}

func makeJettonBody(t *testing.T, op uint32, amount int64) *models.BytesType {
	t.Helper()
	b := cell.BeginCell().MustStoreUInt(uint64(op), 32).MustStoreUInt(1, 64).MustStoreBigCoins(big.NewInt(amount))
	encoded := models.BytesType(base64.StdEncoding.EncodeToString(b.EndCell().ToBOC()))
	return &encoded
}

func makeLegacyBounceBody(t *testing.T, origOp uint32, amount int64) *models.BytesType {
	t.Helper()
	b := cell.BeginCell().
		MustStoreUInt(uint64(opBounceLegacy), 32).
		MustStoreUInt(uint64(origOp), 32).
		MustStoreUInt(1, 64).
		MustStoreBigCoins(big.NewInt(amount))
	encoded := models.BytesType(base64.StdEncoding.EncodeToString(b.EndCell().ToBOC()))
	return &encoded
}

func makeNewBounceBody(t *testing.T, origOp uint32, amount int64) *models.BytesType {
	t.Helper()
	orig := cell.BeginCell().MustStoreUInt(uint64(origOp), 32).MustStoreUInt(1, 64).MustStoreBigCoins(big.NewInt(amount)).EndCell()
	b := cell.BeginCell().MustStoreUInt(uint64(opBounceNew), 32).MustStoreRef(orig)
	encoded := models.BytesType(base64.StdEncoding.EncodeToString(b.EndCell().ToBOC()))
	return &encoded
}

func linkInternalMsg(srcTx, dstTx *ShortTransaction, hash models.HashType, val int64, fwd uint64, op *models.OpcodeType, body *models.BytesType, bounced bool) {
	out := &ShortMessage{
		Hash:        hptr(hash),
		Source:      aptr(srcTx.Account),
		Destination: aptr(dstTx.Account),
		Opcode:      op,
		Value:       i64(val),
		Direction:   sptr("out"),
		FwdFee:      u64(fwd),
		Bounced:     bptr(bounced),
		Body:        body,
		Transaction: srcTx,
	}
	srcTx.OutMsgs = append(srcTx.OutMsgs, out)
	dstTx.InMsg = &ShortMessage{
		Hash:        hptr(hash),
		Source:      aptr(srcTx.Account),
		Destination: aptr(dstTx.Account),
		Opcode:      op,
		Value:       i64(val),
		Direction:   sptr("in"),
		FwdFee:      u64(fwd),
		Bounced:     bptr(bounced),
		Body:        body,
		Transaction: dstTx,
	}
}

func TestComputeBalanceChangesTonAndFees(t *testing.T) {
	const (
		alice     models.AccountAddress = "0:ALICE"
		bob       models.AccountAddress = "0:BOB"
		blackhole models.AccountAddress = "-1:0000"
		tickAcc   models.AccountAddress = "-1:TICK"
	)

	tx1 := &ShortTransaction{
		Hash:      "tx1",
		Account:   alice,
		Lt:        10,
		TotalFees: i64(300),
		InMsg:     &ShortMessage{Hash: hptr("ext_in"), Destination: aptr(alice), Direction: sptr("in")},
	}
	// External-out log with nil FwdFee must neither panic nor add fees.
	tx1.OutMsgs = append(tx1.OutMsgs, &ShortMessage{
		Hash:        hptr("ext_out"),
		Source:      aptr(alice),
		Direction:   sptr("out"),
		Transaction: tx1,
	})
	// Undelivered internal message (incomplete trace) still debits sender.
	tx1.OutMsgs = append(tx1.OutMsgs, &ShortMessage{
		Hash:        hptr("pending_msg"),
		Source:      aptr(alice),
		Destination: aptr("0:OFFLINE"),
		Value:       i64(500),
		FwdFee:      u64(40),
		Direction:   sptr("out"),
		Transaction: tx1,
	})

	// Historical transaction with credit_due_fees_collected and ihr_fee:
	// sender pays value + ihr_fee + fwd_fee, receiver credits (value + ihr_fee) - due.
	tx2 := &ShortTransaction{
		Hash:                   "tx2",
		Account:                bob,
		Lt:                     20,
		TotalFees:              i64(150),
		Credit:                 i64(980),
		CreditDueFeesCollected: i64(50),
	}
	linkInternalMsg(tx1, tx2, "m1", 1000, 60, nil, nil, false)
	tx1.OutMsgs[len(tx1.OutMsgs)-1].IhrFee = u64(30)
	tx2.InMsg.IhrFee = u64(30)

	// Blackhole burn: message carries 700, consensus zeroes credit to 0.
	tx3 := &ShortTransaction{
		Hash:      "tx3",
		Account:   blackhole,
		Lt:        30,
		TotalFees: i64(10),
		Credit:    i64(0),
	}
	linkInternalMsg(tx2, tx3, "m2", 700, 20, nil, nil, false)

	// Tick-tock transaction with no InMsg.
	tx4 := &ShortTransaction{
		Hash:      "tx4",
		Account:   tickAcc,
		Lt:        40,
		TotalFees: i64(25),
	}

	txs := map[models.HashType]*ShortTransaction{"tx1": tx1, "tx2": tx2, "tx3": tx3, "tx4": tx4}
	bc, ok := computeBalanceChanges(txs, nil, nil)
	if !ok {
		t.Fatal("expected ok")
	}

	changes := bc.getSummarizedBalanceChanges()
	// alice: -500 - (1000 + 30) - (300 + 40 + 60) = -1930
	if got := changes[alice]; got != -1930 {
		t.Fatalf("alice change = %d, want -1930", got)
	}
	if got := bc.Fees[alice]; got != 400 {
		t.Fatalf("alice fees = %d, want 400", got)
	}
	// bob: +(980+50) - 700 - (150 + 20) = +160
	if got := changes[bob]; got != 160 {
		t.Fatalf("bob change = %d, want 160", got)
	}
	// blackhole: +0 - 10 = -10 (burned 700 not credited)
	if got := changes[blackhole]; got != -10 {
		t.Fatalf("blackhole change = %d, want -10", got)
	}
	if got := changes[tickAcc]; got != -25 {
		t.Fatalf("tickAcc change = %d, want -25", got)
	}
}

func TestComputeBalanceChangesJettons(t *testing.T) {
	const (
		alice    models.AccountAddress = "0:ALICE"
		bob      models.AccountAddress = "0:BOB"
		master   models.AccountAddress = "0:MASTER"
		ptonMast models.AccountAddress = "0:PTON_MASTER"
		jwAlice  models.AccountAddress = "0:JW_ALICE"
		jwBob    models.AccountAddress = "0:JW_BOB"
		jwPton   models.AccountAddress = "0:JW_PTON"
	)
	wallets := map[models.AccountAddress]walletInfo{
		jwAlice: {address: jwAlice, owner: alice, jettonMaster: master},
		jwBob:   {address: jwBob, owner: bob, jettonMaster: master},
		jwPton:  {address: jwPton, owner: alice, jettonMaster: ptonMast},
	}

	t.Run("transfer and fee-on-transfer", func(t *testing.T) {
		root := &ShortTransaction{Hash: "t0", Account: alice, Lt: 1, TotalFees: i64(10)}
		txSend := &ShortTransaction{Hash: "t1", Account: jwAlice, Lt: 2, TotalFees: i64(10), Credit: i64(100), Aborted: bptr(false)}
		txRecv := &ShortTransaction{Hash: "t2", Account: jwBob, Lt: 3, TotalFees: i64(10), Credit: i64(80), Aborted: bptr(false)}
		linkInternalMsg(root, txSend, "m1", 100, 5, opSigned(opJettonTransfer), makeJettonBody(t, opJettonTransfer, 1000), false)
		linkInternalMsg(txSend, txRecv, "m2", 80, 5, opSigned(opJettonInternalTransfer), makeJettonBody(t, opJettonInternalTransfer, 990), false)

		bc, ok := computeBalanceChanges(map[models.HashType]*ShortTransaction{"t0": root, "t1": txSend, "t2": txRecv}, wallets, nil)
		if !ok {
			t.Fatal("expected ok")
		}
		if got := bc.Jettons[alice][master].String(); got != "-1000" {
			t.Fatalf("alice jetton = %s, want -1000", got)
		}
		if got := bc.Jettons[bob][master].String(); got != "990" {
			t.Fatalf("bob jetton = %s, want 990", got)
		}
	})

	t.Run("mint and ethena timelock credit", func(t *testing.T) {
		minter := &ShortTransaction{Hash: "t0", Account: master, Lt: 1, TotalFees: i64(10)}
		txMint := &ShortTransaction{Hash: "t1", Account: jwAlice, Lt: 2, TotalFees: i64(10), Credit: i64(100), Aborted: bptr(false)}
		txEthena := &ShortTransaction{Hash: "t2", Account: jwBob, Lt: 3, TotalFees: i64(10), Credit: i64(100), Aborted: bptr(false)}
		linkInternalMsg(minter, txMint, "m1", 100, 5, opSigned(opJettonInternalTransfer), makeJettonBody(t, opJettonInternalTransfer, 5400), false)
		linkInternalMsg(minter, txEthena, "m2", 100, 5, opSigned(opJettonInternalEthena), makeJettonBody(t, opJettonInternalEthena, 750), false)

		bc, ok := computeBalanceChanges(map[models.HashType]*ShortTransaction{"t0": minter, "t1": txMint, "t2": txEthena}, wallets, nil)
		if !ok {
			t.Fatal("expected ok")
		}
		if got := bc.Jettons[alice][master].String(); got != "5400" {
			t.Fatalf("alice mint = %s, want 5400", got)
		}
		if got := bc.Jettons[bob][master].String(); got != "750" {
			t.Fatalf("bob ethena = %s, want 750", got)
		}
	})

	t.Run("burn", func(t *testing.T) {
		root := &ShortTransaction{Hash: "t0", Account: alice, Lt: 1, TotalFees: i64(10)}
		txBurn := &ShortTransaction{Hash: "t1", Account: jwAlice, Lt: 2, TotalFees: i64(10), Credit: i64(100), Aborted: bptr(false)}
		linkInternalMsg(root, txBurn, "m1", 100, 5, opSigned(opJettonBurn), makeJettonBody(t, opJettonBurn, 300), false)

		bc, ok := computeBalanceChanges(map[models.HashType]*ShortTransaction{"t0": root, "t1": txBurn}, wallets, nil)
		if !ok {
			t.Fatal("expected ok")
		}
		if got := bc.Jettons[alice][master].String(); got != "-300" {
			t.Fatalf("alice burn = %s, want -300", got)
		}
	})

	t.Run("aborted transfer ignored for jettons", func(t *testing.T) {
		root := &ShortTransaction{Hash: "t0", Account: alice, Lt: 1, TotalFees: i64(10)}
		txFail := &ShortTransaction{Hash: "t1", Account: jwAlice, Lt: 2, TotalFees: i64(10), Credit: i64(100), Aborted: bptr(true)}
		linkInternalMsg(root, txFail, "m1", 100, 5, opSigned(opJettonTransfer), makeJettonBody(t, opJettonTransfer, 500), false)

		bc, ok := computeBalanceChanges(map[models.HashType]*ShortTransaction{"t0": root, "t1": txFail}, wallets, nil)
		if !ok {
			t.Fatal("expected ok")
		}
		if len(bc.Jettons) != 0 {
			t.Fatalf("expected empty jettons on aborted transfer, got %v", bc.Jettons)
		}
	})

	t.Run("legacy and new bounce refunds cancel debits", func(t *testing.T) {
		root := &ShortTransaction{Hash: "t0", Account: alice, Lt: 1, TotalFees: i64(10)}
		txSend := &ShortTransaction{Hash: "t1", Account: jwAlice, Lt: 2, TotalFees: i64(10), Credit: i64(100), Aborted: bptr(false)}
		txRecvFail := &ShortTransaction{Hash: "t2", Account: jwBob, Lt: 3, TotalFees: i64(10), Credit: i64(80), Aborted: bptr(true)}
		txRefund := &ShortTransaction{Hash: "t3", Account: jwAlice, Lt: 4, TotalFees: i64(10), Credit: i64(60), Aborted: bptr(false)}
		linkInternalMsg(root, txSend, "m1", 100, 5, opSigned(opJettonTransfer), makeJettonBody(t, opJettonTransfer, 400), false)
		linkInternalMsg(txSend, txRecvFail, "m2", 80, 5, opSigned(opJettonInternalTransfer), makeJettonBody(t, opJettonInternalTransfer, 400), false)
		linkInternalMsg(txRecvFail, txRefund, "m3", 60, 5, opSigned(opBounceLegacy), makeLegacyBounceBody(t, opJettonInternalTransfer, 400), true)

		// Also test new bounce format (0xfffffffe) refunding a burn notification (0x7bdd97de).
		txBurn := &ShortTransaction{Hash: "t4", Account: jwAlice, Lt: 5, TotalFees: i64(10), Credit: i64(100), Aborted: bptr(false)}
		txMasterFail := &ShortTransaction{Hash: "t5", Account: master, Lt: 6, TotalFees: i64(10), Credit: i64(80), Aborted: bptr(true)}
		txBurnRefund := &ShortTransaction{Hash: "t6", Account: jwAlice, Lt: 7, TotalFees: i64(10), Credit: i64(60), Aborted: bptr(false)}
		linkInternalMsg(root, txBurn, "m4", 100, 5, opSigned(opJettonBurn), makeJettonBody(t, opJettonBurn, 250), false)
		linkInternalMsg(txBurn, txMasterFail, "m5", 80, 5, opSigned(opJettonBurnNotification), makeJettonBody(t, opJettonBurnNotification, 250), false)
		linkInternalMsg(txMasterFail, txBurnRefund, "m6", 60, 5, opSigned(opBounceNew), makeNewBounceBody(t, opJettonBurnNotification, 250), true)

		txs := map[models.HashType]*ShortTransaction{
			"t0": root, "t1": txSend, "t2": txRecvFail, "t3": txRefund,
			"t4": txBurn, "t5": txMasterFail, "t6": txBurnRefund,
		}
		bc, ok := computeBalanceChanges(txs, wallets, nil)
		if !ok {
			t.Fatal("expected ok")
		}
		if len(bc.Jettons) != 0 {
			t.Fatalf("expected bounced transfer and burn to net to zero and be pruned, got %v", bc.Jettons)
		}
	})

	t.Run("pTON unwrap without internal transfer skipped", func(t *testing.T) {
		router := &ShortTransaction{Hash: "t0", Account: alice, Lt: 1, TotalFees: i64(10)}
		txPton := &ShortTransaction{Hash: "t1", Account: jwPton, Lt: 2, TotalFees: i64(10), Credit: i64(100), Aborted: bptr(false)}
		txUser := &ShortTransaction{Hash: "t2", Account: bob, Lt: 3, TotalFees: i64(10), Credit: i64(900), Aborted: bptr(false)}
		linkInternalMsg(router, txPton, "m1", 100, 5, opSigned(opJettonTransfer), makeJettonBody(t, opJettonTransfer, 900), false)
		linkInternalMsg(txPton, txUser, "m2", 900, 5, nil, nil, false)

		bc, ok := computeBalanceChanges(map[models.HashType]*ShortTransaction{"t0": router, "t1": txPton, "t2": txUser}, wallets, nil)
		if !ok {
			t.Fatal("expected ok")
		}
		if len(bc.Jettons) != 0 {
			t.Fatalf("expected pTON unwrap to produce no jetton entries, got %v", bc.Jettons)
		}
	})
}

func TestComputeBalanceChangesActionSlice(t *testing.T) {
	const (
		wallet models.AccountAddress = "0:WALLET"
		router models.AccountAddress = "0:ROUTER"
		pool   models.AccountAddress = "0:POOL"
		carol  models.AccountAddress = "0:CAROL"
	)

	// Wallet sends to Router (Action 1) and Carol (Action 3); Router sends to Pool (Action 2).
	txW := &ShortTransaction{
		Hash: "txW", Account: wallet, Lt: 10, TotalFees: i64(100),
		InMsg: &ShortMessage{Hash: hptr("ext"), Destination: aptr(wallet), Direction: sptr("in")},
	}
	txR := &ShortTransaction{Hash: "txR", Account: router, Lt: 20, TotalFees: i64(50), Credit: i64(1000)}
	txP := &ShortTransaction{Hash: "txP", Account: pool, Lt: 30, TotalFees: i64(30), Credit: i64(800)}
	txC := &ShortTransaction{Hash: "txC", Account: carol, Lt: 25, TotalFees: i64(20), Credit: i64(500)}

	linkInternalMsg(txW, txR, "mWR", 1000, 10, nil, nil, false)
	linkInternalMsg(txR, txP, "mRP", 800, 8, nil, nil, false)
	linkInternalMsg(txW, txC, "mWC", 500, 5, nil, nil, false)

	txs := map[models.HashType]*ShortTransaction{"txW": txW, "txR": txR, "txP": txP, "txC": txC}

	// Action 1: {txW, txR} — must not charge Wallet for Carol or Router for Pool.
	a1, ok := computeBalanceChanges(txs, nil, []models.HashType{"txW", "txR"})
	if !ok {
		t.Fatal("expected ok for action 1")
	}
	c1 := a1.getSummarizedBalanceChanges()
	if c1[wallet] != -1110 || c1[router] != 950 {
		t.Fatalf("action 1 changes = %v, want wallet=-1110 router=950", c1)
	}
	if _, exists := c1[pool]; exists {
		t.Fatalf("action 1 unexpectedly touched pool: %v", c1)
	}
	if _, exists := c1[carol]; exists {
		t.Fatalf("action 1 unexpectedly touched carol: %v", c1)
	}

	// Action 2: {txR, txP} — txR is internal initTx, so skip txR's own fees, credit, and jetton op.
	const master models.AccountAddress = "0:MASTER"
	wallets := map[models.AccountAddress]walletInfo{
		router: {address: router, owner: wallet, jettonMaster: master},
	}
	txR.Aborted = bptr(false)
	txR.InMsg.Opcode = opSigned(opJettonInternalTransfer)
	txR.InMsg.Body = makeJettonBody(t, opJettonInternalTransfer, 777)

	a2, ok := computeBalanceChanges(txs, wallets, []models.HashType{"txR", "txP"})
	if !ok {
		t.Fatal("expected ok for action 2")
	}
	c2 := a2.getSummarizedBalanceChanges()
	if c2[router] != -808 || c2[pool] != 770 {
		t.Fatalf("action 2 changes = %v, want router=-808 pool=770", c2)
	}
	if a2.Fees[router] != 8 {
		t.Fatalf("action 2 router fees = %d, want 8", a2.Fees[router])
	}
	if len(a2.Jettons) != 0 {
		t.Fatalf("action 2 should skip internal initTx jetton op, got %v", a2.Jettons)
	}

	// Single-tx internal-root action (sender outside trace, e.g. elector payout).
	const elector models.AccountAddress = "-1:ELECTOR"
	txSolo := &ShortTransaction{
		Hash: "txSolo", Account: carol, Lt: 50, TotalFees: i64(15), Credit: i64(2000),
		InMsg: &ShortMessage{
			Hash: hptr("mSolo"), Source: aptr(elector), Destination: aptr(carol),
			Value: i64(2000), FwdFee: u64(12), Direction: sptr("in"),
		},
	}
	solo, ok := computeBalanceChanges(map[models.HashType]*ShortTransaction{"txSolo": txSolo}, nil, []models.HashType{"txSolo"})
	if !ok {
		t.Fatal("expected ok for single-tx internal action")
	}
	cSolo := solo.getSummarizedBalanceChanges()
	if cSolo[elector] != -2012 || cSolo[carol] != 1985 {
		t.Fatalf("solo action changes = %v, want elector=-2012 carol=1985", cSolo)
	}
}
