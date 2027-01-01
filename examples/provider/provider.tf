terraform {
  required_providers {
    hosthatch = {
      source = "caass/hosthatch"
    }
  }
}

# The API key is best set through the HOSTHATCH_API_KEY environment variable.
provider "hosthatch" {
  project = "my-project"
}
