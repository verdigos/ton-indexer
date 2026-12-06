from __future__ import annotations

from dataclasses import dataclass
from typing import Optional

from pytoniq_core import Slice

from indexer.core.database import NFTItem
from indexer.events import context
from indexer.events.blocks.basic_blocks import Block, TonTransferBlock, CallContractBlock
from indexer.events.blocks.basic_matchers import BlockMatcher, GenericMatcher, BlockTypeMatcher, ContractMatcher
from indexer.events.blocks.dns import (
    DNS_COLLECTIONS,
    DnsRenewBlock,
    _is_dns_item,
)
from indexer.events.blocks.labels import labeled
from indexer.events.blocks.messages import AuctionFillUp, DnsReleaseBalance
from indexer.events.blocks.messages.getgems import get_sale_data, get_auction_data, SaleUpdateMessage
from indexer.events.blocks.nft import NftTransferBlock, NftPurchaseBlock, NftPurchaseData
from indexer.events.blocks.utils import AccountId, Amount
from indexer.events.blocks.utils.block_utils import get_labeled
from indexer.events.blocks.utils.tree_utils import EventNode
from indexer.events.blocks.messages.nft import TeleitemStartAuction


class AuctionBid(Block):
    def __init__(self, data):
        super().__init__('auction_bid', [], data)

    def __repr__(self):
        return f"Auction bid {self.event_nodes[0].message.transaction.hash}"

def _is_teleitem(data: dict|NFTItem):
    content = None
    if isinstance(data, NFTItem):
        content = data.content
    elif isinstance(data, dict):
        content = data.get('content')
    if content is None:
        return False
    if 'uri' in content and 'https://nft.fragment.com' in content['uri']:
        return True
    return False


# A payment to the .ton collection that deploys a new item is that item's first bid.
class DnsFirstBidMatcher(BlockMatcher):
    def __init__(self):
        super().__init__(child_matcher=None, include_excess=False, include_bounces=False)

    def test_self(self, block: Block) -> bool:
        return (isinstance(block, TonTransferBlock)
                and block.get_message().destination in DNS_COLLECTIONS
                and not block.get_message().bounced
                and block.event_nodes[0].get_opcode() == 0)

    async def build_block(self, block: Block, other_blocks: list[Block]) -> list[Block]:
        if block.failed or block.get_message().transaction.aborted:
            return []

        collection_address = block.get_message().destination
        deploy_block: Block | None = None
        for child in block.next_blocks:
            msg = child.get_message()
            tx = msg.transaction
            if (len(child.contract_deployments) == 1
                    and msg.source == collection_address
                    and not msg.bounced
                    and not child.failed
                    and not tx.aborted
                    and tx.orig_status not in ('active', 'frozen')
                    and len(child.next_blocks) == 0):
                deploy_block = child
                break
        if deploy_block is None:
            return []

        item_address = next(iter(deploy_block.contract_deployments)).as_str()
        if deploy_block.get_message().destination != item_address:
            return []

        nft_item = await context.interface_repository.get().get_nft_item(item_address)
        nft_collection = (
            AccountId(nft_item.collection_address)
            if nft_item is not None and nft_item.collection_address is not None
            else AccountId(collection_address)
        )
        nft_item_index = nft_item.index if nft_item is not None else None

        bid_block = AuctionBid({
            'amount': Amount(deploy_block.get_message().value),
            'bidder': AccountId(block.get_message().source),
            'auction': AccountId(item_address),
            'nft_address': AccountId(item_address),
            'nft_collection': nft_collection,
            'nft_item_index': nft_item_index,
            'auction_type': 'fragment',
        })
        bid_block.failed = False
        bid_block.merge_blocks([block, deploy_block])
        return [bid_block]


