package jobs

import (
	"errors"
	"sync"
)

var (
	TestErrResult   []any
	TestErrResultMu sync.Mutex
)

type TestErr struct {
}

// Signature The name and signature of the job.
func (r *TestErr) Signature() string {
	return "test_err"
}

// Handle Execute the job.
func (r *TestErr) Handle(args ...any) error {
	if len(args) > 0 {
		TestErrResultMu.Lock()
		TestErrResult = append(TestErrResult, args...)
		TestErrResultMu.Unlock()
	}

	return errors.New("test error")
}

// ResetTestErrResult clears the recorded args of TestErr.
func ResetTestErrResult() {
	TestErrResultMu.Lock()
	defer TestErrResultMu.Unlock()

	TestErrResult = nil
}

// TestErrResultSnapshot returns a copy of the recorded args of TestErr.
func TestErrResultSnapshot() []any {
	TestErrResultMu.Lock()
	defer TestErrResultMu.Unlock()

	return append([]any(nil), TestErrResult...)
}
