#include "KvrocksState.h"

#include "td/utils/JsonBuilder.h"
#include "td/utils/base64.h"
#include "td/utils/check.h"
#include "td/utils/port/signals.h"
#include "td/utils/tests.h"

#include <algorithm>
#include <string>

namespace {

td::Bits256 bits256_from_base64(td::Slice b64) {
  auto decoded = td::base64_decode(b64).move_as_ok();
  CHECK(decoded.size() == 32);
  td::Bits256 res;
  res.as_slice().copy_from(td::Slice(decoded.data(), decoded.size()));
  return res;
}

td::JsonObject parse_json_object(std::string payload) {
  auto val = td::json_decode(td::MutableSlice(payload)).move_as_ok();
  CHECK(val.type() == td::JsonValue::Type::Object);
  return std::move(val.get_object());
}

bool has_index(const std::vector<kvrocks_state::KvrocksIndexEntry>& indexes,
               const std::string& key,
               const std::string& member,
               const std::string& score = "0") {
  return std::any_of(indexes.begin(), indexes.end(), [&](const auto& entry) {
    return entry.key == key && entry.member == member && entry.score == score;
  });
}

}  // namespace

TEST(KvrocksState, dns_auction_event_payload_and_indexes) {
  const std::string item_raw = "0:88BDC2CC32C2D6D09B71E48CCD77E307825DF39D071F1DEA2AE60C4FD23554DD";
  const std::string winner_raw = "0:6540EEDC059E667A3F8475C718251D2FF5514348A622838E0AFB2610B85C43F2";
  const std::string releaser_raw = "0:0C293593D25DBB037AE4A160D69977ADFBA3ED96BA043661EDD617ACB79E1684";
  const std::string outbid_raw = "0:21B82AD03C66C471B14E0CC853092719780F45CAF78990BDA10318A3E3CF621D";
  const std::string tx_hash_b64 = "et41BbL9Ig7tGfDM+kWcNCQPiDzmtW52PZP03+bHYAE=";

  auto item = block::StdAddress::parse(item_raw).move_as_ok();
  auto winner = block::StdAddress::parse(winner_raw).move_as_ok();
  auto releaser = block::StdAddress::parse(releaser_raw).move_as_ok();
  auto outbid_addr = block::StdAddress::parse(outbid_raw).move_as_ok();

  // Claim without fill_up: no release, no bid, no bidder index.
  {
    kvrocks_state::PreparedDnsAuctionEventRow row{
      .tx_hash = bits256_from_base64(tx_hash_b64),
      .tx_lt = 61234567000001ULL,
      .utime = 1733220000U,
      .nft_item_address = item,
      .claim = schema::DnsAuctionClaim{winner, td::make_refint(td::BigInt256(997201731)), {}},
      .release = std::nullopt,
      .bid = std::nullopt,
      .source_mc_seqno = 46000000U,
    };

    auto obj = parse_json_object(kvrocks_state::build_dns_auction_event_payload(row));
    ASSERT_EQ(46000000, obj.get_required_long_field("source_mc_seqno").move_as_ok());
    ASSERT_EQ(tx_hash_b64, obj.get_required_string_field("tx_hash").move_as_ok());
    ASSERT_EQ("61234567000001", obj.get_required_string_field("tx_lt").move_as_ok());
    ASSERT_EQ("1733220000", obj.get_required_string_field("utime").move_as_ok());
    ASSERT_EQ(item_raw, obj.get_required_string_field("nft_item_address").move_as_ok());
    ASSERT_TRUE(obj.has_field("claim"));
    ASSERT_TRUE(!obj.has_field("release"));
    ASSERT_TRUE(!obj.has_field("bid"));

    auto claim_val = obj.extract_required_field("claim", td::JsonValue::Type::Object).move_as_ok();
    auto& claim = claim_val.get_object();
    ASSERT_EQ(winner_raw, claim.get_required_string_field("winner").move_as_ok());
    ASSERT_EQ("997201731", claim.get_required_string_field("amount").move_as_ok());
    ASSERT_TRUE(!claim.has_field("fill_up"));

    auto indexes = kvrocks_state::build_dns_auction_event_indexes(row);
    ASSERT_EQ(1u, indexes.size());
    CHECK(has_index(indexes,
                    "ton-index:v1:idx:dns_auction_events:nft_item:" + item_raw + ":by_lt",
                    "00000061234567000001:" + tx_hash_b64));
  }

  // Full forfeit record (claim + fill_up, release + prev_owner + payout, bid + opens + auction_end_time + outbid).
  {
    kvrocks_state::PreparedDnsAuctionEventRow row{
      .tx_hash = bits256_from_base64(tx_hash_b64),
      .tx_lt = 61234567000001ULL,
      .utime = 1733220000U,
      .nft_item_address = item,
      .claim = schema::DnsAuctionClaim{winner, td::make_refint(td::BigInt256(4886683878)),
                                       td::make_refint(td::BigInt256(4764226242))},
      .release = schema::DnsAuctionRelease{winner, td::make_refint(td::BigInt256(1787570))},
      .bid = schema::DnsAuctionBid{releaser, td::make_refint(td::BigInt256(1050000000)), "release", 1733223600ULL,
                                   schema::DnsAuctionOutbid{outbid_addr, td::make_refint(td::BigInt256(997212132))}},
      .source_mc_seqno = 46000000U,
    };

    auto obj = parse_json_object(kvrocks_state::build_dns_auction_event_payload(row));
    auto claim_val = obj.extract_required_field("claim", td::JsonValue::Type::Object).move_as_ok();
    ASSERT_EQ("4764226242", claim_val.get_object().get_required_string_field("fill_up").move_as_ok());

    auto rel_val = obj.extract_required_field("release", td::JsonValue::Type::Object).move_as_ok();
    ASSERT_EQ(winner_raw, rel_val.get_object().get_required_string_field("prev_owner").move_as_ok());
    ASSERT_EQ("1787570", rel_val.get_object().get_required_string_field("payout").move_as_ok());

    auto bid_val = obj.extract_required_field("bid", td::JsonValue::Type::Object).move_as_ok();
    auto& bid = bid_val.get_object();
    ASSERT_EQ(releaser_raw, bid.get_required_string_field("bidder").move_as_ok());
    ASSERT_EQ("1050000000", bid.get_required_string_field("amount").move_as_ok());
    ASSERT_EQ("release", bid.get_required_string_field("opens").move_as_ok());
    ASSERT_EQ("1733223600", bid.get_required_string_field("auction_end_time").move_as_ok());
    auto outbid_val = bid.extract_required_field("outbid", td::JsonValue::Type::Object).move_as_ok();
    ASSERT_EQ(outbid_raw, outbid_val.get_object().get_required_string_field("address").move_as_ok());
    ASSERT_EQ("997212132", outbid_val.get_object().get_required_string_field("amount").move_as_ok());

    auto indexes = kvrocks_state::build_dns_auction_event_indexes(row);
    ASSERT_EQ(2u, indexes.size());
    CHECK(has_index(indexes,
                    "ton-index:v1:idx:dns_auction_events:nft_item:" + item_raw + ":by_lt",
                    "00000061234567000001:" + tx_hash_b64));
    CHECK(has_index(indexes,
                    "ton-index:v1:idx:dns_auction_events:bidder:" + releaser_raw + ":by_lt",
                    "00000061234567000001:" + item_raw + ":" + tx_hash_b64));
  }

  // Absent optional sub-fields in release and bid are omitted.
  {
    kvrocks_state::PreparedDnsAuctionEventRow row{
      .tx_hash = bits256_from_base64(tx_hash_b64),
      .tx_lt = 100ULL,
      .utime = 1733220000U,
      .nft_item_address = item,
      .claim = std::nullopt,
      .release = schema::DnsAuctionRelease{std::nullopt, {}},
      .bid = schema::DnsAuctionBid{releaser, td::make_refint(td::BigInt256(1000000000)), std::nullopt, std::nullopt,
                                   std::nullopt},
      .source_mc_seqno = 46000000U,
    };

    auto obj = parse_json_object(kvrocks_state::build_dns_auction_event_payload(row));
    auto rel_val = obj.extract_required_field("release", td::JsonValue::Type::Object).move_as_ok();
    ASSERT_TRUE(!rel_val.get_object().has_field("prev_owner"));
    ASSERT_TRUE(!rel_val.get_object().has_field("payout"));

    auto bid_val = obj.extract_required_field("bid", td::JsonValue::Type::Object).move_as_ok();
    ASSERT_TRUE(!bid_val.get_object().has_field("opens"));
    ASSERT_TRUE(!bid_val.get_object().has_field("auction_end_time"));
    ASSERT_TRUE(!bid_val.get_object().has_field("outbid"));
  }
}

