# Gateway и Ledger — отдельные Go-модули, поэтому `go test ./...` из корня
# не сработает. Эти цели запускают команды в каждом модуле по очереди.

MODULES := ledger gateway

.PHONY: test cover clean

# Все тесты с детектором гонок.
test:
	@for m in $(MODULES); do \
		echo "== $$m"; \
		(cd $$m && go test -race -count=1 ./...) || exit 1; \
	done

# Покрытие: cover.out и cover.html в каждом модуле + итог по модулю.
cover:
	@for m in $(MODULES); do \
		echo "== $$m"; \
		(cd $$m && go test ./... -count=1 -cover -coverprofile=cover.out \
			&& go tool cover -html=cover.out -o cover.html \
			&& go tool cover -func=cover.out | tail -1) || exit 1; \
	done

clean:
	rm -f ledger/cover.out ledger/cover.html gateway/cover.out gateway/cover.html
