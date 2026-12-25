VERSION ?= 0.2.0
LDFLAGS := -s -w -X main.Version=$(VERSION)
GUI_LDFLAGS := -s -w -H=windowsgui -X main.Version=$(VERSION)

.PHONY: all vet test rsrc build build-windows update-rclone clean

all: vet test build

vet:
	go vet ./...

test:
	go test -v ./...

rsrc:
	go run scripts/gen-rsrc.go -out cmd/rclone-relay/rsrc_windows_amd64.syso

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/rclone-relay ./cmd/rclone-relay

build-windows: rsrc
	GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/rclone-relay.exe ./cmd/rclone-relay
	GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "$(GUI_LDFLAGS)" -o bin/RcloneRelay.exe ./cmd/rclone-relay

update-rclone:
	go get github.com/rclone/rclone@latest
	go mod tidy
	$(MAKE) vet test

clean:
	rm -rf bin dist .cache logs
