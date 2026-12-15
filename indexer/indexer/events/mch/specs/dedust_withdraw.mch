# DeDust v1 withdraw liquidity, anchored on the jetton_burn block: the LP wallet,
# owner, asset and burnt amount come from a burn the jetton matcher has checked.
#
# Both payout items share a head; first-match-wins gives item 1 the first chain.
# Each payout ends in a TON payout (@ton_N) or a jetton transfer (@jt_N).

opcode DedustPayoutFromPool   = 0xad4eb6f5
opcode DedustPayout           = 0x474f86cf

matcher dedust_withdraw {
    produces dex_withdraw_liquidity
    entry    @burn

    btype jetton_burn @burn
      -> { op DedustPayoutFromPool @req_1 -> ( op DedustPayout @ton_1 | btype jetton_transfer @jt_1 )
         ; op DedustPayoutFromPool @req_2 -> ( op DedustPayout @ton_2 | btype jetton_transfer @jt_2 ) }

    parse req_1 as DedustPayoutFromPool
    parse req_2 as DedustPayoutFromPool
    out {
        dex:                 "dedust"
        sender:              burn.data.owner
        sender_wallet:       burn.data.jetton_wallet
        pool:                account(req_1.msg.source)
        asset:               burn.data.asset
        lp_tokens_burnt:     burn.data.amount
        is_refund:           false
        amount1_out:         amount(req_1.body.amount)
        asset1_out:          ton_asset() if jt_1 == null else jt_1.data.asset
        dex_wallet_1:        account(ton_1.msg.source) if jt_1 == null else jt_1.data.sender
        dex_jetton_wallet_1: null if jt_1 == null else jt_1.data.sender_wallet
        wallet1:             null if jt_1 == null else jt_1.data.receiver_wallet
        amount2_out:         amount(req_2.body.amount)
        asset2_out:          ton_asset() if jt_2 == null else jt_2.data.asset
        dex_wallet_2:        account(ton_2.msg.source) if jt_2 == null else jt_2.data.sender
        dex_jetton_wallet_2: null if jt_2 == null else jt_2.data.sender_wallet
        wallet2:             null if jt_2 == null else jt_2.data.receiver_wallet
    }
}
