data "hosthatch_product" "storage" {
  name = "Storage 4TB"
}

output "storage_monthly_price" {
  value = data.hosthatch_product.storage.prices["monthly"]
}

output "storage_in_stock_in_chicago" {
  value = contains(data.hosthatch_product.storage.in_stock_locations, "CHI")
}
