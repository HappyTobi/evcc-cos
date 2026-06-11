.PHONY: fmt lint test build run docker smoke images

# Build metadata stamped into the binary via -ldflags.
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
DATE    ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
VPKG    := github.com/HappyTobi/evcc-cos/server/version
LDFLAGS := -X $(VPKG).Version=$(VERSION) -X $(VPKG).Commit=$(COMMIT) -X $(VPKG).Date=$(DATE)

# Car hero image pipeline. Drop a raw image (png/jpg/webp/avif) into
# CAR_SRC_DIR and `make images` removes its background and normalizes it to a
# common transparent canvas in CAR_OUT_DIR (embedded into the binary). The
# step is incremental: only changed/new sources are reprocessed.
CAR_SRC_DIR := assets/car
CAR_OUT_DIR := server/routes/webui
VENV        := .venv
PY          := $(VENV)/bin/python

fmt:
	gofmt -w .

lint:
	go vet ./...
	@command -v golangci-lint >/dev/null && golangci-lint run || echo "(golangci-lint not installed, skipping)"

test:
	go test ./...

# images prepares the car hero PNGs from raw sources in $(CAR_SRC_DIR).
# It provisions a local Python venv with the imaging deps on first run.
images:
	@if [ ! -d "$(CAR_SRC_DIR)" ]; then \
		echo "(no $(CAR_SRC_DIR) directory, skipping image prep)"; \
	else \
		if [ ! -x "$(PY)" ]; then \
			echo "creating Python venv in $(VENV)"; \
			python3 -m venv $(VENV); \
		fi; \
		$(PY) -c "import PIL, rembg" 2>/dev/null || { \
			echo "installing imaging deps into $(VENV)"; \
			$(PY) -m pip install -q -r scripts/requirements-images.txt; \
		}; \
		$(PY) scripts/prepare_car_images.py --src "$(CAR_SRC_DIR)" --out "$(CAR_OUT_DIR)"; \
	fi

build: images
	mkdir -p bin
	go build -ldflags="$(LDFLAGS)" -o bin/evcc-cos ./server

run: images
	go run -ldflags="$(LDFLAGS)" ./server

# smoke boots the built server and verifies that the API responds with the
# documented JSON envelope. Intended for CI.
smoke: build
	@bash scripts/smoke.sh

docker:
	docker build -t evcc-cos .
