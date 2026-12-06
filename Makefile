VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)
export CGO_ENABLED=0

.PHONY: build test dist tray dist-tray clean
build:
	go build -ldflags "$(LDFLAGS)" -o cpm .
test:
	go vet ./... && go test ./...
dist:
	@mkdir -p dist
	@for t in linux/amd64 linux/arm64 linux/arm/7 linux/arm/6 linux/386 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64 freebsd/amd64; do \
	  os=$${t%%/*}; rest=$${t#*/}; arch=$${rest%%/*}; arm=$${rest#*/}; [ "$$arm" = "$$rest" ] && arm=""; \
	  ext=""; [ $$os = windows ] && ext=.exe; name=cpm-$$os-$$arch$${arm:+v$$arm}; \
	  echo $$name; GOOS=$$os GOARCH=$$arch GOARM=$$arm go build -ldflags "$(LDFLAGS)" -o dist/$$name$$ext . || exit 1; \
	done
tray: # native tray build (macOS needs CGO and must be built on macOS)
	CGO_ENABLED=$(if $(filter Darwin,$(shell uname -s)),1,0) go build -tags tray -ldflags "$(LDFLAGS)" -o cpm-tray .
dist-tray: # Linux + Windows tray builds (macOS: build on a Mac)
	@mkdir -p dist
	GOOS=linux GOARCH=amd64 go build -tags tray -ldflags "$(LDFLAGS)" -o dist/cpm-tray-linux-amd64 .
	GOOS=linux GOARCH=arm64 go build -tags tray -ldflags "$(LDFLAGS)" -o dist/cpm-tray-linux-arm64 .
	GOOS=windows GOARCH=amd64 go build -tags tray -ldflags "$(LDFLAGS) -H=windowsgui" -o dist/cpm-tray-windows-amd64.exe .
clean:
	rm -rf dist cpm cpm.exe
