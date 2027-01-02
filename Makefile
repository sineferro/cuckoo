# What CI runs (.github/workflows), and more. `make check` runs all that CI does but what needs a container, and `make help` lists
# all targets.

SHELL    := bash
GO       ?= go
GOLANGCI ?= github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.16.0
NFPM     ?= github.com/goreleaser/nfpm/v2/cmd/nfpm@v2.49.2
FUZZTIME ?= 40s
CROSS_OS ?= linux freebsd openbsd netbsd
# COUNT=1 runs every test again: without it one whose package is unchanged keeps Go's cached result. PKG narrows test and race.
COUNT    ?=
PKG      ?= ./...
# Empty where neither git nor the archive says it, which leaves the version to what Go knows.
STAMP     = $(shell scripts/version.sh 2>/dev/null)
# JSONDIR=<dir> also keeps each run's events as go test -json in that directory, for their times. Call keep ends the
# command of go test: $(call keep,NAME) writes <dir>/NAME.json and shows the text.
JSONDIR  ?=
asjson   = $(if $(JSONDIR),-json)
keep     = $(if $(JSONDIR),| $(GO) run github.com/sineferro/libhootl/cmd/timings record $(JSONDIR)/$(1).json)
# What make profile runs, and where it puts the CPU profiles. PROFILE_BENCH=<packages> also profiles the benchmarks of those.
PROFILE       ?= ./...
PROFILE_BENCH ?=
PROFILEDIR    ?= local/profile

.PHONY: build test race test-pib fuzz fmt lint cross syntax reference check bin e2e dist packages test-packages \
	test-pib-package test-image test-image-names test-modes pib-changes verdict clean help

## build: every package. make bin makes the programs
build:
	$(GO) build ./...

