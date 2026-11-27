# Atajos del proyecto. El binario vive en go/ y la memoria en .agent-memory/.

PREFIX ?= $(HOME)/.local
GO     := go
COMMIT := $(shell git rev-parse --short HEAD 2>/dev/null || echo dev)

.PHONY: help build test fmt vet check bench init install clean

help: ## Muestra los objetivos disponibles
	@echo "Uso: make [objetivo]"
	@grep -E '^[a-z-]+:.*##' $(MAKEFILE_LIST) | sed 's/:.*##/ → /'

build: ## Compila el CLI en go/acm con la versión y el commit
	cd go && $(GO) build -ldflags "-X main.commit=$(COMMIT)" -o acm ./cmd/acm

test: ## Ejecuta las pruebas de Go
	cd go && $(GO) test ./...

fmt: ## Comprueba el formato sin reescribir
	cd go && test -z "$$(gofmt -l .)"

vet: ## Analiza el código con vet
	cd go && $(GO) vet ./...

check: fmt vet test ## Formato, vet y pruebas
	bash tests/run-tests.sh

bench: ## Regenera el fixture y mide los objetivos M-ACM-01 a M-ACM-04
	python3 tools/gen-fixture.py --db /tmp/acm/memory.db
	python3 tests/benchmark.py --reps 20

init: ## Crea la memoria del proyecto en .agent-memory/
	bash init.sh

install: build ## Enlaza go/acm en $(PREFIX)/bin (requiere autorización del operador)
	mkdir -p $(PREFIX)/bin
	ln -sf "$(abspath go/acm)" $(PREFIX)/bin/acm

clean: ## Retira el binario y los artefactos de prueba
	rm -f go/acm
