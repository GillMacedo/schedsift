.PHONY: test lint demo

RUN = go run ./plugin/scripts

test:
	test -z "$$(gofmt -l plugin tests examples)"
	go vet ./...
	cd examples/workload && go vet ./...
	go test ./...

lint:
	claude plugin validate ./plugin --strict
	claude plugin validate . --strict

# The examples have findings on purpose, so -fail exits 1 there, and the bad
# inputs exit 2 (go run reports every non-zero exit as 1).
demo:
	$(RUN) -cpus 4 examples/traces/cpu.txt
	$(RUN) examples/traces/threads.txt
	$(RUN) examples/traces/cache-limit.txt
	$(RUN) -fail -cpus 4 examples/traces/serve.txt
	$(RUN) -fail examples/traces/threads.txt > /dev/null || test $$? -eq 1
	! $(RUN) tests/testdata/bad/crash.txt