class AuctionBidMatcher(BlockMatcher):
    def __init__(self):
        super().__init__(child_matcher=None, include_excess=False)

    def test_self(self, block: Block):
        return isinstance(block, TonTransferBlock)

    async def build_block(self, block: Block, other_blocks: list[Block]) -> list[Block]:
        interfaces = await context.interface_repository.get().get_interfaces(block.event_nodes[0].message.destination)
        if interfaces is None:
            return []

        if len(block.contract_deployments) > 0:
            return []

        bid_block = AuctionBid({})

        if 'NftAuction' in interfaces:
            if block.comment in ['cancel', 'finish', 'stop']:
                return []
            nft_address = interfaces['NftAuction']['nft_addr']
            nft_item = await context.interface_repository.get().get_nft_item(nft_address)
            data = {
                'amount': Amount(block.event_nodes[0].message.value),
                'bidder': AccountId(block.event_nodes[0].message.source),
                'auction': AccountId(block.event_nodes[0].message.destination),
                'nft_address': AccountId(nft_address),
                'nft_item_index': None,
                'nft_collection': None,
                'auction_type': 'getgems'
            }
            if nft_item:
                data['nft_item_index'] = nft_item.index
                data['nft_collection'] = AccountId(nft_item.collection_address)
            bid_block.data = data
        elif 'NftItem' in interfaces and (_is_teleitem(interfaces['NftItem']) or _is_dns_item(interfaces['NftItem'])):
            nft_data = interfaces['NftItem']
            if _is_dns_item(nft_data):
                has_outbid = False
                for b in block.next_blocks:
                    if isinstance(b, CallContractBlock) and b.opcode == 0x557cea20:
                        has_outbid = True
                        break
                if not has_outbid:
                    msg = block.get_message()
                    if (not block.failed
                            and not block.event_nodes[0].failed
                            and not msg.transaction.aborted
                            and not msg.bounced
                            and block.event_nodes[0].get_opcode() in (0, None)
                            and msg.source not in DNS_COLLECTIONS):
                        renew_block = DnsRenewBlock({
                            'source': AccountId(msg.source),
                            'destination': AccountId(msg.destination),
                            'collection_address': (
                                AccountId(nft_data['collection_address'])
                                if nft_data.get('collection_address') is not None
                                else None
                            ),
                        })
                        renew_block.failed = False
                        renew_block.merge_blocks([block])
                        return [renew_block]
                    return []
            elif block.comment in ['cancel', 'finish', 'stop']:
                return []
            bid_block.data = {
                'amount': Amount(block.event_nodes[0].message.value),
                'bidder': AccountId(block.event_nodes[0].message.source),
                'auction': AccountId(block.event_nodes[0].message.destination),
                'nft_address': AccountId(block.event_nodes[0].message.destination),
                'nft_collection': AccountId(nft_data['collection_address']) if nft_data['collection_address'] is not None else None,
                'nft_item_index': nft_data['index'] if nft_data['index'] is not None else None,
                'auction_type': 'fragment'
            }
        else:
            return []
        bid_block.failed = block.failed
        bid_block.merge_blocks([block])
        return [bid_block]

@dataclass
class AuctionOutbidData:
    auction_address: AccountId
    nft: AccountId
    nft_collection: AccountId
    bidder: AccountId
    new_bidder: AccountId
    amount: Amount
    comment: str|None
    auction_type: str

class AuctionOutbidBlock(Block):
    data: AuctionOutbidData
    def __init__(self, data):
        super().__init__('auction_outbid', [], data)

    def __repr__(self):
        return f"Auction outbid {self.event_nodes[0].message.transaction.hash}"

class AuctionOutbidMatcher(BlockMatcher):
    def __init__(self):
        super().__init__(child_matcher=None, include_excess=False)

    def test_self(self, block: Block) -> bool:
        return isinstance(block, AuctionBid)

    async def build_block(self, block: Block, other_blocks: list[Block]) -> list[Block]:
        data: AuctionOutbidData = None
        include: list[Block] = []
        if block.data['auction_type'] == 'getgems':
            outbid_transfer: TonTransferBlock = None
            for b in block.next_blocks:
                if (isinstance(b, TonTransferBlock) and block.data['auction'] == b.get_message().source
                        and "Your bid has been outbid by another user" in b.comment):
                    if outbid_transfer is not None: # To avoid false positives only one ton transfer allowed
                        return []
                    outbid_transfer = b

            if outbid_transfer is None:
                return []

            include = [outbid_transfer]

            data = AuctionOutbidData(
                auction_address=block.data['auction'],
                nft=block.data['nft_address'],
                nft_collection=block.data['nft_collection'],
                bidder=AccountId(outbid_transfer.get_message().destination),
                new_bidder=block.data['bidder'],
                amount=Amount(outbid_transfer.value),
                comment=outbid_transfer.comment,
                auction_type='getgems'
            )
        elif block.data['auction_type'] == 'fragment':
            outbid_transfer: CallContractBlock = None
            for b in block.next_blocks:
                if (isinstance(b, CallContractBlock) and block.data['auction'] == b.get_message().source
                        and b.opcode == 0x557cea20):
                    if outbid_transfer is not None:  # To avoid false positives only one ton transfer allowed
                        return []
                    outbid_transfer = b
            if outbid_transfer is None:
                return []
            include = [outbid_transfer]

            data = AuctionOutbidData(
                auction_address=block.data['auction'],
                nft=block.data['nft_address'],
                nft_collection=block.data['nft_collection'],
                bidder=AccountId(outbid_transfer.get_message().destination),
                new_bidder=block.data['bidder'],
                amount=Amount(outbid_transfer.get_message().value),
                comment=None,
                auction_type='fragment'
            )
        new_block = AuctionOutbidBlock(data)
        new_block.merge_blocks(include)
        return [new_block]

