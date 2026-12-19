package jobs

import "sync"

var (
	TestResult   []any
	TestResultMu sync.Mutex
)

type Test struct {
}

// Signature The name and signature of the job.
func (r *Test) Signature() string {
	return "test"
}

// Handle Execute the job.
func (r *Test) Handle(args ...any) error {
	if len(args) > 0 {
		TestResultMu.Lock()
		TestResult = append(TestResult, args...)
		TestResultMu.Unlock()
	}
	return nil
}
