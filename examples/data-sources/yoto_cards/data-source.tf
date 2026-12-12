data "yoto_cards" "mine" {}

output "my_cards" {
  value = { for c in data.yoto_cards.mine.cards : c.card_id => c.title }
}
