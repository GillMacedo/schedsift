Add a test for this input that schedsift must refuse: $ARGUMENTS

1. Make the input from a real run where you can (a real program, a real crash, a real `go` command), not by hand. A file goes in `tests/testdata/bad/` and is described in `examples/README.md`; a variation of an existing trace goes in `TestRefusedInputs` in `plugin/scripts/schedsift_test.go`; a live run goes in `tests/integration_test.go`.
2. Run `make test`. The input must exit 2 with nothing on standard output, with and without `-fail`. If it doesn't, fix the tool.
