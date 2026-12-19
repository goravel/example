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
