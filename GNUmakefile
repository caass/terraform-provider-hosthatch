default: fmt lint install generate

build:
	go build -v ./...

install: build
	go install -v ./...

lint:
	golangci-lint run

generate:
	cd tools; go generate ./...

fmt:
	gofmt -s -w -e .

test:
	go test -v -cover -timeout=120s -parallel=10 ./...

# Runs against an in-memory fake of the HostHatch API, so it costs nothing.
testacc:
	TF_ACC=1 \
	TF_ACC_TERRAFORM_PATH="$$(command -v tofu)" \
	TF_ACC_PROVIDER_HOST=registry.opentofu.org \
	TF_ACC_PROVIDER_NAMESPACE=hashicorp \
	go test -v -cover -timeout 10m ./...

# Runs against the real API. Needs HOSTHATCH_API_KEY and HOSTHATCH_PROJECT, for a
# user who is only a member of that one project: see README.md.
testlive:
	TF_ACC=1 HOSTHATCH_LIVE=1 \
	TF_ACC_TERRAFORM_PATH="$$(command -v tofu)" \
	TF_ACC_PROVIDER_HOST=registry.opentofu.org \
	TF_ACC_PROVIDER_NAMESPACE=hashicorp \
	go test -v -count=1 -timeout 10m -run '^TestLive' ./internal/provider/

.PHONY: fmt lint test testacc testlive build install generate
