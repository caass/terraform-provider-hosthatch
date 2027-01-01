resource "hosthatch_firewall_group" "web" {
  name      = "web"
  direction = "ingress"

  rules = [
    { protocol = "tcp", port_min = 22, source_cidr = "203.0.113.0/24", comment = "SSH from the office" },
    { protocol = "tcp", port_min = 80 },
    { protocol = "tcp", port_min = 443 },
    { protocol = "udp", port_min = 60000, port_max = 61000, comment = "Mosh" },
    { protocol = "icmp" },
  ]

  # Detach the group from servers before deleting it.
  lifecycle {
    create_before_destroy = true
  }
}
