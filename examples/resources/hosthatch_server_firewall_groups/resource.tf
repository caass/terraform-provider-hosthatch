resource "hosthatch_server_firewall_groups" "web" {
  server_id          = "8d41f0"
  firewall_group_ids = [hosthatch_firewall_group.web.id]
}
