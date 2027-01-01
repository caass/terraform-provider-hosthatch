data "hosthatch_product" "small" {
  name = "NVMe 2 GB"
}

resource "hosthatch_server" "web" {
  hostname    = "web-01.example.com"
  product_id  = data.hosthatch_product.small.id
  location    = "NYC"
  image       = "debian13"
  ssh_key_ids = [hosthatch_ssh_key.laptop.id]
  ipv6        = true

  # Destroying a server deletes everything on it.
  lifecycle {
    prevent_destroy = true
  }
}

resource "hosthatch_server_firewall_groups" "web" {
  server_id          = hosthatch_server.web.id
  firewall_group_ids = [hosthatch_firewall_group.web.id]
}
