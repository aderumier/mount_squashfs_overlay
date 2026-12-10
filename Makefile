# squashoverlay – Makefile
#
# Build a Windows .exe from Linux using go-winfsp.
# No CGO or mingw-w64 is required.
#
# Build targets:
#   make              – build mount.exe
#   make vendor       – go mod vendor + apply patches
#   make test-win     – overlay tests (Windows build run under Wine)
#   make clean        – remove built binary

BINARY      := mount.exe
GOOS        := windows
GOARCH      := amd64

.PHONY: all vendor clean help winres test-win

all: $(BINARY)

# ── Windows resources (manifest + version info) ───────────────────────────
winres:
	@echo "Generating Windows resources..."
	go-winres make
	@echo "Done: rsrc_windows_*.syso"

# ── Vendor: fetch upstream modules then apply local patches ───────────────
vendor:
	@echo "Running go mod vendor..."
	go mod vendor
	@echo "Applying patches..."
	@for p in patches/*.patch; do \
		echo "  $$p"; \
		patch -p1 --no-backup-if-mismatch < "$$p"; \
	done
	@echo "Done: vendor/ is ready"

# ── Binary ─────────────────────────────────────────────────────────────────
# vendor/ sentinel: re-vendor automatically if the directory is absent.
vendor/modules.txt:
	$(MAKE) vendor

$(BINARY): vendor/modules.txt $(shell find . -path ./vendor -prune -o -name '*.go' -print) winres
	@echo "Building $(BINARY) (GOOS=$(GOOS) GOARCH=$(GOARCH))..."
	CGO_ENABLED=0 \
	GOOS=$(GOOS) \
	GOARCH=$(GOARCH) \
	go build -tags "xz zstd" -ldflags="-s -w" -trimpath -o $(BINARY) .
	@echo "Done: $(BINARY)"

# ── Tests: the overlay is Windows code, run under Wine on a mksquashfs image ──
test-win: vendor/modules.txt
	rm -rf testdata/src testdata/test.squashfs && mkdir -p testdata/src
	for i in $$(seq 2000); do printf 0123456789; done > testdata/src/lower.txt
	mksquashfs testdata/src testdata/test.squashfs -noappend -quiet >/dev/null
	CGO_ENABLED=0 GOOS=$(GOOS) GOARCH=$(GOARCH) WINEDEBUG=-all \
	go test -tags "xz zstd" -exec wine -run 'Test' .

# ── Housekeeping ───────────────────────────────────────────────────────────
clean:
	rm -f $(BINARY)

# ── Quick help ─────────────────────────────────────────────────────────────
help:
	@echo "Targets:"
	@echo "  make          build mount.exe (vendors automatically if needed)"
	@echo "  make vendor   go mod vendor + apply patches/"
	@echo "  make test-win overlay tests under Wine"
	@echo "  make clean    remove binary"
