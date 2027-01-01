resource "hosthatch_server_firewall_groups" "web" {
  server_id          = hosthatch_server.web.id
  firewall_group_ids = [hosthatch_firewall_group.web.id]
}