TEST(KvrocksState, dns_entry_real_owner_and_indexes) {
  const std::string item_raw = "0:88BDC2CC32C2D6D09B71E48CCD77E307825DF39D071F1DEA2AE60C4FD23554DD";
  const std::string sale_raw = "0:1111111111111111111111111111111111111111111111111111111111111111";
  const std::string seller_raw = "0:6540EEDC059E667A3F8475C718251D2FF5514348A622838E0AFB2610B85C43F2";
  const std::string bidder_raw = "0:0C293593D25DBB037AE4A160D69977ADFBA3ED96BA043661EDD617ACB79E1684";

  auto item = block::StdAddress::parse(item_raw).move_as_ok();
  auto sale = block::StdAddress::parse(sale_raw).move_as_ok();
  auto seller = block::StdAddress::parse(seller_raw).move_as_ok();
  auto bidder = block::StdAddress::parse(bidder_raw).move_as_ok();

  // prepare_point_state_batch propagates sale real_owner to both nft_items and dns_entries.
  {
    schema::GetGemsNftFixPriceSaleData sale_data{};
    sale_data.address = sale;
    sale_data.nft_address = item;
    sale_data.nft_owner_address = seller;
    sale_data.full_price = td::make_refint(td::BigInt256(5000000000));
    sale_data.marketplace_fee = td::make_refint(td::BigInt256(0));
    sale_data.royalty_amount = td::make_refint(td::BigInt256(0));
    sale_data.last_transaction_lt = 200;

    schema::NFTItemDataV2 nft_data{};
    nft_data.address = item;
    nft_data.init = true;
    nft_data.index = td::make_refint(td::BigInt256(1));
    nft_data.owner_address = sale;
    nft_data.last_transaction_lt = 201;
    nft_data.dns_entry = schema::NFTItemDataV2::DNSEntry{
      .domain = "example.ton",
      .max_bid_address = bidder,
      .max_bid_amount = td::make_refint(td::BigInt256(1000000000)),
      .auction_end_time = 1796647901ULL,
      .last_fill_up_time = 1796043101ULL,
    };

    auto batch = kvrocks_state::prepare_point_state_batch({sale_data, nft_data}, 46000000U, 1024);
    ASSERT_EQ(1u, batch.nft_items.size());
    ASSERT_EQ(1u, batch.dns_entries.size());
    CHECK(batch.nft_items[0].real_owner.has_value());
    CHECK(batch.dns_entries[0].real_owner.has_value());
    ASSERT_EQ(seller, *batch.nft_items[0].real_owner);
    ASSERT_EQ(seller, *batch.dns_entries[0].real_owner);

    auto obj = parse_json_object(kvrocks_state::build_dns_entry_payload(batch.dns_entries[0]));
    ASSERT_EQ(seller_raw, obj.get_required_string_field("real_owner").move_as_ok());

    auto indexes = kvrocks_state::build_dns_entry_indexes(batch.dns_entries[0]);
    CHECK(has_index(indexes,
                    "ton-index:v1:idx:dns_entries:auctions:by_auction_end_time",
                    "00000000001796647901:" + item_raw));
    CHECK(has_index(indexes,
                    "ton-index:v1:idx:dns_entries:bidder:" + bidder_raw + ":by_auction_end_time",
                    "00000000001796647901:" + item_raw));
    CHECK(has_index(indexes,
                    "ton-index:v1:idx:dns_entries:real_owner:" + seller_raw + ":by_last_fill_up_time",
                    "00000000001796043101:" + item_raw));

    // Missing last_fill_up_time indexes with 0; destroyed rows emit no indexes.
    auto no_fill = batch.dns_entries[0];
    no_fill.last_fill_up_time = std::nullopt;
    auto no_fill_indexes = kvrocks_state::build_dns_entry_indexes(no_fill);
    CHECK(has_index(no_fill_indexes,
                    "ton-index:v1:idx:dns_entries:real_owner:" + seller_raw + ":by_last_fill_up_time",
                    "00000000000000000000:" + item_raw));

    no_fill.destroyed = true;
    ASSERT_EQ(0u, kvrocks_state::build_dns_entry_indexes(no_fill).size());
  }
}

int main(int argc, char** argv) {
  td::set_default_failure_signal_handler().ensure();
  auto& runner = td::TestsRunner::get_default();
  for (int i = 1; i < argc; ++i) {
    runner.add_substr_filter(argv[i]);
  }
  runner.run_all();
  return 0;
}
