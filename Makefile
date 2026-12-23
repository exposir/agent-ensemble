.PHONY: build install test race vet clean

BIN := bin/ensemble

build:
	./scripts/build.sh $(BIN)

install: build
	mkdir -p $(HOME)/.local/bin
	ln -sf $(CURDIR)/$(BIN) $(HOME)/.local/bin/ensemble
	@echo "Linked $(HOME)/.local/bin/ensemble -> $(CURDIR)/$(BIN)"

vet:
	go vet ./...

test: vet
	go test -v ./...

race: vet
	go test -race -count=1 ./...

clean:
	rm -rf bin/ coverage.out
