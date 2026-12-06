import pytest

from event_classifier import process_trace
from indexer.core.database import Trace
from indexer.events import context
from indexer.events.event_processing import trace_post_processors
from tests.utils.generic_yaml_test import BaseGenericActionTest
from tests.utils.repository import TestInterfaceRepository
from tests.utils.trace_deserializer import load_trace_from_file


class TestTonTransfers(BaseGenericActionTest):
    yaml_file = "ton-transfers.yaml"


class TestStonfiSwaps(BaseGenericActionTest):
    yaml_file = "stonfi-swaps.yaml"

class TestStonfiV2Swaps(BaseGenericActionTest):
    yaml_file = "stonfi-v2-swaps.yaml"

class TestJettonMints(BaseGenericActionTest):
    yaml_file = "jetton-mints.yaml"

class TestTonstakersActions(BaseGenericActionTest):
    yaml_file = "tonstakers.yaml"

class TestJvaultActions(BaseGenericActionTest):
    yaml_file = "jvault.yaml"

class TestJettonTransfersActions(BaseGenericActionTest):
    yaml_file = "jetton-transfer.yaml"

class TestEvaaActions(BaseGenericActionTest):
    yaml_file = "evaa.yaml"

class TestVestingActions(BaseGenericActionTest):
    yaml_file = "vesting.yaml"

class TestDedustLiquiditiesActions(BaseGenericActionTest):
    yaml_file = "dedust-liquidities.yaml"

class TestDedustSwapsActions(BaseGenericActionTest):
    yaml_file = "dedust-swaps.yaml"

class TestToncoActions(BaseGenericActionTest):
    yaml_file = "tonco.yaml"

class TestNftActions(BaseGenericActionTest):
    yaml_file = "nft.yaml"

class TestCoffeeActions(BaseGenericActionTest):
    yaml_file = "coffee.yaml"

class TestTgBTCActions(BaseGenericActionTest):
    yaml_file = "tgbtc.yaml"

class TestLayerZeroActions(BaseGenericActionTest):
    yaml_file = "layerzero.yaml"

class TestEthenaActions(BaseGenericActionTest):
    yaml_file = "ethena.yaml"

class TestNominatorActions(BaseGenericActionTest):
    yaml_file = "nominator.yaml"

class TestCocoonActions(BaseGenericActionTest):
    yaml_file = "cocoon.yaml"

class TestSubscriptionActions(BaseGenericActionTest):
    yaml_file = "subscriptions.yaml"

class TestDnsActions(BaseGenericActionTest):
    yaml_file = "dns.yaml"

class TestMultisigActions(BaseGenericActionTest):
    yaml_file = "multisig.yaml"

class TestChangeWalletKeyActions(BaseGenericActionTest):
    yaml_file = "tg-wallet.yaml"

class TestNftOfferActions(BaseGenericActionTest):
    yaml_file = "nft-offer.yaml"

class TestNftFixedSaleActions(BaseGenericActionTest):
    yaml_file = "nft-fixed-sale.yaml"

class TestGaslessRequestActions(BaseGenericActionTest):
    yaml_file = "gasless.yaml"

class TestClassificationCommon:

    def load_trace(self, trace_id, traces_dir) -> Trace:
        filename = traces_dir / f"{trace_id}.lz4"
        assert filename.exists(), f"Trace file not found: {filename}"
        trace, interfaces = load_trace_from_file(filename)
        trace.transactions[0].messages[0].message_content.body = ""
        repository = TestInterfaceRepository(interfaces)
        context.interface_repository.set(repository)
        return trace

    @pytest.mark.asyncio
    async def test_unknown_action(self, traces_dir):
        trace_id = "Ugmymow0mpGDSuNUKC1YHkd28o7qceVvYtokZ--D-3E="
        trace = self.load_trace(trace_id, traces_dir)

        _, _, actions, _ = await process_trace(trace)
        assert len(actions) == 1
        assert actions[0].type == "unknown"
        assert set(actions[0].accounts) == {"0:9E53B9A59CC76005E9B00D571D4933D8548361F87608D58BC1A0029FACCEF345"}
        assert set(actions[0].tx_hashes) == {"Ugmymow0mpGDSuNUKC1YHkd28o7qceVvYtokZ++D+3E="}
        assert all(a.trace_mc_seqno_end == trace.mc_seqno_end for a in actions[0].get_action_accounts())

    @pytest.mark.asyncio
    async def test_forged_ownership_assigned(self, traces_dir):
        trace, interfaces = load_trace_from_file(traces_dir / "oMwLC31zjT834v5yz5Yb8lhqq7kwUi7AgooJw_CSuio=.lz4")
        context.interface_repository.set(TestInterfaceRepository(interfaces))
        _, _, actions, _ = await process_trace(trace)
        assert not any(a.type == 'nft_transfer' for a in actions)

    @pytest.mark.asyncio
    async def test_fallback_classification(self, traces_dir):
        trace_id = "utNOlIUjzWv7MRoSUfkjHkBaIg40RkYMLOy9ljAaykQ="
        trace = self.load_trace(trace_id, traces_dir)
        _, state, actions, _ = await process_trace(trace)
        assert len(actions) > 0 and state == 'ok'

        # Simulate some unexpected error that fires once
        async def unexpected_error(x):
            trace_post_processors.remove(unexpected_error)
            raise Exception("Unexpected error")
        trace_post_processors.append(unexpected_error)

        _, state, actions, _ = await process_trace(trace)
        assert state == 'failed'
        assert len(actions) > 0
        basic_actions = ['ton_transfer', 'call_contract', 'contract_deploy', 'tick_tock']
        for action in actions:
            assert action.type in basic_actions