@dataclass
class NftPutOnSaleBlockData:
    nft_address: AccountId
    nft_index: int
    nft_collection: AccountId
    owner: AccountId
    listing_address: AccountId
    sale_address: AccountId
    full_price: Amount
    marketplace_address: AccountId
    marketplace: str
    marketplace_fee_address: AccountId
    marketplace_fee: Amount
    royalty_address: AccountId
    royalty_amount: Amount

class NftPutOnSaleBlock(Block):
    def __init__(self, data: NftPutOnSaleBlockData):
        super().__init__('nft_put_on_sale', [], data)

@dataclass
class NftPutOnAuctionBlockData:
    nft_address: AccountId
    nft_index: int
    nft_collection: AccountId
    owner: AccountId
    listing_address: AccountId | None
    auction_address: AccountId
    marketplace_address: AccountId | None
    marketplace: str
    mp_fee_address: AccountId
    mp_fee_factor: Amount
    mp_fee_base: Amount
    royalty_fee_addr: AccountId | None
    royalty_fee_base: Amount
    max_bid: Amount
    min_bid: Amount

class NftPutOnAuctionBlock(Block):
    def __init__(self, data: NftPutOnAuctionBlockData):
        super().__init__('nft_put_on_auction', [], data)

class NftPutOnSaleBlockMatcher(BlockMatcher):
    def __init__(self):
        sale_init = GenericMatcher(test_self_func=lambda b:
            b.btype in ['ton_transfer', 'call_contract'] and len(b.contract_deployments) > 0)
        super().__init__(children_matchers=[
            labeled('sale_init', sale_init),
            labeled('transfer_to_sale', BlockTypeMatcher('nft_transfer'))
        ], include_excess=False)

    def test_self(self, block: Block) -> bool:
        return isinstance(block, NftTransferBlock)

    async def build_block(self, block: Block, other_blocks: list[Block]) -> list[Block]:
        transfer_to_listing: NftTransferBlock = block
        transfer_to_sale: NftTransferBlock = get_labeled('transfer_to_sale', other_blocks, NftTransferBlock)
        sale_init: Block = get_labeled('sale_init', other_blocks, Block)
        if transfer_to_sale.data['nft']['address'] != transfer_to_listing.data['nft']['address']:
            return []
        if transfer_to_sale.data['new_owner'] != AccountId(sale_init.get_message().destination):
            return []

        getgems_sale = await context.interface_repository.get().get_nft_sale(sale_init.get_message().destination)

        if getgems_sale is not None:
            assert transfer_to_sale.data['nft']['address'] == getgems_sale.nft_address
            assert transfer_to_listing.data['prev_owner'] == getgems_sale.nft_owner_address
            sale_data = get_sale_data(sale_init.get_message().init_state.body, getgems_sale.code_hash)
            assert sale_data is not None, "Unable to parse sale state init"

            full_price = Amount(sale_data.full_price)
            marketplace = AccountId(sale_data.marketplace_address)
            marketplace_fee_address = AccountId(sale_data.marketplace_fee_address)
            marketplace_fee = Amount(int(sale_data.marketplace_fee)) if sale_data.marketplace_fee is not None else None
            royalty_address = AccountId(sale_data.royalty_address)
            royalty_amount = Amount(int(sale_data.royalty_amount)) if sale_data.royalty_amount is not None else None

            new_block = NftPutOnSaleBlock(NftPutOnSaleBlockData(
                nft_address=AccountId(transfer_to_sale.data['nft']['address']),
                nft_index=transfer_to_sale.data['nft']['index'],
                nft_collection=AccountId(transfer_to_sale.data['nft']['collection']['address'] if transfer_to_sale.data['nft']['collection'] is not None else None),
                owner=AccountId(getgems_sale.nft_owner_address),
                listing_address=AccountId(transfer_to_listing.data['new_owner']),
                sale_address=AccountId(sale_init.get_message().destination),
                full_price=full_price,
                marketplace_address=marketplace,
                marketplace='getgems',
                marketplace_fee_address=marketplace_fee_address,
                marketplace_fee=marketplace_fee,
                royalty_address=royalty_address,
                royalty_amount=royalty_amount,
            ))
            new_block.merge_blocks([block] + other_blocks)

            return [new_block]
        else:
            getgems_auction = await context.interface_repository.get().get_nft_auction(sale_init.get_message().destination)
            if getgems_auction is not None:
                assert transfer_to_sale.data['nft']['address'] == getgems_auction.nft_addr
                assert transfer_to_listing.data['prev_owner'] == getgems_auction.nft_owner
                auction_data = get_auction_data(sale_init.get_message().init_state.body, getgems_auction.code_hash)
                assert auction_data is not None, "Unable to parse auction state init"
                new_block = NftPutOnAuctionBlock(NftPutOnAuctionBlockData(
                    nft_address=AccountId(transfer_to_sale.data['nft']['address']),
                    nft_index=transfer_to_sale.data['nft']['index'],
                    nft_collection=AccountId(
                        transfer_to_sale.data['nft']['collection']['address'] if transfer_to_sale.data['nft'][
                                                                                     'collection'] is not None else None),
                    owner=AccountId(getgems_auction.nft_owner),
                    listing_address=AccountId(transfer_to_listing.data['new_owner']),
                    auction_address=AccountId(sale_init.get_message().destination),
                    marketplace_address=AccountId(getgems_auction.mp_addr),
                    marketplace='getgems',
                    mp_fee_address=AccountId(auction_data.mp_fee_addr) if auction_data.mp_fee_addr else None,
                    mp_fee_factor=Amount(int(auction_data.mp_fee_factor)) if auction_data.mp_fee_factor is not None else None,
                    mp_fee_base=Amount(int(auction_data.mp_fee_base)) if auction_data.mp_fee_base is not None else None,
                    royalty_fee_addr=AccountId(auction_data.royalty_fee_addr) if auction_data.royalty_fee_addr else None,
                    royalty_fee_base=Amount(int(auction_data.royalty_fee_base)) if auction_data.royalty_fee_base is not None else None,
                    max_bid=Amount(int(auction_data.max_bid)) if auction_data.max_bid is not None else None,
                    min_bid=Amount(int(auction_data.min_bid)) if auction_data.min_bid is not None else None,
                ))
                new_block.merge_blocks([block] + other_blocks)
                return [new_block]
            else:
                return []

