package feature

import (
	"fmt"
	"sync"
	"testing"

	contractsqueue "github.com/goravel/framework/contracts/queue"
	frameworkerrors "github.com/goravel/framework/errors"
	"github.com/goravel/framework/support/carbon"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"

	"goravel/app/facades"
	"goravel/app/jobs"
	"goravel/tests"
)

// QueuePopTestSuite covers the database queue driver: Pop locks the candidate
// row in a transaction on postgres and mysql, and sqlite serializes writers
// with the immediate transaction lock. Concurrent workers never receive the
// same job, and framework#1670 recovers jobs whose reservation expired.
type QueuePopTestSuite struct {
	suite.Suite
	tests.TestCase
}

func TestQueuePopDrivers(t *testing.T) {
	for _, connection := range []string{"sqlite", "postgres", "mysql"} {
		t.Run(connection, func(t *testing.T) {
			overrides := map[string]any{
				"database.default":                      connection,
				"queue.connections.database.connection": connection,
				"app.disabled_runners":                  []string{"goravel:queue", "app:queue:database", "app:queue:test"},
			}

			if connection == "sqlite" {
				// SQLite must wait for the write lock so concurrent Pop calls do not fail.
				overrides["database.connections.sqlite.dsn"] = "file:" + facades.Config().GetString("database.connections.sqlite.database") + "?_txlock=immediate&_pragma=busy_timeout(5000)"
			} else {
				database, err := facades.Testing().Docker().Database(connection)
				require.NoError(t, err)
				require.NoError(t, database.Build())
				defer func() { require.NoError(t, database.Shutdown()) }()
				require.NoError(t, database.Ready())

				overrides["database.connections."+connection+".port"] = database.Config().Port
			}

			scope, err := tests.OverrideConfig(overrides)
			defer func() { require.NoError(t, scope.Restore()) }()
			require.NoError(t, err)

			suite.Run(t, &QueuePopTestSuite{})
		})
	}
}

func (s *QueuePopTestSuite) SetupTest() {
	s.RefreshDatabase()
}

func (s *QueuePopTestSuite) dispatch(arg string) {
	s.NoError(facades.Queue().Job(&jobs.Test{}, []contractsqueue.Arg{
		{Type: "string", Value: arg},
	}).OnConnection("database").OnQueue("default").Dispatch())
}

func (s *QueuePopTestSuite) pendingJobs() int64 {
	count, err := facades.DB().Table("jobs").Count()
	s.Require().NoError(err)

	return count
}

func (s *QueuePopTestSuite) reserve(arg string, reservedAt *carbon.Carbon) {
	s.dispatch(arg)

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

func (s *QueuePopTestSuite) TestPopOnce() {
	s.dispatch("single")

	driver, err := facades.Queue().Connection("database")
	s.Require().NoError(err)

	job, err := driver.Pop("default")
	s.Require().NoError(err)
	s.Equal(1, job.Attempts())
	s.Equal([]contractsqueue.Arg{{Type: "string", Value: "single"}}, job.Task().Args)

	_, err = driver.Pop("default")
	s.ErrorIs(err, frameworkerrors.QueueDriverNoJobFound.Args("default"))
}

func (s *QueuePopTestSuite) TestPopExpiredReservation() {
	retryAfter := facades.Config().GetInt("queue.connections.database.retry_after", 60)
	s.reserve("expired", carbon.Now().SubSeconds(retryAfter+1))

	driver, err := facades.Queue().Connection("database")
	s.Require().NoError(err)

	job, err := driver.Pop("default")
	s.Require().NoError(err)
	s.Equal(2, job.Attempts())
	s.Equal([]contractsqueue.Arg{{Type: "string", Value: "expired"}}, job.Task().Args)

	_, err = driver.Pop("default")
	s.ErrorIs(err, frameworkerrors.QueueDriverNoJobFound.Args("default"))
}

func (s *QueuePopTestSuite) TestPopFreshReservation() {
	s.reserve("fresh", carbon.Now())

	driver, err := facades.Queue().Connection("database")
	s.Require().NoError(err)

	_, err = driver.Pop("default")
	s.ErrorIs(err, frameworkerrors.QueueDriverNoJobFound.Args("default"))
	s.Equal(int64(1), s.pendingJobs())
}

func (s *QueuePopTestSuite) TestConcurrentPopEachJobOnce() {
	const (
		jobCount = 50
		workers  = 4
	)

	wantPops := make(map[string]int, jobCount)
	wantAttempts := make(map[string]int, jobCount)
	for i := 0; i < jobCount; i++ {
		arg := fmt.Sprintf("report-%d", i)
		wantPops[arg] = 1
		wantAttempts[arg] = 1
		s.dispatch(arg)
	}

	driver, err := facades.Queue().Connection("database")
	s.Require().NoError(err)

	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		popped   = make(map[string]int, jobCount)
		attempts = make(map[string]int, jobCount)
		errs     []error
	)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			for {
				job, err := driver.Pop("default")
				if err != nil {
					if frameworkerrors.Is(err, frameworkerrors.QueueDriverNoJobFound) {
						return
					}

					mu.Lock()
					errs = append(errs, err)
					mu.Unlock()
					return
				}

				arg := fmt.Sprint(job.Task().Args[0].Value)
				mu.Lock()
				popped[arg]++
				attempts[arg] = job.Attempts()
				mu.Unlock()

				if err := job.Delete(); err != nil {
					mu.Lock()
					errs = append(errs, err)
					mu.Unlock()
					return
				}
			}
		}()
	}
	wg.Wait()

	s.Empty(errs)
	s.Equal(wantPops, popped)
	s.Equal(wantAttempts, attempts)
	s.Zero(s.pendingJobs())
}
