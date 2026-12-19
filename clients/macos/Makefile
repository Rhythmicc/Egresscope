TARGET_ARCH ?= universal
MACOSX_MIN_VERSION ?= 14.0

.PHONY: download-core test build-daemon build-app bundle dmg dmg-all clean

download-core:
	TARGET_ARCH=$(TARGET_ARCH) ./scripts/download-core.sh

test:
	cd ../core && go test -v ./...
	cd daemon && go test -v ./...

build-daemon:
	mkdir -p build
	cd daemon && MACOSX_DEPLOYMENT_TARGET=$(MACOSX_MIN_VERSION) CGO_ENABLED=1 GOOS=darwin GOARCH=$(shell uname -m | sed 's/x86_64/amd64/') GOAMD64=v1 CGO_CFLAGS="-mmacosx-version-min=$(MACOSX_MIN_VERSION)" CGO_LDFLAGS="-mmacosx-version-min=$(MACOSX_MIN_VERSION)" go build -trimpath -ldflags="-s -w -X github.com/metacubex/tailscale/version.shortStamp=1.102.3 -X github.com/metacubex/tailscale/version.longStamp=1.102.3-tff0ecd818 -X github.com/metacubex/tailscale/version.gitCommitStamp=ff0ecd818181" -o ../build/egresscoped ./cmd/egresscoped

build-app:
	cd app && swift build -c release $(if $(filter universal,$(TARGET_ARCH)),--arch arm64 --arch x86_64,--arch $(TARGET_ARCH))

bundle:
	TARGET_ARCH=$(TARGET_ARCH) MACOSX_MIN_VERSION=$(MACOSX_MIN_VERSION) ./scripts/bundle-app.sh

dmg:
	TARGET_ARCH=$(TARGET_ARCH) MACOSX_MIN_VERSION=$(MACOSX_MIN_VERSION) ./scripts/package-dmg.sh

dmg-all:
	TARGET_ARCH=arm64 MACOSX_MIN_VERSION=$(MACOSX_MIN_VERSION) ./scripts/package-dmg.sh
	TARGET_ARCH=universal MACOSX_MIN_VERSION=$(MACOSX_MIN_VERSION) ./scripts/package-dmg.sh

clean:
	rm -rf build dist app/.build