@dataclass
class NftCancelTradeData:
    nft_address: AccountId
    nft_collection: AccountId
    owner: AccountId
    trade_contract: AccountId
    marketplace_address: Optional[AccountId] = None

async def get_cancel_trade_data(block: Block, return_nft: NftTransferBlock, is_sale = True) -> NftCancelTradeData|None:
    contract_address = block.get_message().destination
    marketplace_address = None
    if is_sale:
        sale_info = await context.interface_repository.get().get_nft_sale(contract_address)
        if sale_info is None:
            return None
        if return_nft.data['nft']['address'] != sale_info.nft_address:
            return None
        marketplace_address = sale_info.marketplace_address
    else:
        auction_info = await context.interface_repository.get().get_nft_auction(contract_address)
        if auction_info is None:
            return None
        if return_nft.data['nft']['address'] != auction_info.nft_addr:
            return None
        marketplace_address = auction_info.mp_addr

    return NftCancelTradeData(
        nft_address=return_nft.data['nft']['address'],
        nft_collection=return_nft.get_nft_collection(),
        owner=return_nft.data['new_owner'],
        trade_contract=AccountId(contract_address),
        marketplace_address=AccountId(marketplace_address),
    )

class NftCancelSaleBlock(Block):
    data: NftCancelTradeData
    def __init__(self, data: NftCancelTradeData):
        super().__init__('nft_cancel_sale', [], data)

