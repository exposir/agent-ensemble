.PHONY: web web-test build app install test race vet gate clean

BIN := bin/ensemble

web:
	cd web && npm run build

web-test:
	cd web && npm test

build:
	./scripts/build.sh $(BIN)

app: build
	./macos/build_app.sh

install: build
	mkdir -p $(HOME)/.local/bin
	ln -sf $(CURDIR)/$(BIN) $(HOME)/.local/bin/ensemble
	@echo "Linked $(HOME)/.local/bin/ensemble -> $(CURDIR)/$(BIN)"

vet:
	go vet ./...

test: vet
	go test -v ./...

race: vet
	go test -race -p 4 -count=1 ./...

gate:
	./scripts/gate.sh

clean:
	rm -rf bin/ dist/ macos/build/ coverage.out