class TestDnsEdgeCases:

    @pytest.mark.asyncio
    async def test_case1_no_record_keeps_carrier_only(self, traces_dir):
        trace, interfaces = load_trace_from_file(traces_dir / "Zj5ENVTS1UB57ixoWk5SzPOXqAxUJQ9SyHMUGf6sLEY=.lz4")
        context.interface_repository.set(TestInterfaceRepository(interfaces))
        _, state, actions, _ = await process_trace(trace)
        assert state == 'ok'
        top = [a for a in actions if a.ancestor_type is None]
        assert [a.type for a in top] == ['change_dns']

    @pytest.mark.asyncio
    async def test_case4_first_bid_no_nft_mint_or_ton_transfer(self, traces_dir):
        trace, interfaces = load_trace_from_file(traces_dir / "_Hkxhc9I3LVKriWyrMWsN1eckZAlDjPP7F_wfvpp_1Y=.lz4")
        context.interface_repository.set(TestInterfaceRepository(interfaces))
        _, state, actions, _ = await process_trace(trace)
        assert state == 'ok'
        top = [a for a in actions if a.ancestor_type is None]
        assert sorted(a.type for a in top) == ['auction_bid', 'contract_deploy']

    @pytest.mark.asyncio
    async def test_case4_refund_path_is_not_auction_bid(self, traces_dir):
        trace, interfaces = load_trace_from_file(traces_dir / "_Hkxhc9I3LVKriWyrMWsN1eckZAlDjPP7F_wfvpp_1Y=.lz4")
        # Simulate an already-initialized item: orig_status == 'active' (refund path, not a deploy).
        for tx in trace.transactions:
            if tx.account == "0:8B98C2771DA12C48E13AFE190639E5CC0E8D2434C84656A1478E47D3C0388F37":
                tx.orig_status = 'active'
        context.interface_repository.set(TestInterfaceRepository(interfaces))
        _, state, actions, _ = await process_trace(trace)
        assert state == 'ok'
        assert not any(a.type in ('auction_bid', 'nft_mint') for a in actions)

    @pytest.mark.asyncio
    async def test_case6_release_has_no_top_level_call_contract(self, traces_dir):
        trace, interfaces = load_trace_from_file(traces_dir / "eXIl_PsCILUIlzUKsTP5KPjMcKZFDeNkkQD1UDeZTkE=.lz4")
        context.interface_repository.set(TestInterfaceRepository(interfaces))
        _, state, actions, _ = await process_trace(trace)
        assert state == 'ok'
        top = [a for a in actions if a.ancestor_type is None]
        assert [a.type for a in top] == ['dns_release']

    @pytest.mark.asyncio
    async def test_case7_edit_content_ignores_non_dns_nft(self, traces_dir):
        trace, interfaces = load_trace_from_file(traces_dir / "8A9Yfc9K3FpsK_TXp0P5IU_dUGHxZSVeehzu5xo0Q1c=.lz4")
        item = "0:F4B27E8C14E6F907673C43E87997E67A0B9BFB45000D2EDBE2232E1F6DEAA681"
        interfaces[item]["NftItem"]["collection_address"] = "0:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
        interfaces[item]["NftItem"]["code_hash"] = "NON_DNS_CODE_HASH="
        context.interface_repository.set(TestInterfaceRepository(interfaces))
        _, state, actions, _ = await process_trace(trace)
        assert state == 'ok'
        top = [a for a in actions if a.ancestor_type is None]
        assert [a.type for a in top] == ['call_contract']

    @pytest.mark.asyncio
    async def test_case3_failed_or_bounced_op0_not_renew(self, traces_dir):
        for mutate in ('aborted', 'bounced'):
            trace, interfaces = load_trace_from_file(traces_dir / "kA6x1dvkZPr8JjcUGY2-ExyLFP4B579k-NjIspsRa5I=.lz4")
            for tx in trace.transactions:
                if tx.hash == "LCawa5b7jXGLnRpf4yuNhXZaiT3dAllKrIStDuP5yAo=":
                    if mutate == 'aborted':
                        tx.aborted = True
                    else:
                        for m in tx.messages:
                            if m.direction == 'in':
                                m.bounced = True
            context.interface_repository.set(TestInterfaceRepository(interfaces))
            _, state, actions, _ = await process_trace(trace)
            assert state == 'ok'
            assert not any(a.type == 'renew_dns' for a in actions), f"Unexpected renew_dns for {mutate}"

    @pytest.mark.asyncio
    async def test_forfeit_claim_and_release_in_one_tx(self, traces_dir):
        trace, interfaces = load_trace_from_file(traces_dir / "gNfX_4fYaOs7VuQEOcQiQdMuG6ndQfESNuQ2Og9UkRo=.lz4")
        winner = "0:2222222222222222222222222222222222222222222222222222222222222222"
        records = {
            "5DXtRUqwk6G6IAs5dVSBJt0Rowq6CnAXl1HHjAaLC68=": {
                "tx_hash": "5DXtRUqwk6G6IAs5dVSBJt0Rowq6CnAXl1HHjAaLC68=",
                "nft_item_address": "0:5F8657C294E92BB79156C999F2A01425E9EC863D6AFCCFD4CD755B35258243D2",
                "claim": {"winner": winner, "amount": "1500000000"},
                "release": {"prev_owner": winner},
            }
        }
        context.interface_repository.set(TestInterfaceRepository(interfaces, dns_auction_events=records))
        _, state, actions, _ = await process_trace(trace)
        assert state == 'ok'
        top = [a for a in actions if a.ancestor_type is None]
        assert sorted(a.type for a in top) == ['dns_purchase', 'dns_release']
        purchase = next(a for a in top if a.type == 'dns_purchase')
        release = next(a for a in top if a.type == 'dns_release')
        assert purchase.destination == winner
        assert purchase.nft_transfer_data['price'] == 1500000000
        assert purchase.nft_transfer_data['payout_amount'] is None
        assert release.nft_transfer_data['real_prev_owner'] == winner
        assert winner in release.accounts

    @pytest.mark.asyncio
    async def test_dns_auction_events_batched_once_per_trace(self, traces_dir):
        class CountingRepo(TestInterfaceRepository):
            def __init__(self, interfaces, dns_auction_events=None):
                super().__init__(interfaces, dns_auction_events)
                self.calls = []

            async def get_dns_auction_events(self, tx_hashes):
                self.calls.append(list(tx_hashes))
                return await super().get_dns_auction_events(tx_hashes)

        # Trace with .ton item op != 0 tx: exactly 1 batched call.
        trace, interfaces = load_trace_from_file(traces_dir / "Zj5ENVTS1UB57ixoWk5SzPOXqAxUJQ9SyHMUGf6sLEY=.lz4")
        repo = CountingRepo(interfaces)
        context.interface_repository.set(repo)
        await process_trace(trace)
        assert repo.calls == [["et41BbL9Ig7tGfDM+kWcNCQPiDzmtW52PZP03+bHYAE="]]

        # Trace with only op == 0 on .ton item (testnet bid+outbid): 0 calls.
        trace2, interfaces2 = load_trace_from_file(traces_dir / "nBjsslJOjIeRWiSob8HBPVbcWoKeJFovSonenNhlacg=.lz4")
        repo2 = CountingRepo(interfaces2)
        context.interface_repository.set(repo2)
        await process_trace(trace2)
        assert repo2.calls == []

    @pytest.mark.asyncio
    async def test_dns_purchase_success_when_collection_fill_up_aborts(self, traces_dir):
        record = {
            "Ie/VipzBCoEW2fGsNOWrp6drsDTLH1H04w8osgvxOR8=": {
                "tx_hash": "Ie/VipzBCoEW2fGsNOWrp6drsDTLH1H04w8osgvxOR8=",
                "nft_item_address": "0:88BDC2CC32C2D6D09B71E48CCD77E307825DF39D071F1DEA2AE60C4FD23554DD",
                "claim": {
                    "winner": "0:6540EEDC059E667A3F8475C718251D2FF5514348A622838E0AFB2610B85C43F2",
                    "amount": "4886683878",
                    "fill_up": "4764226242",
                },
            }
        }
        for records in (record, None):
            trace, interfaces = load_trace_from_file(traces_dir / "90eBj4wNJNwsiZa-ZmnOND1W4Te0Bu4crgLCG1gJv90=.lz4")
            for tx in trace.transactions:
                if tx.hash == "L1W3i6ZAbvSINGqX5gW4hpQql3dq0SDRslA05vn06sU=":
                    tx.aborted = True
            context.interface_repository.set(TestInterfaceRepository(interfaces, dns_auction_events=records))
            _, state, actions, _ = await process_trace(trace)
            assert state == 'ok'
            purchase = next(a for a in actions if a.type == 'dns_purchase')
            assert purchase.success is True