class NftCancelSaleMatcher(BlockMatcher):
    def __init__(self):
        super().__init__(
            child_matcher=labeled('nft_transfer', BlockTypeMatcher('nft_transfer'))
        )

    def test_self(self, block: Block) -> bool:
        return isinstance(block, CallContractBlock) and block.opcode == 0x3

    async def build_block(self, block: Block, other_blocks: list[Block]) -> list[Block]:
        return_nft: NftTransferBlock = get_labeled('nft_transfer', other_blocks, NftTransferBlock)
        data = await get_cancel_trade_data(block, return_nft)
        if data is None:
            return []

        new_block = NftCancelSaleBlock(data)
        new_block.merge_blocks([block])
        return [new_block]

class NftCancelAuctionBlock(Block):
    data: NftCancelTradeData
    def __init__(self, data: NftCancelTradeData):
        super().__init__('nft_cancel_auction', [], data)

class NftFinishAuctionBlock(Block):
    data: NftCancelTradeData
    def __init__(self, data: NftCancelTradeData):
        super().__init__('nft_finish_auction', [], data)

class NftCancelAuctionMatcher(BlockMatcher):
    def __init__(self):
        super().__init__(
            child_matcher=labeled('nft_transfer', BlockTypeMatcher('nft_transfer'))
        )
    def test_self(self, block: Block) -> bool:
        if isinstance(block, TonTransferBlock) and block.comment in ['cancel', 'finish', 'stop']:
            return True
        elif isinstance(block, CallContractBlock):
            if block.opcode in [0x5616c572, 0x20c9eb18, 0xb95616b6]: #[cancel, finish, stop]
                return True
        return False

    async def build_block(self, block: Block, other_blocks: list[Block]) -> list[Block]:
        return_nft: NftTransferBlock = get_labeled('nft_transfer', other_blocks, NftTransferBlock)
        data = await get_cancel_trade_data(block, return_nft, is_sale=False)
        if data is None:
            return []

        is_finish = False
        if isinstance(block, CallContractBlock) and block.opcode in [0xb95616b6, 0x20c9eb18]:
            is_finish = True
        elif isinstance(block, TonTransferBlock) and block.comment in ['finish', 'stop']:
            is_finish = True
        if is_finish:
            new_block = NftFinishAuctionBlock(data)
        else:
            new_block = NftCancelAuctionBlock(data)
        new_block.merge_blocks([block])
        return [new_block]

class NftFinishAuctionMatcher(BlockMatcher):
    def __init__(self):
        super().__init__(
            child_matcher=labeled('nft_purchase', BlockTypeMatcher('nft_purchase'))
        )
    def test_self(self, block: Block) -> bool:
        if isinstance(block, TonTransferBlock) and block.comment in ['finish', 'stop']:
            return True
        elif isinstance(block, CallContractBlock):
            if block.opcode in [0xb95616b6, 0x20c9eb18]: #[stop, finish]
                return True
        return False

    async def build_block(self, block: Block, other_blocks: list[Block]) -> list[Block]:
        return_nft: NftPurchaseBlock = get_labeled('nft_purchase', other_blocks, NftPurchaseBlock)
        contract_address = block.get_message().destination
        auction_info = await context.interface_repository.get().get_nft_auction(contract_address)
        if auction_info is None:
            return []
        if return_nft.data.nft_address != auction_info.nft_addr:
            return []

        data = NftCancelTradeData(
            nft_address=return_nft.data.nft_address,
            nft_collection=return_nft.data.collection_address,
            owner=return_nft.data.new_owner,
            trade_contract=AccountId(contract_address),
        )
        new_block = NftFinishAuctionBlock(data)
        new_block.merge_blocks([block])
        return [new_block]

class TeleitemStartAuctionBlock(Block):
    def __init__(self, data: NftPutOnAuctionBlockData):
        super().__init__('teleitem_start_auction', [], data)

class TeleitemCancelAuctionBlock(Block):
    def __init__(self, data: NftCancelTradeData):
        super().__init__('teleitem_cancel_auction', [], data)


