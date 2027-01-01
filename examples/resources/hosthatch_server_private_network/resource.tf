resource "hosthatch_server_private_network" "web" {
  server_id = hosthatch_server.web.id
}
