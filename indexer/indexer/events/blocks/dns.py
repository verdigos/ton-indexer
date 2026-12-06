from __future__ import annotations

from indexer.core.database import NFTItem
from indexer.events.blocks.messages.dns import ChangeDnsRecordMessage
from indexer.events.blocks.utils import AccountId
from indexer.events.blocks.basic_blocks import CallContractBlock
from indexer.events.blocks.basic_matchers import BlockMatcher, ContractMatcher
from indexer.events.blocks.core import Block
from indexer.events import context

DNS_CODE_HASH = 'i1/8nr/TkGTY1fVuRlnIJrt1k5I/XKSHKL5NYK9vUfk='
DNS_TESTNET_CODE_HASH = 'Pwq5JTFwyGqu6/6rst4LwtNbTIVKmOo33Czf/ej06BE='
DNS_CODE_HASHES = frozenset({DNS_CODE_HASH, DNS_TESTNET_CODE_HASH})

DNS_COLLECTION = '0:B774D95EB20543F186C06B371AB88AD704F7E256130CAF96189368A7D0CB6CCF'
DNS_TESTNET_COLLECTION = '0:E33ED33A42EB2032059F97D90C706F8400BB256D32139CA707F1564AD699C7DD'
DNS_COLLECTIONS = frozenset({DNS_COLLECTION, DNS_TESTNET_COLLECTION})

DNS_EDIT_CONTENT_OPCODE = 0x1a0b9d51

zero_key = b'\x00' * 32


def _is_dns_item(data: dict | NFTItem | None) -> bool:
    if data is None:
        return False
    if isinstance(data, NFTItem):
        code_hash = data.code_hash
        collection_address = data.collection_address
    else:
        code_hash = data.get('code_hash')
        collection_address = data.get('collection_address')
    return code_hash in DNS_CODE_HASHES or collection_address in DNS_COLLECTIONS


class DeleteDnsRecordBlock(Block):
    def __init__(self, data):
        super().__init__('delete_dns', [], data)

    def __repr__(self):
        return f"DELETE_DNS {self.event_nodes[0].message.transaction.hash}"

class DnsRenewBlock(Block):
    def __init__(self, data):
        super().__init__('renew_dns', [], data)

    def __repr__(self):
        return f"DNS_RENEW {self.event_nodes[0].message.transaction.hash}"

class ChangeDnsRecordBlock(Block):
    def __init__(self, data):
        super().__init__('change_dns', [], data)

    def __repr__(self):
        return f"CHANGE_DNS {self.event_nodes[0].message.transaction.hash}"


class DnsEditContentBlock(Block):
    def __init__(self, data):
        super().__init__('dns_edit_content', [], data)

    def __repr__(self):
        return f"DNS_EDIT_CONTENT {self.event_nodes[0].message.transaction.hash}"


async def build_change_dns_core(
    dns_block: Block | CallContractBlock,
) -> ChangeDnsRecordBlock | DnsRenewBlock | DeleteDnsRecordBlock:
    """Shared build core for the DNS record-change family. Does NOT merge consumed
    blocks — the caller (legacy build_block or the mch synthesized wrapper) is
    responsible for merge_blocks.

    One anchor opcode, three semantic outcomes dispatched on parsed content:
    has_value -> change_dns, key < 2^32 -> renew_dns, else -> delete_dns.
    """
    change_dns_message = ChangeDnsRecordMessage(dns_block.get_body())
    sender = dns_block.event_nodes[0].message.source
    destination = dns_block.event_nodes[0].message.destination
    nft_item = await context.interface_repository.get().get_nft_item(destination)

    if change_dns_message.has_value:
        new_block = ChangeDnsRecordBlock({
            'source': AccountId(sender) if sender is not None else None,
            'destination': AccountId(destination),
            'key': change_dns_message.key,
            'value': change_dns_message.value,
        })
    elif int.from_bytes(change_dns_message.key, 'big') < (1 << 32):
        # dns.ton.org writes a 32-bit query id, shifting the first 4 domain bytes into the low 32 bits of key.
        new_block = DnsRenewBlock({
            'source': AccountId(sender) if sender is not None else None,
            'destination': AccountId(destination),
        })
    else:
        new_block = DeleteDnsRecordBlock({
            'source': AccountId(sender) if sender is not None else None,
            'destination': AccountId(destination),
            'key': change_dns_message.key,
        })
    if nft_item is not None and nft_item.collection_address is not None:
        new_block.data['collection_address'] = AccountId(nft_item.collection_address)
    else:
        new_block.data['collection_address'] = None
    new_block.failed = dns_block.failed
    return new_block


class ChangeDnsRecordMatcher(BlockMatcher):
    def __init__(self):
        super().__init__(child_matcher=ContractMatcher(opcode=0xffffffff,
                                                       optional=True,
                                                       include_excess=False))

    def test_self(self, block: Block):
        return isinstance(block, CallContractBlock) and block.opcode == ChangeDnsRecordMessage.opcode

    async def build_block(self, block: Block, other_blocks: list[Block]) -> list[Block]:
        new_block = await build_change_dns_core(block)
        new_block.merge_blocks([block] + other_blocks)
        return [new_block]


class DnsEditContentMatcher(BlockMatcher):
    def __init__(self):
        super().__init__(child_matcher=ContractMatcher(opcode=0xffffffff,
                                                       optional=True,
                                                       include_excess=False))

    def test_self(self, block: Block):
        return isinstance(block, CallContractBlock) and block.opcode == DNS_EDIT_CONTENT_OPCODE

    async def build_block(self, block: Block, other_blocks: list[Block]) -> list[Block]:
        destination = block.event_nodes[0].message.destination
        nft_item = await context.interface_repository.get().get_nft_item(destination)
        if not _is_dns_item(nft_item):
            return []
        sender = block.event_nodes[0].message.source
        new_block = DnsEditContentBlock({
            'source': AccountId(sender) if sender is not None else None,
            'destination': AccountId(destination),
            'collection_address': AccountId(nft_item.collection_address) if nft_item.collection_address is not None else None,
        })
        new_block.failed = block.failed
        new_block.merge_blocks([block] + other_blocks)
        return [new_block]