class TeleitemStartAuctionMatcher(BlockMatcher):
    def __init__(self):
        super().__init__(
            child_matcher=labeled('teleitem_ok', ContractMatcher(0xa37a0983, optional=True)),
            include_excess=False
        )

    def test_self(self, block: Block) -> bool:
        return (isinstance(block, CallContractBlock) and
                block.opcode == TeleitemStartAuction.opcode)

    async def build_block(self, block: Block, other_blocks: list[Block]) -> list[Block]:
        nft_data = await context.interface_repository.get().get_nft_item(block.event_nodes[0].message.destination)

        if nft_data is None:
            return []

        if not _is_teleitem(nft_data):
            return []

        start_auction = TeleitemStartAuction(block.get_body())

        data = NftPutOnAuctionBlockData(
            nft_address=AccountId(block.get_message().destination),
            nft_index=nft_data.index,
            nft_collection=AccountId(nft_data.collection_address) if nft_data.collection_address else None,
            owner=AccountId(block.get_message().source),
            listing_address=None,
            auction_address=AccountId(block.get_message().destination),
            marketplace_address=None,
            marketplace='fragment',
            mp_fee_address=AccountId(start_auction.beneficiary_address) if start_auction.beneficiary_address else None,
            mp_fee_factor=Amount(0),
            mp_fee_base=Amount(0),
            royalty_fee_addr=None,    # TODO
            royalty_fee_base=Amount(0),
            max_bid=Amount(start_auction.max_bid),
            min_bid=Amount(start_auction.initial_min_bid),
        )

        new_block = TeleitemStartAuctionBlock(data)

        new_block.failed = block.get_message().transaction.aborted
        new_block.merge_blocks([block] + other_blocks)
        return [new_block]

class TeleitemCancelAuctionMatcher(BlockMatcher):
    def __init__(self):
        super().__init__(
            child_matcher=labeled('teleitem_ok', ContractMatcher(0xa37a0983, optional=True)),
            include_excess=False
        )

    def test_self(self, block: Block) -> bool:
        return (isinstance(block, CallContractBlock) and
                block.opcode == 0x371638ae)  # teleitem_cancel_auction

    async def build_block(self, block: Block, other_blocks: list[Block]) -> list[Block]:
        nft = await context.interface_repository.get().get_nft_item(block.get_message().destination)
        if nft is None:
            return []

        if not _is_teleitem(nft):
            return []
        data = NftCancelTradeData(
            nft_address=AccountId(block.get_message().destination),
            nft_collection=AccountId(nft.collection_address),
            owner=AccountId(block.get_message().source),
            trade_contract=AccountId(block.get_message().destination),
        )

        new_block = TeleitemCancelAuctionBlock(data)

        new_block.merge_blocks([block] + other_blocks)
        new_block.failed = block.get_message().transaction.aborted
        return [new_block]

class DnsPurchaseBlock(Block):

    data: NftPurchaseData

    def __init__(self, data: NftPurchaseData, nodes: list[EventNode] | None = None):
        super().__init__('dns_purchase', nodes or [], data)


class DnsPurchaseMatcher(BlockMatcher):


    def __init__(self):
        super().__init__(parent_matcher=BlockTypeMatcher('call_contract'))

    def test_self(self, block: Block) -> bool:
        return isinstance(block, CallContractBlock) and block.opcode == AuctionFillUp.opcode

    async def build_block(self, block: Block, other_blocks: list[Block]) -> list[Block]:
        call_contract_block = other_blocks[0]
        nft = await context.interface_repository.get().get_nft_item(block.get_message().source)
        if not _is_dns_item(nft):
            return []
        fill_up = AuctionFillUp(block.get_body())

        parent_tx_hash = call_contract_block.get_message().transaction.hash
        record = context.dns_auction_events.get().get(parent_tx_hash)
        claim = record.get('claim') if isinstance(record, dict) else None

        new_owner = (
            AccountId(claim['winner'])
            if isinstance(claim, dict) and claim.get('winner')
            else AccountId(call_contract_block.get_message().source)
        )
        price = (
            Amount(int(claim['amount']))
            if isinstance(claim, dict) and claim.get('amount') is not None
            else Amount(block.get_message().value)
        )

        new_block = DnsPurchaseBlock(NftPurchaseData(
            nft_address = AccountId(block.get_message().source),
            collection_address = AccountId(nft.collection_address),
            nft_index = nft.index,
            prev_owner = None,
            new_owner = new_owner,
            query_id = fill_up.query_id,
            forward_amount = None,
            response_destination = None,
            custom_payload = None,
            forward_payload = None,
            payout_amount = Amount(block.get_message().value),
            payout_comment_encrypted = None,
            payout_comment_encoded = None,
            payout_comment = None,
            price = price,
            real_prev_owner = None,
            marketplace = None,
            marketplace_address = None,
        ))

        new_block.merge_blocks([block])
        new_block.failed = call_contract_block.get_message().transaction.aborted
        return [new_block]