# go test takes the profile of one package at a time. Each is named after its package, with __ for each slash.
## profile: a CPU profile of the tests of each package, and of the benchmarks of PROFILE_BENCH, into local/profile
.PHONY: profile
profile:
	@mkdir -p $(PROFILEDIR)/tests $(PROFILEDIR)/benchmarks; \
	module=$$($(GO) list -m) || exit 1; failed=""; \
	take() { kind=$$1; pkg=$$2; shift 2; name=$${pkg#"$$module"}; name=$${name#/}; name=$${name:-$${module##*/}}; \
		$(GO) test -count=1 "$$@" -cpuprofile $(PROFILEDIR)/$$kind/$${name//\//__}.pb.gz -o $(PROFILEDIR)/test.bin $$pkg || \
			failed="$$failed $$pkg"; }; \
	tested=$$($(GO) list -f '{{if or .TestGoFiles .XTestGoFiles}}{{.ImportPath}}{{end}}' $(PROFILE)) || exit 1; \
	for pkg in $$tested; do take tests $$pkg; done; \
	if [ -n "$(PROFILE_BENCH)" ]; then \
		measured=$$($(GO) list $(PROFILE_BENCH)) || exit 1; \
		for pkg in $$measured; do take benchmarks $$pkg -run '^$$' -bench .; done; \
	fi; \
	if [ -n "$$failed" ]; then echo "profile: failed:$$failed"; exit 1; fi

## test: every test. One that waits for what never comes ends after a minute, and says where it was
test:
	set -o pipefail; $(GO) test -timeout 60s $(asjson) $(if $(COUNT),-count=$(COUNT)) $(PKG) $(call keep,test)

## race: the same under the race detector
race:
	set -o pipefail; $(GO) test -race -timeout 120s $(asjson) $(if $(COUNT),-count=$(COUNT)) $(PKG) $(call keep,race)

## test-pib: what of the guest's driver pib needs no kernel
test-pib:
	mkdir -p local
	$(CC) -std=gnu11 -g -O1 -Wall -Wextra -Werror -Wno-pointer-arith -fsanitize=address,undefined \
		-fno-sanitize-recover -o local/wire_test third-party/pib/test/wire_test.c
	examples=$$($(GO) list -f '{{.Dir}}' github.com/sineferro/libhootl/net/iblink) && \
		local/wire_test "$$examples/testdata/datagrams.txt"
	if echo '#include <infiniband/verbs.h>' | $(CC) -E - > /dev/null 2>&1; then \
		$(CC) -std=gnu11 -O2 -Wall -Wextra -Werror -o local/verbs_test third-party/pib/test/verbs_test.c -libverbs; \
	else echo "no headers of libibverbs: verbs_test is not compiled"; fi

## pib-changes: third-party/pib/changes.patch, after a change to the driver. A test fails where it is not what this writes
pib-changes:
	scripts/pib-changes.sh

## fuzz: run each fuzz target for FUZZTIME (default 40s); test runs only their seeds
fuzz:
	$(GO) test -run '^$$' -fuzz '^FuzzCommands$$' -fuzztime $(FUZZTIME) -fuzzminimizetime 20x ./internal/hca
	$(GO) test -run '^$$' -fuzz '^FuzzRequests$$' -fuzztime $(FUZZTIME) -fuzzminimizetime 20x ./internal/hca
	$(GO) test -run '^$$' -fuzz '^FuzzLoad$$' -fuzztime $(FUZZTIME) -fuzzminimizetime 20x ./internal/hca
	$(GO) test -run '^$$' -fuzz '^FuzzLoad$$' -fuzztime $(FUZZTIME) -fuzzminimizetime 20x ./internal/device
	$(GO) test -run '^$$' -fuzz '^FuzzLoad$$' -fuzztime $(FUZZTIME) -fuzzminimizetime 20x ./internal/listed
	$(GO) test -run '^$$' -fuzz '^FuzzLoad$$' -fuzztime $(FUZZTIME) -fuzzminimizetime 20x ./internal/rshim
	$(GO) test -run '^$$' -fuzz '^FuzzAccess$$' -fuzztime $(FUZZTIME) -fuzzminimizetime 20x ./internal/rshim
	$(GO) test -run '^$$' -fuzz '^FuzzReport$$' -fuzztime $(FUZZTIME) -fuzzminimizetime 20x ./internal/rshim
	$(GO) test -run '^$$' -fuzz '^FuzzDecoder$$' -fuzztime $(FUZZTIME) ./internal/tmfifo
	$(GO) test -run '^$$' -fuzz '^FuzzRead$$' -fuzztime $(FUZZTIME) ./internal/bootstream
	$(GO) test -run '^$$' -fuzz '^FuzzFile$$' -fuzztime $(FUZZTIME) ./internal/listedfile
	$(GO) test -run '^$$' -fuzz '^FuzzPairs$$' -fuzztime $(FUZZTIME) -fuzzminimizetime 20x ./internal/hca
	$(GO) test -run '^$$' -fuzz '^FuzzFabric$$' -fuzztime $(FUZZTIME) -fuzzminimizetime 20x ./internal/hca
	$(GO) test -run '^$$' -fuzz '^FuzzParse$$' -fuzztime $(FUZZTIME) ./internal/transport
	$(GO) test -run '^$$' -fuzz '^FuzzConnection$$' -fuzztime $(FUZZTIME) -fuzzminimizetime 20x ./internal/transport
	$(GO) test -run '^$$' -fuzz '^FuzzUnwrap$$' -fuzztime $(FUZZTIME) ./internal/roce
	$(GO) test -run '^$$' -fuzz '^FuzzFrames$$' -fuzztime $(FUZZTIME) ./internal/offload
	$(GO) test -run '^$$' -fuzz '^FuzzGateway$$' -fuzztime $(FUZZTIME) ./internal/gateway
	$(GO) test -run '^$$' -fuzz '^FuzzExecute$$' -fuzztime $(FUZZTIME) ./internal/registers
	$(GO) test -run '^$$' -fuzz '^FuzzParse$$' -fuzztime $(FUZZTIME) ./internal/image

## fmt: rewrite files with the configured formatters (gofmt)
fmt:
	$(GO) run $(GOLANGCI) fmt

## lint: gofmt, go vet and golangci-lint (.golangci.yml)
lint:
	test -z "$$(gofmt -l .)"
	$(GO) vet ./...
	$(GO) run $(GOLANGCI) run

## cross: cuckoo builds and vets on each system of CROSS_OS, and what is for the guest for Linux on arm64
cross:
	@set -e; for os in $(CROSS_OS); do echo "cross: $$os"; export GOOS=$$os GOARCH=amd64; \
		$(GO) build -o /dev/null ./cmd/cuckoo; $(GO) vet ./cmd/cuckoo ./internal/...; done
	GOOS=linux GOARCH=arm64 $(GO) build ./...

## syntax: the scripts for a shell and those of e2e can be read. It runs none
syntax:
	@set -e; for f in scripts/*.sh examples/ci/*.sh packaging/*/*.sh; do \
		if head -n 1 "$$f" | grep -q bash; then bash -n "$$f"; else sh -n "$$f"; fi; done
	PYTHONPYCACHEPREFIX=local/pycache python3 -m py_compile e2e/*.py

## reference: docs/reference, of the code. The tests fail where it is not what this writes
reference:
	$(GO) test -count=1 -run '^TestReference$$' ./cmd/cuckoo ./cmd/cuckoo-pib ./internal/cardfile ./internal/control \
		./internal/guest ./internal/hca ./internal/listedfile ./internal/registers -update

## check: all that CI runs but what needs a container, with no test result from the cache
check: COUNT := 1
check: build lint cross syntax test-image-names test race test-pib test-modes dist
	@echo 'check: passed. CI also runs, and this did not:'
	@echo '  make test-image        needs docker or nerdctl. CI runs it on arm64 too'
	@echo '  make test-packages     needs docker or nerdctl'
	@echo '  make test-pib-package  needs docker or nerdctl'
	@echo '  make profile           measures where the CPU time of the tests goes, and judges nothing'
	@echo '  integration.yml        needs checkouts of tyto and flightpath, and a virtual machine: scripts/check-tyto.sh,'
	@echo '                         scripts/check-flightpath.sh'

## bin: the card's program and what e2e needs, into bin
bin:
	$(GO) build -ldflags '-X main.stamped=$(STAMP)' -o bin/cuckoo ./cmd/cuckoo
	$(GO) build -o bin/cuckoo-mkimage ./e2e/mkimage

## e2e: in virtual machines. QEMU, DISK and KEY name what e2e/README.md asks for
e2e: bin
	python3 e2e/tools.py
	python3 e2e/infiniband.py
	python3 e2e/listed.py
	python3 e2e/bluefield.py
	python3 e2e/dpu.py
	python3 e2e/rshim.py
	python3 e2e/lifetimes.py
	python3 e2e/faults.py
	python3 e2e/snapshots.py
	python3 e2e/ethernet.py
	python3 e2e/rdma.py
	python3 e2e/ucx.py
	@test -n "$$SWITCH" || echo "e2e: fabric.py is left out, as SWITCH names no switch"
	test -z "$$SWITCH" || python3 e2e/fabric.py
	python3 e2e/virtual.py
	python3 e2e/bound.py
	python3 e2e/broken.py
	python3 e2e/limits.py
	python3 e2e/cable.py
	python3 e2e/dgram.py
	python3 e2e/joined.py

## dist: the program for each system that a release has, and the licences, into local/dist
dist:
	scripts/build-release.sh local/dist

packages test-packages test-pib-package test-modes: export NFPM := $(NFPM)
## packages: cuckoo-pib for the guest, as deb and rpm, into local/packages
packages:
	scripts/build-packages.sh local/packages

## test-packages: what is in them, and the units, in containers
test-packages: packages
	scripts/test-packages.sh local/packages

## test-pib-package: installed in containers, where DKMS builds the driver: make test-pib-package IMAGES=ubuntu:24.04
test-pib-package: packages
	scripts/test-pib.sh local/packages $(IMAGES)

## test-modes: the modes of the package's files are not up to who builds it
test-modes:
	scripts/test-modes.sh

## test-image: build the image and have it serve each example. It needs BuildKit, by docker or nerdctl
test-image:
	scripts/test-image.sh

## test-image-names: the script that says which release the image tag latest is of
test-image-names:
	scripts/test-image-names.sh

## verdict: fail unless each word of RESULTS is success. The job "ci" judges the other jobs so
verdict:
	@[ -n "$$RESULTS" ] || { echo 'verdict: RESULTS is empty'; exit 1; }
	@for r in $$RESULTS; do [ "$$r" = success ] || { echo "a run ended $$r"; exit 1; }; done

## clean: remove what was built, bin and local, and the test cache
clean:
	rm -rf bin local
	$(GO) clean -testcache

## help: list targets
help:
	@grep -E '^## ' $(MAKEFILE_LIST) | sed 's/^## //'
