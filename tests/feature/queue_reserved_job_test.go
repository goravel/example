package feature

import (
	"sync"
	"testing"
	"time"

	contractsqueue "github.com/goravel/framework/contracts/queue"
	"github.com/goravel/framework/support/carbon"
	"github.com/stretchr/testify/suite"

	"goravel/app/facades"
	"goravel/app/jobs"
	"goravel/tests"
)

// QueueReservedJobTestSuite covers framework#1670: the database driver
// recovers jobs whose reservation expired after a worker crashed, and leaves
// reservations still within retry_after alone.
type QueueReservedJobTestSuite struct {
	suite.Suite
	tests.TestCase
}

func TestQueueReservedJobTestSuite(t *testing.T) {
	suite.Run(t, &QueueReservedJobTestSuite{})
}

func (s *QueueReservedJobTestSuite) SetupSuite() {
	scope, err := tests.OverrideConfig(map[string]any{
		"app.disabled_runners": []string{"goravel:queue", "app:queue:database", "app:queue:test"},
	})
	s.Require().NoError(err)
	s.T().Cleanup(func() { s.NoError(scope.Restore()) })
}

func (s *QueueReservedJobTestSuite) SetupTest() {
	s.RefreshDatabase()

	jobs.ResetTestResult()
}

// dispatchReservedJob dispatches a job on the database connection and marks
// its row as reserved by a worker at reservedAt, as a crashed worker would.
func (s *QueueReservedJobTestSuite) dispatchReservedJob(reservedAt *carbon.Carbon) {
	s.Require().NoError(facades.Queue().Job(&jobs.Test{}, []contractsqueue.Arg{
		{Type: "string", Value: "reserved"},
	}).OnConnection("database").OnQueue("default").Dispatch())

	var rows []struct {
		ID uint `db:"id"`
	}
	s.Require().NoError(facades.DB().Table("jobs").Get(&rows))
	s.Require().Len(rows, 1)

	_, err := facades.DB().Table("jobs").Where("id", rows[0].ID).Update(map[string]any{
		"attempts":    1,
		"reserved_at": carbon.NewDateTime(reservedAt),
	})
	s.Require().NoError(err)
}

func (s *QueueReservedJobTestSuite) startWorker() (stop func()) {
	worker := facades.Queue().Worker(contractsqueue.Args{
		Connection: "database",
		Queue:      "default",
		Concurrent: 1,
	})
	errCh := make(chan error, 1)
	go func() { errCh <- worker.Run() }()

	var once sync.Once
	return func() {
		once.Do(func() {
			s.NoError(worker.Shutdown())
			s.NoError(<-errCh)
		})
	}
}

func (s *QueueReservedJobTestSuite) TestWorkerPopsExpiredReservedJob() {
	retryAfter := facades.Config().GetInt("queue.connections.database.retry_after", 60)
	s.dispatchReservedJob(carbon.Now().SubSeconds(retryAfter + 1))

	stop := s.startWorker()
	defer stop()

	s.Require().Eventually(func() bool {
		count, err := facades.DB().Table("jobs").Count()
		return err == nil && count == 0
	}, 5*time.Second, 25*time.Millisecond)

	stop()
	s.Equal([]any{"reserved"}, jobs.TestResultSnapshot())
}

func (s *QueueReservedJobTestSuite) TestWorkerLeavesReservedJobWithinRetryAfter() {
	s.dispatchReservedJob(carbon.Now())

	stop := s.startWorker()
	defer stop()

	// The pop loop polls immediately and then every ~1s; cover two polls
	// while staying far below retry_after.
	s.Require().Never(func() bool {
		return len(jobs.TestResultSnapshot()) > 0
	}, 1500*time.Millisecond, 25*time.Millisecond)

	stop()
	count, err := facades.DB().Table("jobs").Count()
	s.Require().NoError(err)
	s.Equal(int64(1), count)
	s.Empty(jobs.TestResultSnapshot())
}