@dataclass
class DnsReleaseData:
    query_id: int
    nft_address: AccountId
    nft_collection: AccountId
    nft_index: int
    source: AccountId
    value: Amount
    prev_owner: Optional[AccountId] = None
    payout_amount: Optional[Amount] = None

class DnsReleaseBlock(Block):
    data: DnsReleaseData
    def __init__(self, data: DnsReleaseData):
        super().__init__('dns_release', [], data)


class DnsReleaseMatcher(BlockMatcher):
    def __init__(self):
        super().__init__()

    def test_self(self, block: Block) -> bool:
        return isinstance(block, CallContractBlock) and block.opcode == DnsReleaseBalance.opcode

    async def build_block(self, block: Block, other_blocks: list[Block]) -> list[Block]:
        nft = await context.interface_repository.get().get_nft_item(block.get_message().destination)
        if not _is_dns_item(nft):
            return []

        release_balance = DnsReleaseBalance(block.get_body())

        payout_block: CallContractBlock | None = None
        for child in block.next_blocks:
            if (isinstance(child, CallContractBlock)
                    and child.opcode == DnsReleaseBalance.opcode
                    and child.get_message().source == block.get_message().destination
                    and not child.get_message().bounced):
                payout_block = child
                break

        prev_owner: AccountId | None = None
        payout_amount: Amount | None = None
        blocks_to_merge: list[Block] = [block]
        if payout_block is not None:
            prev_owner = AccountId(payout_block.get_message().destination)
            payout_amount = Amount(payout_block.get_message().value)
            blocks_to_merge.append(payout_block)
        else:
            tx_hash = block.get_message().transaction.hash
            record = context.dns_auction_events.get().get(tx_hash)
            release = record.get('release') if isinstance(record, dict) else None
            if isinstance(release, dict) and release.get('prev_owner'):
                prev_owner = AccountId(release['prev_owner'])

        new_block = DnsReleaseBlock(DnsReleaseData(
            nft_address=AccountId(block.get_message().destination),
            nft_collection=AccountId(nft.collection_address),
            nft_index=nft.index,
            query_id=release_balance.query_id,
            source=AccountId(block.get_message().source),
            value=Amount(block.get_message().value),
            prev_owner=prev_owner,
            payout_amount=payout_amount,
        ))
        new_block.merge_blocks(blocks_to_merge)
        new_block.failed = block.get_message().transaction.aborted
        return [new_block]


def _parse_query_id(node: EventNode) -> int | None:
    if node.message is None or node.message.message_content is None or not node.message.message_content.body:
        return None
    try:
        s = Slice.one_from_boc(node.message.message_content.body)
        if s.remaining_bits >= 96:
            s.load_uint(32)
            return s.load_uint(64)
    except Exception:
        pass
    return None


# Loads the records of the trace's .ton item transactions that can claim or release.
async def prefetch_dns_auction_events(root_node: EventNode) -> dict[str, dict]:
    repo = context.interface_repository.get()
    if repo is None:
        return {}
    tx_hashes: list[str] = []
    stack = [root_node]
    while stack:
        ev = stack.pop()
        stack.extend(ev.children)
        if ev.is_tick_tock or ev.message is None:
            continue
        msg = ev.message
        if msg.direction != 'in' or msg.source is None or msg.destination is None:
            continue
        if msg.bounced or ev.failed:
            continue
        tx = ev.get_tx()
        if tx is None or tx.aborted:
            continue
        if tx.compute_exit_code is not None and tx.compute_exit_code not in (0, 1):
            continue
        op = ev.get_opcode()
        if op is None or op == 0:
            continue
        if msg.source in DNS_COLLECTIONS:
            continue
        interfaces = await repo.get_interfaces(msg.destination)
        if interfaces and _is_dns_item(interfaces.get('NftItem')):
            tx_hashes.append(tx.hash)
    if not tx_hashes:
        return {}
    return await repo.get_dns_auction_events(tx_hashes)


