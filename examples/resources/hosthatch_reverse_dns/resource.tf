resource "hosthatch_reverse_dns" "web" {
  server_id = hosthatch_server.web.id
  address   = hosthatch_server.web.ipv4_address
  ptr       = "web-01.example.com"
}
