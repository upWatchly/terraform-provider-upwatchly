.PHONY: build test lint generate testacc

build:
	go build ./...

test:
	go test -race ./...

lint:
	gofmt -l . | (! grep .)
	go vet ./...

generate:
	cd tools && go generate ./...

# Creates real resources in the workspace of UPWATCHLY_API_KEY and deletes them.
testacc:
	TF_ACC=1 go test -count=1 -timeout 30m -run '^TestAcc' ./internal/provider