# Adds dns_purchase for each claim record the fill_up matcher did not cover; the carrier action stays.
async def post_process_dns_claims(blocks: list[Block]) -> list[Block]:
    records = context.dns_auction_events.get()
    if not records:
        return blocks

    claim_records = {
        tx_hash: rec['claim']
        for tx_hash, rec in records.items()
        if isinstance(rec, dict) and isinstance(rec.get('claim'), dict)
    }
    if not claim_records:
        return blocks

    existing_purchase_txs: set[str] = set()
    for b in blocks:
        if b.btype == 'dns_purchase':
            for ev in b.event_nodes:
                tx_h = ev.get_tx_hash()
                if tx_h:
                    existing_purchase_txs.add(tx_h)
                if ev.parent is not None:
                    parent_tx_h = ev.parent.get_tx_hash()
                    if parent_tx_h:
                        existing_purchase_txs.add(parent_tx_h)

    claim_nodes: dict[str, EventNode] = {}
    for b in blocks:
        for ev in b.event_nodes:
            if ev.is_tick_tock or ev.message is None or ev.message.direction != 'in':
                continue
            tx_h = ev.get_tx_hash()
            if tx_h in claim_records and tx_h not in existing_purchase_txs and tx_h not in claim_nodes:
                claim_nodes[tx_h] = ev

    repo = context.interface_repository.get()
    for tx_h, ev in claim_nodes.items():
        claim = claim_records[tx_h]
        winner = claim.get('winner')
        amount = claim.get('amount')
        if not winner or amount is None:
            continue
        item_addr = ev.message.destination
        nft = await repo.get_nft_item(item_addr) if repo is not None else None
        collection_addr = nft.collection_address if nft is not None else None
        nft_index = nft.index if nft is not None else None
        fill_up_val = claim.get('fill_up')
        payout_amount = Amount(int(fill_up_val)) if fill_up_val is not None else None

        purchase_block = DnsPurchaseBlock(
            NftPurchaseData(
                nft_address=AccountId(item_addr),
                collection_address=AccountId(collection_addr) if collection_addr is not None else None,
                nft_index=nft_index,
                prev_owner=None,
                new_owner=AccountId(winner),
                query_id=_parse_query_id(ev),
                forward_amount=None,
                response_destination=None,
                custom_payload=None,
                forward_payload=None,
                payout_amount=payout_amount,
                payout_comment_encrypted=None,
                payout_comment_encoded=None,
                payout_comment=None,
                price=Amount(int(amount)),
                real_prev_owner=None,
                marketplace=None,
                marketplace_address=None,
            ),
            nodes=[ev],
        )
        purchase_block.failed = False
        blocks.append(purchase_block)

    return blocks

@dataclass
class UpdateSaleData:
    sender: AccountId
    sale_contract: AccountId
    nft_address: AccountId
    marketplace_address: AccountId
    new_full_price: Amount
    new_marketplace_fee: Amount
    new_royalty_amount: Amount

class UpdateSaleBlock(Block):
    data: UpdateSaleData
    def __init__(self, data: UpdateSaleData):
        super().__init__('nft_update_sale', [], data)

class UpdateSaleMatcher(BlockMatcher):
    def __init__(self):
        super().__init__()

    def test_self(self, block: Block) -> bool:
        return isinstance(block, CallContractBlock) and block.opcode == SaleUpdateMessage.opcode

    async def build_block(self, block: Block, other_blocks: list[Block]) -> list[Block]:
        sale_contract = block.get_message().destination
        update = SaleUpdateMessage(block.get_body())

        sale = await context.interface_repository.get().get_nft_sale(sale_contract)
        if sale is None:
            return []
        new_block = UpdateSaleBlock(UpdateSaleData(
            sender=AccountId(block.get_message().source),
            sale_contract=AccountId(sale_contract),
            nft_address=AccountId(sale.nft_address),
            new_full_price=Amount(update.new_full_price),
            new_marketplace_fee=Amount(update.new_mp_fee),
            new_royalty_amount=Amount(update.new_royalty_amount),
            marketplace_address=AccountId(sale.marketplace_address)
        ))
        new_block.merge_blocks([block])
        new_block.failed = block.get_message().transaction.aborted
        return [new_block]