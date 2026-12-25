.PHONY: build install test clean

build:
	go build -o git-pulse ./cmd/gitpulse

install: build
	install -m 755 git-pulse $(shell go env GOPATH)/bin/git-pulse
	@echo "Installed git-pulse to $(shell go env GOPATH)/bin/git-pulse (you can now run 'git pulse')"

test:
	go test -v ./...

clean:
	rm -f git-pulse gitpulse
